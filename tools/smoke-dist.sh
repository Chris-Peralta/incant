#!/usr/bin/env bash
# Checks that dist/, or an unpacked release directory given as $1, works
# on its own: copies the helper and its libraries to a fresh directory and
# decodes the fixture's clip there. Run it with the Go module cache hidden
# to prove the binary finds its libraries beside itself.
set -euo pipefail
cd "$(dirname "$0")/.."
src=${1:-dist}
dir=$(mktemp -d)
pid=
trap '[ -n "$pid" ] && { kill $pid 2>/dev/null || true; }; rm -rf "$dir"' EXIT
export INCANT_CONFIG_DIR=$dir/config
if [ -d "$src/Incant.app" ] && [ ! -e "$src/incant" ]; then
  # A macOS release: incant is inside the app, with its libraries.
  cp -R "$src/Incant.app" "$dir/"
  incant=$dir/Incant.app/Contents/MacOS/incant
else
  cp "$src"/incant "$src"/lib* "$dir/"
  incant=$dir/incant
fi
if [ -d "$src/models" ] && [ ! -L "$src/models" ]; then models=$(cd "$src/models" && pwd); else models=$PWD/testdata/external/models; fi
ln -s "$models" "$dir/models"
# decode NAME ARGS: decodes the fixture's clip with ARGS added to
# incant's, failing unless it hears "front pink sun".
decode() {
  local name=$1; shift
  # stdin stays open until the phrase arrives: incant stdio exits when it closes.
  rm -f "$dir/stdin"; mkfifo "$dir/stdin"
  "$incant" stdio -input testdata/fixture/clips/front-pink-sun.wav -fast -dictation-model none -graph-cache none \
    -vocabulary testdata/fixture/awake.json "$@" <"$dir/stdin" >"$dir/stdout" 2>"$dir/stderr" &
  pid=$!
  exec 3>"$dir/stdin"
  want='"method":"phrase","params":{"text":"front pink sun"'
  for _ in $(seq 120); do
    grep -q "$want" "$dir/stdout" && break
    grep -q '"level":"error"' "$dir/stdout" && break
    kill -0 $pid 2>/dev/null || break
    sleep 1
  done
  exec 3>&-
  wait $pid 2>/dev/null || true
  pid=
  if ! grep -q "$want" "$dir/stdout"; then
    echo "FAIL ($name): expected the phrase \"front pink sun\" within 120 s; incant said:"
    cat "$dir/stdout"; tail -20 "$dir/stderr"; exit 1
  fi
}
"$incant" model add sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000   # installed: this chooses it
decode chosen
decode ctc -mode ctc -model "$models/sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms"
# The offline mode, with its transducer, which the models group holds.
decode offline -mode offline -model "$models/sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8"
# The ctc mode with a model that is not streaming, Parakeet's int8 build.
decode "offline ctc" -mode ctc -model "$models/sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8"
echo "dist works on $(uname -s)/$(uname -m)"

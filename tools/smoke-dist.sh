#!/usr/bin/env bash
# Checks that dist/, or an unpacked release directory given as $1, works
# on its own: copies the helper and its libraries to a fresh directory and
# decodes one committed clip there. Run it with the Go module cache hidden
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
emacs -Q --batch -L lisp -L .deps/hatty.el -L .deps/cursorfree.el -L .deps/multiple-cursors.el -L .deps/phony.el -L .deps/simulacrum.el \
  --eval '(progn (require (quote voxmacs))
            (princ (json-serialize (list (cons (quote name) "awake")
                                         (cons (quote grammar) (voxmacs-grammar-protocol-vocabulary (quote awake))))))
            (terpri))' > "$dir/grammar.json"
# stdin stays open until the phrase arrives: incant stdio exits when it closes.
mkfifo "$dir/stdin"
"$incant" stdio -input testdata/ci/clips/001-0-clean.wav -fast -dictation-model none -graph-cache none \
  -vocabulary "$dir/grammar.json" <"$dir/stdin" >"$dir/stdout" 2>"$dir/stderr" &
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
if grep -q "$want" "$dir/stdout"; then
  echo "dist works on $(uname -s)/$(uname -m)"
else
  echo "FAIL: expected the phrase \"front pink sun\" within 120 s; incant said:"
  cat "$dir/stdout"; tail -20 "$dir/stderr"; exit 1
fi

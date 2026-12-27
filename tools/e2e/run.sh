#!/usr/bin/env bash
# End-to-end suite: run.sh DIR, DIR a command set's measurement
# directory. Its session clips (DIR/testdata/sessions) drive the real
# helper and the command set's client, through file input and through a
# PulseAudio null-sink virtual microphone. DIR/tools/e2e-session.sh is
# the client's driver: `prepare` once, then `run` for each session, with
# INCANT_PROGRAM (the helper built here), INCANT_SESSION (the rendered
# session), INCANT_INPUT (file or mic), INCANT_SINK and
# INCANT_HELPER_ARGS set; it prints a result line and fails when the
# session does.
set -uo pipefail
if [ $# -ne 1 ] || [ ! -d "$1" ]; then echo "usage: $0 DIR" >&2; exit 2; fi
commands=$(cd "$1" && pwd)
cd "$(dirname "$0")/../.."
sessions=testdata/external/sets/sessions
if [ ! -d testdata/external/models ]; then
  echo "skipped: models missing (run tools/fetch-testdata/fetch.sh)"; exit 0
fi
tools/build-dist.sh
"$commands/tools/e2e-session.sh" prepare || exit 1
for spec in "$commands"/testdata/sessions/*.json; do
  if [ ! "$sessions/$(basename "$spec")" -nt "$spec" ]; then
    go run ./cmd/testaudio -commands "$commands" sessions || exit 1
    break
  fi
done
helper_args=${INCANT_HELPER_ARGS:-$(cat tools/e2e/helper-args)}
inputs=${INCANT_E2E_INPUTS:-"file mic"}

# Incant reads no config of the user's.
INCANT_CONFIG_DIR=$(mktemp -d)
export INCANT_CONFIG_DIR
# Installed, so add chooses them and downloads nothing.
for m in sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000 \
         sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8 \
         sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01; do
  [ -d "testdata/external/models/$m" ] || { echo "no $m (run tools/fetch-testdata/fetch.sh models dictation)"; exit 1; }
  dist/incant model add "$m" >/dev/null </dev/null || exit 1
done
sink=incant_e2e_$$
module=
trap 'rm -rf "$INCANT_CONFIG_DIR"; [ -n "$module" ] && pactl unload-module $module' EXIT
if [[ $inputs == *mic* ]]; then
  if ! module=$(pactl load-module module-null-sink sink_name=$sink 2>/dev/null); then
    module=
    echo "no PulseAudio server: skipping virtual-microphone input"
    inputs=${inputs//mic/}
  fi
fi

# Each input runs its sessions in turn, and the inputs run side by side:
# the machine is idle while sessions play, so two helpers at once keep
# the timing of one. Not on a small machine with an empty graph cache,
# such as CI's: INCANT_E2E_SERIAL=1 runs them one after the other, so
# the first builds the graphs the next one loads.
run_input() {
  local input=$1 fail=0 log=/tmp/incant-e2e-$$-$1.log
  for s in "$sessions"/*.json; do
    out=$(INCANT_PROGRAM=$PWD/dist/incant INCANT_SESSION=$s INCANT_INPUT=$input INCANT_SINK=$sink INCANT_HELPER_ARGS="$helper_args" \
          "$commands/tools/e2e-session.sh" run 2>"$log")
    status=$?
    echo "$out"
    if [ $status -ne 0 ]; then
      fail=1
      echo "  FAILED $(basename "$s") $input; driver log:"; sed 's/^/    /' "$log" | tail -40
    fi
  done
  rm -f "$log"
  return $fail
}

fail=0
pids=()
for input in $inputs; do
  if [ -n "${INCANT_E2E_SERIAL:-}" ]; then
    run_input "$input" >"/tmp/incant-e2e-$$-$input.out" || fail=1
  else
    run_input "$input" >"/tmp/incant-e2e-$$-$input.out" & pids+=($!)
  fi
done
for pid in "${pids[@]}"; do wait "$pid" || fail=1; done
for input in $inputs; do
  cat "/tmp/incant-e2e-$$-$input.out"
  rm -f "/tmp/incant-e2e-$$-$input.out"
done
exit $fail

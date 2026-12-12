#!/usr/bin/env bash
# End-to-end suite: session clips drive the real helper and a real Emacs,
# through file input and through a PulseAudio null-sink virtual microphone.
set -uo pipefail
cd "$(dirname "$0")/../.."
# Tome's sessions, driven by its Emacs side, until the tools take a
# command set's directory.
commands=$(cd ../tome && pwd)
sessions=testdata/external/sets/sessions
if [ ! -d testdata/external/models ]; then
  echo "skipped: models missing (run tools/fetch-testdata/fetch.sh)"; exit 0
fi
tools/build-dist.sh
"$commands/tools/deps.sh"
for spec in "$commands"/testdata/sessions/*.json; do
  if [ ! "$sessions/$(basename "$spec")" -nt "$spec" ]; then
    go run ./cmd/testaudio -commands "$commands" sessions || exit 1
    break
  fi
done
helper_args=${VOXMACS_HELPER_ARGS:-$(cat tools/e2e/helper-args)}
inputs=${VOXMACS_E2E_INPUTS:-"file mic"}

# Incant reads no config of the user's.
INCANT_CONFIG_DIR=$(mktemp -d)
export INCANT_CONFIG_DIR
sink=voxmacs_e2e_$$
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
# such as CI's: VOXMACS_E2E_SERIAL=1 runs them one after the other, so
# the first builds the graphs the next one loads.
run_input() {
  local input=$1 fail=0 log=/tmp/voxmacs-e2e-$$-$1.log
  for s in "$sessions"/*.json; do
    out=$(VOXMACS_SESSION=$s VOXMACS_INPUT=$input VOXMACS_SINK=$sink VOXMACS_HELPER_ARGS="$helper_args" \
          "$commands/tools/emacs.sh" -l "$commands/tools/e2e.el" 2>"$log")
    status=$?
    echo "$out"
    if [ $status -ne 0 ]; then
      fail=1
      echo "  FAILED $(basename "$s") $input; Emacs log:"; sed 's/^/    /' "$log" | tail -40
    fi
  done
  rm -f "$log"
  return $fail
}

fail=0
pids=()
for input in $inputs; do
  if [ -n "${VOXMACS_E2E_SERIAL:-}" ]; then
    run_input "$input" >"/tmp/voxmacs-e2e-$$-$input.out" || fail=1
  else
    run_input "$input" >"/tmp/voxmacs-e2e-$$-$input.out" & pids+=($!)
  fi
done
for pid in "${pids[@]}"; do wait "$pid" || fail=1; done
for input in $inputs; do
  cat "/tmp/voxmacs-e2e-$$-$input.out"
  rm -f "/tmp/voxmacs-e2e-$$-$input.out"
done
exit $fail

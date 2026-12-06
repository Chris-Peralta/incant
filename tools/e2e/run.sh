#!/usr/bin/env bash
# End-to-end suite: session clips drive the real helper and a real Emacs,
# through file input and through a PulseAudio null-sink virtual microphone.
set -uo pipefail
cd "$(dirname "$0")/../.."
sessions=testdata/external/sets/sessions
if [ ! -d testdata/external/models ]; then
  echo "skipped: models missing (run tools/fetch-testdata/fetch.sh)"; exit 0
fi
tools/build-dist.sh
tools/deps.sh
for spec in testdata/sessions/*.json; do
  if [ ! "$sessions/$(basename "$spec")" -nt "$spec" ]; then
    (cd helper && go run ./cmd/testaudio sessions) || exit 1
    break
  fi
done
helper_args=${VOXMACS_HELPER_ARGS:-$(cat tools/e2e/helper-args)}
inputs=${VOXMACS_E2E_INPUTS:-"file mic"}

sink=voxmacs_e2e_$$
module=
if [[ $inputs == *mic* ]]; then
  if module=$(pactl load-module module-null-sink sink_name=$sink 2>/dev/null); then
    trap 'pactl unload-module $module' EXIT
  else
    echo "no PulseAudio server: skipping virtual-microphone input"
    inputs=${inputs//mic/}
  fi
fi

fail=0
for s in "$sessions"/*.json; do
  for input in $inputs; do
    out=$(VOXMACS_SESSION=$s VOXMACS_INPUT=$input VOXMACS_SINK=$sink VOXMACS_HELPER_ARGS="$helper_args" \
          emacs -Q -batch -L lisp -L .deps/hatty.el -L .deps/cursorfree.el -L .deps/multiple-cursors.el -L .deps/phony.el -L .deps/simulacrum.el -l tools/e2e/e2e.el 2>/tmp/voxmacs-e2e-$$.log)
    status=$?
    echo "$out"
    if [ $status -ne 0 ]; then
      fail=1
      echo "  FAILED $(basename "$s") $input; Emacs log:"; sed 's/^/    /' /tmp/voxmacs-e2e-$$.log | tail -40
    fi
  done
done
rm -f /tmp/voxmacs-e2e-$$.log
exit $fail

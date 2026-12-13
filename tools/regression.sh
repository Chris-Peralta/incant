#!/usr/bin/env bash
# Recognizer regression on a command set's committed CI clips:
# regression.sh DIR [--update], DIR its measurement directory. Runs the
# clips of DIR/testdata/ci/manifest.jsonl with the config and slot fills
# of DIR/testdata/ci/baseline.json, then checks DIR/testdata/gates.json
# (`bakeoff gate`). `--update` runs the chosen config instead and records
# it and its accuracy as the baseline, writing it if missing.
set -euo pipefail
if [ $# -lt 1 ] || [ ! -d "$1" ]; then echo "usage: $0 DIR [--update]" >&2; exit 2; fi
commands=$(cd "$1" && pwd)
update=
[ "${2:-}" = --update ] && update=update
cd "$(dirname "$0")/.."
if [ ! -d testdata/external/models ]; then echo "skipped: models missing"; exit 0; fi
source tools/baseline.sh
flags=(-commands "$commands" -config "$config" -set ci -tag regression)
go run ./cmd/bakeoff "${flags[@]}" -workers 2 "${fills[@]}" >/dev/null
go run ./cmd/bakeoff "${flags[@]}" gate $update

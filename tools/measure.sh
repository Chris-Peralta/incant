#!/usr/bin/env bash
# Measures a command set's set from its script: measure.sh DIR SET, DIR
# its measurement directory and DIR/testdata/SET-script.json written
# (testaudio SET-script, or the command set's own writer). Renders it
# as the set measure-BASENAME-SET,
# only the conditions in $CONDITIONS (default clean, which needs no
# noise datasets), runs it with the config and slot fills of
# DIR/testdata/ci/baseline.json, or else the chosen config, and checks
# DIR/testdata/gates.json.
set -euo pipefail
if [ $# -ne 2 ] || [ ! -d "$1" ]; then echo "usage: $0 DIR SET" >&2; exit 2; fi
commands=$(cd "$1" && pwd)
set=$2
cd "$(dirname "$0")/.."
if [ ! -f "$commands/testdata/$set-script.json" ]; then
  echo "no script $commands/testdata/$set-script.json: write it first" >&2; exit 2
fi
if [ ! -d testdata/external/models ]; then echo "skipped: models missing"; exit 0; fi
source tools/baseline.sh
# Its own name, so it never replaces a render of the full set.
rendered=measure-$(basename "$commands")-$set
go run ./cmd/testaudio -commands "$commands" -conditions "${CONDITIONS:-clean}" \
  -script "$commands/testdata/$set-script.json" -set "$rendered" render
flags=(-commands "$commands" -config "$config" -set "$rendered")

go run ./cmd/bakeoff "${flags[@]}" -workers 2 "${fills[@]}" >/dev/null
go run ./cmd/bakeoff "${flags[@]}" gate

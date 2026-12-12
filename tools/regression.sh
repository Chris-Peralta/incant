#!/usr/bin/env bash
# Recognizer regression on the committed CI subset with the chosen config
# (tools/bakeoff/chosen). Fails on any false wake in the negative slice, or
# on accuracy more than 5 points under the baseline in
# Tome's testdata/ci/baseline.json. Awake false commands are only reported: the
# user sleeps voxmacs before talking. `--update` rewrites the baseline.
set -euo pipefail
cd "$(dirname "$0")/.."
if [ ! -f tools/bakeoff/chosen ]; then echo "skipped: no recognizer chosen yet"; exit 0; fi
config=$(cat tools/bakeoff/chosen)
if [ ! -d testdata/external/models ]; then echo "skipped: models missing"; exit 0; fi
# Tome's clips and baseline, until the tools take a command set's directory.
commands=$(cd ../tome && pwd)
out=testdata/external/bakeoff
go run ./cmd/bakeoff -commands "$commands" -config "$config" -set ci -tag regression -workers 2 -emacs-commands "$commands/testdata/emacs-commands.txt" >/dev/null
results=$out/$config/ci-regression.jsonl
accuracy=$(jq -s '[.[] | select(.clip.kind=="command") | (.clip.text == ([.emissions[]? | select(.rejected|not) | .text] | join("|")))] | (map(select(.)) | length) / length' "$results")
false_count() { jq -s --arg asleep "$1" '[.[] | select(.clip.kind=="negative") | select((.vocabulary|startswith("asleep:")) == ($asleep=="yes")) | .emissions[]? | select(.rejected|not)] | length' "$results"; }
false_commands=$(false_count no)
false_wakes=$(false_count yes)
echo "config $config: accuracy $accuracy, on negatives: false commands awake $false_commands, false wakes $false_wakes"
if [ "${1:-}" = --update ]; then
  jq -n --arg c "$config" --argjson a "$accuracy" '{config: $c, accuracy: $a}' > "$commands/testdata/ci/baseline.json"
  echo "baseline updated"; exit 0
fi
baseline=$(jq -r .accuracy "$commands/testdata/ci/baseline.json")
status=0
if [ "$false_wakes" -gt 0 ]; then echo "FAIL: false wakes"; status=1; fi
if jq -n --argjson a "$accuracy" --argjson b "$baseline" -e '$a < $b - 0.05' >/dev/null; then
  echo "FAIL: accuracy $accuracy below baseline $baseline"; status=1
fi
exit $status

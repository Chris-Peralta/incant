#!/usr/bin/env bash
# Recognizer regression on the committed CI subset with the chosen config
# (tools/bakeoff/chosen). Fails on any executable false command in the
# negative slice, or on accuracy more than 5 points under the baseline in
# testdata/ci/baseline.json. `--update` rewrites the baseline.
set -euo pipefail
cd "$(dirname "$0")/.."
if [ ! -f tools/bakeoff/chosen ]; then echo "skipped: no recognizer chosen yet"; exit 0; fi
config=$(cat tools/bakeoff/chosen)
if [ ! -d testdata/external/models ]; then echo "skipped: models missing"; exit 0; fi
out=testdata/external/bakeoff
(cd helper && go run ./cmd/bakeoff -root .. -config "$config" -set ci -tag regression -workers 4 -emacs-commands ../testdata/emacs-commands.txt >/dev/null)
results=$out/$config/ci-regression.jsonl
accuracy=$(jq -s '[.[] | select(.clip.kind=="command") | (.clip.text == ([.emissions[]? | select(.rejected|not) | .text] | join("|")))] | (map(select(.)) | length) / length' "$results")
false_commands=$(jq -s '[.[] | select(.clip.kind=="negative") | .emissions[]? | select(.rejected|not)] | length' "$results")
echo "config $config: accuracy $accuracy, false commands on negatives $false_commands"
if [ "${1:-}" = --update ]; then
  jq -n --arg c "$config" --argjson a "$accuracy" '{config: $c, accuracy: $a}' > testdata/ci/baseline.json
  echo "baseline updated"; exit 0
fi
baseline=$(jq -r .accuracy testdata/ci/baseline.json)
status=0
if [ "$false_commands" -gt 0 ]; then echo "FAIL: executable false commands"; status=1; fi
if jq -n --argjson a "$accuracy" --argjson b "$baseline" -e '$a < $b - 0.05' >/dev/null; then
  echo "FAIL: accuracy $accuracy below baseline $baseline"; status=1
fi
exit $status

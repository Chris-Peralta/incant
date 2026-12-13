# Sourced with $commands, a measurement directory, and $update set to
# record a baseline: sets $config, the baseline's, or the chosen one
# when there is none or on update, and $fills, -fill flags for the
# baseline's slot fills.
baseline=$commands/testdata/ci/baseline.json
config=$(cat tools/bakeoff/chosen)
fills=()
if [ -f "$baseline" ]; then
  [ -n "${update:-}" ] || config=$(jq -r .config "$baseline")
  while IFS=$'\t' read -r slot file; do
    fills+=(-fill "$slot=$commands/$file")
  done < <(jq -r '.fill // {} | to_entries[] | [.key, .value] | @tsv' "$baseline")
fi

# Measuring a command set

Incant's measurement tools read a command set's words, test sets and
gates from its measurement directory, named with `-commands DIR` (Go
tools) or as the first argument (scripts). They name no command set of
their own. `testdata/minimal/` is the smallest such directory: a
grammar, one sampled set and a gate, which CI renders and scores.

## The directory

Required:

- `grammar/vocabulary.json`: the vocabulary file. Named vocabularies
  (`templates`, by vocabulary name, and `mixes` of them), the lists
  (`slots`) and rules they use, the wake phrase (`wake.phrase`) and
  `meanings` (the `meanings/1` extension). A slot left empty is one the
  client fills at runtime. Commands are said in the vocabulary `awake`
  unless a script names another.
- `testdata/sets.json`: the test sets, each `{"name", "covers",
  "sample"}`. A `sample` writes the set's script from the grammar:
  `per_entry` phrases for each entry of each list or `{literal}` in
  `entries` (all a list's entries when its value is empty), in
  `vocabulary` (default `awake`), with the lists of the JSON file `fill`
  (under `testdata/`) filled first. A set without a sample has its
  script written by the command set's own tools.
- `testdata/NAME-script.json`: each set's script, `{"seed", "commands":
  [{"id", "text", "vocabulary"}]}`. Commit it once measured: a script
  stays as it was, so later runs measure the same phrases.
- `testdata/gates.json`: the gates, each optional:
  - `min_accuracy`: the least share of command clips heard right;
  - `max_accuracy_drop`: how far the `ci` set's accuracy may fall under
    its baseline's;
  - `max_false_wakes`: the most wake phrases heard in the negatives.

  Awake false commands on negatives are reported, never gated.

Optional:

- `grammar/conformance.json`: cases `incant conformance` checks.
- `testdata/ci/`: committed clips the regression runs with no TTS:
  `manifest.jsonl`, the clips, `baseline.json` (`config`, the bake-off
  config measured with; `fill`, slots filled from files of lines, paths
  from the directory; `accuracy`) and `subset.json`, which `testaudio
  subset` copies the clips by (`sets`: `{"set", "clips"}` taken from
  each rendered set; `wake`: the wake phrases from one; and
  `negative_seconds` of LibriSpeech).
- `testdata/sessions/`: end-to-end sessions, and `tools/e2e-session.sh`,
  the client's driver `tools/e2e/run.sh` runs them with (its usage
  there).
- The set named `commands` is the main one: `testaudio spliced`, the
  `switch-gap` set and the report's worst words draw from it.

Rendered sets, negatives and bake-off results go in Incant's
`testdata/external/` (gitignored).

## From a grammar to a measurement

1. `incant lint GRAMMAR` (or `incant lint -vocabulary awake
   grammar/vocabulary.json`): words alike, short words, phrases two
   templates take, templates never heard. A vocabulary file's empty
   slots count as filled. It warns; measuring decides.
2. Write `testdata/sets.json` with a sampled set, and
   `go run ./cmd/testaudio -commands DIR NAME-script`.
3. Set a gate in `testdata/gates.json`.
4. `tools/measure.sh DIR NAME`: renders the set (clean only unless
   `CONDITIONS` names more, which need the noise datasets), runs it with
   the baseline's config and fills (else the chosen config), and checks
   the gates.
5. For a full measurement: `go run ./cmd/testaudio -commands DIR
   NAME-tts`, then `go run ./cmd/bakeoff -commands DIR -config CONFIG
   -set NAME-tts -tag TAG`, `bakeoff ... -report-tag TAG report` and
   `bakeoff ... gate` with the run's flags. `-fill SLOT=FILE` and
   `-slots FILE` fill runtime lists; `-templates FILE` adds a user's
   templates.
6. To keep a regression: render, `testaudio -commands DIR subset`, and
   `tools/regression.sh DIR --update` to record the baseline, with the
   chosen config (write its `fill` first if runtime lists need filling);
   `tools/regression.sh DIR` then checks the gates on every change.

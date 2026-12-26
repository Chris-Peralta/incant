# Measuring a command set

Incant's measurement tools read a command set's words, test sets and
gates from the command set's measurement directory. Go tools take the
directory with `-commands DIR`; scripts take it as the first argument.
The tools do not name any command set of their own.
`testdata/minimal/` is the smallest such directory: a grammar, one
sampled set and a gate. CI renders and scores it.

## The directory

Required files:

- `grammar/vocabulary.json`: the vocabulary file. It holds:
  - named vocabularies (`templates`, by vocabulary name, and `mixes` of
    them);
  - the lists (`slots`) and rules they use;
  - the wake phrase (`wake.phrase`);
  - `meanings` (the `meanings/1` extension).

  An empty slot is a list the client fills at runtime. Commands are
  said in the vocabulary `awake`, unless a script names another one.
- `testdata/sets.json`: the test sets. Each is `{"name", "covers",
  "sample"}`.
  - A set with a `sample` gets its script written from the grammar. It
    writes `per_entry` phrases for each entry of each list (or
    `{literal}`) named in `entries`. If a list's value in `entries` is
    empty, all of that list's entries are used.
  - The phrases use the vocabulary named in `vocabulary` (default
    `awake`).
  - The lists in the JSON file named by `fill` (under `testdata/`) are
    filled first.
  - A set without a `sample` has its script written by the command
    set's own tools.
- `testdata/NAME-script.json`: the script of each set, `{"seed",
  "commands": [{"id", "text", "vocabulary"}]}`. Commit it once you have
  measured with it. A script never changes after that, so later runs
  measure the same phrases.
- `testdata/gates.json`: the gates. Each one is optional:
  - `min_accuracy`: the lowest share of command clips that must be
    heard correctly;
  - `max_accuracy_drop`: how far the `ci` set's accuracy may fall below
    its baseline;
  - `max_false_wakes`: the most wake phrases that may be heard in the
    negatives;
  - `min_wake_model_accuracy` and `max_wake_model_false_wakes`: the
    lowest share of wake phrases heard and the most false wakes, for a
    config with a wake model (`-wake` at the end of its name). They
    replace the gates above. The regression checks them on the `ci`
    set's asleep clips, if it has any.

  False commands on negatives while awake are reported, but never
  gated.

Optional files:

- `grammar/conformance.json`: cases that `incant conformance` checks.
- `testdata/ci/`: committed clips that the regression runs without TTS.
  It holds:
  - `manifest.jsonl` and the clips;
  - `baseline.json`: `config` (the bake-off config it was measured
    with), `fill` (slots filled from files of lines, with paths
    relative to the directory) and `accuracy`;
  - `subset.json`, which tells `testaudio subset` which clips to copy:
    `sets` (`{"set", "clips"}`, taken from each rendered set), `wake`
    (the wake phrases, from one set) and `negative_seconds` (seconds of
    LibriSpeech).
- `testdata/sessions/`: end-to-end sessions, and
  `tools/e2e-session.sh`, the client's driver. `tools/e2e/run.sh` runs
  the sessions with it (see its usage there).
- The set named `commands` is the main one. `testaudio spliced`, the
  `switch-gap` set and the report's worst words all draw from it.

Rendered sets, negatives and bake-off results go in Incant's
`testdata/external/` (gitignored).

## From a grammar to a measurement

1. Run `incant lint GRAMMAR` (or `incant lint -vocabulary awake
   grammar/vocabulary.json`). It finds words that sound alike, short
   words, phrases that two templates both accept, and templates that
   can never be heard. Empty slots in a vocabulary file count as
   filled. Lint only warns; measuring decides.
2. Write `testdata/sets.json` with a sampled set, and run
   `go run ./cmd/testaudio -commands DIR NAME-script`.
3. Set a gate in `testdata/gates.json`.
4. Run `tools/measure.sh DIR NAME`. It renders the set (clean only,
   unless `CONDITIONS` names more; those need the noise datasets). It
   runs the set with the baseline's config and fills (or the chosen
   config if there is no baseline), and checks the gates.
5. For a full measurement, run `go run ./cmd/testaudio -commands DIR
   NAME-tts`, then `go run ./cmd/bakeoff -commands DIR -config CONFIG
   -set NAME-tts -tag TAG`. Then run `bakeoff ... -report-tag TAG
   report` and `bakeoff ... gate` with the same flags as the run.
   `-fill SLOT=FILE` and `-slots FILE` fill runtime lists.
   `-templates FILE` adds a user's templates.
6. To keep a regression: render, run `testaudio -commands DIR subset`,
   and run `tools/regression.sh DIR --update` to record the baseline
   with the chosen config. If runtime lists need filling, write the
   baseline's `fill` first. After that, `tools/regression.sh DIR` checks
   the gates on every change.

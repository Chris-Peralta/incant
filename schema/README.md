<!-- SPDX-License-Identifier: Apache-2.0 -->

# Grammars

A client tells the engine what it can say by sending grammars. The
grammar schema is versioned apart from the protocol; this is schema 1.

- `grammar.schema.json`: the JSON Schema of a grammar.
- `template-language.md`: how templates and rule alternatives are
  written, and their limits.
- `template-conformance.json`: templates with phrases they accept and
  reject, and templates the engine refuses.
- `core-conformance.json`: a grammar and the commands its phrases parse
  into.
- `protocol.md`: how a client sends grammars and hears commands.

## The core

All a client needs:

- `templates`: each with an `id` the client picks and dispatches on, and
  its `text`. A template may be marked `alone` (never chained with
  other commands), `start` (only the first command of a chain) or `end`
  (it ends a chain).
- `lists`: words, each optionally with the value it stands for, any JSON
  value: `"chrome"`, or `{"words": "browser", "value": {"bundle":
  "com.google.Chrome"}}`.
- `rules`: named alternatives, each optionally with an `id`.

Several commands may be said in one utterance, joined by the base's
separator ("then"), unless a template says otherwise. The base's drop
phrase ("cancel cancel") after a command throws the utterance away.

A grammar's names are its own. `uses` names other grammars of the same
client whose lists and rules it may refer to; a name defined in two of
them is refused. Grammars heard together each keep their own names, and
on a tie the earlier grammar's template wins.

## Commands

The engine parses an utterance into commands, in the order said, each
with the words it took:

```json
{"words": "swap air with bat",
 "command": {"id": "swap", "grammar": "editor",
             "parts": [{"word": "swap"},
                       {"capture": "target_1", "ref": "target", "words": "air"},
                       {"word": "with"},
                       {"capture": "target_2", "ref": "target", "words": "bat"}],
             "values": {"target_1": {"alt": 0, "id": "letter", "parts": [...], "values": {...}},
                        "target_2": {"alt": 0, "id": "letter", "parts": [...], "values": {...}}}}}
```

- `id` is the template's, `grammar` the name of the grammar it is from.
- `parts` is the template as said: a `word`, a `{literal}` as said, a
  `capture` of a list or rule (`ref`) with the words it took, or an
  `optional` with whether it was said and, when it was, its `parts`.
- `values` holds each capture's value by its name: the list or rule's
  name, or the name given as `<target:destination>`. A name captured
  more than once at one level is numbered: `target_1`, `target_2`.
- A list's value is its entry's value, or its words when it has none.
  A rule's is the alternative said (`alt`, from 0, and its `id` when it
  has one) with its own `parts` and `values`. Of the base: a letter is
  its letter (`"a"`), an ordinal and the parts of a number their number,
  `<small>` a whole number, `<number>` and `<digits>` their digits as a
  string (`"105"`, `"01"`, keeping a leading zero), and `<quantity>` a
  number.
- An utterance ending with the drop phrase is one command, `drop`, whose
  parts are its words.
- `confidence` and `margin` are for a recognizer that scores what it
  heard; the current one does not, and leaves them out.

Each extension a grammar declares adds its reading of the command under
its own name, as `"meanings": {...}`.

## Extensions

A grammar declares the extensions it uses in `extensions`, by name and
version, and the engine refuses one it does not know. The only one is
`meanings/1`: `meanings` says which lists and rules name the action,
the command and the fields, and `literals`, from each `{literal}` as
said to the literal, names a command whose literal the user renamed.
Its reading of a command is `{"action": ...}` or `{"command": ...}`,
with `fields`, from each field to the capture that fills it, and
`targets`, the captures that are targets. A command whose `<text>` took
all its words is `prose`.

## The base vocabulary

The words every client shares are the base's, not any grammar's: the
wake phrase, the sleep words, the drop phrase, the chain's separator and ender, and the
lists and rules `<letter>`, `<ordinal>`, `<number>` (with its parts
`<small>`, `<zero>`, `<unit>`, `<teen>`, `<tens>`), `<digits>` (with
`<digit>`) and `<quantity>`. A grammar refers to them and may not define
them. The engine ships the base (`../base/base.json`), versioned apart;
a client passes on the user's change to it, another wake phrase or
renamed words, and never sends a base of its own.

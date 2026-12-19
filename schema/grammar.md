<!-- SPDX-License-Identifier: Apache-2.0 -->

# Grammars

A client tells the engine what it can say by sending grammars. The
grammar schema is versioned apart from the protocol; this is schema 1,
whose JSON Schema is `grammar.schema.json`. Templates are written in
the template language (`template-language.md`), and `protocol.md` says
how a client sends grammars and hears commands.

## The core

All a client needs:

- `templates`: each with an `id` the client picks and dispatches on, and
  its `text`. A template may be marked `alone` (never chained with
  other commands), `start` (only the first command of a chain) or `end`
  (it ends a chain).
- `lists`: words, each optionally with the value it stands for, any JSON
  value: `"chrome"`, or `{"words": "browser", "value": {"bundle":
  "com.google.Chrome"}}`. An entry is heard as the recognizer writes
  it: lower case, any character but letters, digits and apostrophes
  ending a word, so `pseudo-device` is heard as `pseudo device`. An
  entry the model cannot spell is left out with a warning
  (`../docs/normalizing-vocabulary.md`).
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
- A list's value is its entry's value, or its words when it has none:
  as written, in lower case, when the words heard differ from them
  (`"pseudo-device"`, heard as `pseudo device`).
  A rule's is the alternative said (`alt`, from 0, and its `id` when it
  has one) with its own `parts` and `values`. Of the base: a letter is
  its letter (`"a"`), an ordinal and the parts of a number their number,
  `<small>` a whole number, `<number>` and `<digits>` their digits as a
  string (`"105"`, `"01"`, keeping a leading zero), and `<quantity>` a
  number.
- An utterance ending with the drop phrase is one command, `drop`, whose
  parts are its words. It is the engine's, not a grammar's: it has no
  `grammar`, and no extension reads it.

Each extension a grammar declares adds its reading of the command under
its own name, as `"meanings": {...}`.

## Extensions

An extension reads each parsed command of a grammar that declares it
and adds its reading to the command. Extensions are part of the
engine, not sent by a client: a client declares those the engine
reads, and `initialize`'s `capabilities` lists them (`protocol.md`).
A reading only one client needs is better computed by that client from
the command's `parts` and `values`, which hold everything an extension
sees.

A grammar declares the extensions it uses in `extensions`, by name and
version, and the engine refuses one it does not know. An extension's
data is the grammar's key of its name before the slash (`meanings` for
`meanings/1`), so a grammar may declare several extensions but one
version of each. The engine refuses any other key: one it does not
know, or a known extension's that the grammar does not declare.

Each declared extension reads every command of its grammar, and its
reading is the command's key of the same name, absent when it has
none. A reader sees one command after the parse: not the chain around
it, nor the grammars its grammar `uses`. No extension changes what is
heard: template syntax, ties, weights and anything in the recognizer's
graph are the core schema's. The engine's own commands, `drop` and the
base's sleep words, are read by none.

### meanings/1

`meanings/1` says which lists and rules name a command's action, its
command and its fields, and which are targets, each by its name:

```json
"meanings": {
  "actions": ["action"],
  "commands": {"numb": "", "letter": "key"},
  "fields": {"snippet": "snippet", "operator": "name"},
  "targets": {"target": "", "found": "text"},
  "literals": {"remove": "chuck"}
}
```

- `actions`: a list whose value (or words) is the action.
- `commands`: a list or rule that names the command: the given name,
  or its value (or words) when the name is empty.
- `fields`: the field each list or rule fills.
- `targets`: lists or rules that are targets. A non-empty value names
  the list or rule (such as `text`) whose words the target searches
  for, which then fills no field.
- `literals`: from a `{literal}` as said, after the user renamed it,
  to the literal, so it names the same command.

The first action and the first command named win, an action over a
command; a template's top-level `{literal}` names the command when no
list or rule did before it. Its reading of a command is
`{"action": ...}` with `targets`, the captures that are targets, or
`{"command": ...}`, each with `fields`, from each field to the capture
that fills it:

```json
"meanings": {"action": "chuck", "targets": ["target"]}
"meanings": {"command": "scroll down", "fields": {"count": "count"}}
```

A command whose `<text>` took all its words is `{"command": "prose",
"fields": {"text": "text"}}`. A command that names no action or
command has no `meanings`.

`meanings/1` reads a template's own captures and those of its said
optionals, never those inside a rule's alternative: a client reads a
rule's values itself. An action or command list that a template says
only inside a rule names nothing there, and the command gets no
reading; put it in the template.

### Ideas

None of these is built; each would be its own extension, read from a
command's `parts` and `values`:

- `format/1`: free words formatted by a formatter list's value, as
  "snake hello world" read as `{"text": "hello_world"}`.
- `punctuation/1`: dictation with its spoken punctuation and casing
  ("comma", "cap", "new paragraph") applied, as the text to type.
- `keys/1`: lists of modifiers and keys read as a chord, as "press
  control shift air" read as `{"keys": "ctrl+shift+a"}`.
- `run/1`: a string per template id with captures filled in, as
  `{"open-app": "open -a {app}"}`, so a client that runs what it is
  given needs no code of its own.
- `args/1`: named paths into a command's nested values, as
  `{"line": "target_1.values.number"}`, read as a flat object.
- `ranges/1`: two numbers joined by "through" or "to" read as
  `{"from": 5, "to": 9}`.
- `confirm/1`: templates or list entries that need a yes before they
  run, read as `{"confirm": true}`.
- `describe/1`: a description per template id, read as the
  description of the command heard, for help.

The first three save the most code each client would otherwise write.
The last two are data per template, which a client may as well keep
itself unless several clients share it. Anything that changes what is
heard (weights, templates heard only under a condition, new template
syntax) is a change to the core schema, not an extension.

## The base vocabulary

The words every client shares are the base's, not any grammar's: the
wake phrase, the sleep words, the drop phrase, the chain's separator and ender, and the
lists and rules `<letter>`, `<ordinal>`, `<number>` (with its parts
`<small>`, `<zero>`, `<unit>`, `<teen>`, `<tens>`), `<digits>` (with
`<digit>`) and `<quantity>`. A grammar refers to them and may not define
them. The engine ships the base (`../base/base.json`), versioned apart;
a client passes on the user's change to it, another wake phrase or
renamed words, and never sends a base of its own.

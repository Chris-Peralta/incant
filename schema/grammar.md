<!-- SPDX-License-Identifier: Apache-2.0 -->

# Grammars

A client tells the engine what the user can say by sending grammars.
The grammar schema has its own version number, separate from the
protocol's. This is schema 1, and its JSON Schema is
`grammar.schema.json`. Templates are written in the template language
(`template-language.md`). `protocol.md` explains how a client sends
grammars and receives commands.

## The core

This is all a client needs:

<<<<<<< Updated upstream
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
=======
- `templates`: each has an `id`, which the client picks and uses to
  decide what to run, and its `text`. A template may be marked:
  - `alone`: never chained with other commands;
  - `start`: only the first command of a chain;
  - `end`: it ends a chain.
- `lists`: words. Each entry may have a value it stands for, which can
  be any JSON value: `"chrome"`, or `{"words": "browser", "value":
  {"bundle": "com.google.Chrome"}}`.
- `rules`: named alternatives. Each alternative may have an `id`.
>>>>>>> Stashed changes

The user can say several commands in one utterance, joined by the
base's separator ("then"), unless a template says otherwise. Saying the
base's drop phrase ("cancel cancel") after a command throws the whole
utterance away.

Commands of two or more words may also be joined without the
separator. A command that can be said in one word joins only through
it, and so does a command after the ender ("over"). The user may make
the separator optional for these too (`incant base separator
optional`, or a client's `setBase`), at a cost: about 1 in 300
commands said as before is then misheard, and up to 1 in 50 of some
kinds, mostly as a stray one-word command added or taken away ("take
pit" heard as "take pit go back").

A grammar's names belong to it alone. `uses` names other grammars of
the same client whose lists and rules it may refer to. If a name is
defined in two of them, the grammar is refused. When several grammars
are heard together, each keeps its own names. If two templates match
the same words, the one from the earlier grammar wins.

## Commands

The engine parses an utterance into commands, in the order they were
said. Each command comes with the words it took:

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

<<<<<<< Updated upstream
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
=======
- `id` is the template's id. `grammar` is the name of the grammar the
  template comes from.
- `parts` is the template as it was said. Each part is one of:
  - a `word`;
  - a `{literal}`, as said;
  - a `capture` of a list or rule (`ref`), with the words it took;
  - an `optional`, saying whether it was said, and its `parts` when it
    was.
- `values` holds the value of each capture, by its name. The name is
  the list or rule's name, or the name given in `<target:destination>`.
  If the same name is captured more than once at one level, the names
  are numbered: `target_1`, `target_2`.
- A list's value is its entry's value, or the entry's words when it has
  no value.
- A rule's value is the alternative that was said: `alt` (counting from
  0), its `id` if it has one, and its own `parts` and `values`.
- Values of the base's lists and rules:
  - a letter is its letter (`"a"`);
  - an ordinal, and each part of a number, is its number;
  - `<small>` is a whole number;
  - `<number>` and `<digits>` are their digits as a string (`"105"`,
    `"01"`), keeping any leading zero;
  - `<quantity>` is a number.
- An utterance that ends with the drop phrase is a single command,
  `drop`, whose parts are its words. It belongs to the engine, not to a
  grammar: it has no `grammar`, and no extension reads it.
>>>>>>> Stashed changes

Each extension that a grammar declares adds its own reading of the
command, under the extension's name, for example `"meanings": {...}`.

## Extensions

An extension reads each parsed command of a grammar that declares it,
and adds what it read to the command. Extensions are part of the
engine; a client does not send them. A client declares which of the
engine's extensions it wants. `initialize`'s `capabilities` lists the
extensions the engine has (`protocol.md`). If only one client needs a
reading, it is better for that client to compute it from the command's
`parts` and `values`. Those hold everything an extension sees.

A grammar declares the extensions it uses in `extensions`, by name and
version. The engine refuses an extension it does not know. An
extension's data goes under the grammar key named by the part of the
extension's name before the slash (`meanings` for `meanings/1`). So a
grammar may declare several extensions, but only one version of each.
The engine refuses any other key: one it does not know, or the key of
a known extension that the grammar did not declare.

Each declared extension reads every command of its grammar. Its
reading goes in the command's key of the same name, and the key is
left out when there is no reading. An extension sees one command,
after the parse. It does not see the chain around the command, or the
grammars that the command's grammar `uses`. No extension changes what
is heard. Template syntax, ties, weights and anything in the
recognizer's graph belong to the core schema. No extension reads the
engine's own commands: `drop` and the base's sleep words.

### meanings/1

`meanings/1` says which lists and rules name a command's action, its
command and its fields, and which are targets. Each is given by name:

```json
"meanings": {
  "actions": ["action"],
  "commands": {"numb": "", "letter": "key"},
  "fields": {"snippet": "snippet", "operator": "name"},
  "targets": {"target": "", "found": "text"},
  "literals": {"remove": "chuck"}
}
```

- `actions`: lists whose value (or words) is the action.
- `commands`: lists or rules that name the command. The command is the
  given name, or, when the name is empty, the value (or words) said.
- `fields`: the field that each list or rule fills.
- `targets`: lists or rules that are targets. A non-empty value names
  the list or rule (such as `text`) whose words the target searches
  for. That list or rule then fills no field.
- `literals`: maps a `{literal}` as said (after the user renamed it)
  back to the original literal, so it still names the same command.

The first action named wins, and so does the first command named. An
action wins over a command. If no list or rule named the command
before it, a `{literal}` at the template's top level names the command.

The reading of a command is either `{"action": ...}` with `targets`
(the captures that are targets), or `{"command": ...}`. Either one can
have `fields`, which maps each field to the capture that fills it:

```json
"meanings": {"action": "chuck", "targets": ["target"]}
"meanings": {"command": "scroll down", "fields": {"count": "count"}}
```

A command whose `<text>` took all of its words is `{"command":
"prose", "fields": {"text": "text"}}`. A command that names no action
and no command has no `meanings`.

`meanings/1` reads a template's own captures and the captures of its
optionals that were said. It never reads captures inside a rule's
alternative: the client reads a rule's values itself. So if a template
says an action or command list only inside a rule, that list names
nothing there, and the command gets no reading. Put the list in the
template itself.

### Ideas

None of these exist yet. Each would be its own extension, read from a
command's `parts` and `values`:

- `format/1`: free words formatted by the value of a formatter list.
  "snake hello world" would read as `{"text": "hello_world"}`.
- `punctuation/1`: dictation with its spoken punctuation and casing
  ("comma", "cap", "new paragraph") applied, as the text to type.
- `keys/1`: lists of modifiers and keys read as a key chord. "press
  control shift air" would read as `{"keys": "ctrl+shift+a"}`.
- `run/1`: a string for each template id, with the captures filled in,
  such as `{"open-app": "open -a {app}"}`. A client that runs what it
  is given would then need no code of its own.
- `args/1`: named paths into a command's nested values, such as
  `{"line": "target_1.values.number"}`, read as a flat object.
- `ranges/1`: two numbers joined by "through" or "to", read as
  `{"from": 5, "to": 9}`.
- `confirm/1`: templates or list entries that need a "yes" before they
  run, read as `{"confirm": true}`.
- `describe/1`: a description for each template id. It reads as the
  description of the command heard, for help.

The first three would save the most code that each client would
otherwise write. The last two are just data for each template, which a
client could keep itself, unless several clients share it. Anything
that changes what is heard (weights, templates heard only under some
condition, new template syntax) is a change to the core schema, not an
extension.

## The base vocabulary

The words every client shares belong to the base, not to any grammar.
They are: the wake phrase, the sleep words, the drop phrase, the
chain's separator and ender, and the lists and rules `<letter>`,
`<ordinal>`, `<number>` (with its parts `<small>`, `<zero>`, `<unit>`,
`<teen>`, `<tens>`), `<digits>` (with `<digit>`) and `<quantity>`. A
grammar can refer to them but may not define them. The engine ships
the base (`../base/base.json`), which has its own version. A client
passes on the user's changes to it (another wake phrase, renamed
words, or the separator made optional), and never sends a base of its
own.

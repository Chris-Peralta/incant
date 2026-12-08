<!-- SPDX-License-Identifier: Apache-2.0 -->

# Grammars

A client tells the engine what it can say by sending grammars. The
grammar schema is versioned apart from the protocol; this is schema 1.

- `grammar.schema.json`: the JSON Schema of a grammar.
- `template-language.md`: how templates and rule alternatives are
  written, and their limits.
- `template-conformance.json`: templates with phrases they accept and
  reject, and templates the engine refuses.

## The core

All a client needs:

- `templates`: each with an `id` the client picks and dispatches on, and
  its `text`. A template may be marked `alone` (never chained with
  other commands) or `end` (it ends a chain).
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

## Extensions

A grammar declares the extensions it uses in `extensions`, by name and
version, and the engine refuses one it does not know. The only one is
`meanings/1`: `meanings` says which lists and rules name the action,
the command and the fields.

## The base vocabulary

The words every client shares are the base's, not any grammar's: the
wake phrase, the drop phrase, the chain's separator and ender, and the
lists and rules `<letter>`, `<ordinal>`, `<number>` (with its parts
`<small>`, `<zero>`, `<unit>`, `<teen>`, `<tens>`), `<digits>` (with
`<digit>`) and `<quantity>`. A grammar refers to them and may not define
them. The engine ships the base (`../base/base.json`), versioned apart;
a client passes on the user's change to it, another wake phrase or
renamed words, and never sends a base of its own.

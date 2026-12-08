<!-- SPDX-License-Identifier: Apache-2.0 -->

# The template language

A grammar's templates and rule alternatives are written in this
language. `template-conformance.json` holds templates with phrases each
accepts or rejects, and templates the engine refuses; a client author
can check a parser or a template against it.

## Grammar

```ebnf
template  = { element } ;
element   = optional | literal | ( word | reference ) [ "+" ] ;
optional  = "[" { element } "]" ;
literal   = "{" word { word } "}" ;
reference = "<" name [ ":" capture ] ">" ;
word      = char { char } ;
name      = char { char } ;
capture   = char { char } ;
char      = ? any character but white space and [ ] { } < > ? ;
```

Elements are separated by white space; `[`, `]` and `+` need none.
Words are matched in lower case, and white space between them is one
space.

## Meaning

- A word is said as written.
- `{words}` is a literal: said as written, and reported, so a client
  can rename its words without changing the template's id.
- `<name>` is said as any entry of the list `name`, or any alternative
  of the rule `name`. A name is the grammar's own, one of a grammar it
  `uses`, or the base's (`<letter>`, `<number>`, `<ordinal>`,
  `<digits>`, `<quantity>`, and their parts). `<name:capture>` reports
  what it matched as `capture` instead of `name`.
- `<text>` is one or more words of any kind; `<word>` is exactly one.
  Both are reserved and take no capture name.
- `[ ... ]` may be said or left out.
- `x+` is `x` said one or more times, with no upper bound.

## Limits

- Free words anywhere but at a template's end, and `<word>`, are kept
  as the command recognizer spelled them. Only free words that end a
  template are transcribed again by the dictation model, when one is
  loaded, so they are the ones to use for dictation. A template such as
  `send <text> to <contact>` works, but its text is spelled less well;
  ending the free words with the base's ender and chaining a second
  command (`send <text>`, then `to <contact>`) keeps them at the end.
- No rule may refer to itself, directly or through other rules: the
  engine refuses it, naming the path.
- There are no bounded repeats (`<x>{2,3}`), no inline alternatives
  (`(a | b)`, written as a rule instead) and no number ranges
  (`<number>` is the base's numbers, nothing narrower). A client checks
  such values itself.

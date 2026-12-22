<!-- SPDX-License-Identifier: Apache-2.0 -->

# The template language

A grammar's templates and rule alternatives are written in this
language. `template-conformance.json` holds templates with the phrases
each one accepts or rejects, and templates the engine refuses. A client
author can use it to check a parser or a template.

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

Elements are separated by white space. `[`, `]` and `+` need no white
space around them. Words are matched in lower case, and any white space
between words counts as one space.

## Meaning

- A word is said as it is written.
- `{words}` is a literal. It is said as written, and it is also
  reported, so a client can rename its words without changing the
  template's id.
- `<name>` is said as any entry of the list `name`, or any alternative
  of the rule `name`. The name can be the grammar's own, one from a
  grammar it `uses`, or one of the base's (`<letter>`, `<number>`,
  `<ordinal>`, `<digits>`, `<quantity>`, and their parts).
  `<name:capture>` reports what it matched as `capture` instead of
  `name`.
- `<text>` is one or more words of any kind. `<word>` is exactly one
  word. Both are reserved, and neither takes a capture name.
- `[ ... ]` is optional: it may be said or left out.
- `x+` means `x` said one or more times, with no upper limit. Repeating
  `<text>`, or a rule that is only `<text>`, changes nothing: it is one
  run of free words.

## Limits

- Only free words at the end of a template are transcribed again by
  the dictation model (when one is loaded), so use those for dictation.
  A rule at the end counts when it was said as free words and nothing
  else: with a rule `<text> [<punctuation>]`, "hello world" is
  transcribed again and "hello world comma" is not. A rule with one
  alternative that ends in free words counts as if it were written in
  the template, so the ender may follow it too.
  Free words anywhere else, and `<word>`, keep the spelling the command
  recognizer gave them. So do those of a rule with several alternatives
  when another command or the drop phrase follows. A template such as
  `send <text> to <contact>` works, but its text is spelled less well.
  To keep the free words at the end, end them with the base's ender and
  chain a second command:
  `send <text>`, then `to <contact>`.
- A rule may not refer to itself, directly or through other rules. The
  engine refuses such a rule and names the path.
- There are no bounded repeats (`<x>{2,3}`), no inline alternatives
  (`(a | b)`; write a rule instead) and no number ranges (`<number>` is
  all of the base's numbers, nothing narrower). A client checks such
  values itself.

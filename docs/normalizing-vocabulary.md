<!-- SPDX-License-Identifier: Apache-2.0 -->

# Normalizing the words a client sends

Incant hears recognizes standard ASCII letters and apostrophes.

## Examples

| Written | Heard as |
|---|---|
| `pseudo-device` | `pseudo device` |
| `x.org` | `x org` |
| `Kripke frame` | `kripke frame` |
| `don't` | `don't` |

## What a client should do

1. **Write words as they are said.** Spell out numbers and symbols
   (`x11` as `x eleven`, `c++` as `c plus plus`) and write accented
   letters as the model has them (`café` as `cafe`). Put what the user
   should get in the entry's `value`.
2. **Normalize words before sending them**, in the same way Incant
   does, so you know what the user will say:

   ```python
   def spoken(text):
       def in_word(c):
           return c.isalpha() or c.isdigit() or c == "'"
       return " ".join("".join(c if in_word(c) else " " for c in text.lower()).split())
   ```

   Do this for template text yourself; the engine rejects invalid templates.
3. **Read a capture by its value, not its words.** The words are what
   was heard (`pseudo device`), not what the client sent.
4. **Normalize typed text** that should match list entries. `parse`
   lower-cases typed text and splits it at white space only, so free
   words (`<text>`) keep the punctuation the user typed.
5. **Show the user `unspellable` warnings and rejected grammars.**

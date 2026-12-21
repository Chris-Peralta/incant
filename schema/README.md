<!-- SPDX-License-Identifier: Apache-2.0 -->

# Incant's schema

These files describe what a client needs to talk to Incant. The grammar
schema and the protocol have separate version numbers.

- `protocol.md`: the protocol. How a client connects, sends grammars
  and receives the commands Incant hears.
- `grammar.md`: grammars, the commands they parse into, extensions, and
  the base vocabulary.
- `grammar.schema.json`: the JSON Schema of a grammar.
- `template-language.md`: how to write templates and rule alternatives,
  and their limits.
- `template-conformance.json`: templates with phrases they accept and
  reject, and templates the engine refuses. `incant conformance
  template-conformance.json` runs them. `incant conformance VOCABULARY
  CASES` runs a command set's own cases.
<<<<<<< Updated upstream
- `core-conformance.json`: a grammar and the commands its phrases parse
  into.
- `clients/`: how to write a client, and an example one in Python.
- `../docs/normalizing-vocabulary.md`: the words Incant can hear, and
  how a client prepares its grammars' words.
=======
- `core-conformance.json`: a grammar, and the commands its phrases
  parse into.
- `clients/`: how to write a client, with an example client in Python.
>>>>>>> Stashed changes

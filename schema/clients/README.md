<!-- SPDX-License-Identifier: Apache-2.0 -->

# Writing a client

A client sends Incant its grammars and runs the commands Incant hears
in them. Incant hears and parses; what a command does is the client's.
These files, the protocol (`../protocol.md`), the grammar schema
(`../grammar.md`, `../grammar.schema.json`) and the template language
are Apache-2.0, so a client may copy them under any license.

Two reference clients are starting points:

- `incant_client.py`, about 60 lines of Python's standard library:
  start Incant, `initialize`, `setGrammar`, `setContext`, print each
  phrase and answer it. Copy it.
- `helper/cmd/incant/clients_test.go`, in Go: a made-up client for the
  whole computer, heard beside an editor's grammar, as Incant's tests
  run it. It shows focus, global grammars, lists with values, a rule
  over the base's `<number>`, and an utterance split between clients.

C# (StreamJsonRpc) and Swift have libraries that speak LSP's framing,
which is the protocol's; use them rather than framing by hand.

## Reaching Incant

- By relay: run `incant connect` as a child and speak the protocol on
  its standard input and output. It starts the daemon if none runs and
  checks the daemon's version. The easy path.
- By socket: a program that would rather not run a child, such as a
  menu-bar app, runs `incant endpoint`, which starts the daemon and
  prints the socket's path, and connects to it. It checks the protocol
  version at `initialize` itself.

Either way the user approves the client once, from a shell:
`incant allow` names the program. Until then it hears nothing. The
program is the executable the OS reports, so a script is approved by
its interpreter: approving `/usr/bin/python3` for `incant_client.py`
approves every Python script. Ship a client as an executable of its
own, or run it from an interpreter only it uses, such as one in a
virtual environment made with `python3 -m venv --copies` (a plain
virtual environment links to the system's interpreter).

## Grammars

A grammar is templates, lists and rules (`../grammar.md`). Send each
feature set as a grammar of its own, and listen with the ones that
apply with `setContext`: a browser client might send `browser`,
`tabs` and `bookmarks`, and listen with `["browser", "tabs"]`. A
grammar that `uses` another may refer to its lists and rules, so
shared lists live in one grammar. A list that changes (open tabs,
running apps) is sent alone with `updateGrammar` `lists`. Commands that
come and go as the user works stay in their grammar, and
`updateGrammar` `off` switches them off and on, which compiles
nothing.

Free words, `<text>`, are transcribed well only at a template's end:
"send <text> to <contact>" works, but its text is spelled as the
command recognizer heard it. Prefer `<contact> send <text>`, or two
steps ("message bob", then "say <text>"), or a chain.

## Focus and routing

Incant hears the context of the client that has focus and every
client's global grammars (`setGrammar` with `global`). Say
`set` `focused` true when your program gains focus and false when
it loses it; a client for the whole computer says it for every program
it controls, through the context it listens with. Each command comes
to the client whose grammar it is from, so your client only ever gets
its own commands, named by the names it gave.

Two clients may say the same words. Fewer free words win, then fewer
commands; only then focus, then global grammars in the user's order.
Incant warns both clients (`log`, code `overlap`) of each phrase only
that order decides: rename one.

An utterance may hold several clients' commands. Each client gets its
part as a `phrase` with the utterance's `chain` id and its `place`; the
next part waits for your answer, so answer once your commands have run,
with an error if one was refused, which drops the rest.

## Answering

Each `phrase` is a request: answer with any result, such as `null`,
once its commands have run, at once if you run nothing; an error says
you refused them. Incant holds the speech after it until you answer,
so a command that switches grammars sends its `setContext` or `set`
`focused` before the answer, and what follows is heard with them.
Answer `ping` requests too; a client that answers nothing for 30 s
while a phrase waits gets no more phrases until it does.

Run only what you sent: refuse a `phrase` naming a grammar or template
id you never sent. Keep a list of commands voice may not run.

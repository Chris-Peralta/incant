<!-- SPDX-License-Identifier: Apache-2.0 -->

# Writing a client

A client sends Incant its grammars, and runs the commands Incant hears
in them. Incant hears and parses; the client decides what a command
does. These files, the protocol (`../protocol.md`), the grammar schema
(`../grammar.md`, `../grammar.schema.json`) and the template language
are Apache-2.0, so a client may copy them under any license.

There are two reference clients to start from:

- `incant_client.py`: about 60 lines using only Python's standard
  library. It starts Incant, sends `initialize`, `setGrammar` and
  `setContext`, then prints each phrase and answers it. Copy it.
- `cmd/incant/clients_test.go`, in Go: a made-up client for the whole
  computer, heard next to an editor's grammar, as Incant's tests run
  it. It shows focus, global grammars, lists with values, a rule built
  on the base's `<number>`, and one utterance split between two
  clients.

C# (StreamJsonRpc) and Swift have libraries that speak LSP's framing,
which is what the protocol uses. Use them instead of writing the
framing by hand.

## Reaching Incant

- Through the relay: run `incant connect` as a child process and speak
  the protocol on its standard input and output. It starts the daemon
  if none is running, and checks the daemon's version. This is the easy
  way.
- Through the socket: a program that would rather not run a child
  process, such as a menu-bar app, runs `incant endpoint`. That starts
  the daemon and prints the socket's path, and the program connects to
  it. The program must check the protocol version at `initialize`
  itself.

Either way, the user approves the client once, from a shell:
`incant allow` names the program. Until then, the client hears
nothing. The program is the executable the OS reports, so a script is
approved through its interpreter: approving `/usr/bin/python3` for
`incant_client.py` approves every Python script. So ship your client
as its own executable, or run it with an interpreter that only it
uses. One way is a virtual environment made with `python3 -m venv
--copies` (a normal virtual environment links to the system's
interpreter).

## Grammars

A grammar is templates, lists and rules (`../grammar.md`). Send each
feature as its own grammar, and use `setContext` to listen with the
grammars that apply right now. For example, a browser client might send
`browser`, `tabs` and `bookmarks`, and listen with `["browser",
"tabs"]`.

- A grammar that `uses` another may refer to its lists and rules, so
  put shared lists in one grammar.
- Send a list that changes (open tabs, running apps) by itself, with
  `updateGrammar` `lists`.
- Keep commands that come and go as the user works in their grammar,
  and switch them off and on with `updateGrammar` `off`. This compiles
  nothing.

Free words (`<text>`) are transcribed well only at the end of a
template. "send <text> to <contact>" works, but its text is spelled as
the command recognizer heard it. Prefer `<contact> send <text>`, or two
steps ("message bob", then "say <text>"), or a chain.

## Focus and routing

Incant listens with the context of the client that has focus, plus
every client's global grammars (`setGrammar` with `global`). Send `set`
`focused` true when your program gains focus, and false when it loses
focus. A client for the whole computer says this for every program it
controls, through the context it listens with. Each command goes to the
client whose grammar it came from, so your client only ever gets its
own commands, under the names it gave them.

Two clients may accept the same words. The parse with fewer free words
wins; if that ties, the one with fewer commands. Only then does focus
decide, and after focus, global grammars in the user's order. Incant
warns both clients (`log`, code `overlap`) about each phrase that only
this order decides. Rename one of them.

One utterance may hold commands for several clients. Each client gets
its part as a `phrase`, with the utterance's `chain` id and its
`place`. The next part waits for your answer. So answer once your
commands have run. If you refused one, answer with an error; that drops
the rest.

## Answering

Each `phrase` is a request. Answer it with any result, such as `null`,
once its commands have run, or at once if you run nothing. An error
means you refused them. Incant holds the speech after a phrase until
you answer. So a command that switches grammars sends its `setContext`
or `set` `focused` before the answer, and what the user says next is
heard with the new grammars. Answer `ping` requests too. If a phrase is
waiting and your client answers nothing for 30 s, it gets no more
phrases until it answers.

Run only what you sent: refuse a `phrase` that names a grammar or
template id you never sent. Keep a list of commands that voice may not
run.

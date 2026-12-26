<!-- SPDX-License-Identifier: Apache-2.0 -->

# The protocol

A client talks to the engine, Incant, with JSON-RPC 2.0. Each message
is framed the way LSP frames it:

```
Content-Length: 53\r\n
\r\n
{"jsonrpc":"2.0","id":1,"method":"status","params":{}}
```

Any LSP-style library can speak it (`jsonrpc.el`, StreamJsonRpc,
Swift's LSP libraries). Requests get replies; the engine's events are
notifications. This is protocol 6, with grammar schema 2. Names are
camelCase. Times are in milliseconds, except `status`'s `uptime`,
which is in seconds.

The simplest client sends `initialize`, then `setGrammar`, and answers
each `phrase` request with any result, such as `null`.
`clients/incant_client.py` is such a client, in about 60 lines of
Python. `clients/README.md` explains how to write one.

## Reaching the engine

Incant runs as a daemon, shared by every client in the user's session.
A client reaches it in one of three ways:

- `incant connect`, run as the client's child process. It relays the
  child's standard input and output to the daemon, and starts the
  daemon if none answers. This is the easy way: speak the protocol on
  the child's pipes.
  - It checks that the daemon is the same build as itself. If not, and
    no other client is connected, it restarts the daemon. If other
    clients are connected, it uses the daemon as long as it speaks the
    same protocol; otherwise it exits and names both versions.
  - Flags given to it (`-mode`, `-front-end`, `-dictation-model`,
    `-wake-model`...)
    are passed to the daemon when it starts one.
  - On macOS the daemon is `Incant.app`, which holds the microphone
    permission. Run the `incant` inside the app
    (`Incant.app/Contents/MacOS/incant connect`). It starts the app
    through Launch Services. An `incant` outside an app refuses to run.
- The socket, for a program that would rather not run a child process,
  such as a menu-bar app. `incant endpoint` starts the daemon if none
  answers, and prints the socket's path. The socket is
  `incant/incant.sock` in `$XDG_RUNTIME_DIR` on Linux, or in `$TMPDIR`
  on macOS. The directory has mode 0700 and the socket 0600. If neither
  variable is set, Incant refuses to start, rather than use a shared
  directory. There is no relay to check the protocol version, so a
  client connected this way checks it at `initialize` itself.
- `incant stdio`: the engine on the client's own pipes, with no daemon.
  It is for tests, measurement, and platforms that do not have the
  daemon yet (Windows). It exits when its input closes. `incant stdio
  -parse-only` loads no model and opens no microphone.

The daemon exits after 30 minutes with no client, and when the user's
session ends. It holds the microphone only while an approved owner is
connected.

## Approval

Incant holds the microphone, so a client hears nothing until the user
approves it. The user approves it from the shell (`incant allow`),
never by voice or through the protocol. Incant knows a client by the
executable the OS reports for the connecting process, not by its
`clientName`. On Linux it uses `SO_PEERCRED` and `/proc`; on macOS,
`LOCAL_PEERPID` and `proc_pidpath`. A connection from any Incant binary
(`incant connect`, a shell command) is known by its parent process.
Incant itself cannot be approved. A client using `incant stdio` is
approved, since it started the engine itself.

| Client | May call | Gets |
|---|---|---|
| approved owner | everything | every event |
| unapproved owner | `status`, `setBase`, `setGrammar`, `updateGrammar`, `setContext`, `warmContext`, `parse`, and `set` of its own `focused` and `sensitive` | replies and `state` |
| approved observer | `status`, `listMicrophones` | every event, with `phrase` as a notification |
| unapproved observer | `status` | replies and `state` |

An unapproved owner's grammars are compiled but not heard, so the
owner hears as soon as it is approved. Every `state` (including the one
in `initialize`'s reply) tells the client whether it is approved, in
`approved`. A `state` whose `changed` names `approved` means the user
approved or revoked the client.

A client is identified by its executable plus the `clientName` it
gives. A new owner with the same executable and name takes over. This
happens, for example, when an editor restarts before its old
connection has closed. The new owner finds the grammars it sent before.
The old one gets a `state` with `owner` false and `changed` naming
`owner`, and can no longer drive anything. Owners with other
executables or names are heard alongside it, each with its own
grammars (see Several clients).

A client acts only on what it sent. If a `phrase` names a grammar or a
template id the client never sent, the client logs it and refuses it,
and never evaluates or calls it. Incant does not need this, but every
client author should do it.

## Requests from the client

| Method | Params | Result |
|---|---|---|
| `initialize` | `protocolVersion`, `schemaVersion`, `clientName`; optional `role` (`owner`, the default, or `observer`) | `engineVersion`, `protocolVersion`, `schemaVersion`, `capabilities`, `state` |
| `status` | none | `engineVersion`, `protocolVersion`, `schemaVersion`, `build`, `args`, `pid`, `uptime`, `asleep`, `muted`, `microphoneOpen`, `clients` (each with `name`, `identity`, `role`, `approved`, `hung`), `grammars` (each with `client`, `name`, `global`, `heard`) |
| `setBase` | `change`: the user's change to the base vocabulary, with optional `wake` (a different wake phrase), `rename` (words to say instead of base words, keyed by the words they replace) and `optionalSeparator` (true: one-word commands chain without the separator, at the cost `grammar.md` gives; false: they need it; either overrides the user's) | null |
| `setGrammar` | `name`, `grammar`, optional `global` | `compiled` |
| `updateGrammar` | `name`; `lists` (entries by list name), `tags` (those that are on), or both | `compiled` |
| `setContext` | `grammars`: names, in priority order | null |
| `warmContext` | `contexts`: lists of names | null |
| `set` | any of `asleep`, `muted`, `pushToTalk`, `held`, `sensitive`, `focused` | null |
| `parse` | `text`; `grammars` or `asleep` | `commands`, `sleep`, `wake`, `closest` |
| `listMicrophones` | none | `devices` (each with `id`, `name`, `default`), `chosen` |
| `setMicrophone` | `id`, or `""` for the system default | null |
| `checkAudio` | none | null; an `audioLevel` follows |
| `record` | `path` of a new WAV file to start recording, `""` to stop | null |
| `shutdown` | optional `ifIdle` | null; the engine then exits |

Before `initialize`, the engine answers only `status`, and `shutdown`
with `ifIdle`. It refuses anything else with -32002. It answers
`initialize` only once.

- `status` is for a relay and for `incant status`. It names every
  client's grammars and which of them are heard, but nothing that was
  heard.
- `shutdown` with `ifIdle` is answered on any connection. It is refused
  while any other connection is open, initialized or not. A relay uses
  it to restart a daemon of a different build. `shutdown` without
  `ifIdle` is only for an approved owner.

### initialize

The engine refuses a protocol or schema version it does not speak, and
names both its own version and the client's. `capabilities` says what
the engine runs:

- `recognizer`, `mode` and `frontEnd`;
- `dictation`: a dictation model is loaded;
- `parseOnly`: it was started with `-parse-only`, so it only parses;
- `extensions`: the grammar extensions it reads (`meanings/1`). A
  client learns from this, before `setGrammar`, whether the extensions
  its grammar declares are known.

`state` is the same as in the `state` notification.

### Grammars and contexts

`setGrammar` keeps a grammar under a name of the client's own (see
`grammar.md` for the schema). An invalid grammar is refused with the
reason. The first grammar sent is heard until a `setContext`.

A client is never told the names of another client's grammars: not in
a `phrase`, a `parse`'s `closest`, an overlap warning or an error. An
error about another client's grammar only says that it cannot be heard.
Only `status`, which is for the user's shell, lists every client's
grammar names.

`setGrammar` always carries the whole grammar. If the grammar is the
same as the one already stored under that name, and that one is already
heard, it is not checked or compiled again. So a client may send its
grammars again after a reconnect; it only costs the sending. The engine
also keeps compiled graphs on disk, keyed by what they were built from,
so a grammar heard in an earlier run is loaded instead of compiled.

`updateGrammar` changes a grammar the client has already sent (a
`setGrammar` that is still compiling counts). It refuses a grammar the
client never sent.

- `lists` replaces the entries of the lists it names, each written as
  in a grammar. Other lists keep their entries. It compiles the grammar,
  like `setGrammar`, but only the lists are sent. So a client sends all
  the lists that changed in one request.
- `tags` are the tags of the grammar's templates and rules
  (`grammar.md`, `when`) that are on; every other one is off. None is
  on until a client sends this. On its own, `tags` compiles nothing and
  is answered at once. The next phrase to end is parsed with them, one
  being said included, and a phrase the recognizer hears as something
  that is off is rejected. A client
  that turns commands on and off as the user works (by buffer, window or
  mode) sends them all in the grammar once, and switches them this way.
  The tags are kept by the grammar's name, across changes to the grammar,
  refused ones too, and across reconnects. Tags the grammar does not have are ignored, and
  there may be at most `limits.tags` of them. In a grammar that
  others `use`, its tags hold for the others too.

With both `lists` and `tags`, the grammar compiles once, and they take
effect together. `compiled` is false when only `tags` was sent.

`setContext` listens with the union of grammars already sent, while
the client has focus. When two of them tie, the first one wins. A
grammar sent with `global` is heard whichever client has focus.
`warmContext` compiles, while the engine is idle, contexts the client
expects to use next, without switching to them. Each is compiled as it
would be heard with the client focused.

A compile runs while the engine keeps listening, and the engine answers
other requests in the meantime.

- When the words of the grammars being heard change, the new words are
  heard once compiled. Until then, the old words are heard.
- After a switch to other grammars (`setContext`, or the first grammar)
  or after a wake, speech is meant for the new grammars. So it waits,
  and is heard with them once they are compiled.
- `setBase`, `setGrammar`, `updateGrammar` with `lists`, `setContext`,
  and `set` with `focused` are answered once what they changed is
  heard. If they change nothing that is heard, they are answered at
  once. So their replies may come after the replies to later requests.
  `set` with `asleep` takes effect at once.

When a grammar change is refused, the client forgets what it sent and
sends it all again, whole (`setGrammar`, then its context). For error
-32003 it does this at once. Otherwise it waits until a `state` says
something changed, such as an approval. Nothing else is needed: the
engine still hears what it heard before the change.

How the engine does this: changes sent during a compile are compiled
together once that compile ends. A change to a grammar that already has
a change waiting waits with it, even if it changes nothing that is
heard. When a compile fails, every change waiting for it is refused and
undone: the ones in that compile with the reason, and later ones with
-32003. After such a change, the grammar it changed accepts
`updateGrammar` `lists` again only after a new `setGrammar`, since
lists built for the refused grammar would apply to a different one.

Limits in Incant's config bound what one client can send, so that no
client can stall the daemon for the others. A grammar that goes over a
limit is refused, naming the limit, while other clients' phrases keep
coming. `limits` holds:

| Limit | Counts | Default |
|---|---|---|
| `grammars` | a client's grammars | 64 |
| `templates` | a grammar's templates | 5,000 |
| `entries` | a grammar's list entries | 100,000 |
| `listEntries` | one list's entries | 50,000 |
| `alternatives` | a grammar's rule alternatives | 20,000 |
| `tags` | the tags in a grammar's `when`s, in all its templates and rules | 50,000 |
| `overlaps` | overlaps reported for two clients | 20 |

These also bound a compile's states and time, because the graph grows
with what they count.

### Several clients

Each owner sends its own grammars. Incant listens, all at once, with
the context of the client that has focus and with every client's
global grammars. Incant does not watch windows, since only a client for
the whole computer can see every program. Instead, each client `set`s
`focused` true when it gains focus, and false when it loses it. The
approved client that most recently said it gained focus has focus. If
none has, the owner that connected first has it. A client that leaves
loses focus, and gets it back by saying so again. Whenever focus moves
to another client (by `set`, by a client leaving, or by an approval),
every client gets a `state` whose `changed` names `focused`.

Each command goes to the client whose template it matched. An
utterance may hold commands for several clients ("focus emacs then
chuck air"). Incant splits it into runs: each run is a series of
consecutive commands for one client. Each run is sent as a `phrase`
with the utterance's `chain` id, its `place` in the chain (from 0), and
the number of `runs`.

- Incant waits for a client's answer before it sends the next run. If a
  run is refused, or cannot be sent to its client, the rest are
  dropped. So a client that resolves targets keeps what it saw at its
  first run of a `chain` (an editor's hats, for example) for its later
  runs.
- A run waits for an earlier utterance's runs to the same client to
  finish. The exception is when that earlier utterance is itself
  waiting on that client: a command waiting on the user in a prompt
  can then be answered by voice.

Ties between clients are first decided by the core's rules: fewest
free words, then fewest commands. So "close window" said as a command
beats dictating "window" into another client's `close <text>`, no
matter which client has focus. Only a parse that is still tied is
decided by client: first the focused client's context, then global
grammars in the order given by `globalOrder` in Incant's config (a list
of client names), then by client name.

The first time Incant hears a combination of clients' grammars, it
looks for phrases that only this order decides. For each one, it sends
both clients a `log` warning with code `overlap`, once. The warning
names the phrase, the client's own template, the other client, and
which one is heard. If one client wins a phrase by having fewer free
words, no one is warned. To fix an overlap, rename the phrase in either
client, or reorder global grammars. Incant reads a changed
`globalOrder`, like its `limits`, without a restart. There is no way to
override a single phrase.

Sleep and wake, the base vocabulary, the drop phrase and dictation are
shared by all clients. The drop phrase goes to the focused client. The
base is the shipped base, plus the user's change in Incant's config,
plus the change from the approved client that most recently sent one.
A client's change is forgotten when it leaves.

### parse

`parse` parses text as if it had been heard, and changes nothing. With
`grammars`, it parses in those of the client's grammars, as
`setContext` would hear them. Without `grammars`, it parses in the
client's context. With `asleep`, it parses as the engine hears while
asleep.

- `commands` is null when the text is not a command. `closest` then
  names the template that matched most of the words: its `id` and
  `grammar`, how many words it `matched`, and the first word that did
  not fit, `unfitted`.
- `sleep` is true when the text ends with the sleep words. The sleep
  words are not included in `commands`.
- `wake` is true when the text is the wake phrase, while asleep.

A client that wants to explain a rejection to its user parses the
`text` of the `rejected` notification. The grammars being heard may
have changed since, so the explanation is only a hint.

### Sleep, mute and push-to-talk

The three switches stop different things:

- Sleep (`asleep`) changes which words count. The engine still
  recognizes speech, but hears only the wake phrase. It is the only
  switch that speech can change, and the engine also changes it itself
  (see Hung clients).
- Mute (`muted`) is about the device. The microphone closes, and
  nothing is heard or recorded. Unmuting opens it again, and can fail.
- Push-to-talk (`pushToTalk`) gates the audio while the microphone
  stays open: recording goes on, but the engine hears only while
  `held`. `held` is the key. Releasing it ends the utterance at once,
  instead of after trailing silence.

The engine hears the base's sleep words ("sleep now") after any
command, or on their own. While asleep, it hears the wake phrase. If a
phrase ends with the sleep words, its commands are sent first, and then
the engine sleeps.

`set` changes only the fields it is given, then sends one `state`
whose `changed` names every field that changed. The whole request is
refused, and nothing changes, if it has a field the client may not set,
a value the field may not have, or an unmute that fails. If the engine
then cannot switch its grammar for `asleep`, it answers with an error,
but keeps the changes it made before that, which the `state` names.
`held` true needs `pushToTalk` on (as it is after the request), so one
`set` may turn on both. Turning `pushToTalk` off also releases a hold.

The microphone chosen with `setMicrophone` is saved in Incant's config
(`incant/config.json` in the user's config directory), so it is used
again after a restart. If that microphone is gone, the system default
is used instead, with a `log` warning.

### Recording

`record` starts writing what the microphone hears to a new WAV file
that only the user can read. It ends any recording already running. It
refuses a path that already exists, and then the earlier recording goes
on. A client should keep the file in a directory that belongs to the
user. The recording ends when the client that started it leaves or is
taken over.

### Sensitive input

`set` `sensitive` true says that secret input, such as a password
prompt, has focus in the owner. `sensitive` false ends it. While it is
on:

- only that owner gets phrases, `partial`, and the `text` of a
  `rejected`;
- a chain's run for another owner is dropped, along with the rest of
  its chain;
- Incant's log says a phrase was heard, but not its words;
- observers get `phrase` with `sensitive` true, and no `text` or
  `commands`;
- a recording gets silence instead of the audio. The timeline stays the
  same, so the client can mark the gap in its own events.

This does not cover input that the client cannot tell is secret. A
password typed into a terminal inside an editor (Emacs's `term` or
`vterm`) looks like any other text.

### Hung clients

A phrase may wait for its answer for as long as its command waits on
the user in a prompt. While a phrase waits, Incant sends the owner a
`ping` request whenever it has sent nothing for 15 s. Any reply will
do.

An owner that sends nothing for 30 s while a phrase waits is hung
(`incant -hung-after` sets this; 0 means never). A hung owner gets no
phrases, and the rest of any chain waiting on it is dropped. While no
responsive owner is connected, Incant sleeps, and does not even hear
the wake phrase until one connects. This way a frozen editor never runs
a command late. Incant wakes once no owner is hung: when the hung owner
answers (a phrase or a ping), leaves, is taken over, or is revoked.

A client that does not read what Incant sends it within 10 s is
disconnected.

### The log

The daemon logs to `incant/daemon.log` in the user's cache directory,
with mode 0600. The log holds no recognized words unless `debug` is
true in Incant's config. With `incant stdio`, the log is the engine's
standard error, and keeping it is up to the client.

## Messages from the engine

| Method | Kind | Params |
|---|---|---|
| `phrase` | request to an owner | `text`, `startMs`, `endMs`, `latencyMs`, `commands`, `chain`, `place`, `runs` |
| `phrase` | notification to an observer | as to an owner, but with every run's commands; `sensitive` while input is secret, with no `text` or `commands` |
| `phrase` | notification to the client of `incant stdio -vocabulary`, before its `initialize` | as to an owner |
| `rejected` | notification | `text`, `startMs`, `endMs` |
| `partial` | notification | `text` |
| `state` | notification | `asleep`, `muted`, `pushToTalk`, `held`, `microphone`, `microphoneOpen`, `approved`, `owner`, `sensitive`, `focused`, `changed`; `capabilities` when `changed` names them |
| `audioLevel` | notification | `peakDb`, `speechDb`, `noiseDb`, `clipped`, `problems`, `requested` |
| `log` | notification | `level` (`info`, `warning` or `error`), `code`, `message` |
| `ping` | request to an owner | none; any reply |

### phrase

`commands` are as described in `grammar.md`. Each has the readings of
the extensions its grammar declares. A `phrase` to an owner holds only
that owner's commands. An observer gets each whole utterance, once.
When there are several runs, a run's `text` is the words of its
commands.

An owner replies once it has run or refused the commands: with any
result, or with an error whose message the engine logs. A client with
nothing to run replies at once. The client of `incant stdio
-vocabulary` (a grammar given at start) gets phrases as notifications
until it sends `initialize`. This is because its standard input may be
carrying audio, so it has no way to reply.

Speech after a phrase waits until that phrase has been answered, but for
at most 1 second after it was sent. A phrase unanswered for longer, as of
a command that waits on the user, holds up nothing more. A command that
switches grammars sends `setContext` or `set` `focused` before its reply,
so the speech after it is heard with the new grammars. If a command waits
on the user, the speech is heard once the wait ends. The speech is held,
not dropped.

### state

`changed` lists the fields that changed; read their new values from the
same message. It also lists `base` when the base changed. The `state`
in `initialize`'s reply has no `changed`. When `changed` names
`capabilities`, the message carries the engine's new capabilities, as
`initialize` gives them. This happens when the user swapped the
daemon's model (`incant model set`): the daemon may have gained or lost
its dictation model, or run another mode. `microphone` is the chosen
device. `microphoneOpen` is false while muted, when there is no
microphone (`-parse-only`, `-input`), and in a daemon with no approved
owner connected.

`approved`, `owner`, `sensitive` and `focused` (whether the client's
context is heard) are about the receiving client itself. Every client
hears every change, except changes to `approved`, `owner` or
`sensitive`, which only the client concerned hears. `focused` comes in
a `state` of its own, once the focused client's grammars are compiled.

### audioLevel and log

`audioLevel` reports on the microphone's first five seconds at start,
and on the five seconds after a `checkAudio` (with `requested` set).
Its `problems` can be `clipping`, `quiet`, `noisy` and `no_speech`.

If a daemon cannot load its models at start, it stays up. It answers
`initialize`, then sends that client a `model_unavailable` log. It
holds the client's other messages until the user's config chooses
models it can load.

`log` codes include `mic_unavailable`, `mic_silent` (only digital
silence for 3 s), `input_unavailable`, `model_unavailable`,
`bad_vocabulary`, `unspellable` (a warning), `trailing_silence` (a
warning: too short for the streaming model), `recognizer_failed`,
`record_failed`, `config`, `client_hung`, `overlap`, and three `info`
codes:

- `input_finished`: an engine reading a file (`-input`) has reached its
  end;
- `model`: a daemon is loading the model the user chose, or is now
  listening with it;
- `model_flags`: the user chose a different model, but this daemon's
  flags keep it from loading it.

## Examples

This is a session with the engine. The messages are shown as sent, but
without their `Content-Length` headers and `"jsonrpc": "2.0"`. `->` is
from the client, and `<-` is from the engine. The grammar, `computer`,
is the one in `core-conformance.json`, plus one more template and list:

```json
{"id": "front", "text": "front <color> <letter>"}
"color": ["pink", "blue"]
```

### Starting

```
-> {"id": 1, "method": "initialize",
    "params": {"protocolVersion": 6, "schemaVersion": 2, "clientName": "example"}}
<- {"id": 1, "result": {"engineVersion": "0.0.3", "protocolVersion": 6, "schemaVersion": 2,
                        "capabilities": {"recognizer": "sherpa", "mode": "ctc",
                                         "frontEnd": "normalize", "dictation": false,
                                         "parseOnly": false, "extensions": ["meanings/1"]},
                        "state": {"asleep": false, "muted": false, "pushToTalk": false,
                                  "held": false, "microphone": "", "microphoneOpen": true,
                                  "approved": true, "owner": true, "sensitive": false, "focused": true}}}
```

A client that speaks a different version is refused:

```
-> {"id": 2, "method": "initialize",
    "params": {"protocolVersion": 2, "schemaVersion": 1, "clientName": "old"}}
<- {"id": 2, "error": {"code": -32004,
                       "message": "the client speaks protocol 2 and grammar schema 1; this engine speaks protocol 6 and grammar schema 2"}}
```

### A grammar, then a phrase

With only one grammar, the client does not need `setContext`:

```
-> {"id": 3, "method": "setGrammar",
    "params": {"name": "computer", "grammar": {"schema": 2, "templates": [...]}}}
<- {"id": 3, "result": {"compiled": true}}
```

The user says "front pink sun". `partial` shows the words as they are
heard, and then the phrase comes as a request. The engine numbers its
own requests, so ids are separate in each direction.

```
<- {"method": "partial", "params": {"text": "front pi"}}
<- {"method": "partial", "params": {"text": "front pink sun"}}
<- {"id": 1, "method": "phrase",
    "params": {"text": "front pink sun",
               "startMs": 359, "endMs": 799, "latencyMs": 1541,
               "chain": 1, "place": 0, "runs": 1,
               "commands": [{"words": "front pink sun",
                             "command": {"id": "front", "grammar": "computer",
                                         "parts": [{"word": "front"},
                                                   {"capture": "color", "ref": "color", "words": "pink"},
                                                   {"capture": "letter", "ref": "letter", "words": "sun"}],
                                         "values": {"color": "pink", "letter": "s"}}}]}}
```

The client answers once the command has run:

```
-> {"id": 1, "result": null}
```

or once it has refused it, and the engine logs why:

```
-> {"id": 1, "error": {"code": 1, "message": "no window named sun"}}
```

### Sending a grammar again

Sending the same grammar under the same name compiles nothing:

```
-> {"id": 4, "method": "setGrammar",
    "params": {"name": "computer", "grammar": {"schema": 2, "templates": [...]}}}
<- {"id": 4, "result": {"compiled": false}}
```

Here one list changes on its own, and of the grammar's tags only `git`
is on. After this, "browser" is not heard, nor a template whose `when`
does not have `git`:

```
-> {"id": 5, "method": "updateGrammar",
    "params": {"name": "computer", "lists": {"app": ["terminal", "mail"]}, "tags": ["git"]}}
<- {"id": 5, "result": {"compiled": true}}
```

### Parsing typed words

```
-> {"id": 6, "method": "parse", "params": {"text": "scroll down three", "grammars": ["computer"]}}
<- {"id": 6, "result": {"commands": [{"words": "scroll down three",
    "command": {"id": "scroll", "grammar": "computer",
                "parts": [{"word": "scroll"},
                          {"capture": "direction", "ref": "direction", "words": "down"},
                          {"optional": true, "parts": [{"capture": "number", "ref": "number", "words": "three"}]}],
                "values": {"direction": {"alt": 1, "parts": [{"word": "down"}], "values": {}},
                           "number": "3"}}}]}}
```

A chain gives one command for each part, in the order they were said:

```
-> {"id": 7, "method": "parse", "params": {"text": "focus terminal then undo that", "grammars": ["computer"]}}
<- {"id": 7, "result": {"commands": [
     {"words": "focus terminal",
      "command": {"id": "focus", "grammar": "computer",
                  "parts": [{"word": "focus"}, {"capture": "app", "ref": "app", "words": "terminal"}],
                  "values": {"app": "terminal"}}},
     {"words": "undo that",
      "command": {"id": "undo", "grammar": "computer",
                  "parts": [{"literal": "undo that"}, {"optional": false}],
                  "values": {}}}]}}
```

The sleep words are not a command. If this were heard, the engine would
send `volume five`, then go to sleep:

```
-> {"id": 8, "method": "parse", "params": {"text": "volume five sleep now", "grammars": ["computer"]}}
<- {"id": 8, "result": {"commands": [{"words": "volume five",
    "command": {"id": "volume", "grammar": "computer",
                "parts": [{"word": "volume"}, {"capture": "quantity", "ref": "quantity", "words": "five"}],
                "values": {"quantity": 5}}}],
    "sleep": true}}
```

While asleep, only the wake phrase is heard:

```
-> {"id": 9, "method": "parse", "params": {"text": "wake up", "asleep": true}}
<- {"id": 9, "result": {"commands": null, "wake": true}}
```

### State

A change reaches the clients as a `state`, before the reply:

```
-> {"id": 10, "method": "setBase", "params": {"change": {"wake": "hey computer"}}}
<- {"method": "state", "params": {"asleep": false, "muted": false, "pushToTalk": false,
                                  "held": false, "microphone": "", "microphoneOpen": true,
                                  "approved": true, "owner": true, "sensitive": false, "focused": true,
                                  "changed": ["base"]}}
<- {"id": 10, "result": null}
-> {"id": 11, "method": "set", "params": {"asleep": true, "muted": true}}
<- {"method": "state", "params": {"asleep": true, "muted": true, "pushToTalk": false,
                                  "held": false, "microphone": "", "microphoneOpen": false,
                                  "approved": true, "owner": true, "sensitive": false, "focused": true,
                                  "changed": ["muted", "microphoneOpen", "asleep"]}}
<- {"id": 11, "result": null}
```

### Two clients

An editor has focus. A client for the whole computer, on its own
connection, sends a grammar that is heard whichever client has focus:

```
-> {"id": 2, "method": "setGrammar",
    "params": {"name": "everywhere", "global": true,
               "grammar": {"schema": 2, "templates": [{"id": "focus", "text": "focus <app>"}],
                           "lists": {"app": ["browser", "editor"]}}}}
<- {"id": 2, "result": {"compiled": true}}
```

The user says "focus browser then chuck air". The computer client gets
the first run. It focuses the browser, and says it has focus before it
replies. So the speech after the phrase is heard with its context, not
the editor's. The editor gets the second run once the computer client
has replied:

```
<- {"id": 4, "method": "phrase",
    "params": {"text": "focus browser", "chain": 7, "place": 0, "runs": 2, "commands": [...], ...}}
-> {"id": 3, "method": "set", "params": {"focused": true}}
<- {"method": "state", "params": {"asleep": false, ..., "focused": true, "changed": ["focused"]}}
<- {"id": 3, "result": null}
-> {"id": 4, "result": null}
```

### A rejection explained

With a grammar `phone` whose templates are `call <contact> now` and
`mail <contact>`, and `contact` holding "bob" and "alice smith", "call
alice jones now" is not a command. Parsing the rejected text names the
template it came closest to, the two words that matched, and the first
word that did not fit:

```
<- {"method": "rejected",
    "params": {"text": "call alice jones now", "startMs": 1200, "endMs": 2350}}
-> {"id": 12, "method": "parse", "params": {"text": "call alice jones now"}}
<- {"id": 12, "result": {"commands": null,
                         "closest": {"id": "call", "grammar": "phone", "matched": 2, "unfitted": "jones"}}}
```

### Errors

```
-> {"id": 13, "method": "listMicrophones"}
<- {"id": 13, "error": {"code": -32000, "message": "no microphone: the engine reads a file"}}
-> {"id": 14, "method": "bogus"}
<- {"id": 14, "error": {"code": -32601, "message": "no method bogus"}}
-> {"id": 15, "method": "shutdown"}
<- {"id": 15, "result": null}
```

## Error codes

| Code | Meaning |
|---|---|
| -32700 | the message is not JSON |
| -32603 | the engine failed |
| -32602 | bad params |
| -32601 | no such method |
| -32600 | not a JSON-RPC request |
| -32004 | a version the engine does not speak |
| -32003 | a change taken back with an earlier one that could not be compiled; send it again |
| -32002 | `initialize` first: LSP's ServerNotInitialized |
| -32000 | refused, with the reason |

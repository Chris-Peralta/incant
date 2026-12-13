<!-- SPDX-License-Identifier: Apache-2.0 -->

# The protocol

A client talks to the engine, Incant, with JSON-RPC 2.0, each message
framed as LSP's:

```
Content-Length: 53\r\n
\r\n
{"jsonrpc":"2.0","id":1,"method":"status","params":{}}
```

Any LSP-style library speaks it (`jsonrpc.el`, StreamJsonRpc, Swift's
LSP libraries). Requests get replies; the engine's events are
notifications. This is protocol 5, with grammar schema 1. Names are
camelCase; times are milliseconds, but `status`'s `uptime`, in seconds.

The simplest client sends `initialize`, then `setGrammar`, and answers
each `phrase` request with any result, such as `null`.
`clients/incant_client.py` is one in about 60 lines of Python, and
`clients/README.md` says how to write one.

## Reaching the engine

Incant runs as a daemon shared by every client of the user's session.
A client reaches it one of three ways:

- `incant connect`, run as the client's child, relays its standard
  input and output to the daemon, starting the daemon if none answers.
  It is the easy path: speak the protocol on the child's pipes.
  - It checks that the daemon is its own build. It restarts one that is
    not when no other client is connected; with others connected it
    uses it if it speaks the same protocol, and otherwise exits naming
    both versions.
  - Flags given to it (`-mode`, `-front-end`, `-dictation-model`...)
    are the daemon's when it starts one.
  - On macOS the daemon is `Incant.app`, which holds the microphone
    permission. Run the `incant` inside it
    (`Incant.app/Contents/MacOS/incant connect`), which starts the app
    through Launch Services; an `incant` outside an app refuses.
- The socket, for a program that would rather not run a child, such as
  a menu-bar app. `incant endpoint` starts the daemon if none answers
  and prints the socket's path: `incant/incant.sock` in
  `$XDG_RUNTIME_DIR` on Linux, in `$TMPDIR` on macOS, the directory
  mode 0700 and the socket 0600. With neither variable set, Incant
  refuses to start rather than use a shared directory. With no relay to
  do it, a direct client checks the protocol version at `initialize`
  itself.
- `incant stdio`, the engine on the client's own pipes with no daemon:
  for tests, measurement, and platforms without the daemon yet
  (Windows). It exits when its input closes. `incant stdio -parse-only`
  loads no model and opens no microphone.

The daemon exits after 30 minutes with no client, and when the user's
session ends. It holds the microphone only while an approved owner is
connected.

## Approval

Incant holds the microphone, so a client hears only once the user
approves it, from the shell (`incant allow`), never by voice or through
the protocol. Incant knows a client by the executable the OS names for
the connecting process, not by its `clientName`: on Linux through
`SO_PEERCRED` and `/proc`, on macOS through `LOCAL_PEERPID` and
`proc_pidpath`. A connection from any Incant binary (`incant connect`,
a shell command) is known by its parent, and Incant itself cannot be
approved. A client over `incant stdio` is approved: it started the
engine.

| Client | May call | Gets |
|---|---|---|
| approved owner | everything | every event |
| unapproved owner | `status`, `setBase`, `setGrammar`, `updateGrammar`, `setContext`, `warmContext`, `parse`, and `set` of its own `focused` and `sensitive` | replies and `state` |
| approved observer | `status`, `listMicrophones` | every event, `phrase` as a notification |
| unapproved observer | `status` | replies and `state` |

An unapproved owner's grammars are compiled but not heard, so it hears
at once when approved. Every `state` says where the client stands in
`approved`, `initialize`'s included; a `state` whose `changed` names
`approved` says the user approved or revoked it.

A client is its executable and the `clientName` it gives. A new owner
of the same executable and name takes over (an editor restarted before
its old connection closed) and finds the grammars it sent before. The
old one gets `state` with `owner` false, its `changed` naming `owner`,
and may drive nothing more. Owners of other executables or names are
heard beside it, each with its own grammars (see Several clients).

A client acts only on what it sent: a `phrase` naming a grammar or a
template id the client never sent is logged and refused, never
evaluated or called. Incant needs nothing for this; every client author
should do it.

## Requests from the client

| Method | Params | Result |
|---|---|---|
| `initialize` | `protocolVersion`, `schemaVersion`, `clientName`; optional `role` (`owner`, the default, or `observer`) | `engineVersion`, `protocolVersion`, `schemaVersion`, `capabilities`, `state` |
| `status` | none | `engineVersion`, `protocolVersion`, `schemaVersion`, `build`, `args`, `pid`, `uptime`, `asleep`, `muted`, `microphoneOpen`, `clients` (each `name`, `identity`, `role`, `approved`, `hung`), `grammars` (each `client`, `name`, `global`, `heard`) |
| `setBase` | `change`: the user's change to the base vocabulary, optional `wake` (another wake phrase) and `rename` (words said in place of base words, by the words they replace) | null |
| `setGrammar` | `name`, `grammar`, optional `global` | `compiled` |
| `updateGrammar` | `name`; `lists` (entries by list name), `off` (ids of its templates switched off), or both | `compiled` |
| `setContext` | `grammars`: names, in priority order | null |
| `warmContext` | `contexts`: lists of names | null |
| `set` | any of `asleep`, `muted`, `pushToTalk`, `held`, `sensitive`, `focused` | null |
| `parse` | `text`; `grammars` or `asleep` | `commands`, `sleep`, `wake`, `closest` |
| `listMicrophones` | none | `devices` (each `id`, `name`, `default`), `chosen` |
| `setMicrophone` | `id`, or `""` for the system default | null |
| `checkAudio` | none | null; an `audioLevel` follows |
| `record` | `path` of a new WAV file to start, `""` to stop | null |
| `shutdown` | optional `ifIdle` | null; the engine then exits |

Before `initialize`, only `status` and `shutdown` with `ifIdle` are
answered; anything else is refused with -32002. `initialize` is
answered once.

- `status` is for a relay and `incant status`. It names every client's
  grammars and which are heard, but nothing heard.
- `shutdown` with `ifIdle` is answered to any connection, and refused
  while another connection is open, initialized or not: a relay asks it
  to restart a daemon of another build. Without `ifIdle`, `shutdown` is
  an approved owner's.

### initialize

The engine refuses a protocol or schema version it does not speak,
naming both its own and the client's. `capabilities` says what it runs:
`recognizer`, `mode`, `frontEnd`, `dictation` (a dictation model is
loaded), `parseOnly` (started with `-parse-only`: it only parses) and
`extensions`, the grammar extensions it reads (`meanings/1`), so a
client learns before `setGrammar` whether its grammar's are known.
`state` is as the `state` notification carries it.

### Grammars and contexts

`setGrammar` keeps a grammar under a name of the client's own (see
`grammar.md` for the schema). A grammar that cannot be heard with those
it `uses` is refused with the reason. A client with one grammar needs
nothing more: the first grammar sent is heard until a `setContext`.

Another client's grammars are never named to a client: not by name,
not in a `phrase`, a `parse`'s `closest`, an overlap warning or an
error: one about another client's grammar says only that it cannot be
heard. Only `status`, for the user's shell, lists every client's
grammar names.

`setGrammar` always carries the whole grammar. A grammar equal to the
one held under that name, and heard already, is neither checked nor
compiled again, so a client may send its grammars again after a
reconnect at the cost of sending them. The engine also keeps compiled
graphs on disk, by what they were built from, so a grammar heard in an
earlier run loads instead of compiling.

`updateGrammar` changes a grammar the client sent already (a
`setGrammar` still compiling counts); one it never sent is refused.

- `lists` replaces the entries of the lists it names, each written as
  in a grammar; other lists keep theirs. It compiles the grammar, like
  `setGrammar`, but sends only the lists, so a client sends every list
  that changed in one request.
- `off` switches templates off by id, and every other template of the
  grammar on; an empty `off` switches them all on. Alone, it compiles
  nothing and is answered at once: the next phrase is parsed without
  those templates, and one the recognizer hears as one of them is
  rejected. A client that turns commands on and off as the user works
  (by buffer, window or mode) sends them all in the grammar once and
  switches them this way. `off` is kept by the grammar's name, across
  changes to the grammar and reconnects; ids the grammar lacks are
  ignored. It holds at most `limits.templates` ids.

With both, the grammar compiles once and the new lists and templates
switched off are heard together. `compiled` is false when only `off`
came.

`setContext` listens with the union of grammars already sent, the
first winning a tie, while the client has focus. A grammar sent with
`global` is heard whatever client has focus. `warmContext` compiles,
while the engine is idle, contexts the client expects to use next,
without switching to them, each as it would be heard with the client
focused.

A compile runs beside listening, and the engine answers other requests
meanwhile.

- A change to the words of the grammars heard is heard once compiled,
  with the words before until then.
- After a switch to other grammars (`setContext`, or the first grammar)
  or a wake, speech is meant for what was switched to, so it waits and
  is heard with it once compiled.
- `setBase`, `setGrammar`, `updateGrammar` with `lists`, `setContext`
  and `set` with `focused` are answered once what they changed is
  heard, or at once when they change nothing heard, so their replies
  may come after those of later requests. `set` with `asleep` takes
  effect at once.

When a grammar change is refused, the client forgets what it sent and
sends it all again whole (`setGrammar`, then its context): at once for
error -32003, otherwise once a `state` says something changed, such as
an approval. Nothing else is needed: the engine still hears what it
heard before the change.

How the engine gets there: changes sent during a compile are compiled
together once it ends, and a change to a grammar with a change waiting
waits with it, even one changing nothing heard. When the compile fails,
every change waiting for it is refused and taken back: those it held
with the reason, later ones with -32003. A grammar such a change
changed takes `updateGrammar` `lists` again only after a `setGrammar`,
since lists made from the refused grammar would apply to another.

Limits in Incant's config bound what one client sends, so none stalls
the daemon for the others. A grammar over one is refused naming it,
while other clients' phrases keep coming. `limits` holds:

| Limit | Counts | Default |
|---|---|---|
| `grammars` | a client's grammars | 64 |
| `templates` | a grammar's templates | 5,000 |
| `entries` | a grammar's list entries | 100,000 |
| `listEntries` | one list's entries | 50,000 |
| `alternatives` | a grammar's rule alternatives | 20,000 |
| `overlaps` | overlaps reported for two clients | 20 |

A compile's states and time are bounded through these: the graph grows
with what they count.

### Several clients

Each owner sends its own grammars, and Incant hears, at once, the
context of the client that has focus and every client's global
grammars. Incant does not watch windows, as only a client for the
whole computer sees every program: each client `set`s `focused` true
when it gains focus and false when it loses it. The approved client
that last said it gained focus has it; with none, the owner connected
first. A client that leaves loses focus, and gets it back by saying so
again. Every client gets a `state` whose `changed` names `focused`
whenever the client with focus changes, by `set`, a client leaving or
an approval.

Each command goes to the client whose template it matched. An
utterance whose commands are several clients' ("focus emacs then chuck
air") is split into runs of consecutive commands for one client, each
sent as a `phrase` carrying the utterance's `chain` id, its `place` in
it from 0 and the number of `runs`.

- Incant waits for a client's answer before sending the next run. A
  refused run, or one its client cannot be sent, drops the rest, so a
  client resolving targets keeps what it saw at its first run of a
  `chain` (an editor's hats) for its later ones.
- A run waits for an earlier utterance's runs to the same client,
  unless that utterance waits on that client itself: a command waiting
  on the user, in a prompt, can be answered by voice.

Ties between clients go first by the core's rules, fewest free words
then fewest commands, so "close window" said as a command beats
dictating "window" into another client's `close <text>`, whoever has
focus. Only a parse still tied goes by client: the focused client's
context, then global grammars in the order of `globalOrder` in
Incant's config (a list of client names), then by client name.

When Incant first hears a combination of clients' grammars, it looks
for the phrases only that order decides, and sends both clients a
`log` warning, code `overlap`, once, naming the phrase, the client's
own template, the other client and which is heard. A phrase one client
takes by fewer free words warns no one. To resolve one, rename the
phrase in either client or reorder global grammars; Incant reads a
changed `globalOrder`, like its `limits`, without a restart, and has
no per-phrase override.

Sleep and wake, the base vocabulary, the drop phrase and dictation are
shared; the drop phrase goes to the focused client. The base is the
shipped one, with the user's change in Incant's config, then the
change of the approved client that sent one last; a client's change is
forgotten when it leaves.

### parse

Parses text as if heard, changing nothing: with `grammars`, in those of
the client's grammars, as `setContext` would hear it; without, in its
context; with `asleep`, as the engine hears asleep.

- `commands` is null when the text is no command. `closest` then names
  the template that matched most of its words: its `id` and `grammar`,
  how many words it `matched`, and the first word that did not fit,
  `unfitted`.
- `sleep` is true when the text ends with the sleep words, which are
  not among `commands`.
- `wake` is true when it is the wake phrase, asleep.

A client that explains a rejection to its user parses the `rejected`
`text`; the grammars heard may have changed since, so the explanation
is a hint.

### Sleep, mute and push-to-talk

The three switches differ in what they stop:

- Sleep (`asleep`) is which words count. The engine still recognizes,
  and hears only the wake phrase. It is the one switch speech changes,
  and the engine changes it itself (see Hung clients).
- Mute (`muted`) is the device. The microphone closes and nothing is
  heard or recorded. Unmuting opens it again, and can fail.
- Push-to-talk (`pushToTalk`) gates the audio with the microphone open:
  recording goes on, and the engine hears only while `held`. `held` is
  the key; releasing it ends what was said at once rather than after
  trailing silence.

The engine hears the base's sleep words ("sleep now") after any
command, or alone, and the wake phrase asleep. A phrase ending in the
sleep words sends its commands first, then sleeps.

`set` changes the fields it gives and nothing else, then sends one
`state` whose `changed` names every field it changed. A request with a
field the client may not set, a value it may not have, or an unmute
that fails is refused whole and changes nothing. If the engine then
cannot switch its grammar for `asleep`, it answers an error and keeps
the changes before it, which the `state` names. `held` true needs
`pushToTalk` on, as the request leaves it, so one `set` may turn on
both. `pushToTalk` off lets go of a hold.

The microphone chosen with `setMicrophone` is kept in Incant's config
(`incant/config.json` in the user's config directory), so it is used
after a restart. A microphone that has gone is replaced by the system
default, with a `log` warning.

### Recording

`record` starts writing what the microphone hears to a new WAV file,
readable by the user only, ending any recording before. It refuses a
path that exists, and the recording before goes on. A client
keeps the file in a directory of the user's own. The recording ends
when the client that started it leaves or is taken over.

### Sensitive input

`set` `sensitive` true says secret input, such as a password prompt,
has focus in the owner; `sensitive` false ends it. While on:

- only that owner gets phrases, `partial` and a `rejected`'s `text`;
- a chain's run for another owner is dropped with the rest of its
  chain;
- Incant's log says a phrase was heard, without its words;
- observers get `phrase` with `sensitive` true and no `text` or
  `commands`;
- a recording gets silence in place of the audio, keeping its
  timeline, for the client to mark the gap in its own events.

Input the client cannot tell is secret is not covered: a password
typed into a terminal inside an editor (Emacs's `term` or `vterm`)
looks like any other text.

### Hung clients

A phrase may wait for its answer as long as its command waits on the
user, in a prompt. While one waits, Incant sends the owner a `ping`
request when it has sent nothing for 15 s; any reply will do.

An owner that sends nothing for 30 s (`incant -hung-after`; 0 never)
while a phrase waits is hung: it gets no phrases, and the rest of a
chain waiting on it is dropped. While no owner that answers is
connected, Incant sleeps, deaf even to the wake phrase until one
connects, so a frozen editor runs no command late. Incant wakes once
no owner is hung: by the hung owner's next answer, to a phrase or a
ping, or its leaving, being taken over or being revoked.

A client that does not read what Incant sends it within 10 s is
disconnected.

### The log

The daemon logs to `incant/daemon.log` in the user's cache directory,
mode 0600. It holds no recognized words unless `debug` is true in
Incant's config. Over `incant stdio` the log is the engine's standard
error, the client's to keep.

## Messages from the engine

| Method | Kind | Params |
|---|---|---|
| `phrase` | request to an owner | `text`, `startMs`, `endMs`, `latencyMs`, `commands`, `chain`, `place`, `runs` |
| `phrase` | notification to an observer | as to an owner, with every run's commands; `sensitive` while input is secret, with no `text` or `commands` |
| `phrase` | notification to the client of `incant stdio -vocabulary` before its `initialize` | as to an owner |
| `rejected` | notification | `text`, `startMs`, `endMs` |
| `partial` | notification | `text` |
| `state` | notification | `asleep`, `muted`, `pushToTalk`, `held`, `microphone`, `microphoneOpen`, `approved`, `owner`, `sensitive`, `focused`, `changed`; `capabilities` when `changed` names them |
| `audioLevel` | notification | `peakDb`, `speechDb`, `noiseDb`, `clipped`, `problems`, `requested` |
| `log` | notification | `level` (`info`, `warning` or `error`), `code`, `message` |
| `ping` | request to an owner | none; any reply |

### phrase

`commands` are as `grammar.md` describes them, each with the readings
of the extensions its grammar declares. A `phrase` to an owner holds
only its own commands; an observer gets each utterance whole, once.
With several runs, a run's `text` is its commands' words.

An owner replies once it has run or refused the commands: any result,
or an error whose message the engine logs. A client with nothing to
run replies at once. The client of `incant stdio -vocabulary` (a
grammar given at start) gets phrases as notifications until it sends
`initialize`, as its standard input may carry audio, with no way to
reply.

Speech after a phrase waits until every phrase sent is answered, for
at most 2 seconds after the last. A command that switches grammars
sends `setContext` or `set` `focused` before its reply, so the speech
after it is heard with what it switched to. A command waiting on the user has the speech
heard once the wait ends. The speech is held, not dropped.

### state

`changed` lists the fields that changed, to read their new values from
the same message, and `base` when the base did; `initialize`'s `state`
has none. When it names `capabilities`, the message carries the
engine's new ones, as `initialize` gives them: a daemon whose model
the user swapped (`incant model set`) may have gained or lost its
dictation model, or run another mode. `microphone` is the device chosen. `microphoneOpen` is false
while muted, with no microphone (`-parse-only`, `-input`), and in a
daemon with no approved owner connected.

`approved`, `owner`, `sensitive` and `focused` (its context is heard)
are the receiving client's own. Every client hears every change except
to `approved`, `owner` or `sensitive`, which only the client concerned
hears. `focused` comes in a `state` of its own, once what the focus
hears is compiled.

### audioLevel and log

`audioLevel` reports the microphone's first five seconds at start, and
the five seconds after a `checkAudio` (`requested`). Its `problems` are
among `clipping`, `quiet`, `noisy` and `no_speech`.

A daemon that cannot load its models at start stays up: it answers
`initialize`, then sends that client a `model_unavailable` log, and
holds the client's other messages until the user's config chooses
models it can load.

`log` codes include `mic_unavailable`, `mic_silent` (only digital
silence for 3 s), `input_unavailable`, `model_unavailable`,
`bad_vocabulary`, `recognizer_failed`, `record_failed`, `config`,
`client_hung`, `overlap`, and three `info` codes:

- `input_finished`: an engine reading a file (`-input`) has heard it to
  its end;
- `model`: a daemon is loading the model the user chose, or hears with
  it now;
- `model_flags`: the user chose another model, which this daemon's flags
  keep it from loading.

## Examples

A session with the engine, the messages as sent, without their
`Content-Length` headers and `"jsonrpc": "2.0"`. `->` is from the
client, `<-` from the engine. The grammar, `computer`, is
`core-conformance.json`'s with one more template and list:

```json
{"id": "front", "text": "front <color> <letter>"}
"color": ["pink", "blue"]
```

### Starting

```
-> {"id": 1, "method": "initialize",
    "params": {"protocolVersion": 5, "schemaVersion": 1, "clientName": "example"}}
<- {"id": 1, "result": {"engineVersion": "0.0.3", "protocolVersion": 5, "schemaVersion": 1,
                        "capabilities": {"recognizer": "sherpa", "mode": "ctc",
                                         "frontEnd": "normalize", "dictation": false,
                                         "parseOnly": false, "extensions": ["meanings/1"]},
                        "state": {"asleep": false, "muted": false, "pushToTalk": false,
                                  "held": false, "microphone": "", "microphoneOpen": true,
                                  "approved": true, "owner": true, "sensitive": false, "focused": true}}}
```

A client of another version is refused:

```
-> {"id": 2, "method": "initialize",
    "params": {"protocolVersion": 2, "schemaVersion": 1, "clientName": "old"}}
<- {"id": 2, "error": {"code": -32004,
                       "message": "the client speaks protocol 2 and grammar schema 1; this engine speaks protocol 5 and grammar schema 1"}}
```

### A grammar, then a phrase

With one grammar, the client needs no `setContext`:

```
-> {"id": 3, "method": "setGrammar",
    "params": {"name": "computer", "grammar": {"schema": 1, "templates": [...]}}}
<- {"id": 3, "result": {"compiled": true}}
```

The user says "front pink sun". `partial` shows the words as they are
heard, then the phrase comes as a request. The engine numbers its own
requests: ids are separate in each direction.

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

or once it was refused, and the engine logs why:

```
-> {"id": 1, "error": {"code": 1, "message": "no window named sun"}}
```

### Sending a grammar again

The same grammar under the same name compiles nothing:

```
-> {"id": 4, "method": "setGrammar",
    "params": {"name": "computer", "grammar": {"schema": 1, "templates": [...]}}}
<- {"id": 4, "result": {"compiled": false}}
```

One list changes alone, and `front` is switched off. "browser" is no
longer heard after this, nor "front pink sun":

```
-> {"id": 5, "method": "updateGrammar",
    "params": {"name": "computer", "lists": {"app": ["terminal", "mail"]}, "off": ["front"]}}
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

A chain is one command for each part, in the order said:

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

The sleep words are not a command. Heard, the engine would send
`volume five`, then sleep:

```
-> {"id": 8, "method": "parse", "params": {"text": "volume five sleep now", "grammars": ["computer"]}}
<- {"id": 8, "result": {"commands": [{"words": "volume five",
    "command": {"id": "volume", "grammar": "computer",
                "parts": [{"word": "volume"}, {"capture": "quantity", "ref": "quantity", "words": "five"}],
                "values": {"quantity": 5}}}],
    "sleep": true}}
```

Asleep, only the wake phrase is heard:

```
-> {"id": 9, "method": "parse", "params": {"text": "wake up", "asleep": true}}
<- {"id": 9, "result": {"commands": null, "wake": true}}
```

### State

A change reaches the clients as `state`, before the reply:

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

An editor has focus; a client for the whole computer, on its own
connection, sends a grammar heard whatever has focus:

```
-> {"id": 2, "method": "setGrammar",
    "params": {"name": "everywhere", "global": true,
               "grammar": {"schema": 1, "templates": [{"id": "focus", "text": "focus <app>"}],
                           "lists": {"app": ["browser", "editor"]}}}}
<- {"id": 2, "result": {"compiled": true}}
```

The user says "focus browser then chuck air". The computer client gets
the first run. It focuses the browser and says it has focus before it
replies, so the speech after the phrase is heard with its context, not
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
alice jones now" is no command. Parsing the rejected text names the
template it came closest to, the two words it matched and the first
that did not fit:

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

<!-- SPDX-License-Identifier: Apache-2.0 -->

# The protocol

A client talks to the engine over its standard input and output with
JSON-RPC 2.0, each message framed as LSP's:

```
Content-Length: 53\r\n
\r\n
{"jsonrpc":"2.0","id":1,"method":"sleep","params":{}}
```

Any LSP-style library speaks it (`jsonrpc.el`, StreamJsonRpc, Swift's
LSP libraries). Requests get replies; the engine's events are
notifications. This is protocol 3, with grammar schema 1. Names are
camelCase; times are milliseconds.

The simplest client is `initialize`, `setGrammar`, then `phrase`
notifications.

## Requests from the client

| Method | Params | Result |
|---|---|---|
| `initialize` | `protocolVersion`, `schemaVersion`, `clientName`; optional `role` (`owner`, the default, or `observer`), `answer`, `debug`, `token` | `engineVersion`, `protocolVersion`, `schemaVersion`, `baseVersion`, `capabilities`, `state` |
| `setBase` | `change`: the user's change to the base vocabulary | null |
| `setGrammar` | `name`, `grammar`, optional `hash` | `compiled` |
| `setLists` | `grammar`, `lists` (entries by list name), optional `hash` | `compiled` |
| `setContext` | `grammars`: names, in priority order | null |
| `warmContext` | `contexts`: lists of names | null |
| `parse` | `text`; `grammars` or `asleep` | `commands`, `sleep`, `wake` |
| `sleep`, `wake` | none | null |
| `mute`, `unmute` | none | null |
| `listen` | `action`: `hold`, `release` or `open` | null |
| `listMicrophones` | none | `devices` (each `id`, `name`, `default`), `chosen` |
| `setMicrophone` | `id`, or `""` for the system default | null |
| `checkAudio` | none | null; an `audioLevel` follows |
| `record` | `path` of a WAV file to start, `""` to stop | null |
| `shutdown` | none | null; the engine then exits |

Every other request before `initialize` is refused. An observer may
parse, list microphones, check the audio and listen to events, but may
not drive the engine: the base, grammars, contexts, sleep, mute,
push-to-talk, the microphone, recording and shutdown are the owner's.

### initialize

The engine refuses a protocol or schema version it does not speak,
naming both its own and the client's. `capabilities` says what it runs:
`recognizer`, `mode`, `frontEnd`, `dictation` (a dictation model is
loaded) and `parseOnly` (a helper started with `-parse-only`, which
loads no model and opens no microphone, and only parses). `state` is
as the `state` notification carries it. `token` is reserved for
platforms whose endpoint needs one, and unused.

### Grammars and contexts

`setGrammar` keeps a grammar under its name (see `README.md` for the
schema). A grammar that cannot be heard with those it `uses` is
refused with the reason. A client with one grammar needs nothing more:
the first grammar sent is heard until a `setContext`.

With `hash`, a content hash the client computes, the engine remembers
the grammar: a later `setGrammar` with the same name and hash compiles
nothing, and one with a hash but no `grammar` sends that grammar again
by its hash. The engine also keeps compiled graphs on disk, by what
they were built from, so a grammar heard in an earlier run loads
instead of compiling.

`setLists` replaces the entries of some lists of a grammar already
sent, each as the list is written in a grammar; lists it does not name
keep theirs. It costs a compile of the grammar, like `setGrammar`, but
sends only the lists, so a client sends every list that changed in one
request. `hash` is the hash of the grammar with the new lists, so the
client can later send it by hash.

`setContext` listens with the union of grammars already sent, the
first winning a tie. `warmContext` compiles contexts the client
expects to use next, while it is idle, without switching to them.

A compile runs beside listening, and the engine answers other requests
meanwhile. A change to the words of the grammars heard is heard once
compiled, with the words before until then. After a switch to other
grammars (`setContext`, or the first grammar) or a wake, speech is
meant for what was switched to, so it waits and is heard with it once
compiled. `setBase`, `setGrammar`, `setLists` and `setContext` are
answered once what they changed is heard, or at once when it changes
nothing heard, so their replies may come after those of later
requests. Changes sent during a compile are compiled together once it
ends. When a compile fails, every change waiting for it is refused and
taken back, and the engine hears what it heard before: those it held
with the reason, later ones with -32003, to be sent again. A change to
a grammar with a change waiting waits with it, even one changing
nothing heard. A grammar such a
change changed must then be sent whole with `setGrammar` before
`setLists` changes it again, since lists the client made from the
refused grammar would apply to another. `sleep` takes effect at once.

### parse

Parses text as if heard, changing nothing (Talon's `mimic`). With
`grammars`, the text is parsed in those grammars, as `setContext` would
hear it; with `asleep`, as the engine hears asleep. `commands` is null
when the text is no command; `sleep` is true when it ends with the
sleep words, which are not among `commands`; `wake` is true when it is
the wake phrase, asleep.

### Sleep, mute and push-to-talk

Sleep is the engine's: it hears the base's sleep words ("sleep now")
after any command, or alone, and the wake phrase asleep. A phrase
ending in the sleep words sends its commands first, then sleeps.
Asleep, the engine hears only the wake phrase.

Muted, the engine hears nothing, not even the wake phrase, and closes
the microphone. `listen` `hold` turns on push-to-talk: from then on
the engine hears only while held, and `release` ends what was said at
once rather than after trailing silence. `open` turns push-to-talk off.

The microphone chosen with `setMicrophone` is kept in the engine's
config (`voiced.json` in the user's config directory, under
`voxmacs`), so it is used after a restart. A microphone that has gone
is replaced by the system default, with a `log` warning.

## Messages from the engine

| Method | Kind | Params |
|---|---|---|
| `phrase` | notification, or request to a client that asked to answer | `text`, `alternatives`, `confidence`, `startMs`, `endMs`, `latencyMs`, `commands` |
| `rejected` | notification | `text`, `startMs`, `endMs`; with `debug`, `closest` |
| `partial` | notification | `text` |
| `state` | notification | `listening` (`awake` or `asleep`), `muted`, `pushToTalk`, `held`, `microphone`, `changed` |
| `audioLevel` | notification | `peakDb`, `speechDb`, `noiseDb`, `clipped`, `problems`, `requested` |
| `inputFinished` | notification | none: an input file has been read to its end |
| `log` | notification | `level` (`warning` or `error`), `code`, `message` |

`commands` are as `README.md` describes them, each with the readings
of the extensions its grammar declares.

A client that sets `answer` at `initialize` gets each `phrase` as a
request, and replies once it has run or refused the commands:
`{"handled": true}`, or an error whose message the engine logs.
Phrases do not wait for replies.

`changed` names what a `state` notification reports: `asleep`, `awake`,
`muted`, `unmuted`, `held`, `released`, `microphone` or `base`. Every
client hears it.

With `debug`, `closest` names the template that matched most of the
words of a rejected phrase: its `id` and `grammar`, how many words it
`matched`, and the first word that did not fit, `unfitted`. Finding it
walks every template, so it is off by default.

`audioLevel` reports the microphone's first five seconds at start, and
the five seconds after a `checkAudio` (`requested`). Its `problems` are
among `clipping`, `quiet`, `noisy` and `no_speech`.

`log` codes include `mic_unavailable`, `mic_silent` (only digital
silence for 3 s), `input_unavailable`, `bad_vocabulary`,
`recognizer_failed`, `record_failed` and `config`.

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

The client asks to answer phrases and to have rejections explained:

```
-> {"id": 1, "method": "initialize",
    "params": {"protocolVersion": 3, "schemaVersion": 1, "clientName": "example",
               "answer": true, "debug": true}}
<- {"id": 1, "result": {"engineVersion": "0.0.3", "protocolVersion": 3, "schemaVersion": 1,
                        "baseVersion": 1,
                        "capabilities": {"recognizer": "sherpa", "mode": "ctc",
                                         "frontEnd": "normalize", "dictation": false,
                                         "parseOnly": false},
                        "state": {"listening": "awake", "muted": false, "pushToTalk": false,
                                  "held": false, "microphone": ""}}}
```

A client of another version is refused:

```
-> {"id": 2, "method": "initialize",
    "params": {"protocolVersion": 2, "schemaVersion": 1, "clientName": "old"}}
<- {"id": 2, "error": {"code": -32001,
                       "message": "the client speaks protocol 2 and grammar schema 1; this engine speaks protocol 3 and grammar schema 1"}}
```

### A grammar, then a phrase

With one grammar, the client needs no `setContext`:

```
-> {"id": 3, "method": "setGrammar",
    "params": {"name": "computer", "hash": "9f2c", "grammar": {"schema": 1, "templates": [...]}}}
<- {"id": 3, "result": {"compiled": true}}
```

The user says "front pink sun". `partial` shows the words as they are
heard, then the phrase comes as a request, since this client answers.
The engine numbers its own requests: ids are separate in each
direction.

```
<- {"method": "partial", "params": {"text": "front pi"}}
<- {"method": "partial", "params": {"text": "front pink sun"}}
<- {"id": 1, "method": "phrase",
    "params": {"text": "front pink sun", "confidence": 0,
               "startMs": 359, "endMs": 799, "latencyMs": 1541,
               "commands": [{"words": "front pink sun",
                             "command": {"id": "front", "grammar": "computer",
                                         "parts": [{"word": "front"},
                                                   {"capture": "color", "ref": "color", "words": "pink"},
                                                   {"capture": "letter", "ref": "letter", "words": "sun"}],
                                         "values": {"color": "pink", "letter": "s"}}}]}}
```

The client answers once the command has run:

```
-> {"id": 1, "result": {"handled": true}}
```

or once it was refused, and the engine logs why:

```
-> {"id": 1, "error": {"code": 1, "message": "no window named sun"}}
```

### Sending a grammar again

The same name and hash compile nothing, and the grammar need not be
sent:

```
-> {"id": 4, "method": "setGrammar", "params": {"name": "computer", "hash": "9f2c"}}
<- {"id": 4, "result": {"compiled": false}}
```

One list changes alone. "browser" is no longer heard after this:

```
-> {"id": 5, "method": "setLists",
    "params": {"grammar": "computer", "lists": {"app": ["terminal", "mail"]}}}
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
-> {"id": 10, "method": "parse", "params": {"text": "wake up", "asleep": true}}
<- {"id": 10, "result": {"commands": null, "wake": true}}
```

### State

Every change reaches every client as `state`, before the reply:

```
-> {"id": 11, "method": "setBase", "params": {"change": {"wake": "hey computer"}}}
<- {"method": "state", "params": {"listening": "awake", "muted": false, "pushToTalk": false,
                                  "held": false, "microphone": "", "changed": "base"}}
<- {"id": 11, "result": null}
-> {"id": 12, "method": "sleep"}
<- {"method": "state", "params": {"listening": "asleep", "muted": false, "pushToTalk": false,
                                  "held": false, "microphone": "", "changed": "asleep"}}
<- {"id": 12, "result": null}
-> {"id": 13, "method": "mute"}
<- {"method": "state", "params": {"listening": "asleep", "muted": true, "pushToTalk": false,
                                  "held": false, "microphone": "", "changed": "muted"}}
<- {"id": 13, "result": null}
```

### A rejection explained

With a grammar `phone` whose templates are `call <contact> now` and
`mail <contact>`, and `contact` holding "bob" and "alice smith", "call
alice jones now" is no command. With `debug`, the engine names the
template it came closest to, the two words it matched and the first
that did not fit:

```
<- {"method": "rejected",
    "params": {"text": "call alice jones now", "startMs": 1200, "endMs": 2350,
               "closest": {"id": "call", "grammar": "phone", "matched": 2, "unfitted": "jones"}}}
```

### Errors

```
-> {"id": 15, "method": "listMicrophones"}
<- {"id": 15, "error": {"code": -32000, "message": "no microphone: the engine reads a file"}}
-> {"id": 16, "method": "bogus"}
<- {"id": 16, "error": {"code": -32601, "message": "no method bogus"}}
-> {"id": 17, "method": "shutdown"}
<- {"id": 17, "result": null}
```

## Errors

| Code | Meaning |
|---|---|
| -32700 | the message is not JSON |
| -32600 | not a JSON-RPC request |
| -32601 | no such method |
| -32602 | bad params |
| -32603 | the engine failed |
| -32003 | a change taken back with an earlier one that could not be compiled; send it again |
| -32002 | `initialize` first |
| -32001 | a version the engine does not speak |
| -32000 | refused, with the reason |

# Incant

A speech engine for voice commands, in Go. A client, such as
[incant.el](https://github.com/Chris-Peralta/incant.el) in Emacs, sends
the grammar of its commands; Incant listens to the microphone,
recognizes whole commands with
[Sherpa-ONNX](https://github.com/k2-fsa/sherpa-onnx), restricted to that
grammar, and sends each phrase parsed into commands: the template each
matched, its words and values, and what the grammar's meanings make of
them.

Status: prototype. Runs on Linux and macOS (macOS not yet tried on a real Mac).
The daemon and relay packages build and are tested on Windows; the
engine does not run there yet.

## Installing by hand

In Emacs, incant.el's `M-x incant-install-helper` does all of this. By
hand, on Linux x86_64 (glibc 2.35 or newer) or macOS: you need `curl`,
`tar` and `ssh-keygen`, which both have, and about 1.5 GB of disk for
the models. `incant model` is in releases after 0.0.4.

1. Download the release for your platform: `linux-x86_64`,
   `darwin-arm64` (Apple Silicon) or `darwin-x86_64` (Intel).

   ```sh
   platform=linux-x86_64
   mkdir incant-download && cd incant-download
   for f in SHA256SUMS SHA256SUMS.sig incant-$platform.tar.gz; do
     curl -fLO https://github.com/Chris-Peralta/incant/releases/latest/download/$f
   done
   ```

2. Check it. The signature proves `SHA256SUMS` is Incant's, signed with
   its release key; the sum proves the archive is the one it names.
   `sha256sum` warns of one line it cannot read: the first, which names
   the release.

   ```sh
   echo 'incant-release ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBJkODplLZP/QG/Ot2boIz4v31dPtLmpFQsJhNXD519d' > allowed_signers
   ssh-keygen -Y verify -f allowed_signers -I incant-release -n incant-release -s SHA256SUMS.sig < SHA256SUMS
   sha256sum -c --ignore-missing SHA256SUMS     # macOS: shasum -a 256 -c --ignore-missing SHA256SUMS
   ```

   Both must succeed: `Good "incant-release" signature` and `OK`.

3. Install it. The archive unpacks into `incant/`; keep its files
   together, since `incant` loads its libraries from beside itself.
   Then put `incant` on your `PATH`, since you run it from the shell to
   choose models and approve clients.

   ```sh
   # Linux
   mkdir -p ~/.local/opt ~/.local/bin
   tar xzf incant-linux-x86_64.tar.gz -C ~/.local/opt
   ln -sf ~/.local/opt/incant/incant ~/.local/bin/incant   # ~/.local/bin must be on PATH

   # macOS: the daemon must be Incant.app, so run the incant inside it
   mkdir -p ~/Applications
   tar xzf incant-$platform.tar.gz -C ~/Applications
   echo 'export PATH="$HOME/Applications/incant/Incant.app/Contents/MacOS:$PATH"' >> ~/.zshrc
   ```

   Open a new shell; `incant version` prints the version.

4. Add the default models (Models, below, has the rest). The command
   model is needed, 430 MB, and brings the Silero VAD; the dictation
   model is optional, 480 MB to download and 1 GB of memory while
   listening. Each prints its URLs and asks before downloading.

   ```sh
   incant model add sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms
   incant model add sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8   # optional
   ```

5. Set them. `add` sets the first model of each role already; setting
   them again does no harm and checks that each loads.

   ```sh
   incant model set sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms
   incant model set -dictation sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8
   incant model list   # the chosen ones are marked *
   ```

6. Test it: listen with a one-phrase grammar, without the daemon or any
   client to approve.

   ```sh
   echo '{"name": "hello", "grammar": {"schema": 1, "templates": [{"id": "hello", "text": "hello computer"}]}}' > hello.json
   incant stdio -vocabulary hello.json
   ```

   Say "hello computer": a line holding `"method":"phrase"` and
   `"text":"hello computer"` appears. Ctrl-C stops it. On macOS the
   terminal asks for the microphone first, as it runs `incant` here.

7. Approve your client, once. Incant hears for a client only once you
   approve its executable: with the client connected, `incant allow`
   approves the one waiting, or `incant allow PATH` names it
   (`incant clients` lists both). incant.el's setup does this for Emacs.

To remove Incant, delete `~/.local/opt/incant` and the link (or
`~/Applications/incant`), and its models, config and log:
`~/.local/share/incant`, `~/.config/incant` and `~/.cache/incant` (on
macOS `~/Library/Application Support/incant` and
`~/Library/Caches/incant`).

## How it works

Incant runs as a daemon (on macOS, Incant.app), started the first time a
client connects and kept running across the client's restarts, so its
models and grammars stay loaded. It holds the microphone only while a
client is connected. A client runs `incant connect`, a relay to the
daemon, and speaks JSON-RPC framed as LSP's over it, or runs `incant
stdio`, an engine of its own. The protocol, the grammar schema and the
template language are in `schema/`, with reference clients.

## From the shell

These change what Incant trusts or hears, so no voice command or client
can run them:

- `incant allow` approves the client waiting, or `incant allow PATH` an
  executable. Incant hears for a client, and lets it record, mute or
  sleep, only once you approve it. It knows a client by the executable
  the OS names for it, not the name it gives.
- `incant revoke PATH` takes an approval back, and `incant clients` lists
  approved and waiting clients.
- `incant status` shows the daemon's state, version, clients and
  grammars.
- `incant base` shows the words every client shares: the wake phrase,
  "sleep now", letters, numbers. `incant base wake hey computer` changes
  the wake phrase, `incant base rename air arch` a word, `incant base
  reset` goes back. A client may change the same words for itself.
- `incant model` finds, downloads and chooses models (below).
- `incant lint GRAMMAR` warns of a grammar's words and templates
  before you measure it: words that sound alike, short words, phrases
  two templates take, templates that can never be heard. With
  `-templates IDS` it checks only those templates against the rest, and
  `-base CHANGE` adds a client's renamed base words to yours.

Its config is `~/.config/incant/config.json`, its log
`~/.cache/incant/daemon.log` (on macOS `~/Library/Application
Support/incant/config.json` and `~/Library/Caches/incant/daemon.log`). The log holds no words heard unless
`"debug": true` is set in the config. While a client says it reads a
password, Incant keeps what it hears out of its log, `incant status`,
other clients and recordings.

## Models

Incant ships no model. You choose one from
[Sherpa-ONNX's `asr-models` release](https://github.com/k2-fsa/sherpa-onnx/releases/tag/asr-models)
and download it:

```
incant model add sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms   # the command model, 430 MB
incant model add sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8               # optional: dictation, 480 MB, 1 GB of memory
```

`add` prints each URL it will fetch and asks first (`-yes` does not
ask), fetches the Silero VAD with the first model, and checks each
download's SHA-256. The default models and the VAD are checked against
sums built into Incant, so a changed release or mirror cannot swap
them. Any other model is checked against the release's `checksum.txt`,
which catches a damaged download but not a changed release: check
those yourself. A mirror's URL must be `https`. The first model of each
role is chosen for it. Then:

- `incant model search [query]` lists the release's models, with the
  mode each name suggests; `-all` adds those whose name suggests none.
- `incant model list` shows the models installed and the chosen ones.
- `incant model set NAME` chooses the command model, `incant model set
  -dictation NAME` the dictation model. `-mode` chooses the mode when a
  model may run more than one. `set` loads the model first, refusing one
  that cannot run.
- `incant model remove NAME` deletes a model `add` downloaded.

Models are in `~/.local/share/incant/models` (on macOS
`~/Library/Application Support/incant/models`); a model unpacked there
by hand is listed and set like any other.

`incant model set` swaps a running daemon's model with its clients
connected, nothing to stop: the model before keeps hearing until the
new one is loaded, and if it fails to load the daemon keeps the one
before and logs why. The exception: a daemon started with `-mode`,
`-model` or `-dictation-model` keeps its model, and changing those
flags takes effect only once every client has disconnected and one
connects again.

### Trying an offline model

Incant hears with a streaming CTC model, but can also hear with a
non-streaming one, which decodes each utterance once you stop speaking:
a transducer such as Parakeet, or Moonshine. This is for experimenting;
it is not measured against the default.

```
incant model add sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8
incant model set -mode offline sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8
```

A transducer is given the grammar's words as hotwords only when its
sentencepiece model is known (`bpe.model` beside it, or `-bpe-model`);
otherwise it hears freely, and the log says so. Either way, what it
hears must match a command, as with the default model.

## Linux

Incant records from the default input of PipeWire, PulseAudio or ALSA.
It needs no permission. It runs as a systemd user unit, `incant-daemon`,
where there is a user manager, so it stops when you log out. The Linux build needs glibc 2.35 or newer (Ubuntu
22.04, Debian 12, Fedora 36). Other platforms build from source (below).

## macOS

On macOS Incant's daemon is `Incant.app`, which the archive holds; a client
runs `Incant.app/Contents/MacOS/incant connect`, which starts the app
through Launch Services. macOS asks once whether Incant may use the
microphone, naming Incant, whichever client you run. The app quits when
you log out. An `incant` outside the app refuses to start a daemon,
since it would hold no microphone permission. The app is signed ad hoc,
so macOS asks again after each new build of it.

A client that runs `incant stdio` instead gives the microphone to the app
that started it, not to `incant`. That app needs
`NSMicrophoneUsageDescription` in its Info.plist, or macOS kills
`incant` without asking.

If you answered the prompt wrongly, `tccutil reset Microphone
io.github.chris-peralta.incant` (or the bundle id of the client's app, with `stdio`)
asks again. Incant, hearing only digital silence, reports `mic_silent`.

## Building and testing

```sh
tools/fetch-testdata/fetch.sh  # models and datasets, several GB
tools/build-dist.sh            # dist/incant plus its shared libraries, and Incant.app on macOS
tools/check.sh                 # go vet and go test
```

Tests run `incant stdio`, never the daemon, so they share nothing with
the Incant you talk to. `testdata/fixture/` is the grammar the tests
use, and `testdata/minimal/` Incant's own measurement directory, which
CI renders and scores (`tools/measure.sh`). The measurement tools take a
command set's measurement directory (`tools/measurement.md`):
`tools/regression.sh DIR`, `tools/e2e/run.sh DIR`, and `cmd/bakeoff` and
`cmd/testaudio` with `-commands DIR`.

## Releases

Releases are made only by running the release workflow on main,
choosing patch, minor or major: it raises the version in
`cmd/incant/main.go`, builds every platform, and once all pass commits
the version, tags `v<version>` and publishes. Each archive is
`incant-OS-ARCH.tar.gz`, unpacking into `incant/`;
`tools/package-release.sh` builds the same archive locally, and
`tools/smoke-dist.sh` checks that `dist/` or an unpacked archive decodes
a clip on its own. `SHA256SUMS` names the release on its first line and
is signed with Incant's release key (`ssh-keygen -Y sign -n
incant-release`), the secret `INCANT_RELEASE_KEY` of the `release`
environment. Its public key is `tools/release/allowed_signers`, which
the workflow checks the signature against before tagging. To check a
release by hand, with that file:

```
ssh-keygen -Y verify -f tools/release/allowed_signers -I incant-release \
  -n incant-release -s SHA256SUMS.sig < SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
```

## Dependencies

- [Sherpa-ONNX Go bindings](https://github.com/k2-fsa/sherpa-onnx-go) (Apache-2.0):
  the recognizer, keyword spotter, VAD and the TTS used to make test audio.
- [malgo](https://github.com/gen2brain/malgo): microphone capture through
  [miniaudio](https://miniaud.io/), with nothing to install at build time.
- [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys): the daemon's platform calls.
- [Parakeet TDT 0.6B v2](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v2)
  (NVIDIA, CC BY 4.0; int8 export by sherpa-onnx),
  optional: transcribes dictation. About 480 MB to download and 1 GB of
  memory. `incant connect -dictation-model none` turns it off.
- Offline models, optional, for the offline mode (above), and fetched
  for its tests: [Parakeet TDT CTC 110M](https://huggingface.co/nvidia/parakeet-tdt_ctc-110m)
  (NVIDIA, CC BY 4.0; transducer int8 export by sherpa-onnx) and
  [Moonshine](https://github.com/moonshine-ai/moonshine) tiny (MIT;
  quantized export by sherpa-onnx).
- [Silero VAD](https://github.com/snakers4/silero-vad) model: endpointing for the open-vocabulary, CTC and offline modes,
  whose own trailing-blank endpoints cut commands short.
- [ffmpeg](https://ffmpeg.org/) (test tools only): decodes LibriSpeech FLAC.

Test data, downloaded by `tools/fetch-testdata/fetch.sh` and never
committed in full: [LibriSpeech](https://www.openslr.org/12) (speech and
spliced commands), [RIRs and noises](https://www.openslr.org/28)
(reverb), [ESC-50](https://github.com/karolpiczak/ESC-50) (noise, CC
BY-NC, test use only),
[Speech Commands](https://www.tensorflow.org/datasets/catalog/speech_commands)
(negatives), and the
[Sherpa-ONNX TTS models](https://k2-fsa.github.io/sherpa/onnx/tts/) that
synthesize command audio.

## License

AGPL-3.0-or-later (`LICENSE`), except what a client author copies,
which is Apache-2.0 (`LICENSE-APACHE`), as each file's
`SPDX-License-Identifier` says: the protocol and grammar docs, the
JSON Schema, the template language and the conformance files in
`schema/`, and the reference clients in `schema/clients/`. Release
archives also carry the licenses of the bundled libraries and models
(`THIRD_PARTY_NOTICES.md`).

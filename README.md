# Incant

A extensible speech recognition engine for voice commands. It:

- Receives a command grammar from client applications
- Listens to the mic for client application commands
- Sends the parsed commands to the client applications
- The client applications invoke the command
- Provides a CLI for managing itself

In other words, it's a speech recognition engine built for other programs to use. Something like [Cursorless](https://www.cursorless.org/) could package Incant into its VS Code extension, start it with stdio, and have the full VS Code voice control with no other dependencies. 

If Incant is running as a daemon, then an OS application could use it for OS-level voice control while a browser is simultaneously using it for browsing by voice.

It uses [Sherpa-ONNX](https://github.com/k2-fsa/sherpa-onnx) models for
speech to text.

Example clients:
- [incant.el](https://github.com/Chris-Peralta/incant.el) in Emacs

## Installation

### Linux:

```bash
platform=linux-x86_64
mkdir incant-download && cd incant-download
for f in SHA256SUMS SHA256SUMS.sig incant-$platform.tar.gz; do
  curl -fLO https://github.com/Chris-Peralta/incant/releases/latest/download/$f
done

# Check that SHA256SUMS is signed with Incant's release key (prints Good "incant-release" signature)
echo 'incant-release ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBJkODplLZP/QG/Ot2boIz4v31dPtLmpFQsJhNXD519d' > allowed_signers
ssh-keygen -Y verify -f allowed_signers -I incant-release -n incant-release -s SHA256SUMS.sig < SHA256SUMS

# Linux: unpack into incant/, keeping its files together, and put incant on your PATH
mkdir -p ~/.local/opt ~/.local/bin
tar xzf incant-$platform.tar.gz -C ~/.local/opt
ln -sf ~/.local/opt/incant/incant ~/.local/bin/incant   # ~/.local/bin must be on PATH

# Open a new shell

incant version

# The command model and silero VAD)
incant model add sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000

# Optional kws model, use for faster wake-up and less while asleep cpu:
incant model add sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01

# Optional, dictation model:
incant model add sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8

# add already chose them; setting them again checks that each loads
incant model set sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000
incant model set -dictation sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8

# Testing
echo '{"name": "hello", "grammar": {"schema": 2, "templates": [{"id": "hello", "text": "hello computer"}]}}' > hello.json
incant stdio -vocabulary hello.json
```

Say "hello computer" and you should see text appear.

Finally do the 1 time per client approval: 

Incant only listens for clients approved with `incant allow` or 
`incant allow PATH`.

To remove Incant, delete everything you did above.

### macOS

```bash
# After cloning
platform=darwin-arm64
# platform=darwin-x86_64

mkdir incant-download && cd incant-download
for f in SHA256SUMS SHA256SUMS.sig incant-$platform.tar.gz; do
  curl -fLO https://github.com/Chris-Peralta/incant/releases/latest/download/$f
done

sha256sum -c --ignore-missing SHA256SUMS     # macOS: shasum -a 256 -c --ignore-missing SHA256SUMS

mkdir -p ~/Applications
tar xzf incant-$platform.tar.gz -C ~/Applications
echo 'export PATH="$HOME/Applications/incant/Incant.app/Contents/MacOS:$PATH"' >> ~/.zshrc

# Open a new shell before going on

incant version

incant model add sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000
# Optional kws model, use for faster wake-up and less while asleep cpu:
incant model add sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01
# Optional dictation model:
incant model add sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8

incant model set sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000
incant model set -dictation sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8
incant model list   # the chosen ones are marked *

echo '{"name": "hello", "grammar": {"schema": 2, "templates": [{"id": "hello", "text": "hello computer"}]}}' > hello.json
incant stdio -vocabulary hello.json
```

Say "hello computer" and you should see text appear.

Finally do the 1 time per client approval: 

Incant only listens for clients approved with `incant allow` or 
`incant allow PATH`.

To remove Incant, delete everything you did above.

## How it works (at a high level)

Incant runs as a daemon (on macOS, Incant.app), and is started the 
by client applications or from the CLI (as shown above). It only uses
the microphone only while a client is connected. 

A client runs `incant connect` (or `incant stdio`). The daemon uses 
JSON-RPC to communicate with clients. 

The protocol, the grammar schema, and the template language are in
`schema/`, with reference clients.

## The CLI

The CLI manages incant and it's models. Run `incant` for details.

- Its config is `~/.config/incant/config.json`
- Its log is in `~/.cache/incant/daemon.log` (on macOS `~/Library/Application Support/incant/config.json` and `~/Library/Caches/incant/daemon.log`). 
- The log holds no words heard unless `"debug": true` is set in the config.

If you say a password (and the client tells incant that it is a password), incant will not log it even with debug mode on.

## Models

Incant does not come with preinstalled models. 

You choose one from `incant model -h`

Recommended models:

```
incant model add sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000
incant model add sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8
incant model add sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01

incant model set sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000
incant model set -dictation sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8
incant model set -wake sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01
```

The dictation model and the wake model are optional. To turn one off:

```
incant model set -dictation none
incant model set -wake none
```

Models come from Sherpa-ONNX's releases and are checked against the `checksum.txt`
there to validate download integrity.

Not all models will be tested or are guaranteed to work with all clients.

These command models have been tested:

- `sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000`, and its `-int8` build
- `sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms`
- `sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8`
- `sherpa-onnx-moonshine-tiny-en-quantized-2026-02-27`

Other NeMo CTC models may work. CTC models of other kinds will not run.

## Linux

Incant records from the default input of PipeWire, PulseAudio or ALSA.
It shouldn't need permissions. It runs as a systemd user unit, `incant-daemon`,
where there is a user manager, so it stops when you log out. The Linux
build needs glibc 2.35.

## macOS

On macOS Incant's daemon is `Incant.app`.

You can add it to your path or run commands like this:
`Incant.app/Contents/MacOS/incant connect`

macOS asks once whether Incant may use the microphone. The app is signed
ad hoc, so you need to grant permission after each upgrade.

A client that runs `incant stdio` gives the microphone permission to the 
client and not to `incant`.

That app needs `NSMicrophoneUsageDescription` in its Info.plist, or macOS kills
`incant`.

If you denied:
`tccutil reset Microphone io.github.chris-peralta.incant` 

## Building from source

You'll need Go 1.27 or newer, a C compiler and git.

```bash
git clone https://github.com/Chris-Peralta/incant
cd incant

# Builds incant into dist/, with the Sherpa-ONNX libraries it loads from its own folder
tools/build-dist.sh

# Linux
mkdir -p ~/.local/opt/incant ~/.local/bin
cp dist/incant dist/lib* ~/.local/opt/incant/
ln -sf ~/.local/opt/incant/incant ~/.local/bin/incant

# macOS
mkdir -p ~/Applications/incant
cp -R dist/Incant.app ~/Applications/incant/
echo 'export PATH="$HOME/Applications/incant/Incant.app/Contents/MacOS:$PATH"' >> ~/.zshrc

# Open a new shell and test with:
incant version
```

Then add the models as shown above.

### Guix and NixOS

Build inside a shell that has the system's own compiler, so the binary
uses the system's loader. 

Sherpa-ONNX's libraries also need `libstdc++.so.6` and `libgcc_s.so.1`,
which these systems don't put where the loader looks, so copy them next
to `incant`. 

On Guix:

```bash
guix shell go gcc-toolchain git -- tools/build-dist.sh
# Install as above, then check for missing libraries
ldd ~/.local/opt/incant/incant | grep 'not found'
# If libstdc++ or libgcc_s is listed, copy both from Guix's compiler
guix shell gcc-toolchain -- sh -c 'cp "$(gcc -print-file-name=libstdc++.so.6)" "$(gcc -print-file-name=libgcc_s.so.1)" ~/.local/opt/incant/'
incant version
```

## Building and testing

```sh
tools/fetch-testdata/fetch.sh  # models and datasets, several GB
tools/build-dist.sh            # dist/incant plus its shared libraries, and Incant.app on macOS
tools/check.sh                 # go vet and go test
```

## Releases

The `SHA256SUMS` artifact has the release name on its first line and
is signed with Incant's release key 
(`ssh-keygen -Y sign -n incant-release`) and the secret 
`INCANT_RELEASE_KEY`. Its public key is `tools/release/allowed_signers`, 
which the workflow checks the signature against before tagging. 

To check a release by hand, with that file:

```
ssh-keygen -Y verify -f tools/release/allowed_signers -I incant-release \
  -n incant-release -s SHA256SUMS.sig < SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
```

## Dependencies

- [Sherpa-ONNX Go bindings](https://github.com/k2-fsa/sherpa-onnx-go) (Apache-2.0):
  the recognizer, keyword spotter, VAD and the TTS used to make test audio.
- [onnxruntime_go](https://github.com/yalue/onnxruntime_go) (MIT): runs CTC models on
  the ONNX Runtime library that Sherpa-ONNX ships.
- [malgo](https://github.com/gen2brain/malgo): microphone capture through
  [miniaudio](https://miniaud.io/), with nothing to install at build time.
- [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys): the daemon's platform calls.
- [Parakeet TDT CTC 110M](https://huggingface.co/nvidia/parakeet-tdt_ctc-110m)
  (NVIDIA, CC BY 4.0; CTC exports by sherpa-onnx): the recommended
  command model. About 430 MB to download.
- [Parakeet TDT 0.6B v2](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v2)
  (NVIDIA, CC BY 4.0; int8 export by sherpa-onnx),
  optional: transcribes dictation. About 480 MB to download and 1 GB of
  memory. `incant connect -dictation-model none` turns it off.
- [KWS Zipformer, GigaSpeech](https://www.modelscope.cn/pkufool/sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01)
  (Apache-2.0; exported by its makers), optional: hears the wake phrase
  while asleep. 18 MB to download.
- Offline models, optional, for the offline mode (above), and fetched
  for its tests: Parakeet TDT CTC 110M's transducer (int8 export by sherpa-onnx) and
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

AGPL-3.0-or-later (`LICENSE`) for the engine.

Things schema authors use (such as the protocol) are Apache-2.0 
(`LICENSE-APACHE`). This is also indicated in each file headers
using `SPDX-License-Identifier`.

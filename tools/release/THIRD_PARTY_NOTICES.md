# Third-party notices

Incant (`incant`) is AGPL-3.0-or-later; see `LICENSE`.

This archive contains the projects below, or `incant` is built from
them. The table also lists the models that Incant's README recommends,
which `incant model add` downloads. Their full license texts are in `licenses/`.

| Component | Version | License | Text |
|---|---|---|---|
| [Sherpa-ONNX](https://github.com/k2-fsa/sherpa-onnx): `libsherpa-onnx-c-api` and the Go bindings | v2.0.4 | Apache-2.0 | `sherpa-onnx-LICENSE.txt` |
| [ONNX Runtime](https://github.com/microsoft/onnxruntime): `libonnxruntime` | 1.28.2 | MIT | `onnxruntime-LICENSE.txt` |
| [onnxruntime_go](https://github.com/yalue/onnxruntime_go): the Go bindings of ONNX Runtime, in `incant` | v1.32.1 | MIT | `onnxruntime_go-LICENSE.txt` |
| [malgo](https://github.com/gen2brain/malgo): microphone capture in `incant` | v0.11.27 | Unlicense | `malgo-LICENSE.txt` |
| [golang.org/x/sys](https://github.com/golang/sys): naming a client's process on macOS, in `incant` | v0.51.0 | BSD-3-Clause | `golang-x-sys-LICENSE.txt` |
| [Silero VAD](https://github.com/snakers4/silero-vad): `silero_vad.onnx`, downloaded by `incant model add` with the first command model | as published by Sherpa-ONNX | MIT | `silero-vad-LICENSE.txt` |
| [Parakeet TDT-CTC 110M](https://huggingface.co/nvidia/parakeet-tdt_ctc-110m): `sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000`, a command model, downloaded by `incant model add` | | CC BY 4.0 | `cc-by-4.0-legalcode.txt` |
| [Parakeet TDT 0.6B v2](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v2): `sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8`, a dictation model, downloaded by `incant model add` | v2 | CC BY 4.0 | `cc-by-4.0-legalcode.txt` |

Both NVIDIA models were made by NVIDIA and changed by Sherpa-ONNX,
which exported them to ONNX and quantized the 0.6B model to int8. `incant model
add` downloads Sherpa-ONNX's releases of them, with every file of the
archive, and does not change those exports.

`incant model add` also downloads any other model from Sherpa-ONNX's
`asr-models` and `kws-models` releases that the user names, the recommended
wake model (`sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01`, Apache-2.0)
among them. Each such model is under its own license. `incant model set NAME` swaps a running daemon's model
while its clients stay connected. A daemon started with `-mode`,
`-model`, `-dictation-model` or `-wake-model` keeps its models until every client has
disconnected and a new one connects.

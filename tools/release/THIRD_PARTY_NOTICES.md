# Third-party notices

Incant (`incant`) is AGPL-3.0-or-later; see `LICENSE`.

This archive contains, or `incant` is built from, the projects below,
and the default models `incant model add` downloads. Their full license texts are in
`licenses/`.

| Component | Version | License | Text |
|---|---|---|---|
| [Sherpa-ONNX](https://github.com/k2-fsa/sherpa-onnx): `libsherpa-onnx-c-api` and the Go bindings | v1.13.8 | Apache-2.0 | `sherpa-onnx-LICENSE.txt` |
| [ONNX Runtime](https://github.com/microsoft/onnxruntime): `libonnxruntime` | 1.28.2 | MIT | `onnxruntime-LICENSE.txt` |
| [malgo](https://github.com/gen2brain/malgo): microphone capture in `incant` | v0.11.27 | Unlicense | `malgo-LICENSE.txt` |
| [golang.org/x/sys](https://github.com/golang/sys): naming a client's process on macOS, in `incant` | v0.51.0 | BSD-3-Clause | `golang-x-sys-LICENSE.txt` |
| [Silero VAD](https://github.com/snakers4/silero-vad): `silero_vad.onnx`, downloaded by `incant model add` with the first command model | as published by Sherpa-ONNX | MIT | `silero-vad-LICENSE.txt` |
| NVIDIA NeMo streaming FastConformer CTC, 480 ms: `sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms`, the default command model, downloaded by `incant model add` | | CC BY 4.0 | `cc-by-4.0-legalcode.txt` |
| [Parakeet TDT 0.6B v2](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v2): `sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8`, the default dictation model, downloaded by `incant model add` | v2 | CC BY 4.0 | `cc-by-4.0-legalcode.txt` |

Both NVIDIA models are by NVIDIA and were changed by Sherpa-ONNX: exported
to ONNX and quantized to int8. `incant model add` downloads Sherpa-ONNX's
releases of them and keeps those exports unchanged, with every file of
the archive.

`incant model add` downloads any other model of Sherpa-ONNX's
`asr-models` release the user names, under that model's own license.
`incant model set NAME` swaps a running daemon's model with its clients
connected; a daemon started with `-mode`, `-model` or `-dictation-model`
keeps its model until every client has disconnected and one connects
again.

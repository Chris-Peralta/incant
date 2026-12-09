# Third-party notices

voxmacs, including `incant`, is AGPL-3.0-or-later; see `LICENSE`.

This archive contains, `incant` is built from, or `incant setup`
downloads the projects below. Their full license texts are in
`licenses/`.

| Component | Version | License | Text |
|---|---|---|---|
| [Sherpa-ONNX](https://github.com/k2-fsa/sherpa-onnx): `libsherpa-onnx-c-api` and the Go bindings | v1.13.8 | Apache-2.0 | `sherpa-onnx-LICENSE.txt` |
| [ONNX Runtime](https://github.com/microsoft/onnxruntime): `libonnxruntime` | 1.28.2 | MIT | `onnxruntime-LICENSE.txt` |
| [malgo](https://github.com/gen2brain/malgo): microphone capture in `incant` | v0.11.27 | Unlicense | `malgo-LICENSE.txt` |
| [golang.org/x/sys](https://github.com/golang/sys): naming a client's process on macOS, in `incant` | v0.51.0 | BSD-3-Clause | `golang-x-sys-LICENSE.txt` |
| [Silero VAD](https://github.com/snakers4/silero-vad): `silero_vad.onnx`, downloaded by `incant setup` | as published by Sherpa-ONNX | MIT | `silero-vad-LICENSE.txt` |
| NVIDIA NeMo streaming FastConformer CTC, 480 ms: `sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms`, downloaded by `incant setup` | | CC BY 4.0 | `cc-by-4.0-legalcode.txt` |
| [Parakeet TDT 0.6B v2](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v2): `sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8`, downloaded by `incant setup -dictation` | v2 | CC BY 4.0 | `cc-by-4.0-legalcode.txt` |

Both NVIDIA models are by NVIDIA and were changed by Sherpa-ONNX: exported
to ONNX and quantized to int8. `incant setup` downloads Sherpa-ONNX's
releases of them and keeps those exports unchanged, without their test
clips.

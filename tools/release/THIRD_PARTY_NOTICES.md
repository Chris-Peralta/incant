# Third-party notices

voxmacs, including `voiced`, is AGPL-3.0-or-later; see `LICENSE`.

This archive contains, or the helper is built from, the projects below.
Their full license texts are in `licenses/`.

| Component | Version | License | Text |
|---|---|---|---|
| [Sherpa-ONNX](https://github.com/k2-fsa/sherpa-onnx): `libsherpa-onnx-c-api` and the Go bindings | v1.13.8 | Apache-2.0 | `sherpa-onnx-LICENSE.txt` |
| [ONNX Runtime](https://github.com/microsoft/onnxruntime): `libonnxruntime` | 1.28.2 | MIT | `onnxruntime-LICENSE.txt` |
| [malgo](https://github.com/gen2brain/malgo): microphone capture in `voiced` | v0.11.27 | Unlicense | `malgo-LICENSE.txt` |
| [Silero VAD](https://github.com/snakers4/silero-vad): `models/silero_vad.onnx` | as published by Sherpa-ONNX | MIT | `silero-vad-LICENSE.txt` |
| NVIDIA NeMo streaming FastConformer CTC, 480 ms: `models/sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms-int8` | | CC BY 4.0 | `cc-by-4.0-legalcode.txt` |
| [Parakeet TDT 0.6B v2](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v2): `models/sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8` (dictation archive) | v2 | CC BY 4.0 | `cc-by-4.0-legalcode.txt` |

Both NVIDIA models are by NVIDIA and were changed by Sherpa-ONNX: exported
to ONNX and quantized to int8. voxmacs ships those exports unchanged,
without their test clips.

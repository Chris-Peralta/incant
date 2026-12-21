<!-- SPDX-License-Identifier: Apache-2.0 -->

# Model benchmarks

The models Incant has been tested with.

I have no idea if these numbers are good or bad because I'm not aware of a baseline, but they are useful for development.

## How the models are measured

Each test plays synthesized speech of a commands

- Clear speech with minimal background noise
- Speech with loud background noise
- Latency: the median time from the end of speech to the command.
  Most silence is due to allowing the user to finish speaking.
- False wakes: commands heard as the wake-up command while asleep

## Command models

sherpa-onnx v2.0.4, December 2026. About 850 commands, each played
quiet and noisy.

| Model | Kind | Clear speech | Not clear speech | Latency | CPU |
|---|---|---|---|---|---|
| NeMo fast conformer CTC 480 ms, float (default) | streaming | 97.4% | 90.1% | 1.07 s | 13% |
| Parakeet TDT-CTC 110M, int8 | offline | 99.3% | 92.1% | 1.15 s | 4% |
| Citrinet-512, int8 | offline | 97.5% | 75.2% | 1.13 s | 3% |
| icefall Zipformer CTC small, int8 | streaming | 94.2% | 75.9% | 1.07 s | 6% |
| Nemotron 3.5 ASR streaming 0.6B 560 ms, int8 | streaming, hotwords | 68.8% | 52.2% | 1.07 s | 35% |

- Offline just means that it waits until the speaker is done speaking to decide what it heard.
- A streaming model hears speech in realtime and can act on the wake
  phrase before the speaker stops.

## Dictation models

| Model | Word error rate | Phrases exactly right |
|---|---|---|
| Parakeet TDT 0.6B v2, int8 (default) | 6.2% | 81% |
| Moonshine base, int8 | 12.6% | 64% |
| Without a dictation model | 15.6% | 57% |

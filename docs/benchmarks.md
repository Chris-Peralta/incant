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
- Wait: the seconds of silence that end an utterance (`-trailing-silence`). It contributes to latency.
- False wakes: commands heard as the wake-up command while asleep
- False commands: commands heard per hour in recordings of speech and
  noise while awake. Most of them come from recordings of single words.

## Command models

December 2026. 850 commands were each played clearly and unclearly. In 10
hours of speech and noises, no CTC model below woke by mistake. Nemotron
was measured earlier in the month, with sherpa-onnx v2.0.4.

| Model | Kind | Wait | Clear speech | Not clear speech | Latency | CPU | False commands |
|---|---|---|---|---|---|---|---|
| NeMo fast conformer CTC 480 ms, float | streaming | 0.9 s | 97.4% | 90.1% | 1.07 s | 12% | 50 / h |
| Parakeet TDT-CTC 110M, float (default) | offline | 0.3 s | 98.5% | 90.0% | 0.54 s | 3% | 42 / h |
| Parakeet TDT-CTC 110M, float | offline | 0.9 s | 98.9% | 91.0% | 1.14 s | 3% | 36 / h |
| Parakeet TDT-CTC 110M, int8 | offline | 0.9 s | 98.7% | 90.3% | 1.12 s | 2% | 35 / h |
| Citrinet-512, float | offline | 0.9 s | 97.7% | 75.6% | 1.12 s | 2% | 58 / h |
| Nemotron 3.5 ASR streaming 0.6B 560 ms, int8 | streaming, hotwords | 0.9 s | 68.8% | 52.2% | 1.07 s | 35% | not measured |

- Offline just means that it waits until the speaker is done speaking to decide what it heard.
- A streaming model hears speech in realtime and can act on the wake
  phrase before the speaker stops. It needs a longer wait than an offline
  one: with 0.3 s the 480 ms model gets about half of the commands right.

## Dictation models

| Model | Word error rate | Phrases exactly right |
|---|---|---|
| Parakeet TDT 0.6B v2, int8 (default) | 6.2% | 81% |
| Moonshine base, int8 | 12.6% | 64% |
| Without a dictation model | 15.6% | 57% |

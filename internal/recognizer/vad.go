package recognizer

import (
	"fmt"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// vad tracks where speech last occurred, using Silero VAD. Endpointing on
// it instead of on the recognizer's trailing blanks matters for the ctc
// mode, whose best path on a restricted graph can stall mid-command and
// look like silence.
type vad struct {
	v          *sherpa.VoiceActivityDetector
	window     int
	pending    []float32
	fed        int64 // samples given to the detector since reset
	lastSpeech int64 // sample index just after the last speech window, or -1
	onset      int64 // sample index just after the first speech window since mark, or -1
}

func newVAD(model string) (*vad, error) {
	cfg := sherpa.VadModelConfig{
		SileroVad: sherpa.SileroVadModelConfig{
			Model: model, Threshold: 0.5, MinSilenceDuration: 0.1, MinSpeechDuration: 0.1,
			WindowSize: 512, MaxSpeechDuration: 30,
		},
		SampleRate: Rate,
		NumThreads: 1,
		Provider:   "cpu",
	}
	v := sherpa.NewVoiceActivityDetector(&cfg, 30)
	if v == nil {
		return nil, fmt.Errorf("cannot load VAD model %s", model)
	}
	return &vad{v: v, window: 512, lastSpeech: -1, onset: -1}, nil
}

func (d *vad) reset() {
	d.v.Reset()
	d.pending, d.fed, d.lastSpeech, d.onset = nil, 0, -1, -1
}

// mark starts looking for the next onset of speech.
func (d *vad) mark() { d.onset = -1 }

// sinceOnset is how many samples have passed since speech was first
// heard after mark, or -1 if none was.
func (d *vad) sinceOnset() int64 {
	if d.onset < 0 {
		return -1
	}
	return d.fed - d.onset
}

func (d *vad) accept(s []float32) {
	d.pending = append(d.pending, s...)
	for len(d.pending) >= d.window {
		d.v.AcceptWaveform(d.pending[:d.window])
		d.pending = d.pending[d.window:]
		d.fed += int64(d.window)
		if d.v.IsSpeech() {
			d.lastSpeech = d.fed
			if d.onset < 0 {
				d.onset = d.fed
			}
		}
		for !d.v.IsEmpty() {
			d.v.Pop()
		}
	}
}

// silentFor is how many samples have passed since the last speech, or
// since reset if there was none.
func (d *vad) silentFor() int64 {
	if d.lastSpeech < 0 {
		return d.fed
	}
	return d.fed - d.lastSpeech
}

// spokeWithin reports whether there was speech in the last n samples.
func (d *vad) spokeWithin(n int64) bool {
	return d.lastSpeech >= 0 && d.fed-d.lastSpeech < n
}

func (d *vad) close() { sherpa.DeleteVoiceActivityDetector(d.v) }

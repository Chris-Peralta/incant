package audio

import (
	"math"
	"slices"

	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/wav"
)

// Level measures how loud the input is over a stretch of audio, in dB
// relative to full scale, from the loudness of each 20 ms frame.
type Level struct {
	frames  []float64 // mean square of each whole frame
	partial []float32
	clipped int
	samples int
	peak    float32
}

const (
	fullScale   = 32767.0 / 32768
	speechRange = 10  // dB louder than the noise floor that counts as speech
	quietDB     = -40 // speech quieter than this is too quiet
	noisyDB     = -40 // a noise floor louder than this is noisy
	minSNR      = 15
	maxClipped  = 0.0005
)

func (l *Level) Add(s []float32) {
	l.samples += len(s)
	for _, v := range s {
		a := float32(math.Abs(float64(v)))
		l.peak = max(l.peak, a)
		if a >= fullScale {
			l.clipped++
		}
	}
	l.partial = append(l.partial, s...)
	for len(l.partial) >= ChunkFrames {
		l.frames = append(l.frames, wav.Power(l.partial[:ChunkFrames]))
		l.partial = l.partial[ChunkFrames:]
	}
}

func (l *Level) Seconds() float64 { return float64(l.samples) / Rate }

// Report takes the noise floor as the 10th percentile of frame loudness
// and the speech level as the 95th.
func (l *Level) Report() protocol.LevelReport {
	sorted := slices.Sorted(slices.Values(l.frames))
	at := func(p float64) float64 {
		if len(sorted) == 0 {
			return 0
		}
		return sorted[int(p*float64(len(sorted)-1))]
	}
	r := protocol.LevelReport{
		PeakDB:   db(float64(l.peak) * float64(l.peak)),
		SpeechDB: db(at(0.95)),
		NoiseDB:  db(at(0.10)),
	}
	if l.samples > 0 {
		r.Clipped = float64(l.clipped) / float64(l.samples)
	}
	speech := r.SpeechDB-r.NoiseDB >= speechRange
	switch {
	case r.Clipped > maxClipped:
		r.Problems = append(r.Problems, "clipping")
	case speech && r.SpeechDB < quietDB:
		r.Problems = append(r.Problems, "quiet")
	}
	if r.NoiseDB > noisyDB || speech && r.SpeechDB-r.NoiseDB < minSNR {
		r.Problems = append(r.Problems, "noisy")
	}
	if !speech {
		r.Problems = append(r.Problems, "no_speech")
	}
	return r
}

// db is 10 log10 of a mean square, rounded to a tenth, floored at -120
// so digital silence still encodes as JSON.
func db(ms float64) float64 {
	return math.Round(10*math.Log10(max(ms, 1e-12))*10) / 10
}

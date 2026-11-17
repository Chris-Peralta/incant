package audio

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// talk is a second of noise at noiseDB then a second of a 300 Hz tone at
// speechDB over the same noise, clamped to full scale as a converter does.
func talk(noiseDB, speechDB float64) []float32 {
	r := rand.New(rand.NewPCG(1, 2))
	sigma := math.Pow(10, noiseDB/20)
	amp := math.Sqrt2 * math.Pow(10, speechDB/20)
	out := make([]float32, 2*Rate)
	for i := range out {
		v := r.NormFloat64() * sigma
		if i >= Rate {
			v += amp * math.Sin(2*math.Pi*300*float64(i)/Rate)
		}
		out[i] = float32(max(-1, min(fullScale, v)))
	}
	return out
}

func problems(s []float32) []string {
	var l Level
	for c := range slices.Chunk(s, 333) {
		l.Add(c)
	}
	return l.Report().Problems
}

func TestLevelFindsWhatHurtsRecognition(t *testing.T) {
	for _, c := range []struct {
		name            string
		noiseDB, speech float64
		want            []string
	}{
		{"fine", -60, -20, nil},
		{"quiet", -80, -50, []string{"quiet"}},
		{"clipping", -60, 3, []string{"clipping"}},
		{"noisy room", -35, -15, []string{"noisy"}},
		{"speech barely above the noise", -50, -38, []string{"noisy"}},
		{"nobody talking", -60, math.Inf(-1), []string{"no_speech"}},
	} {
		if got := problems(talk(c.noiseDB, c.speech)); !slices.Equal(got, c.want) {
			t.Errorf("%s: problems %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLevelReportsLoudnessInDecibels(t *testing.T) {
	var l Level
	l.Add(talk(-60, -20))
	r := l.Report()
	if math.Abs(r.NoiseDB+60) > 1 || math.Abs(r.SpeechDB+20) > 1 {
		t.Errorf("noise %.1f dB, speech %.1f dB, want about -60 and -20", r.NoiseDB, r.SpeechDB)
	}
}

func TestLevelOfDigitalSilenceEncodes(t *testing.T) {
	var l Level
	l.Add(make([]float32, Rate))
	if r := l.Report(); math.IsInf(r.NoiseDB, 0) || math.IsInf(r.PeakDB, 0) {
		t.Errorf("silence gave %+v", r)
	}
}

package wav

import (
	"math"
	"slices"
	"testing"
)

// session is n utterances of a 300 Hz tone at speechDB, each a second
// long after half a second of hiss at -70 dBFS.
func session(speechDB float64, n int) []float32 {
	var s []float32
	for range n {
		s = append(s, tone(3000, math.Sqrt2*math.Pow(10, -70/20.0), Rate/2)...)
		s = append(s, tone(300, math.Sqrt2*math.Pow(10, speechDB/20), Rate)...)
	}
	return s
}

func lastUtterance(s []float32) float64 { return 10 * math.Log10(Power(s[len(s)-Rate/2:])) }

func TestNormalizerBringsOnlyQuietOrLoudSpeechToAboutMinus20(t *testing.T) {
	for _, c := range []struct{ in, want float64 }{{-50, -20}, {-35, -20}, {-25, -25}, {-14, -14}, {-3, -20}} {
		out := NewNormalizer().Apply(session(c.in, 6))
		if got := lastUtterance(out); math.Abs(got-c.want) > 3 {
			t.Errorf("speech at %g dBFS came out at %.1f, want about %g", c.in, got, c.want)
		}
	}
}

func TestNormalizerGainHasNoStepAtTheEdgeOfTheBand(t *testing.T) {
	below := lastUtterance(NewNormalizer().Apply(session(-30.5, 6)))
	above := lastUtterance(NewNormalizer().Apply(session(-29.5, 6)))
	if math.Abs(below-above) > 2 {
		t.Errorf("speech at -30.5 and -29.5 dBFS came out at %.1f and %.1f", below, above)
	}
}

func TestNormalizerChangesGainWithoutClicks(t *testing.T) {
	// The gain starts to move in the middle of a word, whose period does
	// not divide a frame.
	in := append(tone(3000, math.Sqrt2*math.Pow(10, -70/20.0), Rate/2), tone(310, math.Sqrt2*math.Pow(10, -50/20.0), 6*Rate)...)
	out := NewNormalizer().Apply(in)
	for i := 1; i < len(in); i++ {
		if math.Abs(float64(in[i])) < 1e-3 || math.Abs(float64(in[i-1])) < 1e-3 {
			continue
		}
		if before, after := float64(out[i-1]/in[i-1]), float64(out[i]/in[i]); math.Abs(after/before-1) > 0.05 {
			t.Fatalf("gain jumps from %.2f to %.2f at sample %d", before, after, i)
		}
	}
}

func TestNormalizerHoldsItsGainThroughSilence(t *testing.T) {
	n := NewNormalizer()
	n.Apply(session(-20, 6))
	n.Apply(tone(3000, math.Sqrt2*math.Pow(10, -70/20.0), 30*Rate))
	out := n.Apply(tone(300, math.Sqrt2*0.1, Rate))
	if got := 10 * math.Log10(Power(out)); math.Abs(got+20) > 3 {
		t.Errorf("speech after 30 s of silence came out at %.1f dBFS, want about -20", got)
	}
}

func TestNormalizerLeavesANoisyRoomsSpeechAlone(t *testing.T) {
	hiss := tone(3000, math.Sqrt2*math.Pow(10, -45/20.0), 2*Rate)
	n := NewNormalizer()
	n.Apply(hiss)
	out := n.Apply(tone(300, math.Sqrt2*0.1, Rate))
	if got := 10 * math.Log10(Power(out[Rate/2:])); math.Abs(got+20) > 3 {
		t.Errorf("speech at -20 dBFS after noise came out at %.1f, want about -20", got)
	}
}

func TestNormalizerPassesOrdinarySpeechThroughUntouched(t *testing.T) {
	for _, db := range []float64{-28, -17, -12} {
		// Hiss, then a word's soft onset at -38 dBFS, then the session.
		in := append(tone(3000, math.Sqrt2*math.Pow(10, -70/20.0), Rate/2), tone(300, math.Sqrt2*math.Pow(10, -38/20.0), Rate/5)...)
		in = append(in, session(db, 6)...)
		if out := NewNormalizer().Apply(in); !slices.Equal(out, in) {
			t.Errorf("speech at %g dBFS was changed", db)
		}
	}
}

func TestNormalizerIsNotFooledByWordTailsInDigitalSilence(t *testing.T) {
	var in []float32
	for range 6 {
		in = append(in, make([]float32, Rate/2)...)
		in = append(in, tone(300, math.Sqrt2*0.1, Rate/2)...)
		in = append(in, tone(300, math.Sqrt2*0.001, Rate/2)...) // a fading tail at -60 dBFS
	}
	if out := NewNormalizer().Apply(in); !slices.Equal(out, in) {
		t.Error("speech at -20 dBFS was changed")
	}
}

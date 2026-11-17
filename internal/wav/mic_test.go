package wav

import (
	"math"
	"slices"
	"testing"
)

func tone(hz, amp float64, n int) []float32 {
	s := make([]float32, n)
	for i := range s {
		s[i] = float32(amp * math.Sin(2*math.Pi*hz*float64(i)/Rate))
	}
	return s
}

// level is the dB of the second half's power, after filters settle.
func level(s []float32) float64 { return 10 * math.Log10(Power(s[len(s)/2:])) }

func TestBandKeepsSpeechAndCutsHumAndHiss(t *testing.T) {
	in := level(tone(1000, 0.5, Rate))
	for _, c := range []struct {
		hz       float64
		min, max float64
	}{{50, -100, -40}, {1000, -1, 1}, {7900, -100, -10}} {
		if d := level(Mics["band"](tone(c.hz, 0.5, Rate))) - in; d < c.min || d > c.max {
			t.Errorf("%g Hz changed by %.1f dB, want %g to %g", c.hz, d, c.min, c.max)
		}
	}
}

func TestAGCRaisesQuietSpeechAndTheNoiseBetweenWords(t *testing.T) {
	quiet := tone(300, 0.005, Rate)
	if d := level(Mics["agc"](quiet)) - level(quiet); d < 20 {
		t.Errorf("quiet speech rose %.1f dB, want 20 or more", d)
	}
	hiss := tone(3000, 0.001, 6*Rate)
	words := append(tone(300, 0.3, Rate), hiss...)
	out := Mics["agc"](words)
	if d := level(out[Rate:]) - level(hiss); d < 20 {
		t.Errorf("noise after speech rose %.1f dB, want 20 or more", d)
	}
}

func TestClipFlattensPeaksAtFullScale(t *testing.T) {
	out := Mics["clip"](tone(300, 0.2, Rate))
	flat := 0
	for _, v := range out {
		if math.Abs(float64(v)) > 1 {
			t.Fatalf("sample %g past full scale", v)
		}
		if math.Abs(float64(v)) == 1 {
			flat++
		}
	}
	if flat < Rate/10 {
		t.Errorf("%d samples at full scale, want a tenth or more", flat)
	}
}

func TestMicsAreTheSameEveryRunAndLeaveTheClipAlone(t *testing.T) {
	in := tone(440, 0.3, Rate)
	orig := slices.Clone(in)
	for name, m := range Mics {
		if !slices.Equal(m(in), m(in)) {
			t.Errorf("%s differs between runs", name)
		}
		if !slices.Equal(in, orig) {
			t.Fatalf("%s changed its input", name)
		}
	}
}

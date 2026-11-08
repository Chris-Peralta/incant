package wav

import (
	"bytes"
	"math"
	"testing"
)

func sine(freq float64, rate, n int) []float32 {
	s := make([]float32, n)
	for i := range s {
		s[i] = float32(0.5 * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return s
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	in := Audio{Rate: Rate, Samples: sine(440, Rate, 1600)}
	var buf bytes.Buffer
	if err := Encode(&buf, in); err != nil {
		t.Fatal(err)
	}
	out, err := Decode(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if out.Rate != Rate || len(out.Samples) != len(in.Samples) {
		t.Fatalf("got rate %d, %d samples", out.Rate, len(out.Samples))
	}
	for i := range in.Samples {
		if math.Abs(float64(in.Samples[i]-out.Samples[i])) > 1e-4 {
			t.Fatalf("sample %d: %v vs %v", i, in.Samples[i], out.Samples[i])
		}
	}
}

func TestResampleKeepsToneAndLength(t *testing.T) {
	in := Audio{Rate: 24000, Samples: sine(1000, 24000, 24000)}
	out := Resample(in, Rate)
	if len(out.Samples) != Rate {
		t.Fatalf("got %d samples", len(out.Samples))
	}
	want := sine(1000, Rate, Rate)
	var errPow float64
	for i := 100; i < len(want)-100; i++ {
		d := float64(out.Samples[i] - want[i])
		errPow += d * d
	}
	if snr := 10 * math.Log10(Power(want)*float64(len(want)-200)/errPow); snr < 40 {
		t.Errorf("resampled tone SNR %.1f dB", snr)
	}
}

func TestResampleRemovesAliasingTone(t *testing.T) {
	out := Resample(Audio{Rate: 48000, Samples: sine(12000, 48000, 48000)}, Rate)
	if p := Power(out.Samples[200 : len(out.Samples)-200]); p > 1e-3 {
		t.Errorf("12 kHz tone survived downsampling to 16 kHz with power %g", p)
	}
}

func TestMixAtSNR(t *testing.T) {
	speech := sine(300, Rate, Rate)
	noise := sine(2000, Rate, 4000)
	mixed := MixAtSNR(speech, Power(speech), noise, 10)
	added := make([]float32, len(mixed))
	for i := range mixed {
		added[i] = mixed[i] - speech[i]
	}
	if got := 10 * math.Log10(Power(speech)/Power(added)); math.Abs(got-10) > 0.2 {
		t.Errorf("SNR %.2f dB, want 10", got)
	}
}

func TestConvolveWithImpulseIsIdentity(t *testing.T) {
	x := sine(500, Rate, 3000)
	y := Convolve(x, []float32{1})
	for i := range x {
		if math.Abs(float64(x[i]-y[i])) > 1e-5 {
			t.Fatalf("sample %d: %v vs %v", i, x[i], y[i])
		}
	}
}

func TestRecorderFileIsReadableAfterEachWrite(t *testing.T) {
	path := t.TempDir() + "/rec.wav"
	r, err := NewRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for i := 1; i <= 3; i++ {
		if err := r.Write(sine(440, Rate, 160)); err != nil {
			t.Fatal(err)
		}
		a, err := Read(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(a.Samples) != 160*i {
			t.Fatalf("after %d writes: %d samples", i, len(a.Samples))
		}
	}
}

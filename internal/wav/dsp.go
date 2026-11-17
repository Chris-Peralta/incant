package wav

import (
	"math"
	"math/cmplx"
)

// Resample converts to the given rate with a windowed-sinc filter.
func Resample(a Audio, rate int) Audio {
	if a.Rate == rate {
		return a
	}
	ratio := float64(rate) / float64(a.Rate)
	cutoff := math.Min(1, ratio)
	const half = 16
	out := make([]float32, int(float64(len(a.Samples))*ratio))
	reach := half / cutoff
	for i := range out {
		center := float64(i) / ratio
		var sum, wsum float64
		for j := int(math.Ceil(center - reach)); j <= int(center+reach); j++ {
			if j < 0 || j >= len(a.Samples) {
				continue
			}
			x := (float64(j) - center) * cutoff
			w := sinc(x) * (0.5 + 0.5*math.Cos(math.Pi*x/half))
			sum += float64(a.Samples[j]) * w
			wsum += w
		}
		if wsum != 0 {
			out[i] = float32(sum / wsum)
		}
	}
	return Audio{Rate: rate, Samples: out}
}

func sinc(x float64) float64 {
	if x == 0 {
		return 1
	}
	return math.Sin(math.Pi*x) / (math.Pi * x)
}

// Power is the mean square of the samples.
func Power(s []float32) float64 {
	if len(s) == 0 {
		return 0
	}
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	return sum / float64(len(s))
}

// MixAtSNR adds noise to speech so that speech power over noise power is snrDB.
// Noise is looped to cover the speech. speechPower is measured by the caller
// over the voiced part only, so leading and trailing silence do not dilute it.
func MixAtSNR(speech []float32, speechPower float64, noise []float32, snrDB float64) []float32 {
	out := make([]float32, len(speech))
	np := Power(noise)
	if np == 0 || len(noise) == 0 {
		copy(out, speech)
		return out
	}
	gain := math.Sqrt(speechPower / (np * math.Pow(10, snrDB/10)))
	for i := range out {
		out[i] = speech[i] + float32(gain)*noise[i%len(noise)]
	}
	return Limit(out)
}

// Limit scales samples down if any would clip.
func Limit(s []float32) []float32 {
	var peak float32
	for _, v := range s {
		peak = max(peak, float32(math.Abs(float64(v))))
	}
	if peak > 0.99 {
		g := 0.99 / peak
		for i := range s {
			s[i] *= g
		}
	}
	return s
}

// Convolve applies an impulse response, keeping the input length, with the
// output matched to the input's power.
func Convolve(x, h []float32) []float32 {
	n := 1
	for n < len(x)+len(h) {
		n <<= 1
	}
	a := make([]complex128, n)
	b := make([]complex128, n)
	for i, v := range x {
		a[i] = complex(float64(v), 0)
	}
	for i, v := range h {
		b[i] = complex(float64(v), 0)
	}
	fft(a, false)
	fft(b, false)
	for i := range a {
		a[i] *= b[i]
	}
	fft(a, true)
	out := make([]float32, len(x))
	for i := range out {
		out[i] = float32(real(a[i]))
	}
	if p := Power(out); p > 0 {
		g := float32(math.Sqrt(Power(x) / p))
		for i := range out {
			out[i] *= g
		}
	}
	return Limit(out)
}

func fft(a []complex128, inverse bool) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		ang := 2 * math.Pi / float64(size)
		if inverse {
			ang = -ang
		}
		w := cmplx.Exp(complex(0, -ang))
		for start := 0; start < n; start += size {
			wn := complex(1, 0)
			for k := 0; k < size/2; k++ {
				u, v := a[start+k], a[start+k+size/2]*wn
				a[start+k], a[start+k+size/2] = u+v, u-v
				wn *= w
			}
		}
	}
	if inverse {
		for i := range a {
			a[i] /= complex(float64(n), 0)
		}
	}
}

// Biquad is a second-order filter from the RBJ cookbook. It keeps its
// state between calls, so a stream can be filtered chunk by chunk.
type Biquad struct{ b0, b1, b2, a1, a2, z1, z2 float64 }

func biquad(rate int, hz, q float64, high bool) *Biquad {
	w := 2 * math.Pi * hz / float64(rate)
	alpha := math.Sin(w) / (2 * q)
	c := math.Cos(w)
	a0 := 1 + alpha
	f := &Biquad{a1: -2 * c / a0, a2: (1 - alpha) / a0}
	if high {
		f.b0, f.b1 = (1+c)/2/a0, -(1+c)/a0
	} else {
		f.b0, f.b1 = (1-c)/2/a0, (1-c)/a0
	}
	f.b2 = f.b0
	return f
}

// Butterworth is a fourth-order high- or low-pass filter at hz.
func Butterworth(rate int, hz float64, high bool) []*Biquad {
	return []*Biquad{biquad(rate, hz, 0.5412, high), biquad(rate, hz, 1.3066, high)}
}

// Filter runs s through each filter in turn, in place.
func Filter(s []float32, fs ...*Biquad) []float32 {
	for _, f := range fs {
		for i, v := range s {
			x := float64(v)
			y := f.b0*x + f.z1
			f.z1 = f.b1*x - f.a1*y + f.z2
			f.z2 = f.b2*x - f.a2*y
			s[i] = float32(y)
		}
	}
	return s
}

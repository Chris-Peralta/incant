package scorer

import (
	"math"
	"math/cmplx"
)

// The features NeMo's models take, as sherpa-onnx computes them: log mels
// of Hann windows centered on their hop.
const (
	rate     = 16000
	hop      = 160
	width    = 400
	fftSize  = 512
	mels     = 80
	lead     = width/2 - hop/2 // how far the first window starts before the audio
	emphasis = 0.97
)

// filter is a mel bin's weights, of the spectrum from bin from.
type filter struct {
	from    int
	weights []float64
}

var (
	hann     [width]float64
	filters  [mels]filter
	twiddles [fftSize]complex128
	floor    = math.Pow(2, -24)
)

func init() {
	for i := range hann {
		hann[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/width)
	}
	for i := range twiddles {
		twiddles[i] = cmplx.Exp(complex(0, -2*math.Pi*float64(i)/fftSize))
	}
	// Slaney's mel scale: linear to 1 kHz, then logarithmic.
	logStep := math.Log(6.4) / 27
	toHz := func(mel float64) float64 {
		if mel <= 15 {
			return 200.0 / 3 * mel
		}
		return 1000 * math.Exp((mel-15)*logStep)
	}
	step := (15 + math.Log(rate/2/1000)/logStep) / (mels + 1)
	for b := range filters {
		left, center, right := toHz(float64(b)*step), toHz(float64(b+1)*step), toHz(float64(b+2)*step)
		f := &filters[b]
		for i := 0; i <= fftSize/2; i++ {
			hz := float64(i) * rate / fftSize
			if hz <= left || hz >= right {
				continue
			}
			w := (right - hz) / (right - center)
			if hz <= center {
				w = (hz - left) / (center - left)
			}
			if f.weights == nil {
				f.from = i
			}
			f.weights = append(f.weights, w*2/(right-left))
		}
	}
}

func fft(x *[fftSize]complex128) {
	for i, j := 1, 0; i < fftSize; i++ {
		b := fftSize >> 1
		for ; j&b != 0; b >>= 1 {
			j ^= b
		}
		j ^= b
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for s := 2; s <= fftSize; s <<= 1 {
		for i := 0; i < fftSize; i += s {
			for k := range s / 2 {
				u, v := x[i+k], x[i+k+s/2]*twiddles[k*(fftSize/s)]
				x[i+k], x[i+k+s/2] = u+v, u-v
			}
		}
	}
}

// melFrame is the features of a window of audio.
func melFrame(w *[width]float64) [mels]float32 {
	var x [fftSize]complex128
	prev := w[0]
	for i, v := range w {
		x[i] = complex((v-emphasis*prev)*hann[i], 0)
		prev = v
	}
	fft(&x)
	var out [mels]float32
	for b, f := range filters {
		e := 0.0
		for i, weight := range f.weights {
			v := x[f.from+i]
			e += weight * (real(v)*real(v) + imag(v)*imag(v))
		}
		out[b] = float32(math.Log(e + floor))
	}
	return out
}

// features computes frames as audio arrives. Audio is mirrored at its
// edges.
type features struct {
	samples []float32
	from    int // where samples starts in the audio
	next    int // the next frame
}

// accept returns the frames that samples complete.
func (f *features) accept(samples []float32) [][mels]float32 {
	f.samples = append(f.samples, samples...)
	end := f.from + len(f.samples)
	var out [][mels]float32
	for f.next*hop-lead+width <= end {
		out = append(out, f.frame(end))
	}
	if keep := min(f.next*hop-lead, end); keep > f.from {
		f.samples = append(f.samples[:0], f.samples[keep-f.from:]...)
		f.from = keep
	}
	return out
}

// frame is the next frame of audio that ends at end.
func (f *features) frame(end int) [mels]float32 {
	var w [width]float64
	at := f.next*hop - lead
	for i := range w {
		j := at + i
		for j < 0 || j >= end {
			if j < 0 {
				j = -j - 1
			} else {
				j = 2*end - 1 - j
			}
		}
		w[i] = float64(f.samples[j-f.from])
	}
	f.next++
	return melFrame(&w)
}

// segmentFeatures are the frames of audio that is whole.
func segmentFeatures(samples []float32) [][mels]float32 {
	f := features{samples: samples}
	out := make([][mels]float32, (len(samples)+hop/2)/hop)
	for i := range out {
		out[i] = f.frame(len(samples))
	}
	return out
}

// normalize gives each mel bin a mean of 0 and a deviation of 1.
func normalize(x [][mels]float32) {
	n := float64(len(x))
	for b := range mels {
		mean, variance := 0.0, 0.0
		for i := range x {
			mean += float64(x[i][b])
		}
		mean /= n
		for i := range x {
			d := float64(x[i][b]) - mean
			variance += d * d
		}
		deviation := math.Sqrt(variance/n) + 1e-5
		for i := range x {
			x[i][b] = float32((float64(x[i][b]) - mean) / deviation)
		}
	}
}

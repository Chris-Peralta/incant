package wav

import (
	"math"
	"slices"
)

// Mics simulate poor microphones on whole 16 kHz clips. None is random,
// so a clip comes out the same every run.
var Mics = map[string]func([]float32) []float32{
	"band":  band,
	"agc":   agc,
	"clip":  clip,
	"quiet": func(s []float32) []float32 { return gain(s, 0.01) },
	"cheap": func(s []float32) []float32 { return agc(band(s)) },
}

// band keeps a cheap microphone's range, 200 to 7000 Hz.
func band(s []float32) []float32 {
	return Filter(slices.Clone(s), append(Butterworth(Rate, 200, true), Butterworth(Rate, 7000, false)...)...)
}

// agc brings the level toward -20 dBFS with up to 30 dB of gain, rising
// within 10 ms and falling over 300 ms, so it raises the noise between
// words as a laptop's input processing does.
func agc(s []float32) []float32 {
	const target, maxGain = 0.1, 31.6
	attack := 1 - math.Exp(-1/(0.010*Rate))
	release := 1 - math.Exp(-1/(0.300*Rate))
	var env float64
	out := make([]float32, len(s))
	for i, v := range s {
		x := float64(v) * float64(v)
		k := release
		if x > env {
			k = attack
		}
		env += k * (x - env)
		g := maxGain
		if env > 0 {
			g = min(maxGain, target/math.Sqrt(env))
		}
		out[i] = float32(max(-1, min(1, g*float64(v))))
	}
	return out
}

// clip drives the peak 6 dB past full scale, as a hot input does.
func clip(s []float32) []float32 {
	var peak float32
	for _, v := range s {
		peak = max(peak, float32(math.Abs(float64(v))))
	}
	if peak == 0 {
		return s
	}
	out := gain(s, 2/peak)
	for i, v := range out {
		out[i] = max(-1, min(1, v))
	}
	return out
}

func gain(s []float32, g float32) []float32 {
	out := make([]float32, len(s))
	for i, v := range s {
		out[i] = v * g
	}
	return out
}

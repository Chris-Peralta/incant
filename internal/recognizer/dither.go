package recognizer

import "math/rand"

// ditherer adds noise at about -90 dBFS, as Kaldi-style front ends do, so
// digital silence does not produce degenerate log-mel features.
type ditherer struct{ r *rand.Rand }

func newDitherer() *ditherer { return &ditherer{rand.New(rand.NewSource(1))} }

func (d *ditherer) apply(s []float32) []float32 {
	out := make([]float32, len(s))
	for i, v := range s {
		out[i] = v + float32(d.r.NormFloat64()*3e-5)
	}
	return out
}

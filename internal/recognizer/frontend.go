package recognizer

import (
	"fmt"
	"strings"

	"github.com/Chris-Peralta/incant/internal/wav"
)

// frontEnd cleans up input before the ring buffer and VAD, so endpointing
// and replay hear what the model hears. Its steps are joined by "+":
// highpass (90 Hz, which also removes DC) and normalize (wav.Normalizer).
type frontEnd []func([]float32) []float32

func newFrontEnd(spec string) (frontEnd, error) {
	var f frontEnd
	for _, step := range strings.Split(spec, "+") {
		switch step {
		case "", "none":
		case "highpass":
			hp := wav.Butterworth(Rate, 90, true)
			f = append(f, func(s []float32) []float32 {
				return wav.Filter(append([]float32(nil), s...), hp...)
			})
		case "normalize":
			f = append(f, wav.NewNormalizer().Apply)
		default:
			return nil, fmt.Errorf("unknown front end step %q", step)
		}
	}
	return f, nil
}

func (f frontEnd) apply(s []float32) []float32 {
	for _, step := range f {
		s = step(s)
	}
	return s
}

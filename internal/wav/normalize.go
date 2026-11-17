package wav

import (
	"math"
	"slices"
)

// Normalizer brings speech that is under -35 or over -5 dBFS to -20,
// about where clean recordings read, from the loudness of each 20 ms
// frame; speech between -30 and -10 is left alone, and between the two
// the correction grows with the distance so the gain never jumps. It follows the
// microphone, not a phrase: the speech level moves only on frames well
// above the noise floor, so long silences do not raise the gain, and it
// leaves the first 2 s of speech alone while it settles.
type Normalizer struct {
	speech, noise float64   // dB estimates
	first         []float64 // dB of the speech frames heard while settling
	gain, want    float64   // linear; gain follows want sample by sample
	frame         []float32
}

const (
	normTarget  = -20
	normBand    = 10 // dB either side of the target left alone
	normKnee    = 5  // dB beyond the band over which the correction grows
	normMinGain = -20
	normMaxGain = 30
	normFrame   = Rate / 50
	normSettle  = 100 // speech frames heard before the gain moves
)

func NewNormalizer() *Normalizer {
	return &Normalizer{speech: normTarget, noise: math.NaN(), gain: 1, want: 1}
}

func (n *Normalizer) Apply(s []float32) []float32 {
	out := make([]float32, len(s))
	for i, v := range s {
		n.frame = append(n.frame, v)
		if len(n.frame) == normFrame {
			n.measure(10 * math.Log10(max(Power(n.frame), 1e-12)))
			n.frame = n.frame[:0]
		}
		n.gain += normGlide * (n.want - n.gain)
		out[i] = float32(max(-1, min(1, n.gain*float64(v))))
	}
	return out
}

func (n *Normalizer) measure(db float64) {
	switch {
	case math.IsNaN(n.noise):
		n.noise = db
	case db < n.noise:
		n.noise += 0.3 * (db - n.noise)
	default:
		n.noise += 0.002 * (db - n.noise)
	}
	if db > n.noise+10 {
		if len(n.first) < normSettle {
			// The first estimate is the 95th percentile, which word tails
			// do not pull down; after it, rising faster than falling keeps
			// the estimate near the loud end of speech.
			n.first = append(n.first, db)
			if len(n.first) == normSettle {
				n.speech = slices.Sorted(slices.Values(n.first))[normSettle*95/100]
			}
		} else {
			k := 0.002
			if db > n.speech {
				k = 0.05
			}
			n.speech += k * (db - n.speech)
		}
	}
	if len(n.first) < normSettle {
		return
	}
	off := n.speech - normTarget
	share := max(0, min(1, (math.Abs(off)-normBand)/normKnee))
	n.want = math.Pow(10, max(normMinGain, min(normMaxGain, -off*share))/20)
}

// normGlide moves the gain a tenth of the way to its target every frame.
var normGlide = 1 - math.Pow(0.9, 1.0/normFrame)

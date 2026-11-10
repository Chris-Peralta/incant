package main

import (
	"math"
	"testing"
)

func TestPoissonUpperBound(t *testing.T) {
	// Known one-sided 95% bounds: 3.00 for none observed, 9.15 for 4.
	for k, want := range map[int]float64{0: 2.996, 4: 9.154} {
		if got := poissonUpper(k); math.Abs(got-want) > 0.01 {
			t.Errorf("k=%d: %.3f, want %.3f", k, got, want)
		}
	}
	for _, k := range []int{800, 2128} {
		got := poissonUpper(k)
		if got <= float64(k) || got > float64(k)+2*math.Sqrt(float64(k)) {
			t.Errorf("k=%d: bound %.1f, want a little above %d", k, got, k)
		}
	}
}

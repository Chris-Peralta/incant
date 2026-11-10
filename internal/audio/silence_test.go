package audio

import "testing"

func feed(c *SilenceCheck, chunks ...[]float32) (reports int) {
	for _, s := range chunks {
		if c.Silent(s) {
			reports++
		}
	}
	return reports
}

func TestSilentStartIsReportedOnce(t *testing.T) {
	c := &SilenceCheck{Samples: 4}
	zero := []float32{0, 0}
	if n := feed(c, zero, zero, zero, zero); n != 1 {
		t.Fatalf("reported %d times, want 1", n)
	}
}

func TestSoundBeforeTheLimitIsNeverReported(t *testing.T) {
	c := &SilenceCheck{Samples: 4}
	if n := feed(c, []float32{0, 0}, []float32{0, 0.001}, []float32{0, 0}, []float32{0, 0}); n != 0 {
		t.Fatalf("reported %d times, want 0", n)
	}
}

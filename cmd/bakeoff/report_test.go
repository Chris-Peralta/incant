package main

import (
	"math"
	"path/filepath"
	"testing"

	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/meanings"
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

func TestTypedProseIsNotAFalseCommand(t *testing.T) {
	g, err := grammar.Load(filepath.Join("..", "..", "..", "grammar", "vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	check := &proseCheck{file: g, parsers: map[string]*meanings.Parser{}}
	for _, c := range []struct {
		vocab, text string
		prose       bool
	}{
		{"dictation", "the cat sat on the mat", true},
		{"dictation", "command mode", false},
		{"mixed", "the cat sat on the mat", true},
		{"mixed", "chuck air", false},
		{"awake", "say the cat", false},
		{"asleep:wake up", "wake up", false},
	} {
		if got := check.prose(c.vocab, c.text); got != c.prose {
			t.Errorf("%s %q: prose %v, want %v", c.vocab, c.text, got, c.prose)
		}
	}
}

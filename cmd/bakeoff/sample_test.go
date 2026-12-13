package main

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/Chris-Peralta/incant/testset"
)

func clipsFrom(counts map[string]int) []testset.Clip {
	var clips []testset.Clip
	for src, n := range counts {
		for i := 0; i < n; i++ {
			clips = append(clips, testset.Clip{Path: fmt.Sprintf("../testdata/external/sets/negatives/%s/clip%d.wav", src, i)})
		}
	}
	return clips
}

func perSource(clips []testset.Clip) map[string]int {
	n := map[string]int{}
	for _, c := range clips {
		n[filepath.Base(filepath.Dir(c.Path))]++
	}
	return n
}

func TestSampleKeepsEverySourceInProportion(t *testing.T) {
	clips := clipsFrom(map[string]int{"librispeech": 146, "esc50": 19, "speech_commands": 3})
	got := perSource(sampleClips(clips, 0.25))
	want := map[string]int{"librispeech": 37, "esc50": 5, "speech_commands": 1}
	for src, n := range want {
		if got[src] != n {
			t.Errorf("%s: kept %d, want %d", src, got[src], n)
		}
	}
}

func TestSampleIsTheSameEveryRun(t *testing.T) {
	clips := clipsFrom(map[string]int{"librispeech": 50, "esc50": 20})
	a := sampleClips(clips, 0.3)
	reversed := make([]testset.Clip, len(clips))
	for i, c := range clips {
		reversed[len(clips)-1-i] = c
	}
	b := map[string]bool{}
	for _, c := range sampleClips(reversed, 0.3) {
		b[c.Path] = true
	}
	for _, c := range a {
		if !b[c.Path] {
			t.Fatalf("%s kept in one order but not the other", c.Path)
		}
	}
	if len(a) != len(b) {
		t.Fatalf("kept %d and %d", len(a), len(b))
	}
}

func TestSampledCommandKeepsAllItsConditions(t *testing.T) {
	var clips []testset.Clip
	for id := 1; id <= 40; id++ {
		for _, cond := range []string{"clean", "reverb", "snr20"} {
			clips = append(clips, testset.Clip{Path: fmt.Sprintf("sets/commands-tts/clips/%03d-%s.wav", id, cond), CommandID: id, Condition: cond})
		}
	}
	perCommand := map[int]int{}
	for _, c := range sampleClips(clips, 0.25) {
		perCommand[c.CommandID]++
	}
	if len(perCommand) != 10 {
		t.Errorf("kept %d commands, want 10", len(perCommand))
	}
	for id, n := range perCommand {
		if n != 3 {
			t.Errorf("command %d: kept %d of 3 conditions", id, n)
		}
	}
}

func TestFullSampleKeepsEverything(t *testing.T) {
	clips := clipsFrom(map[string]int{"esc50": 7})
	if got := len(sampleClips(clips, 1)); got != 7 {
		t.Fatalf("kept %d of 7", got)
	}
}

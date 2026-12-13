package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/Chris-Peralta/incant/internal/wav"
	"github.com/Chris-Peralta/incant/testset"
)

// subsetSpec is DIR/testdata/ci/subset.json: how many commands to copy
// from each rendered set, the first's copies unprefixed and the rest's
// named after their set; how many wake phrases from a set, copied right
// after its commands; and the seconds of LibriSpeech negative.
type subsetSpec struct {
	Sets []struct {
		Set   string `json:"set"`
		Clips int    `json:"clips"`
	} `json:"sets"`
	Wake struct {
		Set   string `json:"set"`
		Clips int    `json:"clips"`
	} `json:"wake"`
	NegativeSeconds float64 `json:"negative_seconds"`
}

// buildSubset copies a small, redistributable slice into testdata/ci, as
// its subset.json says: TTS clips that are clean or mixed with
// public-domain RIRS noise (never ESC-50), and LibriSpeech (CC BY 4.0) as
// negatives.
func buildSubset() error {
	out := filepath.Join(*commands, "testdata", "ci")
	data, err := os.ReadFile(filepath.Join(out, "subset.json"))
	if err != nil {
		return err
	}
	var spec subsetSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		return fmt.Errorf("subset.json: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(out, "clips"), 0o755); err != nil {
		return err
	}
	g, err := loadGrammar()
	if err != nil {
		return err
	}
	var picked []testset.Clip
	want := 1
	for i, s := range spec.Sets {
		prefix := ""
		if i > 0 {
			prefix = s.Set + "-"
		}
		clips, err := pickClips(s.Set+"-tts", s.Clips, prefix, out, nil)
		if err != nil {
			return err
		}
		picked = append(picked, clips...)
		want += s.Clips
		if s.Set != spec.Wake.Set {
			continue
		}
		// The first commands may predate the wake phrase.
		wake, err := pickClips(s.Set+"-tts", spec.Wake.Clips, "wake-", out, func(c testset.Clip) bool {
			return c.Vocabulary == "asleep" && c.Text == g.Wake.Phrase
		})
		if err != nil {
			return err
		}
		picked = append(picked, wake...)
		want += spec.Wake.Clips
	}
	negs, err := testset.ReadManifest(ext("sets", "negatives", "manifest.jsonl"))
	if err != nil {
		return err
	}
	for _, n := range negs {
		if !strings.HasPrefix(n.Source, "librispeech/") {
			continue
		}
		a, err := wav.Read(n.Path)
		if err != nil {
			return err
		}
		a.Samples = a.Samples[:min(len(a.Samples), int(spec.NegativeSeconds*wav.Rate))]
		name := "negative-" + strings.TrimPrefix(n.Source, "librispeech/") + ".wav"
		if err := wav.Write(filepath.Join(out, name), a); err != nil {
			return err
		}
		picked = append(picked, testset.Clip{Path: name, Set: "ci", Kind: "negative", Source: n.Source, Duration: a.Duration()})
		break
	}
	if len(picked) < want {
		return fmt.Errorf("subset: only %d clips of %d", len(picked), want)
	}
	log.Printf("ci subset: %d clips", len(picked))
	return testset.WriteManifest(filepath.Join(out, "manifest.jsonl"), picked)
}

// pickClips copies the first clip of each of n commands of a set that
// keep accepts (nil keeps all), clean or with RIRS noise, naming the
// copies with prefix.
func pickClips(set string, n int, prefix, out string, keep func(testset.Clip) bool) ([]testset.Clip, error) {
	clips, err := testset.ReadManifest(ext("sets", set, "manifest.jsonl"))
	if err != nil {
		return nil, err
	}
	var picked []testset.Clip
	seen := map[int]bool{}
	for _, c := range clips {
		if len(picked) >= n || seen[c.CommandID] || keep != nil && !keep(c) {
			continue
		}
		if c.Condition != "clean" && !(c.Condition == "snr10" && strings.HasPrefix(c.Source, "RIRS_NOISES")) {
			continue
		}
		seen[c.CommandID] = true
		data, err := os.ReadFile(c.Path)
		if err != nil {
			return nil, err
		}
		name := prefix + filepath.Base(c.Path)
		if err := os.WriteFile(filepath.Join(out, "clips", name), data, 0o644); err != nil {
			return nil, err
		}
		c.Path = filepath.Join("clips", name)
		c.Set = "ci"
		picked = append(picked, c)
	}
	return picked, nil
}

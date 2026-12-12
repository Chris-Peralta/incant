package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"voxmacs/helper/internal/testset"
	"voxmacs/helper/internal/wav"
)

const (
	subsetCommands = 60
	subsetTransfer = 15
	subsetLists    = 15
	subsetWake     = 3
	subsetNegative = 90.0 // seconds
)

// buildSubset copies a small, redistributable slice into testdata/ci:
// TTS clips that are clean or mixed with public-domain RIRS noise (never
// ESC-50), and a few minutes of LibriSpeech (CC BY 4.0) as negatives.
func buildSubset() error {
	out := filepath.Join(*commands, "testdata", "ci")
	if err := os.MkdirAll(filepath.Join(out, "clips"), 0o755); err != nil {
		return err
	}
	g, err := loadGrammar()
	if err != nil {
		return err
	}
	picked, err := pickClips("commands-tts", subsetCommands, "", out, nil)
	if err != nil {
		return err
	}
	// The first commands may predate the wake phrase.
	wake, err := pickClips("commands-tts", subsetWake, "wake-", out, func(c testset.Clip) bool {
		return c.Vocabulary == "asleep" && c.Text == g.Wake.Phrase
	})
	if err != nil {
		return err
	}
	transfer, err := pickClips("transfer-tts", subsetTransfer, "transfer-", out, nil)
	if err != nil {
		return err
	}
	lists, err := pickClips("lists-tts", subsetLists, "lists-", out, nil)
	if err != nil {
		return err
	}
	picked = append(append(append(picked, wake...), transfer...), lists...)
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
		a.Samples = a.Samples[:min(len(a.Samples), int(subsetNegative*wav.Rate))]
		name := "negative-" + strings.TrimPrefix(n.Source, "librispeech/") + ".wav"
		if err := wav.Write(filepath.Join(out, name), a); err != nil {
			return err
		}
		picked = append(picked, testset.Clip{Path: name, Set: "ci", Kind: "negative", Source: n.Source, Duration: a.Duration()})
		break
	}
	if len(picked) < subsetCommands+subsetWake+subsetTransfer+subsetLists+1 {
		return fmt.Errorf("subset: only %d clips", len(picked))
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

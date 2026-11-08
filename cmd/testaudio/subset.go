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
	subsetNegative = 90.0 // seconds
)

// buildSubset copies a small, redistributable slice into testdata/ci:
// TTS clips that are clean or mixed with public-domain RIRS noise (never
// ESC-50), and a few minutes of LibriSpeech (CC BY 4.0) as negatives.
func buildSubset() error {
	clips, err := testset.ReadManifest(ext("sets", "commands-tts", "manifest.jsonl"))
	if err != nil {
		return err
	}
	out := filepath.Join(*root, "testdata", "ci")
	if err := os.MkdirAll(filepath.Join(out, "clips"), 0o755); err != nil {
		return err
	}
	var picked []testset.Clip
	seen := map[int]bool{}
	for _, c := range clips {
		if len(picked) >= subsetCommands || seen[c.CommandID] {
			continue
		}
		if c.Condition != "clean" && !(c.Condition == "snr10" && strings.HasPrefix(c.Source, "RIRS_NOISES")) {
			continue
		}
		seen[c.CommandID] = true
		data, err := os.ReadFile(c.Path)
		if err != nil {
			return err
		}
		name := filepath.Base(c.Path)
		if err := os.WriteFile(filepath.Join(out, "clips", name), data, 0o644); err != nil {
			return err
		}
		c.Path = filepath.Join("clips", name)
		c.Set = "ci"
		picked = append(picked, c)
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
		a.Samples = a.Samples[:min(len(a.Samples), int(subsetNegative*wav.Rate))]
		name := "negative-" + strings.TrimPrefix(n.Source, "librispeech/") + ".wav"
		if err := wav.Write(filepath.Join(out, name), a); err != nil {
			return err
		}
		picked = append(picked, testset.Clip{Path: name, Set: "ci", Kind: "negative", Source: n.Source, Duration: a.Duration()})
		break
	}
	if len(picked) < subsetCommands+1 {
		return fmt.Errorf("subset: only %d clips", len(picked))
	}
	log.Printf("ci subset: %d clips", len(picked))
	return testset.WriteManifest(filepath.Join(out, "manifest.jsonl"), picked)
}

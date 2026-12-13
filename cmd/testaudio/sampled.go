package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/testset"
	"github.com/Chris-Peralta/incant/vocabulary"
)

// writeSampledScript writes the script of a set with a sample.
func writeSampledScript(name string, spec *testset.Sample) error {
	g, err := loadGrammar()
	if err != nil {
		return err
	}
	if spec.Fill != "" {
		fill, err := testset.ReadSlots(filepath.Join(*commands, "testdata", spec.Fill))
		if err != nil {
			return err
		}
		for slot, words := range fill {
			g.Slots[slot] = append(g.Slots[slot], words...)
		}
	}
	vocab := spec.Vocabulary
	if vocab == "" {
		vocab = "awake"
	}
	noDrop := base.Default()
	noDrop.Drop = ""
	m, err := grammar.NewMatcher(noDrop, g.Vocabulary(vocab, noDrop))
	if err != nil {
		return err
	}
	parser, err := vocabulary.NewParser(g, base.Default(), vocab)
	if err != nil {
		return err
	}
	r := rand.New(rand.NewSource(*seed))
	slots := make([]string, 0, len(spec.Entries))
	for slot := range spec.Entries {
		slots = append(slots, slot)
	}
	sort.Strings(slots)
	var phrases []string
	for _, slot := range slots {
		entries := spec.Entries[slot]
		if len(entries) == 0 {
			entries = g.Slots[slot]
		}
		for _, e := range entries {
			for range spec.PerEntry {
				p, ok := m.Sample(r, slot, e)
				if !ok {
					return fmt.Errorf("%s script: no phrase says %s %q", name, slot, e)
				}
				phrases = append(phrases, p)
			}
		}
	}
	r.Shuffle(len(phrases), func(i, j int) { phrases[i], phrases[j] = phrases[j], phrases[i] })
	var cmds []testset.Command
	for _, p := range phrases {
		if _, ok := parser.Parse(p); !ok {
			return fmt.Errorf("%s script: %q is not a command", name, p)
		}
		cmds = append(cmds, testset.Command{ID: len(cmds) + 1, Text: p, Vocabulary: vocab})
	}
	data, err := json.MarshalIndent(testset.Script{Seed: *seed, Commands: cmds}, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(*commands, "testdata", name+"-script.json"), append(data, '\n'), 0o644)
}

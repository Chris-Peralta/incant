package grammar_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/testset"
)

// TestExportedVocabularyIsEquivalent compares the vocabulary file with
// the one phony exports (tools/phony-export.sh), named by
// VOXMACS_EXPORTED_VOCABULARY: every vocabulary's graph accepts the same
// phrases, and both matchers match every phrase of the set scripts and
// the conformance cases alike, with the runtime slots measurements use.
func TestExportedVocabularyIsEquivalent(t *testing.T) {
	exported := os.Getenv("VOXMACS_EXPORTED_VOCABULARY")
	if exported == "" {
		t.Skip("VOXMACS_EXPORTED_VOCABULARY is not set")
	}
	root := filepath.Join("..", "..", "..")
	load := func(path string) *grammar.File {
		f, err := grammar.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		emacs, err := testset.ReadLines(filepath.Join(root, "testdata", "emacs-commands.txt"))
		if err != nil {
			t.Fatal(err)
		}
		f.Slots["emacs"] = emacs
		fill, err := testset.ReadSlots(filepath.Join(root, "testdata", "mode-words.json"))
		if err != nil {
			t.Fatal(err)
		}
		for slot, words := range fill {
			f.Slots[slot] = append(f.Slots[slot], words...)
		}
		return f
	}
	committed, fresh := load(filepath.Join(root, "grammar", "vocabulary.json")), load(exported)

	phrases := map[string][]string{}
	scripts, err := filepath.Glob(filepath.Join(root, "testdata", "*-script.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range scripts {
		s, err := testset.ReadScript(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range s.Commands {
			phrases[c.Vocabulary] = append(phrases[c.Vocabulary], c.Text)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "grammar", "conformance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var conf struct {
		Cases []struct{ Vocabulary, Input string } `json:"cases"`
	}
	if err := json.Unmarshal(data, &conf); err != nil {
		t.Fatal(err)
	}
	for _, c := range conf.Cases {
		phrases[c.Vocabulary] = append(phrases[c.Vocabulary], c.Input)
	}

	for _, vocab := range []string{"awake", "code", "dictation", "mixed", "mixed-code", "asleep"} {
		ma, err := grammar.NewMatcher(committed.Vocabulary(vocab, committed.Wake.Phrase))
		if err != nil {
			t.Fatal(err)
		}
		mb, err := grammar.NewMatcher(fresh.Vocabulary(vocab, fresh.Wake.Phrase))
		if err != nil {
			t.Fatal(err)
		}
		if err := grammar.SameGraph(ma.Graph(), mb.Graph()); err != nil {
			t.Errorf("%s: %v", vocab, err)
		}
		for _, p := range phrases[vocab] {
			a, okA := ma.Match(p)
			b, okB := mb.Match(p)
			if okA != okB || !reflect.DeepEqual(a, b) {
				t.Errorf("%s %q: %v %+v, exported %v %+v", vocab, p, okA, a, okB, b)
			}
		}
		t.Logf("%s: same graph, %d phrases matched alike", vocab, len(phrases[vocab]))
	}
}

// TestSameGraphFindsADifference checks the comparison is not vacuous.
func TestSameGraphFindsADifference(t *testing.T) {
	g := func(templates ...string) *grammar.Graph {
		m, err := grammar.NewMatcher(grammar.Grammar{Slots: map[string][]string{"x": {"air", "bomb"}}, Templates: templates})
		if err != nil {
			t.Fatal(err)
		}
		return m.Graph()
	}
	if err := grammar.SameGraph(g("take <x>", "chuck <x>"), g("chuck <x>", "take <x>")); err != nil {
		t.Errorf("same phrases: %v", err)
	}
	if err := grammar.SameGraph(g("take <x>"), g("take <x>", "take <x> <x>")); err == nil {
		t.Error("different phrases compared equal")
	}
	if err := grammar.SameGraph(g("take <x>"), g("take <x>", "<text>")); err == nil {
		t.Error("free words compared equal")
	}
}

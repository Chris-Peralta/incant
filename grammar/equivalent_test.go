package grammar_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"voxmacs/helper/base"
	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/testset"
)

// TestExportedVocabularyIsEquivalent compares the vocabulary file with
// the one phony exports (tools/phony-export.sh), named by
// VOXMACS_EXPORTED_VOCABULARY: every vocabulary's graph accepts the same
// phrases, and both matchers match every phrase of the set scripts and
// the conformance cases alike, with the runtime slots measurements use.
func TestExportedVocabularyIsEquivalent(t *testing.T) {
	t.Parallel()
	exported := os.Getenv("VOXMACS_EXPORTED_VOCABULARY")
	if exported == "" {
		t.Skip("VOXMACS_EXPORTED_VOCABULARY is not set")
	}
	root := testset.TomeFile(t)
	a, errA := os.ReadFile(exported)
	b, errB := os.ReadFile(filepath.Join(root, "grammar", "vocabulary.json"))
	if errA == nil && errB == nil && bytes.Equal(a, b) {
		t.Skip("the export is the committed file")
	}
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

	for _, vocab := range []string{"awake", "code", "dictation", "mixed", "mixed-code"} {
		ma, err := grammar.NewMatcher(base.Default(), committed.Vocabulary(vocab, base.Default()))
		if err != nil {
			t.Fatal(err)
		}
		mb, err := grammar.NewMatcher(base.Default(), fresh.Vocabulary(vocab, base.Default()))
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
		m, err := grammar.NewMatcher(grammar.Base{}, grammar.Grammar{Schema: grammar.SchemaVersion,
			Lists: map[string][]grammar.Entry{"x": grammar.Words("air", "bomb")}, Templates: grammar.Templates(grammar.ChainAlone, templates...)})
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

// TestEmacsSendsTheVocabularyFile compares the grammar Emacs sends for
// each vocabulary (tools/emacs-grammars.sh, named by
// VOXMACS_EMACS_GRAMMARS) with the one the vocabulary file gives the
// measurement tools, key for key.
func TestEmacsSendsTheVocabularyFile(t *testing.T) {
	path := os.Getenv("VOXMACS_EMACS_GRAMMARS")
	if path == "" {
		t.Skip("VOXMACS_EMACS_GRAMMARS is not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(data, &sent); err != nil {
		t.Fatal(err)
	}
	sameAsFile(t, sent, testset.TomeFile(t, "grammar", "vocabulary.json"))
}

// TestFixtureAwakeIsItsFile checks the awake grammar the smoke test
// sends, which Emacs wrote, is the fixture file's.
func TestFixtureAwakeIsItsFile(t *testing.T) {
	data, err := os.ReadFile(testset.Fixture("awake.json"))
	if err != nil {
		t.Fatal(err)
	}
	var params struct {
		Name    string          `json:"name"`
		Grammar json.RawMessage `json:"grammar"`
	}
	if err := json.Unmarshal(data, &params); err != nil {
		t.Fatal(err)
	}
	sameAsFile(t, map[string]json.RawMessage{params.Name: params.Grammar}, testset.Fixture("vocabulary.json"))
}

// sameAsFile compares each grammar sent, by vocabulary, with the one the
// vocabulary file at path gives, key for key.
func sameAsFile(t *testing.T, sent map[string]json.RawMessage, path string) {
	t.Helper()
	f, err := grammar.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	generic := func(v any) any {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var out any
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for name, g := range sent {
		var got grammar.Grammar
		if err := json.Unmarshal(g, &got); err != nil {
			t.Fatal(err)
		}
		if err := got.Check(base.Default()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		want := f.Vocabulary(name, base.Default())
		gotJSON, wantJSON := generic(got).(map[string]any), generic(want).(map[string]any)
		for k := range mergeKeys(gotJSON, wantJSON) {
			if !reflect.DeepEqual(gotJSON[k], wantJSON[k]) {
				t.Errorf("%s: %s differs:\nEmacs %v\nfile  %v", name, k, gotJSON[k], wantJSON[k])
			}
		}
	}
}

func mergeKeys(a, b map[string]any) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

package grammar_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/fixture"
	"github.com/Chris-Peralta/incant/vocabulary"
)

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

// TestFixtureAwakeIsItsFile checks the awake grammar the smoke test
// sends, which Emacs wrote, is the fixture file's.
func TestFixtureAwakeIsItsFile(t *testing.T) {
	data, err := os.ReadFile(fixture.Path("awake.json"))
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
	sameAsFile(t, map[string]json.RawMessage{params.Name: params.Grammar}, fixture.Path("vocabulary.json"))
}

// sameAsFile compares each grammar sent, by vocabulary, with the one the
// vocabulary file at path gives, key for key.
func sameAsFile(t *testing.T, sent map[string]json.RawMessage, path string) {
	t.Helper()
	f, err := vocabulary.Load(path)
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

package grammar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// shipped is the shipped base, read from disk since its package imports
// this one.
func shipped(t testing.TB) Base {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "base", "base.json"))
	if err != nil {
		t.Fatal(err)
	}
	var b Base
	if err := json.Unmarshal(data, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

// plain is a grammar of lists of plain words, rules without ids and
// templates whose ids are their text, each alone.
func plain(lists, rules map[string][]string, templates ...string) Grammar {
	g := Grammar{Schema: SchemaVersion, Templates: Templates(ChainAlone, templates...),
		Lists: map[string][]Entry{}, Rules: map[string][]Alternative{}}
	for n, ws := range lists {
		g.Lists[n] = Words(ws...)
	}
	for n, alts := range rules {
		g.Rules[n] = Alternatives(alts...)
	}
	return g
}

// chained is g with its templates chained, those of ends ending a chain
// and a bare <text> alone.
func chained(g Grammar, ends ...string) Grammar {
	for i, t := range g.Templates {
		switch {
		case t.Text == "<"+FreeSlot+">":
		case slices.Contains(ends, t.Text):
			g.Templates[i].Chain = ChainEnd
		default:
			g.Templates[i].Chain = ""
		}
	}
	return g
}

func TestOptionalAndNestedTemplates(t *testing.T) {
	m, err := NewMatcher(Base{}, plain(map[string][]string{"x": {"a", "b"}}, nil, "go [<x> [now]] home"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"go a home", "go a now home", "go b home", "go b now home", "go home"}
	got := m.Phrases()
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestRulesBindInSpokenOrder(t *testing.T) {
	m, err := NewMatcher(Base{}, plain(map[string][]string{"letter": {"air", "bomb"}, "color": {"red"}},
		map[string][]string{"target": {"[<color>] <letter>"}}, "swap <target> with <target>"))
	if err != nil {
		t.Fatal(err)
	}
	said, ok := m.Parse("swap red air with bomb")
	if !ok {
		t.Fatal("swap red air with bomb rejected")
	}
	values := said[0].Command.Values
	rule := func(capture string) map[string]any { r, _ := values[capture].(Rule); return r.Values }
	if got := []map[string]any{rule("target_1"), rule("target_2")}; !reflect.DeepEqual(got,
		[]map[string]any{{"color": "red", "letter": "air"}, {"letter": "bomb"}}) {
		t.Fatalf("got %+v", values)
	}
	if _, ok := m.Match("swap red air with"); ok {
		t.Error("accepted a missing second target")
	}
}

func TestRecursiveRuleIsAnError(t *testing.T) {
	_, err := NewMatcher(Base{}, plain(nil, map[string][]string{"a": {"x <b>"}, "b": {"y [<a>]"}}, "<a>"))
	if err == nil {
		t.Fatal("want an error")
	}
}

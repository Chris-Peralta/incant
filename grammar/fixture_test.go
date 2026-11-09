package grammar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func repoFile(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "grammar", name)
}

func TestConformance(t *testing.T) {
	f, err := Load(repoFile(t, "vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(repoFile(t, "conformance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var conf struct {
		RuntimeSlots map[string][]string `json:"runtime_slots"`
		Cases        []struct {
			Vocabulary string   `json:"vocabulary"`
			Input      string   `json:"input"`
			Expect     *Command `json:"expect"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &conf); err != nil {
		t.Fatal(err)
	}
	for name, words := range conf.RuntimeSlots {
		f.Slots[name] = words
	}
	parsers := map[string]*Parser{}
	for _, c := range conf.Cases {
		p, ok := parsers[c.Vocabulary]
		if !ok {
			p, err = NewParser(f, c.Vocabulary, f.Wake.Phrase)
			if err != nil {
				t.Fatal(err)
			}
			parsers[c.Vocabulary] = p
		}
		got, ok := p.Parse(c.Input)
		switch {
		case c.Expect == nil && ok:
			t.Errorf("%s %q: want rejection, got %+v", c.Vocabulary, c.Input, got)
		case c.Expect != nil && !ok:
			t.Errorf("%s %q: want %+v, got rejection", c.Vocabulary, c.Input, *c.Expect)
		case c.Expect != nil && got != *c.Expect:
			t.Errorf("%s %q: want %+v, got %+v", c.Vocabulary, c.Input, *c.Expect, got)
		}
	}
}

func TestVocabularyWordsAreDistinct(t *testing.T) {
	f, err := Load(repoFile(t, "vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	owner := map[string]string{}
	claim := func(word, by string) {
		if prev, ok := owner[word]; ok {
			t.Errorf("word %q used by both %s and %s", word, prev, by)
		}
		owner[word] = by
	}
	for slot, words := range f.Slots {
		for _, w := range words {
			claim(w, slot)
		}
	}
	for name, w := range f.Commands {
		claim(w, name)
	}
	if len(f.Slots["letter"]) != 26 || len(f.Letters) != 26 {
		t.Errorf("want 26 letter words, got %d slot words and %d mappings", len(f.Slots["letter"]), len(f.Letters))
	}
}

func TestOptionalAndNestedTemplates(t *testing.T) {
	m, err := NewMatcher(map[string][]string{"x": {"a", "b"}}, []string{"go [<x> [now]] home"})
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

package meanings_test

import (
	"math/rand"
	"strings"
	"testing"

	"voxmacs/helper/base"
	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/meanings"
	"voxmacs/helper/internal/testset"
)

func repoFile(name string) string { return testset.Fixture(name) }

func vocabulary(t *testing.T) *grammar.File {
	t.Helper()
	f, err := grammar.Load(repoFile("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestChainNeedsEveryCommandToNameSomething(t *testing.T) {
	f := vocabulary(t)
	f.Templates["awake"] = append(f.Templates["awake"], "hello there")
	p, err := meanings.NewParser(f, base.Default(), "awake")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Parse("chuck air then press bomb"); !ok {
		t.Error("chain of named commands rejected")
	}
	if got, ok := p.Parse("chuck air then hello there"); ok {
		t.Errorf("chain ending in an unnamed command: got %+v, want rejection", got)
	}
}

func TestSampledPhrasesSayTheEntry(t *testing.T) {
	f := vocabulary(t)
	f.Slots["snippet"] = []string{"loop"}
	noDrop := base.Default()
	noDrop.Drop = ""
	m, err := grammar.NewMatcher(noDrop, f.Vocabulary("code", noDrop))
	if err != nil {
		t.Fatal(err)
	}
	p, err := meanings.NewParser(f, base.Default(), "code")
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewSource(1))
	for _, slot := range []string{"lookup", "action", "snippet", "codescope", "rowcommand"} {
		for _, e := range f.Slots[slot] {
			for range 5 {
				phrase, ok := m.Sample(r, slot, e)
				if !ok {
					t.Fatalf("no phrase says %s %q", slot, e)
				}
				if _, ok := p.Parse(phrase); !ok || !strings.Contains(" "+phrase+" ", " "+e+" ") {
					t.Errorf("%s %q: sampled %q", slot, e, phrase)
				}
			}
		}
	}
	if phrase, ok := m.Sample(r, "customcommand", "git stage"); !ok || phrase != "git stage" {
		t.Errorf("sampled %q for a runtime slot's entry", phrase)
	}
	if phrase, ok := m.Sample(r, grammar.Literal("funky"), "funky"); !ok || !strings.HasPrefix(phrase, "funky ") {
		t.Errorf("sampled %q for a literal", phrase)
	}
	if _, ok := m.Sample(r, "no such slot", "anything"); ok {
		t.Error("sampled a slot no template names")
	}
}

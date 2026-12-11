package meanings_test

import (
	"encoding/json"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"voxmacs/helper/base"
	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/meanings"
)

func repoFile(name string) string { return filepath.Join("..", "..", "..", "grammar", name) }

func vocabulary(t *testing.T) *grammar.File {
	t.Helper()
	f, err := grammar.Load(repoFile("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// fieldKeys are the keys of a conformance expectation that are fields;
// the rest but the action and command are the targets', which voxmacs
// reads.
var fieldKeys = []string{"position", "name", "snippet", "formatter", "text", "language", "count", "keys", "unit"}

type expected map[string]any

// reading is the part of an expectation meanings/1 gives: the action or
// command, the fields filled, and how many targets.
func (e expected) reading() (action, command string, fields []string, targets int) {
	action, _ = e["action"].(string)
	command, _ = e["command"].(string)
	for _, k := range fieldKeys {
		if _, ok := e[k]; ok {
			fields = append(fields, k)
		}
	}
	if action != "" {
		targets = 1
		if _, ok := e["destination"]; ok {
			targets = 2
		}
	}
	slices.Sort(fields)
	return action, command, fields, targets
}

func TestConformance(t *testing.T) {
	f := vocabulary(t)
	data, err := os.ReadFile(repoFile("conformance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var conf struct {
		RuntimeSlots map[string][]string `json:"runtime_slots"`
		Cases        []struct {
			Vocabulary string              `json:"vocabulary"`
			Slots      map[string][]string `json:"slots"` // runtime slots of this case alone
			Input      string              `json:"input"`
			Expect     expected            `json:"expect"`
			Then       []expected          `json:"then"`
			State      string              `json:"state"`   // the state the words change the engine to
			Dropped    bool                `json:"dropped"` // the drop phrase threw the utterance away
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &conf); err != nil {
		t.Fatal(err)
	}
	for name, words := range conf.RuntimeSlots {
		f.Slots[name] = words
	}
	b := base.Default()
	for _, c := range conf.Cases {
		g := *f
		g.Slots = maps.Clone(f.Slots)
		maps.Copy(g.Slots, c.Slots)
		if c.Vocabulary == "asleep" {
			m, err := grammar.NewAsleep(b)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := m.Parse(c.Input); ok != (c.State == "awake") || c.Expect != nil {
				t.Errorf("asleep %q: woke %v, want state %q", c.Input, ok, c.State)
			}
			continue
		}
		vocab := g.Vocabulary(c.Vocabulary, b)
		m, err := grammar.NewMatcher(b, vocab)
		if err != nil {
			t.Fatal(err)
		}
		ms, err := meanings.Read(vocab.Data[grammar.DataKey(meanings.Name)])
		if err != nil {
			t.Fatal(err)
		}
		said, ok := m.Parse(c.Input)
		dropped := ok && len(said) == 1 && said[0].Command.ID == grammar.DropID && said[0].Command.Grammar == ""
		if dropped != c.Dropped {
			t.Errorf("%s %q: dropped %v, want %v", c.Vocabulary, c.Input, dropped, c.Dropped)
		}
		if dropped {
			continue
		}
		said, sleep := grammar.Sleeps(said)
		if ok && sleep != (c.State == "asleep") {
			t.Errorf("%s %q: sleeps %v, want state %q", c.Vocabulary, c.Input, sleep, c.State)
		}
		if len(said) == 0 && c.Expect == nil {
			ok = false
		}
		var got []meanings.Meaning
		for _, s := range said {
			r, named := ms.Of(s)
			if !named {
				ok = false
			}
			got = append(got, r)
		}
		want := append([]expected{c.Expect}, c.Then...)
		switch {
		case c.Expect == nil && ok:
			t.Errorf("%s %q: want rejection, got %+v", c.Vocabulary, c.Input, got)
		case c.Expect != nil && !ok:
			t.Errorf("%s %q: want %v, got rejection", c.Vocabulary, c.Input, c.Expect)
		case c.Expect != nil && len(got) != len(want):
			t.Errorf("%s %q: want %d commands, got %+v", c.Vocabulary, c.Input, len(want), got)
		case c.Expect != nil:
			for i, w := range want {
				action, command, fields, targets := w.reading()
				g := got[i]
				gotFields := slices.Sorted(maps.Keys(g.Fields))
				// An action without a target is at the cursor, as one with "this".
				if g.Action != action || action == "" && g.Command != command ||
					len(gotFields)+len(fields) > 0 && !reflect.DeepEqual(gotFields, fields) ||
					len(g.Targets) != targets && !(targets == 1 && len(g.Targets) == 0) {
					t.Errorf("%s %q, command %d: want %v, got %+v", c.Vocabulary, c.Input, i+1, w, g)
				}
			}
		}
	}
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

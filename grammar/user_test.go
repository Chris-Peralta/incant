package grammar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// accepts is whether g takes words from state s.
func accepts(g *Graph, s int, words []string) bool {
	if len(words) == 0 {
		return g.Final[s]
	}
	if t, ok := g.Next[s][words[0]]; ok && accepts(g, t, words[1:]) {
		return true
	}
	if t, ok := g.Next[s][AnyWord]; ok && accepts(g, t, words[1:]) {
		return true
	}
	if t, ok := g.Next[s][AnyWords]; ok {
		for i := 1; i <= len(words); i++ {
			if accepts(g, t, words[i:]) {
				return true
			}
		}
	}
	return g.Free[s]
}

// TestUserRules reads what Emacs sends for the user's phony rules of its
// tests (testdata/user-rules.json): rules built on others, repeats,
// open rules and many alternatives.
func TestUserRules(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "user-rules.json"))
	if err != nil {
		t.Fatal(err)
	}
	var g Grammar
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	m, err := NewMatcher(g)
	if err != nil {
		t.Fatal(err)
	}
	graph := m.Graph()
	ticks := func(n int) string { return strings.TrimSpace(strings.Repeat(" tick", n)) }
	for phrase, want := range map[string]bool{
		"greet sue ellen":             true,
		"twice greet bob":             true,
		"stars twenty three":          true,
		"stars one hundred and five":  true,
		"stars":                       false,
		"plant apple":                 true,
		"plant pear tree":             true,
		"plant pear":                  false,
		"many h g f e":                true,
		"many h g f":                  false,
		"ticks " + ticks(1):           true,
		"ticks " + ticks(8):           true,
		"ticks " + ticks(20):          true,
		"pause now":                   true,
		"pause " + ticks(8) + " now":  true,
		"pause " + ticks(20) + " now": true,
		"echo banana twice":           true,
		"echo banana":                 false,
		"hunt the cat backward":       true,
		"hunt backward":               false,
		"maybe done":                  true,
		"maybe the cat done":          true,
		"ring call sue please":        true,
		"ring nobody please":          true,
		"ring call please":            false,
	} {
		if _, ok := m.Match(phrase); ok != want {
			t.Errorf("Match(%q) = %v, want %v", phrase, ok, want)
		}
		if got := accepts(graph, 0, strings.Fields(phrase)); got != want {
			t.Errorf("graph accepts %q = %v, want %v", phrase, got, want)
		}
	}
}

func TestWildcardSlots(t *testing.T) {
	m, err := NewMatcher(Grammar{
		Slots:     map[string][]string{"letter": {"air", "bomb"}},
		Templates: []string{"word <word>", "seek <text> backward", "seek <letter> backward", "<word> twice"},
		Chain:     &Chain{Separator: "then"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for phrase, want := range map[string]string{
		"word banana":                "word",
		"seek hello there backward":  "text",
		"seek air backward":          "letter",
		"banana twice":               "word",
		"word banana then word pear": "word",
	} {
		got, ok := m.Match(phrase)
		if !ok {
			t.Errorf("Match(%q) failed", phrase)
			continue
		}
		if _, bound := got.Slots[want]; !bound {
			t.Errorf("Match(%q) bound %v, want %s", phrase, got.Slots, want)
		}
	}
	for _, phrase := range []string{"word", "word banana apple", "seek backward", "twice"} {
		if _, ok := m.Match(phrase); ok {
			t.Errorf("Match(%q) accepted", phrase)
		}
	}
}

// TestFreeWordsAnywhere covers what phony's rules say as Talon does:
// free words in optional parts and rules, and repeats without a limit.
func TestFreeWordsAnywhere(t *testing.T) {
	m, err := NewMatcher(Grammar{
		Slots: map[string][]string{"letter": {"air", "bomb"}},
		Rules: map[string][]string{"name": {"call <text>", "<letter>"}, "pair": {"<letter> <letter>"}, "maybe": {"[tick]"}},
		Templates: []string{"go [<text>] now", "greet <name> please", "tap tick+", "spell <letter>+ done",
			"swap <pair>+", "<text> twice", "tock <maybe>+ end"},
	})
	if err != nil {
		t.Fatal(err)
	}
	graph := m.Graph()
	for phrase, want := range map[string]bool{
		"go now":                             true,
		"go up the hill now":                 true,
		"greet call sue ellen please":        true,
		"greet air please":                   true,
		"greet please":                       false,
		"tap tick":                           true,
		"tap " + strings.Repeat("tick ", 20): true,
		"tap":                                false,
		"spell air bomb air bomb air bomb air bomb air done": true,
		"spell done":             false,
		"swap air bomb bomb air": true,
		"swap air bomb bomb":     false,
		"la la twice":            true,
		"tock end":               true,
		"tock tick tick end":     true,
		"tock tick tock end":     false,
	} {
		if _, ok := m.Match(phrase); ok != want {
			t.Errorf("Match(%q) = %v, want %v", phrase, ok, want)
		}
		if got := accepts(graph, 0, strings.Fields(phrase)); got != want {
			t.Errorf("graph accepts %q = %v, want %v", phrase, got, want)
		}
	}
	got, _ := m.Match("spell air bomb done")
	if len(got.Bindings) != 2 || got.Bindings[1].Value != "bomb" {
		t.Errorf("spell air bomb done bound %v, want each letter", got.Bindings)
	}
}

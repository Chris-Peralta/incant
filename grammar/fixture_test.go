package grammar

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func repoFile(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "grammar", name)
}

// shipped is the shipped base, read from disk since its package imports
// this one.
func shipped(t testing.TB) Base {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "base", "base.json"))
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
			Vocabulary string              `json:"vocabulary"`
			Slots      map[string][]string `json:"slots"` // runtime slots of this case alone
			Input      string              `json:"input"`
			Expect     *Command            `json:"expect"` // only its command or action; Elisp checks the rest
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
		if !ok || c.Slots != nil {
			g := *f
			g.Slots = maps.Clone(f.Slots)
			maps.Copy(g.Slots, c.Slots)
			p, err = NewParser(&g, shipped(t), c.Vocabulary)
			if err != nil {
				t.Fatal(err)
			}
			if c.Slots == nil {
				parsers[c.Vocabulary] = p
			}
		}
		got, ok := p.Parse(c.Input)
		switch {
		case c.Expect == nil && ok:
			t.Errorf("%s %q: want rejection, got %+v", c.Vocabulary, c.Input, got)
		case c.Expect != nil && !ok:
			t.Errorf("%s %q: want %+v, got rejection", c.Vocabulary, c.Input, *c.Expect)
		case c.Expect != nil && !reflect.DeepEqual(got, *c.Expect):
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
	// Words in slots that never stand in the same place may be shared: a
	// formatter or a paired symbol only starts a command and a scope
	// never does ("sentence", "round"); a plural only follows a number
	// ("skis"); a line mark is in a target and an arrow key is not
	// ("up"); "inside" is a modifier alone or before "car"; an action
	// only starts a command ("comment", "call"); "capital" is a dictation command
	// and a reformatter after "format"; a row
	// command is said alone and a mark only in a target ("mark"). A
	// command's argument only follows its command word. "wrap" after a
	// snippet is the same action as after a pair. "type" starts a command
	// for a code type and is a scope in a target. "paste" after a
	// formatter types the kill; as an action it starts a command. "funk"
	// starts a command for a function call and is a scope in a target;
	// "dot" alone types "." and before a method calls it.
	pairs := map[[2]string]bool{
		{"formatter", "scope"}: true, {"plural", "scope"}: true, {"codeplural", "codescope"}: true,
		{"pair", "scope"}: true, {"pair", "plural"}: true, {"arrow", "row"}: true, {"side", "modifier"}: true,
		{"action", "codescope"}: true, {"callaction", "codescope"}: true,
		{"{capital}", "reformatter"}: true, {"rowcommand", "mark"}: true,
		{"wrap", "snipwrap"}: true, {"{type}", "codescope"}: true, {"paste", "pasted"}: true,
		{"{funk}", "codescope"}: true, {"{dot}", "symbol"}: true,
	}
	arguments := []string{"vertical", "horizontal", "lineunit", "textunit", "operator", "comparison", "keyword", "codetype",
		"codefunction", "codemethod", "library", "annotation", "exception"}
	shared := func(a, b string) bool {
		return pairs[[2]string{a, b}] || pairs[[2]string{b, a}] || slices.Contains(arguments, a) || slices.Contains(arguments, b)
	}
	claim := func(word, by string) {
		if prev, ok := owner[word]; ok && prev != by && !shared(prev, by) {
			t.Errorf("word %q used by both %s and %s", word, prev, by)
		}
		owner[word] = by
	}
	for slot, words := range f.Slots {
		if slot == "abbreviation" {
			continue // a user's list, only ever after "brief"
		}
		if _, ok := f.Copies[slot]; ok {
			continue
		}
		for _, w := range words {
			claim(w, slot)
		}
	}
	for _, ts := range f.Templates {
		for _, tm := range ts {
			for _, tok := range tokenize(tm) {
				if strings.HasPrefix(tok, "{") {
					claim(tok[1:len(tok)-1], tok)
				}
			}
		}
	}
	if len(f.Slots["letter"]) != 26 || len(f.Letters) != 26 {
		t.Errorf("want 26 letter words, got %d slot words and %d mappings", len(f.Slots["letter"]), len(f.Letters))
	}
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
	got, ok := m.Match("swap red air with bomb")
	want := []Binding{
		{Name: "target", Sub: []Binding{{Name: "color", Value: "red"}, {Name: "letter", Value: "air"}}},
		{Name: "target", Sub: []Binding{{Name: "letter", Value: "bomb"}}},
	}
	if !ok || !reflect.DeepEqual(got.Bindings, want) {
		t.Fatalf("got %+v, %v", got.Bindings, ok)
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

// The word graph the recognizer decodes with must accept what the
// parser accepts, and nothing else.
func TestGraphAcceptsExactlyTheParsedPhrases(t *testing.T) {
	f, err := Load(repoFile(t, "vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.Slots["emacs"] = []string{"save buffer", "save some buffers"}
	for _, vocab := range []string{"awake", "code", "dictation", "mixed-code"} {
		m, err := NewMatcher(shipped(t), f.Vocabulary(vocab, shipped(t)))
		if err != nil {
			t.Fatal(err)
		}
		g := m.Graph()
		// free: the phrase ends in dictation, -1 in one the ender can end,
		// -2 in another. A link state may also go on as the command start.
		accepts := func(text string) (final, free bool) {
			states := []int{0}
			for _, w := range strings.Fields(text) {
				var next []int
				add := func(t int) {
					if !slices.Contains(next, t) {
						next = append(next, t)
					}
				}
				for _, s := range states {
					if s < 0 {
						add(s)
						if s == -1 {
							if t, ok := g.Next[g.Ender][w]; ok {
								add(t)
							}
						}
						continue
					}
					if g.Free[s] {
						add(-2)
						if g.Endable[s] {
							add(-1)
						}
					}
					from := []int{s}
					if g.Link[s] {
						from = append(from, g.Command)
					}
					for _, f := range from {
						if t, ok := g.Next[f][w]; ok {
							add(t)
						}
					}
				}
				if states = next; len(states) == 0 {
					return false, false
				}
			}
			return slices.ContainsFunc(states, func(s int) bool { return s >= 0 && g.Final[s] }),
				slices.ContainsFunc(states, func(s int) bool { return s < 0 })
		}
		for _, text := range []string{
			"chuck air", "bring red bomb after blue cap", "swap this with that", "move air before bomb",
			"run save some buffers", "say hello world", "pour this",
			"bring air", "bring air after", "swap air", "chuck air to bomb", "run save", "say",
			"take air past red bomb", "chuck past bomb", "chuck tail", "take air past", "take past",
			"take inside round air", "take second last token", "chuck next line", "post end of block",
			"take air until bomb", "take pair box curly diamond", "take grand", "take first",
			"take every line", "chuck third previous char that",
			"take funk name funk name funk name air", "take funk name funk name funk name funk air",
			"take funk funk funk", "take funk funk funk funk", "take class name params if state",
			"take full line", "take full", "take if", "take air slice bomb", "bring air after its line",
			"force c plus plus", "force c lang", "force c", "force", "clear language mode", "clear language", "place funk air",
			"chuck tags air", "take start tag", "take start", "take sub sub section", "take sub paragraph", "take sub", "take trim left paint",
			"take escaped round", "take escaped",
			"take three lines", "take three lines backward", "take funk backward", "take first two lines", "take lines",
			"take row five past ten", "take up three until down two", "take long row one hundred five", "take row",
			"number zero five", "three times", "repeat that four times", "twice", "times",
			"take air cancel cancel", "cancel cancel", "take air cancel", "say hello cancel cancel",
			"command mode", "dictation mode", "the cat sat", "capital", "capital that", "go up three lines", "go up",
			"spell that air bomb", "spell that", "escape command mode", "formatted snake hello there",
			"recent repeat two", "copy to vocabulary as kubernetes", "select left two words",
			"chuck air then take bomb", "chuck air take bomb", "chuck air then", "then chuck air",
			"pour this say hello then", "say hello then chuck air", "chuck air sleep now", "sleep now chuck air",
			"take air then chuck bomb cancel cancel", "chuck air cancel cancel take bomb", "chuck air the cat sat",
			"take air past bomb then chuck line", "run save buffer then press enter", "wake up", "chuck air wake up",
			"say hello over take air", "say hello over air", "say hello over", "say hello over take air cancel cancel",
			"chuck air say one over say two over take bomb", "say game over now over take air", "hello over take air",
		} {
			parsed, ok := m.Match(text)
			final, free := accepts(text)
			dictated := len(parsed.Spans) > 0 && parsed.Spans[len(parsed.Spans)-1][1] == len(strings.Fields(text))
			if ok != (final || free) || ok && (dictated == final || dictated && !free) {
				t.Errorf("%s %q: parser %v, graph final %v free %v", vocab, text, ok, final, free)
			}
		}
		if vocab == "code" {
			for _, text := range []string{"bring funk air to line this", "swap line with funk", "clone statement"} {
				if final, _ := accepts(text); !final {
					t.Errorf("%s %q: graph rejects", vocab, text)
				}
			}
		}
	}
}

func TestRedictatedReplacesEachDictationBetweenEnders(t *testing.T) {
	f, err := Load(repoFile(t, "vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewMatcher(shipped(t), f.Vocabulary("awake", shipped(t)))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ graph, heard, want string }{
		{"say hello world", "zay hello word", "say hello word"},
		{"say game over", "say game over", "say game over"},
		{"snake game over screen", "snake game over scream", "snake game over scream"},
		{"snake hello world over take air", "snake hello word over take air", "snake hello word over take air"},
		{"say game over cow over take air", "say game over now over take air", "say game over now over take air"},
		{"say one over say two over take bomb", "say won over say too over take bomb", "say won over say too over take bomb"},
		{"chuck air say one over take bomb", "chuck air say won over take bomb", "chuck air say won over take bomb"},
		{"say one over camel fetch data", "say won over camelfetch data", "say won over camel fetch data"},
		{"say hello over take air cancel cancel", "say hollow over take air cancel cancel", "say hollow over take air cancel cancel"},
		{"snake hello world over take air", "snake hello word over take error", "snake hello word over take air"},
		{"say game over cow over take air", "say game over now over take error", "say game over now over take air"},
		{"snake hello world over take air", "snake hello word take air", "snake hello world over take air"},
		{"say one over take air say hello world", "say won over take say hello world", "say one over take air say hello world"},
		{"paste after visible row zero say hello", "paste after visible row 0 say hollow", "paste after visible row zero say hollow"},
		{"f four say hello", "f4 say hollow", "f four say hollow"},
		{"tutorial seventy say hello", "tutorial 70 say hollow", "tutorial seventy say hollow"},
		{"macro stop say hello", "macrostop say hollow", "macro stop say hollow"},
		{"say one over tutorial seventy say two", "say won over tutorial 70 say too", "say won over tutorial seventy say too"},
	} {
		match, ok := m.Match(c.graph)
		if !ok {
			t.Fatalf("%q does not parse", c.graph)
		}
		if got, ok := m.Redictated(match, strings.Fields(c.heard)); !ok || got != c.want {
			t.Errorf("%q heard as %q: got %q, %v, want %q", c.graph, c.heard, got, ok, c.want)
		}
	}
	for _, c := range []struct{ graph, heard string }{
		{"say hello", "hey there hello"},
		{"say hello", "say"},
		{"say hello", "12 hello"},
	} {
		match, _ := m.Match(c.graph)
		if got, ok := m.Redictated(match, strings.Fields(c.heard)); ok {
			t.Errorf("%q heard as %q: got %q, want rejection", c.graph, c.heard, got)
		}
	}
}

func TestChainNeedsEveryCommandToNameSomething(t *testing.T) {
	f, err := Load(repoFile(t, "vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.Templates["awake"] = append(f.Templates["awake"], "hello there")
	p, err := NewParser(f, shipped(t), "awake")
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

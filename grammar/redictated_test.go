package grammar_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
)

func TestCommandsKeepTheirWordsWhenOnlyEarlierFreeWordsAreHeardDifferently(t *testing.T) {
	m, err := grammar.NewMatcher(base.Default(), grammar.Grammar{Schema: grammar.SchemaVersion,
		Rules: map[string][]grammar.Alternative{
			"prose": {{Text: "<text> [<part>+]"}, {Text: "<part>+"}},
			"part":  {{Text: "graft <letter> [<text>]"}},
		},
		Templates: []grammar.Template{
			{ID: "note", Text: "note <prose>"},
			{ID: "copy", Text: "copy this"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		graph, heard string
		ok           bool
	}{
		{"note grafana then note foo bar", "note graph anna than note foo bar", true},
		{"copy this note grafana then note foo bar", "copy this note graph anna than note foo bar", true},
		// Speech that does not start as the commands do is no dictation.
		{"note grafana then note foo bar", "hey there graph anna than note foo bar", false},
		{"note grafana then note foo bar", "note", false},
		{"copy this note foo bar", "copy that thing foo bar", false},
		// Nor is speech without the words between the free ones.
		{"note grafana then copy this note foo bar", "note graph anna than copy this note foo bar", true},
		{"note grafana then copy this note foo bar", "note i was thinking about dinner", false},
	} {
		match, ok := m.Match(c.graph)
		if !ok {
			t.Fatalf("%q does not parse", c.graph)
		}
		got, ok := m.Redictated(match, strings.Fields(c.heard))
		if ok != c.ok || ok && got != c.graph {
			t.Errorf("%q heard as %q: got %q, %v, want its own words: %v", c.graph, c.heard, got, ok, c.ok)
		}
	}
}

func TestRedictatedWordsRunNoOtherCommand(t *testing.T) {
	b := base.Default()
	m, err := grammar.NewMatcher(b, grammar.Grammar{Schema: grammar.SchemaVersion,
		Rules: map[string][]grammar.Alternative{"prose": {{Text: "<text> [comma]"}, {Text: "comma"}}},
		Templates: []grammar.Template{
			{ID: "note", Text: "note <prose>"},
			{ID: "say", Text: "say <text>"},
			{ID: "copy", Text: "copy this"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ graph, heard, want string }{
		{"note hullo coffee this", "note hello copy this", "note hullo coffee this"},
		{"note hullo word", "note hello " + b.Separator + " copy this", "note hullo word"},
		{"say hullo word", "say hello " + b.Ender + " copy this", "say hullo word"},
		{"note hullo coma", "note hello comma", "note hello comma"},
		{"say hullo coffee this", "say hello copy this", "say hello copy this"},
	} {
		match, ok := m.Match(c.graph)
		if !ok {
			t.Fatalf("%q does not parse", c.graph)
		}
		if got, ok := m.Redictated(match, strings.Fields(c.heard)); !ok || got != c.want {
			t.Errorf("%q heard as %q: got %q, %v, want %q", c.graph, c.heard, got, ok, c.want)
		}
	}
}

func TestFreeWordsOfARuleAreRedictatedWhenItWasSaidAsNothingElse(t *testing.T) {
	b := base.Default()
	m, err := grammar.NewMatcher(b, grammar.Grammar{Schema: grammar.SchemaVersion,
		Rules: map[string][]grammar.Alternative{
			"prose": {{Text: "<text> [<part>+]"}, {Text: "<part>+"}},
			"part":  {{Text: "graft <letter> [<text>]"}},
			"outer": {{Text: "<prose>"}},
			"named": {{Text: "<prose:text>"}},
		},
		Templates: []grammar.Template{
			{ID: "dictate", Text: "<outer>"},
			{ID: "note", Text: "note <prose>"},
			{ID: "jot", Text: "jot <named>"},
			{ID: "pen", Text: "pen <prose:text>"},
			{ID: "say", Text: "say <text> [[please] [now]]"},
			{ID: "ignore", Text: "<text> ignore that"},
			{ID: "copy", Text: "copy this"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ graph, heard, want string }{
		{"hullo word", "hello world", "hello world"},
		{"note hullo word", "note hello world", "note hello world"},
		{"copy this note hullo word", "copy this note hello world", "copy this note hello world"},
		{"jot hullo word", "jot hello world", "jot hello world"},
		{"pen hullo word", "pen hello world", "pen hello world"},
		{"say hullo word", "say hello world", "say hello world"},
		// Said with other words, or before them, they stay.
		{"jot hullo graft air", "12 hello graph tear", "jot hullo graft air"},
		{"pen hullo word " + b.Drop, "12 hello world " + b.Drop, "pen hullo word " + b.Drop},
		{"hullo graft air word", "hello graph tear world", "hullo graft air word"},
		{"graft air word", "graph tear world", "graft air word"},
		{"hullo word ignore that", "hello world ignore that", "hullo word ignore that"},
		{"hullo word then copy this", "hello world then copy this", "hullo word then copy this"},
		{"note hullo word copy this", "12 hello world copy this", "note hullo word copy this"},
		{"note hullo word " + b.Drop, "12 hello world " + b.Drop, "note hullo word " + b.Drop},
	} {
		match, ok := m.Match(c.graph)
		if !ok {
			t.Fatalf("%q does not parse", c.graph)
		}
		if got, ok := m.Redictated(match, strings.Fields(c.heard)); !ok || got != c.want {
			t.Errorf("%q heard as %q: got %q, %v, want %q", c.graph, c.heard, got, ok, c.want)
		}
	}
}

func TestFreeWordsThatEndARuleAreTheTemplatesOwn(t *testing.T) {
	b := base.Default()
	parse := func(jot, pen string) *grammar.Matcher {
		m, err := grammar.NewMatcher(b, grammar.Grammar{Schema: grammar.SchemaVersion,
			Rules: map[string][]grammar.Alternative{
				"prose": {{Text: "<text>"}}, "outer": {{Text: "<prose>"}}, "quoted": {{Text: "quote <text>"}}},
			Templates: []grammar.Template{{ID: "jot", Text: jot}, {ID: "pen", Text: pen}, {ID: "copy", Text: "copy this"}}})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	inRules, inPlace := parse("jot <outer>", "pen <quoted>"), parse("jot <text>", "pen quote <text>")
	if a, b := inRules.Graph(), inPlace.Graph(); len(a.Next) != len(b.Next) || count(a.Free) != count(b.Free) || count(a.Endable) != count(b.Endable) {
		t.Errorf("the graphs differ: %d states and %d", len(a.Next), len(b.Next))
	}
	for _, c := range []struct{ text, heard, want string }{
		{"jot hullo word", "jot hello world", "jot hello world"},
		{"pen quote hullo word", "pen quote hello world", "pen quote hello world"},
		{"jot hullo word over copy this", "jot hello world over copy this", "jot hello world over copy this"},
		{"pen quote hullo over jot word", "pen quote hello over jot world", "pen quote hello over jot world"},
		{"jot hullo copy this", "jot hello copy this", "jot hello copy this"},
	} {
		for i, m := range []*grammar.Matcher{inRules, inPlace} {
			match, ok := m.Match(c.text)
			if !ok {
				t.Fatalf("%q does not parse", c.text)
			}
			if got, ok := m.Redictated(match, strings.Fields(c.heard)); !ok || got != c.want {
				t.Errorf("%q, in a rule %v: got %q, %v, want %q", c.text, i == 0, got, ok, c.want)
			}
		}
		a, _ := inRules.Match(c.text)
		b, _ := inPlace.Match(c.text)
		if !slices.Equal(a.IDs, b.IDs) {
			t.Errorf("%q: %v in a rule, %v in place", c.text, a.IDs, b.IDs)
		}
	}
}

func count(bs []bool) int {
	n := 0
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
}

func TestTheDropPhraseAfterFreeWordsIsNeverRewritten(t *testing.T) {
	b := base.Default()
	for _, jot := range []string{"jot <text>", "jot <prose>"} {
		for _, chain := range []string{"", grammar.ChainAlone} {
			m, err := grammar.NewMatcher(b, grammar.Grammar{Schema: grammar.SchemaVersion,
				Rules:     map[string][]grammar.Alternative{"prose": {{Text: "<text>"}}},
				Templates: []grammar.Template{{ID: "jot", Text: jot, Chain: chain}}})
			if err != nil {
				t.Fatal(err)
			}
			said := "jot hullo " + b.Drop
			match, ok := m.Match(said)
			if !ok {
				t.Fatalf("%q does not parse", said)
			}
			for _, heard := range []string{"jot hello", "jot hello cancel council"} {
				got, ok := m.Redictated(match, strings.Fields(heard))
				if cmds, _ := m.Parse(got); !ok || len(cmds) != 1 || cmds[0].Command.ID != grammar.DropID {
					t.Errorf("%q, chain %q, heard as %q: %q runs %+v", jot, chain, heard, got, cmds)
				}
			}
		}
	}
}

func TestRepeatedFreeWordsAreOneRunOfThem(t *testing.T) {
	long := "jot" + strings.Repeat(" word", 40)
	for _, c := range []struct{ jot, hunt string }{{"jot <text>+", "hunt <text>+ backward"},
		{"jot <prose>+", "hunt <prose>+ backward"}, {"jot <outer>", "hunt <outer> backward"}} {
		m, err := grammar.NewMatcher(base.Default(), grammar.Grammar{Schema: grammar.SchemaVersion,
			Rules:     map[string][]grammar.Alternative{"outer": {{Text: "<prose>+"}}, "prose": {{Text: "<text>"}}},
			Templates: []grammar.Template{{ID: "jot", Text: c.jot}, {ID: "hunt", Text: c.hunt}, {ID: "copy", Text: "copy this"}}})
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{long, "hunt" + strings.Repeat(" word", 40) + " backward"} {
			if match, ok := m.Match(text); !ok || len(match.Commands) != 1 {
				t.Errorf("%q: %v commands, %v", text, len(match.Commands), ok)
			}
		}
		match, _ := m.Match("jot hullo word over copy this")
		if !slices.Equal(match.IDs, []string{"jot", "copy"}) {
			t.Errorf("%q does not end at the ender: %v", c.jot, match.IDs)
		}
		if got, _ := m.Redictated(match, strings.Fields("jot hello word over copy this")); got != "jot hello word over copy this" {
			t.Errorf("%q: got %q", c.jot, got)
		}
	}
}

package grammar_test

import (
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

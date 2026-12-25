package recognizer

import (
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
)

// blurred are the scores of a model that heard said, but found each token
// of meant nearly as likely: less by gap.
func blurred(t *testing.T, said, meant string, gap float32) [][]float32 {
	t.Helper()
	tv := ctcTokens(t)
	rows := rowsOf(tv.Size(), frames(t, tv, said))
	for i, l := range frames(t, tv, meant) {
		if row := rows[i]; row[l-1] < 0 {
			row[l-1] = -gap
		}
	}
	return rows
}

// TestSpeechIsTakenForACommandOnlyIfItIsNearOne hears with the graph an
// awake vocabulary gets by default.
func TestSpeechIsTakenForACommandOnlyIfItIsNearOne(t *testing.T) {
	tv := ctcTokens(t)
	v := Vocabulary{Seq: 1, Base: base.Default(), Listen: []string{"g"}, Client: map[string]grammar.Grammar{"g": {
		Schema: grammar.SchemaVersion,
		Lists:  map[string][]grammar.Entry{"mark": {{Words: "air"}, {Words: "bat"}}},
		Templates: []grammar.Template{
			{ID: "take", Text: "take <mark>"},
			{ID: "say", Text: "say <text>"},
			{ID: "dictate", Text: "<text>", When: []string{"dictation"}, Chain: "alone"},
		},
	}}}
	g, _, err := ctcGraph(Config{}, v, tv)
	if err != nil {
		t.Fatal(err)
	}
	m, err := v.matcher()
	if err != nil {
		t.Fatal(err)
	}
	long := " the meeting moved to friday so we will see them all there next week"
	for _, c := range []struct {
		name        string
		rows        [][]float32
		dictating   bool
		text        string
		noneMatches bool
	}{
		{name: "a clear command", rows: blurred(t, "take air", "take air", 0), text: "take air"},
		{name: "an unclear command", rows: blurred(t, "tape hair", "take air", 4), text: "take air"},
		{name: "dictation after its word", rows: blurred(t, "say"+long, "say", 0), text: "say" + long},
		{name: "dictation after another command", rows: blurred(t, "take air then say hello there", "", 0), text: "take air then say hello there"},
		{name: "talk that starts a little like a command", rows: blurred(t, "they"+long, "say", 9), noneMatches: true},
		{name: "an unclear command for dictation while dictating", rows: blurred(t, "they hello there", "say", 1), dictating: true, text: "say hello there"},
		{name: "dictation that starts a little like a command", rows: blurred(t, "they"+long, "say", 9), dictating: true, text: "they" + long},
	} {
		on := map[string][]string{"g": nil}
		if c.dictating {
			on["g"] = []string{"dictation"}
		}
		s := newSearch(g, g.opened(v.placedTags(on)))
		for _, r := range c.rows {
			s.advance(r)
		}
		h, _ := ctcDecoder{ctcModel: &ctcModel{}, tv: tv, blank: blankOf(tv)}.heard(s)
		_, matches := m.Switched(on).Match(h.text)
		if c.noneMatches && matches {
			t.Errorf("%s: heard as %q", c.name, h.text)
		}
		if !c.noneMatches && h.text != c.text {
			t.Errorf("%s: heard as %q, not %q", c.name, h.text, c.text)
		}
	}
}

// TestFreeTextCostsTheSameWhateverElseMayBeSaid adds a command that shares
// words with another, or begins with a free one.
func TestFreeTextCostsTheSameWhateverElseMayBeSaid(t *testing.T) {
	tv := ctcTokens(t)
	cost := func(phrase string, templates ...string) float64 {
		m, err := grammar.NewMatcher(base.Default(), testGrammar(map[string][]string{"mark": {"air", "bat"}}, nil, nil, templates...))
		if err != nil {
			t.Fatal(err)
		}
		f, err := buildCtcGraph(m.Graph(), tv, 2, 10, 2, 7)
		if err != nil {
			t.Fatal(err)
		}
		return f.cost(frames(t, tv, phrase))
	}
	for _, c := range []struct{ phrase, template, other string }{
		{"say hello there", "say <text>", "<word> bang"},
		{"move air to hello", "move <mark> to <word>", "take <word> to <word>"},
	} {
		alone, beside := cost(c.phrase, c.template), cost(c.phrase, c.template, c.other)
		if alone != beside {
			t.Errorf("%q costs %v, but %v beside %q", c.phrase, alone, beside, c.other)
		}
	}
}

// TestATaggedRuleThatIsOffMakesNoOtherWordsDearer says a one-token word
// and, less clearly, the next with no blank between.
func TestATaggedRuleThatIsOffMakesNoOtherWordsDearer(t *testing.T) {
	tv := ctcTokens(t)
	home := grammar.Template{ID: "home", Text: "name <word> home"}
	prose := grammar.Template{ID: "prose", Text: "name <word> <prose>"}
	text := func(templates ...grammar.Template) string {
		m, err := grammar.NewContext(base.Default(), map[string]grammar.Grammar{"g": {Schema: grammar.SchemaVersion,
			Rules:     map[string][]grammar.Alternative{"prose": {{Text: "<text>", When: []string{"prose"}}}},
			Templates: templates}}, "g")
		if err != nil {
			t.Fatal(err)
		}
		f, err := buildCtcGraph(m.GatedGraph(), tv, 2, 10, 2, 7)
		if err != nil {
			t.Fatal(err)
		}
		g := newSearchGraph(f)
		s := newSearch(g, g.opened(map[string][]string{}))
		rows := rowsOf(tv.Size(), tightFrames(t, tv, "name the then"))
		for _, row := range rows {
			if row[tv.ID("▁then")] == 0 {
				row[tv.ID("▁home")] = -4
			}
			s.advance(row)
		}
		h, _ := ctcDecoder{ctcModel: &ctcModel{}, tv: tv, blank: blankOf(tv)}.heard(s)
		return h.text
	}
	if alone, beside := text(home), text(home, prose); alone != "name the home" || beside != alone {
		t.Errorf("heard as %q alone and %q beside a rule that is off", alone, beside)
	}
}

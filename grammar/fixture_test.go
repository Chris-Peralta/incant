package grammar_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/fixture"
	"github.com/Chris-Peralta/incant/vocabulary"
)

// The word graph the recognizer decodes with must accept what the
// parser accepts, and nothing else.
func TestGraphAcceptsExactlyTheParsedPhrases(t *testing.T) {
	t.Parallel()
	f, err := vocabulary.Load(fixture.Path("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.Slots["emacs"] = []string{"save buffer", "save some buffers"}
	for _, vocab := range []string{"awake", "code", "dictation", "mixed-code"} {
		m, err := grammar.NewMatcher(base.Default(), f.Vocabulary(vocab, base.Default()))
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
			// What the drop phrase throws away has no dictation to hear again.
			dropped := strings.HasSuffix(text, "cancel cancel")
			if ok != (final || free) || dropped && dictated || ok && !dropped && (dictated == final || dictated && !free) {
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
	f, err := vocabulary.Load(fixture.Path("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := grammar.NewMatcher(base.Default(), f.Vocabulary("awake", base.Default()))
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
		{"say hello over take air cancel cancel", "say hollow over take air cancel cancel", "say hello over take air cancel cancel"},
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

package recognizer

import (
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/scorer"
)

// tagsGrammar has tags on templates and on alternatives, before words,
// free words and lists, at the start of a phrase and inside one.
func tagsGrammar() grammar.Grammar {
	return grammar.Grammar{Schema: grammar.SchemaVersion,
		Lists: map[string][]grammar.Entry{"color": {{Words: "red"}, {Words: "read"}, {Words: "blue"}}, "never": {}},
		Rules: map[string][]grammar.Alternative{
			"thing": {{Text: "gizmo", When: []string{"extra"}}, {Text: "widget"}, {Text: "red <color>", When: []string{"color"}}},
			"extra": {{Text: "gizmo", When: []string{"extra"}}},
			"maybe": {{Text: "[<color>]", When: []string{"color"}}},
			"prose": {{Text: "<text>", When: []string{"prose"}}},
			"chat":  {{Text: "<text>", When: []string{"prose"}}, {Text: "goodbye"}},
		},
		Templates: []grammar.Template{
			{ID: "chat", Text: "<chat>", When: []string{"chat"}, Chain: "alone"},
			{ID: "clear", Text: "shell clear", When: []string{"shell", "clear"}},
			{ID: "home", Text: "shell home"},
			{ID: "colored", Text: "<color> <thing>", When: []string{"color"}},
			{ID: "need", Text: "polish <extra>"},
			{ID: "option", Text: "wash [<extra>]"},
			{ID: "maybe", Text: "sweep <maybe>"},
			{ID: "choice", Text: "grab <thing>"},
			{ID: "again", Text: "stack <thing>+"},
			{ID: "word", Text: "name <word> [<extra>]"},
			{ID: "repeat", Text: "rinse <maybe>+"},
			{ID: "called", Text: "call <word> <prose>"},
			{ID: "note", Text: "jot <prose>"},
			{ID: "talk", Text: "<text>", When: []string{"talk"}, Chain: "alone"},
			{ID: "done", Text: "finish"},
		}}
}

// without is g with what only tags that are off turn on never said.
func without(g grammar.Grammar, on []string) grammar.Grammar {
	off := func(when []string) bool {
		return len(when) > 0 && !slices.ContainsFunc(when, func(w string) bool { return slices.Contains(on, w) })
	}
	g.Templates = slices.Clone(g.Templates)
	for i, t := range g.Templates {
		if off(t.When) {
			g.Templates[i].Text = "<never>"
		}
		g.Templates[i].When = nil
	}
	rules := map[string][]grammar.Alternative{}
	for name, alts := range g.Rules {
		for _, a := range alts {
			if off(a.When) {
				a.Text = "<never>"
			}
			a.When = nil
			rules[name] = append(rules[name], a)
		}
	}
	g.Rules = rules
	return g
}

// noisy are scores that favor labels, more or less.
func noisy(size int, labels []int32, rnd *rand.Rand) [][]float32 {
	var rows [][]float32
	for _, l := range labels {
		row, sum := make([]float32, size), 0.0
		for i := range row {
			row[i] = float32(rnd.NormFloat64() * 2)
		}
		row[l-1] += float32(5 + rnd.Float64()*8)
		for _, v := range row {
			sum += math.Exp(float64(v))
		}
		for i := range row {
			row[i] -= float32(math.Log(sum))
		}
		rows = append(rows, row)
	}
	return rows
}

// TestARuleThatIsOffIsHeardAsIfItWereNotThere compares hearing phrases,
// some unclearly, with a graph built of only the rules that are on.
func TestARuleThatIsOffIsHeardAsIfItWereNotThere(t *testing.T) {
	tv := ctcTokens(t)
	graph := func(g grammar.Grammar) *searchGraph {
		m, err := grammar.NewContext(base.Default(), map[string]grammar.Grammar{"g": g}, "g")
		if err != nil {
			t.Fatal(err)
		}
		f, err := buildCtcGraph(m.GatedGraph(), tv, 2, 10, 2, 7)
		if err != nil {
			t.Fatal(err)
		}
		return newSearchGraph(f)
	}
	gated := graph(tagsGrammar())
	phrases := []string{"shell clear", "shell home", "red gizmo", "read widget", "polish gizmo", "wash", "wash gizmo", "sweep", "sweep blue",
		"grab gizmo", "grab red red", "stack gizmo widget red blue", "name shell gizmo", "name hello", "jot hello world", "hello there", "finish",
		"rinse", "rinse blue red", "call home hello world"}
	rnd := rand.New(rand.NewPCG(1, 2))
	heard := map[string]bool{}
	for _, on := range [][]string{{}, {"extra"}, {"color"}, {"prose"}, {"talk"}, {"clear"}, {"extra", "color"}, {"chat"}, {"chat", "prose"}, {"extra", "color", "prose", "talk", "shell"}} {
		exact := graph(without(tagsGrammar(), on))
		if len(exact.gates) > 0 {
			t.Fatal("a grammar without tags has gates")
		}
		for range 150 {
			said := phrases[rnd.IntN(len(phrases))]
			for rnd.IntN(2) == 0 {
				said += []string{" ", " then ", " over "}[rnd.IntN(3)] + phrases[rnd.IntN(len(phrases))]
			}
			spell := frames
			if rnd.IntN(2) == 0 {
				spell = tightFrames
			}
			rows := noisy(tv.Size(), spell(t, tv, said), rnd)
			var texts [2]string
			for i, s := range []*search{newSearch(gated, gated.opened(map[string][]string{"g": on})), newSearch(exact, nil)} {
				s.least = maxActive // or what is pruned depends on the size of the graph
				for _, r := range rows {
					s.advance(r)
				}
				d := ctcDecoder{ctcModel: &ctcModel{}, tv: tv, blank: blankOf(tv)}
				h, _ := d.heard(s)
				texts[i] = h.text
			}
			if texts[0] != texts[1] {
				t.Errorf("with %q on, %q is heard as %q, not %q", on, said, texts[0], texts[1])
			}
			heard[strings.Join(on, " ")+": "+texts[0]] = true
		}
	}
	if len(heard) < 200 {
		t.Errorf("only %d things were heard", len(heard))
	}
}

// frontGrammar hears "front pink sun" as a command, and as free words
// with the tag talk.
func frontGrammar(command string, when ...string) Vocabulary {
	return Vocabulary{Seq: 1, Listen: []string{"g"}, Base: base.Default(), Client: map[string]grammar.Grammar{"g": {
		Schema: grammar.SchemaVersion,
		Rules:  map[string][]grammar.Alternative{"color": {{Text: "pink", When: when}, {Text: "blue"}}},
		Templates: []grammar.Template{
			{ID: "command", Text: command, When: when},
			{ID: "other", Text: "chuck blue"},
			{ID: "talk", Text: "front <text>", When: []string{"talk"}},
		}}}}
}

// run plays samples and returns what runs with the tags: what only
// others allow is not rejected, but left to who asked.
func run(t *testing.T, r Recognizer, v Vocabulary, tags []string, samples []float32) (out []string) {
	t.Helper()
	m, err := v.matcher()
	if err != nil {
		t.Fatal(err)
	}
	m = m.Switched(map[string][]string{v.Listen[0]: tags})
	play(t, r, samples, func(res Result) {
		if _, ok := m.Match(res.Text); ok && !res.Rejected {
			out = append(out, res.Text)
		}
	})
	return out
}

func on(tags ...string) map[string][]string { return map[string][]string{"g": tags} }

func TestWhatARuleThatIsOffWouldTakeIsHeardAsWhatIsOn(t *testing.T) {
	for kind := range ctcModels {
		t.Run(kind, func(t *testing.T) {
			r := ctcListener(t, kind, "")
			hear := func(v Vocabulary, tags ...string) string {
				r.(Tagger).SetTags(on(tags...))
				if err := r.SetVocabulary(v); err != nil {
					t.Fatal(err)
				}
				return strings.Join(run(t, r, v, tags, clip(t)), "; ")
			}
			for _, c := range []struct {
				v    Vocabulary
				tags []string
				want string // "" when refused
			}{
				{frontGrammar("front pink sun", "git"), []string{"git"}, "front pink sun"},
				{frontGrammar("front pink sun", "git"), nil, ""},
				{frontGrammar("front <color> sun", "git"), []string{"git"}, "front pink sun"},
				{frontGrammar("front <color> sun", "git"), nil, ""},
				{frontGrammar("front pink son"), nil, "front pink son"},
			} {
				if got := hear(c.v, c.tags...); got != c.want {
					t.Errorf("%q with %q on: heard %q, want %q", c.v.Client["g"].Templates[0].Text, c.tags, got, c.want)
				}
			}
			// Parakeet is torn between "sun" and "sn" as free text.
			if got := hear(frontGrammar("front blue sun"), "talk"); !strings.HasPrefix(got, "front pink s") {
				t.Errorf("free text heard as %q", got)
			}
		})
	}
}

// TestACommandThatIsOffIsLeftToTheEngineWithACTCModel turns no rule on:
// a phrase before it, still to be answered, may.
func TestACommandThatIsOffIsLeftToTheEngineWithACTCModel(t *testing.T) {
	for kind := range ctcModels {
		t.Run(kind, func(t *testing.T) {
			r := ctcListener(t, kind, "")
			r.(Tagger).SetTags(on())
			if got := hears(t, r, frontGrammar("front pink sun", "git"), clip(t)); len(got) != 1 || got[0] != "front pink sun" {
				t.Errorf("heard %q", got)
			}
		})
	}
}

func TestTaggedDictationAfterAnyWordKeepsTheGraphSmall(t *testing.T) {
	tv := ctcTokens(t)
	arcs := func(when ...string) int {
		m, err := grammar.NewContext(base.Default(), map[string]grammar.Grammar{"g": {Schema: grammar.SchemaVersion,
			Rules:     map[string][]grammar.Alternative{"prose": {{Text: "<text>", When: when}}},
			Templates: []grammar.Template{{ID: "called", Text: "call <word> <prose>"}}}}, "g")
		if err != nil {
			t.Fatal(err)
		}
		f, err := buildCtcGraph(m.GatedGraph(), tv, 2, 10, 2, 7)
		if err != nil {
			t.Fatal(err)
		}
		return len(newSearchGraph(f).emit)
	}
	if tagged, plain := arcs("prose"), arcs(); tagged > 2*plain {
		t.Errorf("%d arcs with a tag, %d without", tagged, plain)
	}
}

// TestAGrammarNamedOtherwiseKeepsItsTags switches between grammars that
// are the same but for their names, whose tags differ, in one recognizer
// and in one that finds the first's graph cached.
func TestAGrammarNamedOtherwiseKeepsItsTags(t *testing.T) {
	for kind := range ctcModels {
		t.Run(kind, func(t *testing.T) {
			cache := t.TempDir()
			for range 2 {
				r := ctcListener(t, kind, cache)
				r.(Tagger).SetTags(map[string][]string{"h": {"git"}})
				for _, c := range []struct{ name, want string }{{"g", ""}, {"h", "front pink sun"}, {"g", ""}} {
					v := frontGrammar("front pink sun", "git")
					v.Client = map[string]grammar.Grammar{c.name: v.Client["g"]}
					v.Listen = []string{c.name}
					if err := r.SetVocabulary(v); err != nil {
						t.Fatal(err)
					}
					tags := map[string][]string{"h": {"git"}}[c.name]
					if got := strings.Join(run(t, r, v, tags, clip(t)), "; "); got != c.want {
						t.Errorf("named %q: heard %q, want %q", c.name, got, c.want)
					}
				}
			}
		})
	}
}

// TestASegmentIsHeardWithTheTagsOnWhenItEnded switches the rule off
// after the command's silence, while it may still be decoding.
func TestASegmentIsHeardWithTheTagsOnWhenItEnded(t *testing.T) {
	r := ctcListener(t, "offline", "")
	v := frontGrammar("front pink sun", "git")
	r.(Tagger).SetTags(on("git"))
	if err := r.SetVocabulary(v); err != nil {
		t.Fatal(err)
	}
	samples := clip(t)
	ended := len(samples) - Rate*7/10
	got, err := r.Accept(samples[:ended])
	if err != nil {
		t.Fatal(err)
	}
	r.(Tagger).SetTags(on())
	rest, err := AcceptAll(r, samples[ended:])
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, rest...)
	if len(got) != 1 || got[0].Text != "front pink sun" {
		t.Errorf("heard %+v", got)
	}
}

// TestARuleSwitchedInMidSpeechIsHeardFromItsStart switches as each fifth
// of a second of "front pink sun" is said.
func TestARuleSwitchedInMidSpeechIsHeardFromItsStart(t *testing.T) {
	samples := clip(t)
	r := ctcListener(t, "streaming", "")
	v := frontGrammar("front pink sun", "git")
	for _, c := range []struct {
		from, to []string
		want     string
	}{
		{nil, []string{"git"}, "front pink sun"},
		{[]string{"git"}, nil, ""},
	} {
		for at := Rate / 10; at < len(samples)-2*Rate; at += Rate / 5 {
			r.(Restarter).Restart()
			r.(Tagger).SetTags(on(c.from...))
			if err := r.SetVocabulary(v); err != nil {
				t.Fatal(err)
			}
			got := run(t, r, v, c.from, samples[:at])
			r.(Tagger).SetTags(on(c.to...))
			got = append(got, run(t, r, v, c.to, samples[at:])...)
			if text := strings.Join(got, "; "); text != c.want {
				t.Errorf("from %q to %q at %d ms: heard %q, want %q", c.from, c.to, at*1000/Rate, text, c.want)
			}
		}
	}
}

// saying is a CTC model that is sure of what it was told to say, a row
// for each frame of audio.
type saying struct {
	rows [][]float32
	at   int
}

func (s *saying) NewStream() (scorer.Stream, error)            { return s, nil }
func (s *saying) Score(samples []float32) ([][]float32, error) { return s.Accept(samples) }
func (s *saying) Reset()                                       {}
func (s *saying) Close()                                       {}

const sayFrame = 0.04

func (s *saying) Accept(samples []float32) ([][]float32, error) {
	from := s.at
	s.at = min(s.at+int(float64(len(samples))/Rate/sayFrame), len(s.rows))
	return s.rows[from:s.at], nil
}

// TestARuleSwitchedInUnbrokenSpeechIsHeardFromThereOn stacks widgets
// without a pause, for less and more than the scores that are kept, then
// a gizmo, which is on only from just before it is said.
func TestARuleSwitchedInUnbrokenSpeechIsHeardFromThereOn(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewContext(base.Default(), map[string]grammar.Grammar{"g": tagsGrammar()}, "g")
	if err != nil {
		t.Fatal(err)
	}
	f, err := buildCtcGraph(m.GatedGraph(), tv, 2, 10, 2, 7)
	if err != nil {
		t.Fatal(err)
	}
	for _, seconds := range []int{10, 90} {
		say := func(text string) [][]float32 { return rowsOf(tv.Size(), frames(t, tv, text)) }
		rows := say("stack widget")
		n := 1
		for ; float64(len(rows))*sayFrame < float64(seconds); n++ {
			rows = append(rows, say("widget")...)
		}
		first := len(rows)
		rows = append(rows, say("gizmo")...)
		model := &saying{rows: rows}
		d := ctcDecoder{ctcModel: &ctcModel{Model: model, info: scorer.Info{Streaming: true, FrameSeconds: sayFrame}}, g: newSearchGraph(f), tv: tv, blank: blankOf(tv)}
		s := d.newStream().(*ctcSegment)
		s.setTags(on())
		audio := make([]float32, int(sayFrame*Rate))
		for i := range rows {
			if i == first {
				s.setTags(on("extra"))
			}
			s.accept(audio)
		}
		if want := "stack" + strings.Repeat(" widget", n) + " gizmo"; s.heard().text != want {
			t.Errorf("after %d s: heard %q", seconds, s.heard().text)
		}
	}
}

// TestSwitchingRulesInUnbrokenSpeechKeepsMemorySmall says widgets for an
// hour, switching every ten seconds.
func TestSwitchingRulesInUnbrokenSpeechKeepsMemorySmall(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewContext(base.Default(), map[string]grammar.Grammar{"g": tagsGrammar()}, "g")
	if err != nil {
		t.Fatal(err)
	}
	f, err := buildCtcGraph(m.GatedGraph(), tv, 2, 10, 2, 7)
	if err != nil {
		t.Fatal(err)
	}
	word := rowsOf(tv.Size(), frames(t, tv, "stack widget"))
	model := &saying{}
	d := ctcDecoder{ctcModel: &ctcModel{Model: model, info: scorer.Info{Streaming: true, FrameSeconds: sayFrame}}, g: newSearchGraph(f), tv: tv, blank: blankOf(tv)}
	s := d.newStream().(*ctcSegment)
	audio := make([]float32, int(sayFrame*float64(len(word)))*Rate+Rate)
	most := 0
	for i, frame := 0, 0; float64(frame)*sayFrame < 3600; i++ {
		model.rows, model.at = word, 0
		s.accept(audio)
		frame += len(word)
		if i%20 == 0 {
			s.setTags(on([]string{"extra", "color"}[i/20%2]))
		}
		most = max(most, cap(s.search.steps)+len(s.rows))
	}
	if most > 1<<20 {
		t.Errorf("kept %d steps and scores", most)
	}
}

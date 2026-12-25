package recognizer

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

func ctcTokens(t *testing.T) *tokens.Vocab {
	dir := filepath.Join("..", "..", "testdata", "external", "models", "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms")
	tv, err := tokens.Load(filepath.Join(dir, "tokens.txt"), "")
	if err != nil {
		t.Skip("model not downloaded:", err)
	}
	return tv
}

// frames spells text as CTC frames: each token twice, with a blank before
// each word and between repeated tokens.
func frames(t *testing.T, tv *tokens.Vocab, text string) []int32 {
	pieces, err := tv.Encode(text)
	if err != nil {
		t.Fatal(err)
	}
	blank := int32(tv.ID("<blk>") + 1)
	out := []int32{blank}
	for _, p := range pieces {
		label := int32(tv.ID(p) + 1)
		if out[len(out)-1] == label || tv.StartsWord(tv.ID(p)) {
			out = append(out, blank)
		}
		out = append(out, label, label)
	}
	return append(out, blank)
}

// tightFrames is frames with a blank only where CTC needs one: between
// two of the same token.
func tightFrames(t *testing.T, tv *tokens.Vocab, text string) []int32 {
	pieces, err := tv.Encode(text)
	if err != nil {
		t.Fatal(err)
	}
	blank := int32(tv.ID("<blk>") + 1)
	out := []int32{blank}
	for _, p := range pieces {
		label := int32(tv.ID(p) + 1)
		if out[len(out)-1] == label {
			out = append(out, blank)
		}
		out = append(out, label, label)
	}
	return append(out, blank)
}

// closure adds the states epsilon arcs reach from cur.
func (f *fst) closure(cur map[int32]float64) map[int32]float64 {
	for changed := true; changed; {
		changed = false
		for s, c := range cur {
			for _, a := range f.arcs[s] {
				if old, ok := cur[a.next]; a.ilabel == 0 && (!ok || c+float64(a.weight) < old) {
					cur[a.next], changed = c+float64(a.weight), true
				}
			}
		}
	}
	return cur
}

// cost is the cheapest path through f that reads labels and ends final.
func (f *fst) cost(labels []int32) float64 {
	cur := map[int32]float64{f.start: 0}
	for _, l := range labels {
		next := map[int32]float64{}
		for s, c := range f.closure(cur) {
			for _, a := range f.arcs[s] {
				if a.ilabel != l {
					continue
				}
				if old, ok := next[a.next]; !ok || c+float64(a.weight) < old {
					next[a.next] = c + float64(a.weight)
				}
			}
		}
		cur = next
	}
	best := math.Inf(1)
	for s, c := range cur {
		if w, ok := f.finals[s]; ok {
			best = min(best, c+float64(w))
		}
	}
	return best
}

// testGrammar is a grammar of lists of plain words, rules without ids
// and templates whose ids are their text. With marks nil every template
// is alone; otherwise they are chained, but those marks names.
func testGrammar(lists, rules map[string][]string, marks map[string]string, templates ...string) grammar.Grammar {
	g := grammar.Grammar{Schema: grammar.SchemaVersion, Lists: map[string][]grammar.Entry{}, Rules: map[string][]grammar.Alternative{}}
	for n, ws := range lists {
		g.Lists[n] = grammar.Words(ws...)
	}
	for n, alts := range rules {
		g.Rules[n] = grammar.Alternatives(alts...)
	}
	for _, t := range templates {
		mark, ok := marks[t]
		if !ok && marks == nil {
			mark = grammar.ChainAlone
		}
		g.Templates = append(g.Templates, grammar.Template{ID: t, Text: t, Chain: mark})
	}
	return g
}

func TestCtcGraphAcceptsPhrasesFreely(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewMatcher(grammar.Base{}, testGrammar(map[string][]string{
		"action": {"take", "chuck"}, "transfer": {"bring"}, "position": {"to", "after"},
		"color": {"blue"}, "letter": {"air", "bomb"}, "mark": {"this"},
		"formatter": {"say"}, "emacs": {"save buffer", "save some buffers"},
	}, map[string][]string{"target": {"[<color>] <letter>", "<mark>"}}, nil,
		"<action> <target>", "<transfer> <target> [<position> <target>]",
		"run <emacs>", "<formatter> <text>"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := buildCtcGraph(m.Graph(), tv, 4, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"chuck air", "take blue bomb", "chuck this", "bring air", "bring air after blue bomb",
		"bring this to this", "run save buffer", "run save some buffers",
	} {
		if c := g.cost(frames(t, tv, text)); c != 0 {
			t.Errorf("%q: cost %v, want 0", text, c)
		}
	}
	for _, text := range []string{"chuck", "bring air after", "chuck air bomb", "take blue", "run save", "air"} {
		if c := g.cost(frames(t, tv, text)); c == 0 {
			t.Errorf("%q: accepted for free", text)
		}
	}
	if c := g.cost(frames(t, tv, "say hello there")); c == 0 || c > 2*8 {
		t.Errorf("dictation cost %v, want the free cost of a few tokens", c)
	}
}

func TestCtcGraphTakesAnySpeechInDictationMode(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewMatcher(grammar.Base{}, testGrammar(nil, nil, nil, "command mode", "<text>"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := buildCtcGraph(m.Graph(), tv, 8, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if c := g.cost(frames(t, tv, "command mode")); c != 0 {
		t.Errorf("command mode: cost %v, want 0", c)
	}
	prose := frames(t, tv, "the meeting moved to friday")
	if c := g.cost(prose); c == 0 || math.IsInf(c, 1) {
		t.Errorf("prose: cost %v, want the free cost", c)
	}
	nonBlank := 0
	for _, l := range prose {
		if l != int32(tv.ID("<blk>")+1) {
			nonBlank++
		}
	}
	if c := g.cost(prose); c >= 8*float64(nonBlank) {
		t.Errorf("prose: cost %v, no cheaper than garbage", c)
	}
}

func TestCtcGraphChainsCommands(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewMatcher(grammar.Base{Separator: "then", Drop: "cancel cancel"},
		testGrammar(map[string][]string{"action": {"take", "chuck"}, "letter": {"air", "bomb"}, "formatter": {"say"}}, nil,
			map[string]string{"sleep now": grammar.ChainEnd, "cancel cancel": grammar.ChainAlone},
			"<action> <letter>", "<letter>", "sleep now", "<formatter> <text>", "cancel cancel"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := buildCtcGraph(m.Graph(), tv, 4, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"chuck air", "chuck air then take bomb", "chuck air take bomb", "take air chuck bomb then take air",
		"chuck air sleep now", "chuck air cancel cancel", "cancel cancel", "chuck air then bomb", "air then take bomb",
	} {
		if c := g.cost(frames(t, tv, text)); c != 0 {
			t.Errorf("%q: cost %v, want 0", text, c)
		}
	}
	for _, text := range []string{
		"chuck air then", "then chuck air", "sleep now chuck air", "chuck air cancel cancel take bomb",
		"chuck air bomb", "air take bomb", "air bomb",
	} {
		if c := g.cost(frames(t, tv, text)); c == 0 {
			t.Errorf("%q: accepted for free", text)
		}
	}
	if c := g.cost(frames(t, tv, "chuck air say hello")); c == 0 || c > 2*8 {
		t.Errorf("chain ending in dictation: cost %v, want the free cost of a few tokens", c)
	}
}

func TestCtcGraphEndsDictationBeforeACommand(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewMatcher(grammar.Base{Separator: "then", Ender: "over"},
		testGrammar(map[string][]string{"action": {"take", "chuck"}, "letter": {"air", "bomb"}, "formatter": {"say"}}, nil,
			map[string]string{"<text>": grammar.ChainAlone},
			"<action> <letter>", "<letter>", "<formatter> <text>", "<text>"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := buildCtcGraph(m.Graph(), tv, 4, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	text := g.cost(frames(t, tv, "say hello"))
	for s, want := range map[string]float64{
		"say hello over take bomb":                text,
		"say hello over say there over chuck air": text + g.cost(frames(t, tv, "say there")),
	} {
		if c := g.cost(frames(t, tv, s)); c != want {
			t.Errorf("%q: cost %v, want that of its dictated words, %v", s, c, want)
		}
	}
	if c := g.cost(frames(t, tv, "say hello over bomb")); c <= text {
		t.Errorf("say hello over bomb: cost %v, want over dictated too, since one word needs then", c)
	}
	if c := g.cost(frames(t, tv, "say hello over")); c <= text {
		t.Errorf("say hello over: cost %v, want over dictated too", c)
	}
	if c, over := g.cost(frames(t, tv, "say over take bomb")), g.cost(frames(t, tv, "say over")); c < over {
		t.Errorf("say over take bomb: cost %v, want at least %v, since one over is not both dictation and the ender", c, over)
	}
	if c, bare := g.cost(frames(t, tv, "hello over take bomb")), g.cost(frames(t, tv, "hello")); c <= bare {
		t.Errorf("hello over take bomb as a whole utterance: cost %v, want over dictated too", c)
	}
}

func TestCtcGraphReadsARepeatedTokenAcrossAJoinOnce(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewMatcher(grammar.Base{Separator: "then"},
		testGrammar(map[string][]string{"action": {"take", "chuck"}, "letter": {"air", "take"}}, nil, map[string]string{},
			"<action> <letter>"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := buildCtcGraph(m.Graph(), tv, 4, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if c := g.cost(frames(t, tv, "chuck take take air")); c != 0 {
		t.Errorf("chuck take take air: cost %v, want 0", c)
	}
	if c := g.cost(frames(t, tv, "chuck take air")); c == 0 {
		t.Error("chuck take air: one \"take\" read as two for free")
	}
}

func TestCtcGraphReadsARepeatedTokenAcrossWordsOnce(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewMatcher(grammar.Base{},
		testGrammar(map[string][]string{"action": {"the", "chuck"}, "letter": {"air", "the"}}, nil, nil,
			"<action> <letter>", "of <text>"))
	if err != nil {
		t.Fatal(err)
	}
	const garbage = 100
	g, err := buildCtcGraph(m.Graph(), tv, garbage, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"the", "of"} {
		if pieces, _ := tv.Encode(w); len(pieces) != 1 {
			t.Fatalf("%s is %v, want one token", w, pieces)
		}
	}
	for _, text := range []string{"the the", "the air", "chuck the"} {
		if c := g.cost(tightFrames(t, tv, text)); c != 0 {
			t.Errorf("%q: cost %v, want 0", text, c)
		}
	}
	for _, text := range []string{"of of", "of the"} {
		if c := g.cost(tightFrames(t, tv, text)); c == 0 || c >= garbage {
			t.Errorf("%q: cost %v, want the free cost of its dictated word", text, c)
		}
	}
	for _, text := range []string{"the", "of"} {
		if c := g.cost(tightFrames(t, tv, text)); c < garbage {
			t.Errorf("%q: cost %v, want garbage, since one word is not two", text, c)
		}
	}
}

func TestCtcGraphTakesWildcards(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewMatcher(grammar.Base{Separator: "then"},
		testGrammar(map[string][]string{"action": {"take", "chuck"}, "letter": {"air", "bomb"}},
			map[string][]string{"name": {"call <text>", "nobody"}}, map[string]string{},
			"<action> <letter>", "word <word>", "seek <text> backward", "<word> twice", "go [<text>] now", "ring <name> please"))
	if err != nil {
		t.Fatal(err)
	}
	const garbage = 100
	repeats, err := grammar.NewMatcher(grammar.Base{},
		testGrammar(map[string][]string{"letter": {"air", "bomb"}}, nil, nil, "spell <letter>+ done", "go now"))
	if err != nil {
		t.Fatal(err)
	}
	rg, err := buildCtcGraph(repeats.Graph(), tv, garbage, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if c := rg.cost(frames(t, tv, "spell air bomb air bomb air bomb air bomb air bomb air done")); c != 0 {
		t.Errorf("eleven letters: cost %v, want 0", c)
	}
	if c := rg.cost(frames(t, tv, "spell done")); c < garbage {
		t.Errorf("no letters: cost %v, want garbage", c)
	}
	g, err := buildCtcGraph(m.Graph(), tv, garbage, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"word banana", "word extraordinary", "seek hello there backward", "banana twice",
		"word banana take air", "take air then seek it backward", "seek it backward chuck bomb",
		"go up the hill now", "ring call sue please",
	} {
		if c := g.cost(frames(t, tv, text)); c == 0 || c >= garbage {
			t.Errorf("%q: cost %v, want the free cost of its free words", text, c)
		}
	}
	if pieces, _ := tv.Encode("the"); len(pieces) != 1 {
		t.Fatalf("the is %v, want one token", pieces)
	}
	for _, text := range []string{"the twice", "word the take air", "word the"} {
		if c := g.cost(tightFrames(t, tv, text)); c == 0 || c >= garbage {
			t.Errorf("%q without blanks: cost %v, want the free cost of its free words", text, c)
		}
	}
	for _, text := range []string{"word", "word banana apple", "seek backward", "twice", "word banana bomb", "ring please"} {
		if c := g.cost(frames(t, tv, text)); c < garbage {
			t.Errorf("%q: cost %v, want garbage", text, c)
		}
	}
}

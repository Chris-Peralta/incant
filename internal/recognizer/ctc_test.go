package recognizer

import (
	"math"
	"path/filepath"
	"testing"

	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/tokens"
)

func ctcTokens(t *testing.T) *tokens.Vocab {
	dir := filepath.Join("..", "..", "..", "testdata", "external", "models", "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms")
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

// cost is the cheapest path through f that reads labels and ends final.
func (f *fst) cost(labels []int32) float64 {
	cur := map[int32]float64{f.start: 0}
	for _, l := range labels {
		next := map[int32]float64{}
		for s, c := range cur {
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

func TestCtcGraphAcceptsPhrasesFreely(t *testing.T) {
	tv := ctcTokens(t)
	m, err := grammar.NewMatcher(grammar.Grammar{
		Slots: map[string][]string{
			"action": {"take", "chuck"}, "transfer": {"bring"}, "position": {"to", "after"},
			"color": {"blue"}, "letter": {"air", "bomb"}, "mark": {"this"},
			"formatter": {"say"}, "emacs": {"save buffer", "save some buffers"},
		},
		Rules: map[string][]string{"target": {"[<color>] <letter>", "<mark>"}},
		Templates: []string{
			"<action> <target>", "<transfer> <target> [<position> <target>]",
			"run <emacs>", "<formatter> <text>",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	g, err := buildCtcGraph(m.Graph(), tv, 4, 2)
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
	m, err := grammar.NewMatcher(grammar.Grammar{Templates: []string{"command mode", "<text>"}})
	if err != nil {
		t.Fatal(err)
	}
	g, err := buildCtcGraph(m.Graph(), tv, 8, 2)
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

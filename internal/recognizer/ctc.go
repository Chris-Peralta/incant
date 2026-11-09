package recognizer

import (
	"fmt"
	"path/filepath"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/tokens"
)

// ctcEngine decodes a streaming CTC model against a graph that only
// accepts whole phrases of the vocabulary, or a costly garbage path.
func ctcEngine(cfg Config, v Vocabulary, m *grammar.Matcher, tv *tokens.Vocab, dir string) (*sherpa.OnlineRecognizer, error) {
	c, err := onlineConfig(cfg)
	if err != nil {
		return nil, err
	}
	if c.ModelConfig.NemoCtc.Model == "" {
		return nil, fmt.Errorf("ctc mode needs a CTC model, %s is not one", cfg.ModelDir)
	}
	garbage := cfg.GarbageCost
	if !v.literalOnly() {
		// Awake, a false command is cheap and a dropped one is not; asleep,
		// a false wake re-enables editing, so the wake graph keeps the
		// stricter cost (VERIFICATION.md).
		garbage = cfg.AwakeGarbageCost
		if garbage == 0 {
			garbage = 8
		}
	}
	g, err := buildCtcGraph(m.Phrases(), m.Prefixes(), tv, garbage, cfg.FreeCost)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "graph.fst")
	if err := g.writeFile(path); err != nil {
		return nil, err
	}
	c.CtcFstDecoderConfig = sherpa.OnlineCtcFstDecoderConfig{Graph: path, MaxActive: 3000}
	rec := sherpa.NewOnlineRecognizer(&c)
	if rec == nil {
		return nil, fmt.Errorf("cannot create recognizer for %s", cfg.ModelDir)
	}
	return rec, nil
}

// buildCtcGraph compiles phrases into a CTC decoding graph. Input labels are
// token id + 1, as kaldi-decoder's DecodableCtc numbers them, with 0 as
// epsilon. Each phrase is a path through a token trie where every token
// state repeats on its own label and may pass through a blank state before
// the next token. A garbage state accepts any token at garbageCost per
// frame, so speech that is not a command has somewhere to go. Prefixes,
// such as "say", lead into dictation: any tokens at freeCost per token
// frame, the first starting a word.
func buildCtcGraph(phrases, prefixes []string, tv *tokens.Vocab, garbageCost, freeCost float32) (*fst, error) {
	blankID := tv.ID("<blk>")
	if blankID < 0 {
		blankID = 0
	}
	blank := int32(blankID + 1)
	f := newFst()
	root := f.addState()
	f.start = root
	f.finals[root] = 0
	f.addArc(root, fstArc{ilabel: blank, next: root})

	type node struct {
		token, state, blankState int32
		children                 map[int32]*node
	}
	insert := func(top *node, pieces []string) *node {
		cur := top
		for _, piece := range pieces {
			label := int32(tv.ID(piece) + 1)
			child, ok := cur.children[label]
			if !ok {
				q := f.addState()
				b := f.addState()
				f.addArc(q, fstArc{ilabel: label, next: q})
				f.addArc(q, fstArc{ilabel: blank, next: b})
				f.addArc(b, fstArc{ilabel: blank, next: b})
				f.addArc(cur.blankState, fstArc{ilabel: label, next: q})
				if cur.state != cur.blankState && cur.token != label {
					f.addArc(cur.state, fstArc{ilabel: label, next: q})
				}
				child = &node{token: label, state: q, blankState: b, children: map[int32]*node{}}
				cur.children[label] = child
			}
			cur = child
		}
		return cur
	}
	top := &node{token: -1, state: root, blankState: root, children: map[int32]*node{}}
	var free []*node
	for i, p := range append(append([]string{}, phrases...), prefixes...) {
		pieces, err := tv.Encode(p)
		if err != nil {
			return nil, err
		}
		cur := insert(top, pieces)
		if i >= len(phrases) {
			free = append(free, cur)
			continue
		}
		f.finals[cur.state] = 0
		f.finals[cur.blankState] = 0
	}

	if freeCost == 0 {
		// Free enough that "say" plus speech beats garbage, costly enough
		// that "run save buffer" is not heard as "say ..." (VERIFICATION.md).
		freeCost = 2
	}
	if len(free) > 0 {
		w := f.addState()
		f.finals[w] = 0
		f.addArc(w, fstArc{ilabel: blank, next: w})
		for id := 0; id < tv.Size(); id++ {
			label := int32(id + 1)
			if label == blank {
				continue
			}
			f.addArc(w, fstArc{ilabel: label, weight: freeCost, next: w})
			if !tv.StartsWord(id) {
				continue
			}
			for _, n := range free {
				f.addArc(n.blankState, fstArc{ilabel: label, weight: freeCost, next: w})
				if n.token != label {
					f.addArc(n.state, fstArc{ilabel: label, weight: freeCost, next: w})
				}
			}
		}
	}

	if garbageCost == 0 {
		garbageCost = 4
	}
	g := f.addState()
	f.finals[g] = 0
	f.addArc(g, fstArc{ilabel: blank, next: g})
	for id := 0; id < tv.Size(); id++ {
		if int32(id+1) == blank {
			continue
		}
		f.addArc(root, fstArc{ilabel: int32(id + 1), weight: garbageCost, next: g})
		f.addArc(g, fstArc{ilabel: int32(id + 1), weight: garbageCost, next: g})
	}
	return f, nil
}

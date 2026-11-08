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
	g, err := buildCtcGraph(m.Phrases(), tv, cfg.GarbageCost)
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
// frame, so speech that is not a command has somewhere to go.
func buildCtcGraph(phrases []string, tv *tokens.Vocab, garbageCost float32) (*fst, error) {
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
	top := &node{token: -1, state: root, blankState: root, children: map[int32]*node{}}
	for _, p := range phrases {
		pieces, err := tv.Encode(p)
		if err != nil {
			return nil, err
		}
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
				if cur != top && cur.token != label {
					f.addArc(cur.state, fstArc{ilabel: label, next: q})
				}
				child = &node{token: label, state: q, blankState: b, children: map[int32]*node{}}
				cur.children[label] = child
			}
			cur = child
		}
		f.finals[cur.state] = 0
		f.finals[cur.blankState] = 0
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

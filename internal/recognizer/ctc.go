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
		// stricter cost.
		garbage = cfg.AwakeGarbageCost
		if garbage == 0 {
			garbage = 8
		}
	}
	g, err := buildCtcGraph(m.Graph(), tv, garbage, cfg.FreeCost)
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

// buildCtcGraph compiles a word graph into a CTC decoding graph. Input
// labels are token id + 1, as kaldi-decoder's DecodableCtc numbers them,
// with 0 as epsilon. The words leaving each word-graph state form a token
// trie whose token states repeat on their own label and may pass through
// a blank state before the next token. A word's last token state leads
// into the trie of the state the word reaches. A garbage state accepts
// any token at garbageCost per frame, so speech that is not a command has
// somewhere to go. Free states, such as after "say", lead into dictation:
// any tokens at freeCost per token frame, the first starting a word. A
// free start state, as in dictation mode, leads there from the root.
// Dictation that the chain's ender may end has a loop of its own, which
// also leads into the trie of the word graph's Ender state, though not on
// the token it just read, which only a blank repeats. A
// word reaching a link state also leads, through an epsilon hub rather
// than an arc per first token, into the trie of the word graph's Command
// state, so a chain's next command may follow without the separator. A
// token state's hub leaves out its own token, which only a blank repeats.
func buildCtcGraph(words *grammar.Graph, tv *tokens.Vocab, garbageCost, freeCost float32) (*fst, error) {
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
		reaches                  int // word-graph state at the end of a word, or -1
	}
	newNode := func(token int32) *node {
		q, b := f.addState(), f.addState()
		f.addArc(q, fstArc{ilabel: token, next: q})
		f.addArc(q, fstArc{ilabel: blank, next: b})
		f.addArc(b, fstArc{ilabel: blank, next: b})
		return &node{token: token, state: q, blankState: b, children: map[int32]*node{}, reaches: -1}
	}
	// link lets from continue with the token of to.
	link := func(from, to *node) {
		f.addArc(from.blankState, fstArc{ilabel: to.token, next: to.state})
		if from.state != from.blankState && from.token != to.token {
			f.addArc(from.state, fstArc{ilabel: to.token, next: to.state})
		}
	}
	tries := make([]*node, len(words.Next))
	var ends []*node
	for s, next := range words.Next {
		top := &node{token: -1, children: map[int32]*node{}, reaches: -1}
		if s == 0 {
			top.state, top.blankState = root, root
		}
		tries[s] = top
		for w, to := range next {
			pieces, err := tv.Encode(w)
			if err != nil {
				return nil, err
			}
			cur := top
			for _, piece := range pieces {
				label := int32(tv.ID(piece) + 1)
				child, ok := cur.children[label]
				if !ok {
					child = newNode(label)
					cur.children[label] = child
					if cur != top || s == 0 {
						link(cur, child)
					}
				}
				cur = child
			}
			cur.reaches = to
			ends = append(ends, cur)
		}
	}

	if freeCost == 0 {
		// Free enough that "say" plus speech beats garbage, costly enough
		// that "run save buffer" is not heard as "say ...".
		freeCost = 2
	}
	var free, endable []*node
	if words.Free[0] {
		free = append(free, tries[0])
	}
	firsts := tries[words.Command].children
	hubs := map[int32]int32{} // by the first token each leaves out, or -1
	hub := func(except int32) int32 {
		if _, ok := firsts[except]; !ok {
			except = -1
		}
		h, ok := hubs[except]
		if !ok {
			h = f.addState()
			for token, first := range firsts {
				if token != except {
					f.addArc(h, fstArc{ilabel: token, next: first.state})
				}
			}
			hubs[except] = h
		}
		return h
	}
	for _, e := range ends {
		for _, first := range tries[e.reaches].children {
			link(e, first)
		}
		if words.Link[e.reaches] {
			f.addArc(e.blankState, fstArc{next: hub(-1)})
			if e.blankState != e.state {
				f.addArc(e.state, fstArc{next: hub(e.token)})
			}
		}
		if words.Final[e.reaches] {
			f.finals[e.state] = 0
			f.finals[e.blankState] = 0
		}
		switch {
		case words.Endable[e.reaches]:
			endable = append(endable, e)
		case words.Free[e.reaches]:
			free = append(free, e)
		}
	}
	for i, from := range [][]*node{free, endable} {
		if len(from) == 0 {
			continue
		}
		w := f.addState()
		f.finals[w] = 0
		f.addArc(w, fstArc{ilabel: blank, next: w})
		// After an ender's first token, dictation waits in a state of its
		// own, so that only a blank lets the same token start the ender.
		var enders map[int32]*node
		after := map[int32]int32{}
		if i == 1 && words.Ender >= 0 {
			enders = tries[words.Ender].children
			for token := range enders {
				s := f.addState()
				f.finals[s] = 0
				f.addArc(s, fstArc{ilabel: blank, next: w})
				after[token] = s
			}
		}
		to := func(label int32) int32 {
			if s, ok := after[label]; ok {
				return s
			}
			return w
		}
		for id := 0; id < tv.Size(); id++ {
			label := int32(id + 1)
			if label == blank {
				continue
			}
			f.addArc(w, fstArc{ilabel: label, weight: freeCost, next: to(label)})
			for _, s := range after {
				f.addArc(s, fstArc{ilabel: label, weight: freeCost, next: to(label)})
			}
			if !tv.StartsWord(id) {
				continue
			}
			for _, n := range from {
				f.addArc(n.blankState, fstArc{ilabel: label, weight: freeCost, next: to(label)})
				if n.state != n.blankState && n.token != label {
					f.addArc(n.state, fstArc{ilabel: label, weight: freeCost, next: to(label)})
				}
			}
		}
		for token, first := range enders {
			f.addArc(w, fstArc{ilabel: token, next: first.state})
			for t, s := range after {
				if t != token {
					f.addArc(s, fstArc{ilabel: token, next: first.state})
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

package recognizer

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	lx "github.com/k2-fsa/sherpa-onnx-go-linux/v2"
	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

// sharedCTC is one recognizer, whose streams each have their own graph.
type sharedCTC struct {
	mu  sync.Mutex
	rec *lx.OnlineRecognizer
}

func (sh *sharedCTC) close() {
	if sh.rec != nil {
		lx.DeleteOnlineRecognizer(sh.rec)
	}
}

func (sh *sharedCTC) engine(cfg Config, v Vocabulary, m *grammar.Matcher, tv *tokens.Vocab, dir string) (decoder, bool, error) {
	c, err := onlineConfig(cfg)
	if err != nil {
		return nil, false, err
	}
	path, cached, err := ctcGraph(cfg, v, m, tv, dir)
	if err != nil {
		return nil, false, err
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.rec == nil {
		c.CtcFstDecoderConfig = sherpa.OnlineCtcFstDecoderConfig{Graph: seedGraph(dir), MaxActive: 3000}
		if sh.rec = lx.NewOnlineRecognizer(&c); sh.rec == nil {
			return nil, false, fmt.Errorf("no recognizer")
		}
	}
	g := lx.NewCtcGraph(path)
	if g == nil {
		return nil, false, fmt.Errorf("no graph %s", path)
	}
	return graphDecoder{online{sh.rec}, g}, cached, nil
}

// seedGraph is a graph of a blank, for a recognizer whose streams all
// have their own.
func seedGraph(dir string) string {
	f := newFst()
	s := f.addState()
	f.start = s
	f.finals[s] = 0
	f.addArc(s, fstArc{ilabel: 1, next: s})
	p := filepath.Join(dir, "seed.fst")
	f.writeFile(p)
	return p
}

// garbageEntry is what entering garbage costs, besides each token.
var garbageEntry = func() float32 {
	v, _ := strconv.ParseFloat(os.Getenv("GE"), 32)
	return float32(v)
}()

type graphDecoder struct {
	online
	g *lx.CtcGraph
}

func (d graphDecoder) newStream() segment {
	return &onlineSegment{rec: d.rec, s: lx.NewOnlineStreamWithCtcGraph(d.rec, d.g)}
}
func (d graphDecoder) close() { lx.DeleteCtcGraph(d.g) }

// ctcGraph returns the path of v's CTC decoding graph, built unless an
// earlier build cached it (cached).
func ctcGraph(cfg Config, v Vocabulary, m *grammar.Matcher, tv *tokens.Vocab, dir string) (path string, cached bool, err error) {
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
	cache := graphCache{dir: cfg.GraphCache, keep: cmp.Or(cfg.GraphCacheKeep, 4)}
	key := cache.key(cfg, v, garbage, cfg.FreeCost)
	if cfg.GraphCache != "" {
		path, cached = cache.get(key)
	}
	if !cached {
		write := func() error {
			g, err := buildCtcGraph(m.Graph(), tv, garbage, cfg.FreeCost)
			if err != nil {
				return err
			}
			if cfg.GraphCache != "" {
				path, err = cache.put(key, g)
				return err
			}
			path = filepath.Join(dir, "graph.fst")
			return g.writeFile(path)
		}
		if cfg.ahead {
			// Most of a build, the graph, yields to recognition; the
			// recognizer it loads does not, as its threads would keep
			// the priority they start with.
			err = LowPriority(write)
		} else {
			err = write()
		}
		if err != nil {
			return "", false, err
		}
	}
	return path, cached, nil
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
// the token it just read, which only a blank repeats. A word reaching a
// link state also leads into the trie of the word graph's Command state,
// so a chain's next command may follow without the separator. The last
// token states of words lead on through epsilon hubs they share, rather
// than an arc each per next token. A token state's hub leaves out its own
// token, which only a blank repeats.
// A wildcard of the word graph is tokens at freeCost each: for AnyWord a
// token starting a word, then tokens continuing it; for AnyWords any
// tokens, the first starting a word, ended by a blank.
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
		wild                     []*node // the first token states of wildcards from here
		cost                     float32 // of the arc into it
		reaches                  int     // word-graph state at the end of a word, or -1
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
		f.addArc(from.blankState, fstArc{ilabel: to.token, weight: to.cost, next: to.state})
		if from.state != from.blankState && from.token != to.token {
			f.addArc(from.state, fstArc{ilabel: to.token, weight: to.cost, next: to.state})
		}
	}
	firstsOf := func(top *node) []*node {
		return append(slices.Collect(maps.Values(top.children)), top.wild...)
	}
	if freeCost == 0 {
		// Free enough that "say" plus speech beats garbage, costly enough
		// that "run save buffer" is not heard as "say ...".
		freeCost = 2
	}
	var starts, continues []int32
	for id := 0; id < tv.Size(); id++ {
		switch label := int32(id + 1); {
		case label == blank:
		case tv.StartsWord(id):
			starts = append(starts, label)
		default:
			continues = append(continues, label)
		}
	}
	// wildcard builds the states of a wildcard: its first token states,
	// and the nodes its last token ends in.
	wildcard := func(one bool) (firsts, last []*node) {
		if !one {
			w, wb := f.addState(), f.addState()
			for _, label := range append(slices.Clone(starts), continues...) {
				f.addArc(w, fstArc{ilabel: label, weight: freeCost, next: w})
				f.addArc(wb, fstArc{ilabel: label, weight: freeCost, next: w})
			}
			f.addArc(w, fstArc{ilabel: blank, next: wb})
			f.addArc(wb, fstArc{ilabel: blank, next: wb})
			for _, label := range starts {
				firsts = append(firsts, &node{token: label, state: w, blankState: wb, cost: freeCost, reaches: -1})
			}
			return firsts, []*node{{token: -1, state: wb, blankState: wb, reaches: -1}}
		}
		sb, x, xb, more := f.addState(), f.addState(), f.addState(), f.addState()
		for _, label := range continues {
			f.addArc(more, fstArc{ilabel: label, weight: freeCost, next: x})
		}
		f.addArc(sb, fstArc{ilabel: blank, next: sb})
		f.addArc(x, fstArc{ilabel: blank, next: xb})
		f.addArc(xb, fstArc{ilabel: blank, next: xb})
		for _, s := range []int32{sb, x, xb} {
			f.addArc(s, fstArc{next: more})
		}
		for _, label := range starts {
			q := f.addState()
			f.addArc(q, fstArc{ilabel: label, weight: freeCost, next: q})
			f.addArc(q, fstArc{ilabel: blank, next: sb})
			f.addArc(q, fstArc{next: more})
			firsts = append(firsts, &node{token: label, state: q, blankState: sb, cost: freeCost, reaches: -1})
		}
		return firsts, []*node{{token: -1, state: x, blankState: xb, reaches: -1}, {token: -1, state: sb, blankState: sb, reaches: -1}}
	}
	tries := make([]*node, len(words.Next))
	type way struct {
		gate int32
		to   int
	}
	gates := make([][]way, len(words.Next)) // by word-graph state
	var ends []*node
	type exit struct {
		one *node // a one-token word of AnyWord
		to  int
	}
	var exits []exit
	for s, next := range words.Next {
		top := &node{token: -1, children: map[int32]*node{}, reaches: -1}
		if s == 0 {
			top.state, top.blankState = root, root
		}
		tries[s] = top
		for w, to := range next {
			if grammar.IsGate(w) {
				f.gates = append(f.gates, w)
				gates[s] = append(gates[s], way{int32(len(f.gates)), to})
				continue
			}
			if grammar.IsWildcard(w) {
				firsts, last := wildcard(w == grammar.AnyWord)
				top.wild = append(top.wild, firsts...)
				if s == 0 {
					for _, first := range firsts {
						link(top, first)
					}
				}
				for _, e := range last {
					e.reaches = to
				}
				ends = append(ends, last...)
				if w == grammar.AnyWord {
					for _, first := range firsts {
						exits = append(exits, exit{first, to})
					}
				}
				continue
			}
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

	var free, endable []*node
	if words.Free[0] {
		free = append(free, tries[0])
	}
	// anyFirst is whether ok holds for a first token of state s, or past
	// its gates.
	var anyFirst func(s int, ok func(*node) bool) bool
	anyFirst = func(s int, ok func(*node) bool) bool {
		return slices.ContainsFunc(firstsOf(tries[s]), ok) ||
			slices.ContainsFunc(gates[s], func(g way) bool { return anyFirst(g.to, ok) })
	}
	starting := func(s int) bool { return anyFirst(s, func(*node) bool { return true }) || len(gates[s]) > 0 }
	wild := func(s int) bool { return anyFirst(s, func(n *node) bool { return n.cost > 0 }) }
	hubs := map[[2]int]int32{} // by word-graph state and the first token each leaves out, or -1
	var hubAt func(s int, except int32) int32
	hubAt = func(s int, except int32) int32 {
		firsts := firstsOf(tries[s])
		if except >= 0 && len(gates[s]) == 0 && !slices.ContainsFunc(firsts, func(n *node) bool { return n.token == except }) {
			except = -1
		}
		key := [2]int{s, int(except)}
		h, ok := hubs[key]
		if !ok {
			h = f.addState()
			for _, first := range firsts {
				if first.token != except {
					f.addArc(h, fstArc{ilabel: first.token, weight: first.cost, next: first.state})
				}
			}
			hubs[key] = h
			for _, g := range gates[s] {
				to := hubAt(g.to, except)
				if words.Free[g.to] || words.Endable[g.to] {
					// Dictation behind the gate, without what follows it.
					past := f.addState()
					f.addArc(past, fstArc{next: to})
					n := &node{token: except, state: past, blankState: past, reaches: g.to}
					if except >= 0 {
						n.blankState = f.addState()
					}
					if words.Endable[g.to] {
						endable = append(endable, n)
					} else {
						free = append(free, n)
					}
					to = past
				}
				f.addArc(h, fstArc{olabel: g.gate, next: to})
			}
		}
		return h
	}
	if len(gates[0]) > 0 {
		f.addArc(root, fstArc{next: hubAt(0, -1)})
	}
	hub := func(except int32) int32 { return hubAt(words.Command, except) }
	for _, e := range ends {
		if starting(e.reaches) {
			f.addArc(e.blankState, fstArc{next: hubAt(e.reaches, -1)})
			if e.blankState != e.state {
				f.addArc(e.state, fstArc{next: hubAt(e.reaches, e.token)})
			}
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
	// A one-token word goes on without a blank, as a word's last token
	// does, but not to a wildcard: that would take a hub per token.
	for _, x := range exits {
		if !wild(x.to) && starting(x.to) {
			f.addArc(x.one.state, fstArc{next: hubAt(x.to, x.one.token)})
		}
		if words.Link[x.to] {
			f.addArc(x.one.state, fstArc{next: hub(x.one.token)})
		}
		if words.Final[x.to] {
			f.finals[x.one.state] = 0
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
		freeHubs := map[int32]int32{} // by the token each leaves out, or -1
		freeHub := func(except int32) int32 {
			h, ok := freeHubs[except]
			if !ok {
				h = f.addState()
				freeHubs[except] = h
			}
			return h
		}
		for _, n := range from {
			f.addArc(n.blankState, fstArc{next: freeHub(-1)})
			if n.state != n.blankState {
				f.addArc(n.state, fstArc{next: freeHub(n.token)})
			}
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
			for except, h := range freeHubs {
				if except != label {
					f.addArc(h, fstArc{ilabel: label, weight: freeCost, next: to(label)})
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
		f.addArc(root, fstArc{ilabel: int32(id + 1), weight: garbageCost + garbageEntry, next: g})
		f.addArc(g, fstArc{ilabel: int32(id + 1), weight: garbageCost, next: g})
	}
	return f, nil
}

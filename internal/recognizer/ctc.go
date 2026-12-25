package recognizer

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/scorer"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

// ctcModel is a loaded CTC model, which every vocabulary shares. Each has
// a graph of its own to search the model's scores with, which only
// accepts whole phrases of the vocabulary, or a costly garbage path.
type ctcModel struct {
	scorer.Model
	info scorer.Info
	log  func(format string, args ...any)
}

// newCTC runs a streaming model as the ctc mode, and one that scores
// whole segments as the offline mode.
func newCTC(cfg Config) (Recognizer, error) {
	path, err := CTCModel(cfg.ModelDir, cfg.Int8)
	if err != nil {
		return nil, err
	}
	info, err := scorer.Describe(path)
	if err != nil {
		return nil, err
	}
	if info.Streaming != (cfg.Mode == "ctc") {
		return nil, fmt.Errorf("%s cannot run the %s mode", cfg.ModelDir, cfg.Mode)
	}
	model, err := scorer.Open(scorer.Config{Model: path, Tokens: filepath.Join(cfg.ModelDir, "tokens.txt"), Threads: cfg.Threads})
	if err != nil {
		return nil, err
	}
	m := &ctcModel{Model: model, info: info, log: cfg.Log}
	if m.log == nil {
		m.log = func(string, ...any) {}
	}
	a, err := newASR(cfg, m.build, model.Close)
	if err != nil {
		model.Close()
		return nil, err
	}
	a.spells = true
	return a, nil
}

func (m *ctcModel) build(cfg Config, v Vocabulary, _ *grammar.Matcher, tv *tokens.Vocab, _ string) (decoder, bool, error) {
	g, cached, err := ctcGraph(cfg, v, tv)
	if err != nil {
		return nil, false, err
	}
	return ctcDecoder{ctcModel: m, g: g, tv: tv, blank: blankOf(tv)}, cached, nil
}

func blankOf(tv *tokens.Vocab) int32 { return int32(max(tv.ID("<blk>"), 0)) }

type ctcDecoder struct {
	*ctcModel
	g     *searchGraph
	tv    *tokens.Vocab
	blank int32
}

func (d ctcDecoder) partials() bool { return d.info.Streaming }
func (d ctcDecoder) close()         {}

func (d ctcDecoder) newStream() segment {
	if d.info.Streaming {
		return &ctcSegment{d: d, search: newSearch(d.g, d.g.opened(nil))}
	}
	w := &wholeSegment{d: d}
	w.setTags(nil)
	return w
}

// wholeSegment decodes once the segment ends, with the tags on then.
type wholeSegment struct {
	offlineSegment
	d ctcDecoder
}

func (w *wholeSegment) setTags(on map[string][]string) {
	open := w.d.g.opened(on)
	w.decode = func(audio []float32) hypothesis { return w.d.decode(audio, open) }
}

// decode reads a segment whole, passing the gates open.
func (d ctcDecoder) decode(audio []float32, open []bool) hypothesis {
	rows, err := d.Score(audio)
	if err != nil {
		d.log("cannot score speech: %v", err)
	}
	return d.search(rows, open)
}

// search is what rows say, passing the gates open.
func (d ctcDecoder) search(rows [][]float32, open []bool) hypothesis {
	s := newSearch(d.g, open)
	for _, r := range rows {
		s.advance(r)
	}
	h, _ := d.heard(s)
	h.every = d.every(rows, open)
	return h
}

// every is what rows say with every gate open, or nil when they are.
func (d ctcDecoder) every(rows [][]float32, open []bool) func() hypothesis {
	if !slices.Contains(open, false) || len(rows) == 0 {
		return nil
	}
	return func() hypothesis { return d.search(rows, d.g.opened(nil)) }
}

// heard is the words of the best path that ends a phrase, or false when
// none does.
func (d ctcDecoder) heard(s *search) (h hypothesis, ok bool) {
	labels, ok := s.best()
	var text strings.Builder
	prev := int32(-1)
	for frame, l := range labels {
		if l != d.blank && l != prev {
			text.WriteString(d.tv.Piece(int(l)))
			h.times = append(h.times, float32(float64(frame)*d.info.FrameSeconds))
		}
		prev = l
	}
	h.text = grammar.Normalize(strings.ReplaceAll(text.String(), "▁", " "))
	return h, ok
}

// ctcSegment decodes as audio arrives.
type ctcSegment struct {
	d      ctcDecoder
	stream scorer.Stream // nil before any audio
	search *search
	rows   [][]float32 // the segment's scores, to search again, unless there are too many
	frames int         // in the segment
	last   hypothesis
}

// keepRows is how many seconds of scores a segment keeps.
const keepRows = ringSeconds

func (c *ctcSegment) accept(samples []float32) {
	var err error
	if c.stream == nil {
		if c.stream, err = c.d.NewStream(); err != nil {
			c.stream = nil
			c.d.log("cannot score speech: %v", err)
			return
		}
	}
	rows, err := c.stream.Accept(samples)
	if err != nil {
		c.d.log("cannot score speech: %v", err)
	}
	c.frames += len(rows)
	if float64(c.frames)*c.d.info.FrameSeconds <= keepRows {
		c.rows = append(c.rows, rows...)
	} else {
		c.rows = nil
	}
	c.read(rows)
}

func (c *ctcSegment) read(rows [][]float32) {
	for _, r := range rows {
		c.search.advance(r)
	}
	if len(rows) == 0 {
		return
	}
	if h, ok := c.d.heard(c.search); ok {
		c.last = h
	}
}

// setTags searches the segment again, or, when it is too long to be kept,
// listens with the tags from here on.
func (c *ctcSegment) setTags(on map[string][]string) {
	open := c.d.g.opened(on)
	if slices.Equal(open, c.search.open) {
		return
	}
	c.search.open = open
	if c.frames == len(c.rows) {
		c.search.restart()
		c.last = hypothesis{}
		c.read(c.rows)
	}
}

func (c *ctcSegment) heard() hypothesis { return c.last }

func (c *ctcSegment) end(_, _ int64) func() hypothesis {
	h := c.last
	h.every = c.d.every(c.rows, c.search.open)
	return func() hypothesis { return h }
}

func (c *ctcSegment) reset() {
	if c.stream != nil {
		c.stream.Reset()
	}
	c.search.restart()
	c.rows, c.frames, c.last = nil, 0, hypothesis{}
}

func (c *ctcSegment) close() {
	if c.stream != nil {
		c.stream.Close()
	}
}

// ctcGraph returns v's CTC decoding graph, built unless an earlier build
// cached it (cached).
func ctcGraph(cfg Config, v Vocabulary, tv *tokens.Vocab) (g *searchGraph, cached bool, err error) {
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
	var key string
	if cfg.GraphCache != "" {
		key = cache.key(cfg, v, garbage, cfg.FreeCost)
		if g, ok := cache.get(key); ok {
			return g, true, nil
		}
	}
	build := func() error {
		// Its gates are of grammars by their places, as the key is.
		m, err := v.placed().matcher()
		if err != nil {
			return err
		}
		f, err := buildCtcGraph(m.GatedGraph(), tv, garbage, cfg.FreeCost)
		if err != nil {
			return err
		}
		g = newSearchGraph(f)
		if cfg.GraphCache != "" {
			return cache.put(key, g)
		}
		return nil
	}
	if cfg.ahead {
		// The build yields to recognition.
		err = LowPriority(build)
	} else {
		err = build()
	}
	return g, false, err
}

// buildCtcGraph compiles a word graph into a CTC decoding graph. Input
// labels are token id + 1, with 0 as epsilon. The words leaving each word-graph state form a token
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
// A gate of the word graph is an epsilon arc to the hub of the state it
// leads to, or, where more than words may follow, to a state that leads on
// as the end of a word does.
func buildCtcGraph(words *grammar.Graph, tv *tokens.Vocab, garbageCost, freeCost float32) (*fst, error) {
	blank := blankOf(tv) + 1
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
	}
	newNode := func(token int32) *node {
		q, b := f.addState(), f.addState()
		f.addArc(q, fstArc{ilabel: token, next: q})
		f.addArc(q, fstArc{ilabel: blank, next: b})
		f.addArc(b, fstArc{ilabel: blank, next: b})
		return &node{token: token, state: q, blankState: b, children: map[int32]*node{}}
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
				firsts = append(firsts, &node{token: label, state: w, blankState: wb, cost: freeCost})
			}
			return firsts, []*node{{token: -1, state: wb, blankState: wb}}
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
			firsts = append(firsts, &node{token: label, state: q, blankState: sb, cost: freeCost})
		}
		return firsts, []*node{{token: -1, state: x, blankState: xb}, {token: -1, state: sb, blankState: sb}}
	}
	tries := make([]*node, len(words.Next))
	type way struct {
		gate int32
		to   int
	}
	gates := make([][]way, len(words.Next)) // out of each word-graph state
	places := map[string]int32{}
	// end is a state where a word of the word graph, or a gate, has led to
	// its state to, and the token read last if no blank followed, or -1.
	type end struct {
		state, token int32
		to           int
	}
	var ends []end
	ended := func(n *node, to int) {
		ends = append(ends, end{n.blankState, -1, to})
		if n.state != n.blankState {
			ends = append(ends, end{n.state, n.token, to})
		}
	}
	type exit struct {
		one *node // a one-token word of AnyWord
		to  int
	}
	var exits []exit
	for s, next := range words.Next {
		top := &node{token: -1, children: map[int32]*node{}}
		if s == 0 {
			top.state, top.blankState = root, root
		}
		tries[s] = top
		for w, to := range next {
			if grammar.IsGate(w) {
				if places[w] == 0 {
					f.gates = append(f.gates, w)
					places[w] = int32(len(f.gates))
				}
				gates[s] = append(gates[s], way{places[w], to})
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
				for _, n := range last {
					ended(n, to)
				}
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
			ended(cur, to)
		}
	}

	var free, endable []end
	if words.Free[0] {
		free = append(free, end{root, -1, 0})
	}
	// anyFrom is whether ok holds for state s or one past its gates, which
	// may lead back to it.
	anyFrom := func(s int, ok func(s int) bool) bool {
		seen := []int{s}
		for i := 0; i < len(seen); i++ {
			if ok(seen[i]) {
				return true
			}
			for _, g := range gates[seen[i]] {
				if !slices.Contains(seen, g.to) {
					seen = append(seen, g.to)
				}
			}
		}
		return false
	}
	// mayStart is whether token may come next from state s. Past a gate to
	// dictation or another command, any may.
	mayStart := func(s int, token int32) bool {
		return token >= 0 && anyFrom(s, func(to int) bool {
			return to != s && (words.Free[to] || words.Endable[to] || words.Link[to]) || tries[to].children[token] != nil ||
				slices.ContainsFunc(tries[to].wild, func(n *node) bool { return n.token == token })
		})
	}
	leads := func(s int) bool { return len(tries[s].children)+len(tries[s].wild)+len(gates[s]) > 0 }
	hubs := map[[2]int]int32{} // by word-graph state and the first token each leaves out, or -1
	var hubAt func(s int, except int32) int32
	past := map[end]int32{} // the state past a gate, by what it is the end of
	pass := func(from int32, s int, token int32) {
		for _, g := range gates[s] {
			if !words.Final[g.to] && !words.Link[g.to] && !words.Free[g.to] && !words.Endable[g.to] {
				f.addArc(from, fstArc{gate: g.gate, next: hubAt(g.to, token)})
				continue
			}
			e := end{token: token, to: g.to}
			p, ok := past[e]
			if !ok {
				p = f.addState()
				past[e] = p
				e.state = p
				ends = append(ends, e)
			}
			f.addArc(from, fstArc{gate: g.gate, next: p})
		}
	}
	hubAt = func(s int, except int32) int32 {
		if !mayStart(s, except) {
			except = -1
		}
		key := [2]int{s, int(except)}
		h, ok := hubs[key]
		if !ok {
			h = f.addState()
			for _, first := range firstsOf(tries[s]) {
				if first.token != except {
					f.addArc(h, fstArc{ilabel: first.token, weight: first.cost, next: first.state})
				}
			}
			hubs[key] = h
			pass(h, s, except)
		}
		return h
	}
	pass(root, 0, -1)
	hub := func(except int32) int32 { return hubAt(words.Command, except) }
	// A one-token word goes on without a blank, as a word's last token
	// does, but not to a wildcard or, past a gate, to dictation: that would
	// take a hub per token.
	for _, x := range exits {
		if leads(x.to) && !anyFrom(x.to, func(s int) bool {
			return len(tries[s].wild) > 0 || s != x.to && (words.Free[s] || words.Endable[s])
		}) {
			f.addArc(x.one.state, fstArc{next: hubAt(x.to, x.one.token)})
		}
		if words.Link[x.to] {
			f.addArc(x.one.state, fstArc{next: hub(x.one.token)})
		}
		if words.Final[x.to] {
			f.finals[x.one.state] = 0
		}
	}
	// Hubs add the ends their gates lead to.
	for i := 0; i < len(ends); i++ {
		e := ends[i]
		if leads(e.to) {
			f.addArc(e.state, fstArc{next: hubAt(e.to, e.token)})
		}
		if words.Link[e.to] {
			f.addArc(e.state, fstArc{next: hub(e.token)})
		}
		if words.Final[e.to] {
			f.finals[e.state] = 0
		}
		switch {
		case words.Endable[e.to]:
			endable = append(endable, e)
		case words.Free[e.to]:
			free = append(free, e)
		}
	}
	for i, from := range [][]end{free, endable} {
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
			f.addArc(n.state, fstArc{next: freeHub(n.token)})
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
		f.addArc(root, fstArc{ilabel: int32(id + 1), weight: garbageCost, next: g})
		f.addArc(g, fstArc{ilabel: int32(id + 1), weight: garbageCost, next: g})
	}
	return f, nil
}

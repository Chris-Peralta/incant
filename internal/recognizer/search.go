package recognizer

import (
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	lx "github.com/k2-fsa/sherpa-onnx-go-linux/v2"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

// SearchNs and ModelNs are the time spent in each.
var SearchNs, ModelNs, BuildNs, SearchFrames, SearchTokens atomic.Int64

type emitArc struct {
	label, next int32
	weight      float32
}
type epsArc struct {
	gate, next int32
	weight     float32
}

// searchGraph is an fst to search: a state's arcs are those from its
// index to the next state's.
type searchGraph struct {
	start      int32
	final      []float32
	emitAt     []int32
	epsAt      []int32
	emit       []emitArc
	eps        []epsArc
	gates      []string
	blank      int32
	tv         *tokens.Vocab
	frameShift float32
}

func newSearchGraph(f *fst, tv *tokens.Vocab) *searchGraph {
	g := &searchGraph{start: f.start, gates: f.gates, tv: tv, blank: int32(max(tv.ID("<blk>"), 0)), frameShift: 0.08}
	ne, np := 0, 0
	for _, arcs := range f.arcs {
		for _, a := range arcs {
			if a.ilabel == 0 {
				np++
			} else {
				ne++
			}
		}
	}
	g.emit, g.eps = make([]emitArc, 0, ne), make([]epsArc, 0, np)
	for s, arcs := range f.arcs {
		g.emitAt, g.epsAt = append(g.emitAt, int32(len(g.emit))), append(g.epsAt, int32(len(g.eps)))
		w, ok := f.finals[int32(s)]
		if !ok {
			w = float32(math.Inf(1))
		}
		g.final = append(g.final, w)
		for _, a := range arcs {
			if a.ilabel == 0 {
				g.eps = append(g.eps, epsArc{a.olabel, a.next, a.weight})
			} else {
				g.emit = append(g.emit, emitArc{a.ilabel - 1, a.next, a.weight})
			}
		}
	}
	g.emitAt, g.epsAt = append(g.emitAt, int32(len(g.emit))), append(g.epsAt, int32(len(g.eps)))
	return g
}

// Kaldi's FasterDecoder's settings, as sherpa-onnx uses them.
const (
	beam      = 16.0
	maxActive = 3000
	minActive = 20
	beamDelta = 0.5
)

// step is one token of a path: the label read, and the step before.
type step struct{ prev, label int32 }

// tok is the best path to state.
type tok struct {
	cost  float64
	state int32
	step  int32
}

// search is Kaldi's FasterDecoder: a beam search for the cheapest path
// through g. Arcs of a gate that is not open are not there.
type search struct {
	g      *searchGraph
	open   []bool // by gate, from 1
	cur    []tok
	next   []tok
	at     []int32 // a state's place in the list being made, plus one
	steps  []step
	queue  []int32
	costs  []float64
	frames int
}

func newSearch(g *searchGraph, open []bool) *search {
	s := &search{g: g, open: open, at: make([]int32, len(g.final))}
	s.start()
	return s
}

func (s *search) start() {
	s.steps, s.frames = s.steps[:0], 0
	s.next = append(s.next[:0], tok{state: s.g.start, step: -1})
	s.at[s.g.start] = 1
	s.epsilons(math.Inf(1))
	s.swap()
}

// swap makes the list being made the current one.
func (s *search) swap() {
	for i := range s.next {
		s.at[s.next[i].state] = 0
	}
	s.cur, s.next = s.next, s.cur[:0]
}

func (s *search) epsilons(cutoff float64) {
	s.queue = s.queue[:0]
	for i := range s.next {
		s.queue = append(s.queue, int32(i))
	}
	for len(s.queue) > 0 {
		t := s.next[s.queue[len(s.queue)-1]]
		s.queue = s.queue[:len(s.queue)-1]
		if t.cost > cutoff {
			continue
		}
		for _, a := range s.g.eps[s.g.epsAt[t.state]:s.g.epsAt[t.state+1]] {
			if a.gate > 0 && !s.open[a.gate] {
				continue
			}
			n := tok{cost: t.cost + float64(a.weight), state: a.next, step: t.step}
			if n.cost > cutoff {
				continue
			}
			if at := s.at[a.next]; at == 0 {
				s.next = append(s.next, n)
				s.at[a.next] = int32(len(s.next))
				s.queue = append(s.queue, int32(len(s.next)-1))
			} else if n.cost < s.next[at-1].cost {
				s.next[at-1] = n
				s.queue = append(s.queue, at-1)
			}
		}
	}
}

// cutoff is the cost above which a path is dropped, and how far above the
// best a next one may be.
func (s *search) cutoff() (cut, adaptive float64, best int) {
	low := math.Inf(1)
	best = -1
	s.costs = s.costs[:0]
	for i := range s.cur {
		c := s.cur[i].cost
		s.costs = append(s.costs, c)
		if c < low {
			low, best = c, i
		}
	}
	if len(s.costs) > maxActive {
		if c := nth(s.costs, maxActive); c < low+beam {
			return c, c - low + beamDelta, best
		}
		s.costs = s.costs[:maxActive]
	}
	if len(s.costs) > minActive {
		if c := nth(s.costs, minActive); c > low+beam {
			return c, c - low + beamDelta, best
		}
	} else {
		return math.Inf(1), math.Inf(1), best
	}
	return low + beam, beam, best
}

// nth puts the kth smallest of v in its place, smaller ones before it.
func nth(v []float64, k int) float64 {
	lo, hi := 0, len(v)-1
	for lo < hi {
		p := v[(lo+hi)/2]
		i, j := lo, hi
		for i <= j {
			for v[i] < p {
				i++
			}
			for v[j] > p {
				j--
			}
			if i <= j {
				v[i], v[j] = v[j], v[i]
				i++
				j--
			}
		}
		if k <= j {
			hi = j
		} else if k >= i {
			lo = i
		} else {
			break
		}
	}
	return v[k]
}

// advance reads a frame of log probabilities.
func (s *search) advance(p []float32) {
	cut, adaptive, best := s.cutoff()
	limit := math.Inf(1)
	g := s.g
	if best >= 0 {
		t := s.cur[best]
		for _, a := range g.emit[g.emitAt[t.state]:g.emitAt[t.state+1]] {
			limit = min(limit, float64(a.weight)+t.cost-float64(p[a.label])+adaptive)
		}
	}
	for i := range s.cur {
		t := &s.cur[i]
		if t.cost >= cut {
			continue
		}
		for _, a := range g.emit[g.emitAt[t.state]:g.emitAt[t.state+1]] {
			c := float64(a.weight) + t.cost - float64(p[a.label])
			if c >= limit {
				continue
			}
			limit = min(limit, c+adaptive)
			at := s.at[a.next]
			if at == 0 {
				s.next = append(s.next, tok{state: a.next})
				at = int32(len(s.next))
				s.at[a.next] = at
			} else if c >= s.next[at-1].cost {
				continue
			}
			s.steps = append(s.steps, step{t.step, a.label})
			s.next[at-1] = tok{cost: c, state: a.next, step: int32(len(s.steps) - 1)}
		}
	}
	s.frames++
	SearchTokens.Add(int64(len(s.cur)))
	s.epsilons(limit)
	s.swap()
}

// best is the labels of the cheapest path that may end here, one a frame.
func (s *search) best() ([]int32, bool) {
	low, at := math.Inf(1), int32(-1)
	for _, t := range s.cur {
		if c := t.cost + float64(s.g.final[t.state]); c < low {
			low, at = c, t.step
		}
	}
	if math.IsInf(low, 1) {
		return nil, false
	}
	var out []int32
	for ; at >= 0; at = s.steps[at].prev {
		out = append(out, s.steps[at].label)
	}
	slices.Reverse(out)
	return out, true
}

func (s *search) hypothesis(labels []int32) hypothesis {
	var h hypothesis
	var b strings.Builder
	prev := int32(-1)
	for f, l := range labels {
		if l != s.g.blank && l != prev {
			b.WriteString(s.g.tv.Piece(int(l)))
			h.times = append(h.times, s.g.frameShift*float32(f))
		}
		prev = l
	}
	h.text = grammar.Normalize(strings.ReplaceAll(b.String(), "▁", " "))
	return h
}

// searcher is one recognizer, whose scores Incant searches itself.
type searcher struct {
	mu    sync.Mutex
	rec   *lx.OnlineRecognizer
	gated bool
}

func (sh *searcher) close() {
	if sh.rec != nil {
		lx.DeleteOnlineRecognizer(sh.rec)
	}
}

// graphs are shared by the recognizers of a process.
var graphs = struct {
	sync.Mutex
	m map[string]func() *searchGraph
}{m: map[string]func() *searchGraph{}}

func (sh *searcher) engine(cfg Config, v Vocabulary, m *grammar.Matcher, tv *tokens.Vocab, dir string) (decoder, bool, error) {
	garbage := cfg.AwakeGarbageCost
	if garbage == 0 {
		garbage = 8
	}
	k := v.key()
	graphs.Lock()
	get, ok := graphs.m[k]
	if !ok {
		get = sync.OnceValue(func() *searchGraph {
			t := time.Now()
			w := m.Graph
			if sh.gated {
				w = m.GatedGraph
			}
			f, err := buildCtcGraph(w(), tv, garbage, cfg.FreeCost)
			if err != nil {
				panic(err)
			}
			g := newSearchGraph(f, tv)
			BuildNs.Add(int64(time.Since(t)))
			return g
		})
		graphs.m[k] = get
	}
	graphs.Unlock()
	g := get()
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.rec == nil {
		c, err := onlineConfig(cfg)
		if err != nil {
			return nil, false, err
		}
		c.DecodingMethod = "greedy_search"
		sh.rec = lx.NewOnlineRecognizer(&c)
	}
	return searchDecoder{online{sh.rec}, g}, ok, nil
}

type searchDecoder struct {
	online
	g *searchGraph
}

func (d searchDecoder) newStream() segment {
	s := &searchSegment{d: d, s: lx.NewOnlineStream(d.rec), open: make([]bool, len(d.g.gates)+1)}
	for i := range s.open {
		s.open[i] = true
	}
	s.search = newSearch(d.g, s.open)
	return s
}
func (searchDecoder) close() {}

type searchSegment struct {
	d      searchDecoder
	s      *lx.OnlineStream
	open   []bool
	search *search
	scores []float32 // of the segment so far
	size   int
	last   hypothesis
}

// setTags opens the gates of the tags on, and searches the segment again.
func (o *searchSegment) setTags(on map[string][]string) {
	changed := false
	for i, g := range o.d.g.gates {
		is := on == nil || grammar.GateOn(g, on)
		changed = changed || is != o.open[i+1]
		o.open[i+1] = is
	}
	if !changed {
		return
	}
	o.search.start()
	o.last = hypothesis{}
	o.advance(o.scores)
}

func (o *searchSegment) advance(p []float32) {
	if len(p) == 0 {
		return
	}
	t := time.Now()
	for ; len(p) > 0; p = p[o.size:] {
		o.search.advance(p[:o.size])
		SearchFrames.Add(1)
	}
	if labels, ok := o.search.best(); ok {
		o.last = o.search.hypothesis(labels)
	}
	SearchNs.Add(int64(time.Since(t)))
}

func (o *searchSegment) accept(samples []float32) {
	t := time.Now()
	o.s.AcceptWaveform(Rate, samples)
	for o.d.rec.IsReady(o.s) {
		o.d.rec.Decode(o.s)
		p, size := o.s.CtcLogProbs()
		ModelNs.Add(int64(time.Since(t)))
		o.size = size
		o.scores = append(o.scores, p...)
		o.advance(p)
		t = time.Now()
	}
	ModelNs.Add(int64(time.Since(t)))
}

func (o *searchSegment) heard() hypothesis { return o.last }

func (o *searchSegment) end(_, _ int64) func() hypothesis {
	h := o.heard()
	return func() hypothesis { return h }
}

func (o *searchSegment) reset() {
	o.d.rec.Reset(o.s)
	o.scores, o.last = o.scores[:0], hypothesis{}
	o.search.start()
}
func (o *searchSegment) close() { lx.DeleteOnlineStream(o.s) }

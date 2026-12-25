package recognizer

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"slices"
	"unsafe"

	"github.com/Chris-Peralta/incant/grammar"
)

// emitArc reads a frame as the token label.
type emitArc struct {
	label, next int32
	weight      float32
}

// epsArc reads nothing. One with a gate, a place in the graph's gates plus
// one, is there while that is open.
type epsArc struct {
	gate, next int32
	weight     float32
}

// searchGraph is an fst laid out to search: a state's arcs are those from
// its place in emitAt or epsAt to the next state's.
type searchGraph struct {
	start         int32
	final         []float32 // cost of ending in each state, infinite where no phrase ends
	emitAt, epsAt []int32
	emit          []emitArc
	eps           []epsArc
	gates         []string
}

func newSearchGraph(f *fst) *searchGraph {
	emits, epsilons := 0, 0
	for _, arcs := range f.arcs {
		for _, a := range arcs {
			if a.ilabel == 0 {
				epsilons++
			} else {
				emits++
			}
		}
	}
	g := &searchGraph{start: f.start, gates: f.gates, final: make([]float32, len(f.arcs)),
		emitAt: make([]int32, len(f.arcs)+1), epsAt: make([]int32, len(f.arcs)+1),
		emit: make([]emitArc, 0, emits), eps: make([]epsArc, 0, epsilons)}
	for s, arcs := range f.arcs {
		if w, ok := f.finals[int32(s)]; ok {
			g.final[s] = w
		} else {
			g.final[s] = float32(math.Inf(1))
		}
		for _, a := range arcs {
			if a.ilabel == 0 {
				g.eps = append(g.eps, epsArc{a.gate, a.next, a.weight})
			} else {
				g.emit = append(g.emit, emitArc{a.ilabel - 1, a.next, a.weight})
			}
		}
		g.emitAt[s+1], g.epsAt[s+1] = int32(len(g.emit)), int32(len(g.eps))
	}
	return g
}

// opened is which of g's gates the tags on open: all while nil.
func (g *searchGraph) opened(on map[string][]string) []bool {
	open := make([]bool, len(g.gates))
	for i, gate := range g.gates {
		open[i] = on == nil || grammar.GateOn(gate, on)
	}
	return open
}

// bytesOf is the memory of s, which this machine alone reads again.
func bytesOf[T any](s []T) []byte {
	var one T
	return unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(s))), len(s)*int(unsafe.Sizeof(one)))
}

func (g *searchGraph) parts() [][]byte {
	return [][]byte{bytesOf(g.final), bytesOf(g.emitAt), bytesOf(g.epsAt), bytesOf(g.emit), bytesOf(g.eps)}
}

func (g *searchGraph) writeFile(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	buf, sum := bufio.NewWriter(f), crc32.New(castagnoli)
	w := io.MultiWriter(buf, sum)
	gates, err := json.Marshal(g.gates)
	if err != nil {
		return err
	}
	binary.Write(w, binary.LittleEndian, []int64{int64(g.start), int64(len(g.final)), int64(len(g.emit)), int64(len(g.eps)), int64(len(gates))})
	w.Write(gates)
	for _, p := range g.parts() {
		w.Write(p)
	}
	binary.Write(buf, binary.LittleEndian, sum.Sum32())
	if err := buf.Flush(); err != nil {
		return err
	}
	return f.Close()
}

// castagnoli is a checksum the processor computes.
var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func readSearchGraph(path string) (*searchGraph, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	sum := crc32.New(castagnoli)
	r := io.TeeReader(f, sum)
	var head [5]int64
	if err := binary.Read(r, binary.LittleEndian, &head); err != nil {
		return nil, err
	}
	states, emits, epsilons, names := head[1], head[2], head[3], head[4]
	size := int64(unsafe.Sizeof(head)) + names + 12*states + 8 +
		emits*int64(unsafe.Sizeof(emitArc{})) + epsilons*int64(unsafe.Sizeof(epsArc{})) + crc32.Size
	if min(states, emits, epsilons, names) < 0 || max(states, emits, epsilons, names) > info.Size() || size != info.Size() {
		return nil, fmt.Errorf("%s is damaged", path)
	}
	g := &searchGraph{start: int32(head[0]), final: make([]float32, states),
		emitAt: make([]int32, states+1), epsAt: make([]int32, states+1),
		emit: make([]emitArc, emits), eps: make([]epsArc, epsilons)}
	gates := make([]byte, names)
	for _, p := range append([][]byte{gates}, g.parts()...) {
		if _, err := io.ReadFull(r, p); err != nil {
			return nil, err
		}
	}
	var want uint32
	if err := binary.Read(f, binary.LittleEndian, &want); err != nil || want != sum.Sum32() {
		return nil, fmt.Errorf("%s is damaged", path)
	}
	return g, json.Unmarshal(gates, &g.gates)
}

// How far the search looks: sherpa-onnx's settings of Kaldi's
// FasterDecoder.
const (
	beam      = 16.0
	maxActive = 3000
	minActive = 20
	beamDelta = 0.5
)

// step is one token of a path: the label read, and the step before, or -1.
type step struct{ prev, label int32 }

// path is the cheapest way found to state, and its last step.
type path struct {
	cost  float64
	state int32
	step  int32
}

// search looks for the cheapest path through a graph, a frame at a time,
// as Kaldi's FasterDecoder does.
type search struct {
	g         *searchGraph
	open      []bool // the gates
	least     int    // how many paths are kept however costly
	cur, next []path
	at        []int32 // each state's place in next, plus one
	steps     []step
	trimAt    int
	queue     []int32   // scratch
	costs     []float64 // scratch
}

// newSearch passes the gates open, as opened gives them.
func newSearch(g *searchGraph, open []bool) *search {
	s := &search{g: g, open: open, least: minActive, at: make([]int32, len(g.final))}
	s.restart()
	return s
}

func (s *search) restart() {
	s.steps, s.trimAt = s.steps[:0], minTrim
	s.next = append(s.next[:0], path{state: s.g.start, step: -1})
	s.at[s.g.start] = 1
	s.epsilons(math.Inf(1))
	s.swap()
}

// swap makes next the current paths.
func (s *search) swap() {
	for i := range s.next {
		s.at[s.next[i].state] = 0
	}
	s.cur, s.next = s.next, s.cur[:0]
}

// epsilons follows the arcs of next that read nothing.
func (s *search) epsilons(cutoff float64) {
	s.queue = s.queue[:0]
	for i := range s.next {
		s.queue = append(s.queue, int32(i))
	}
	for len(s.queue) > 0 {
		p := s.next[s.queue[len(s.queue)-1]]
		s.queue = s.queue[:len(s.queue)-1]
		if p.cost > cutoff {
			continue
		}
		for _, a := range s.g.eps[s.g.epsAt[p.state]:s.g.epsAt[p.state+1]] {
			if a.gate > 0 && !s.open[a.gate-1] {
				continue
			}
			n := path{cost: p.cost + float64(a.weight), state: a.next, step: p.step}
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

// cutoff is the cost from which a current path is dropped, how far above
// the best the next ones may be, and which path is best.
func (s *search) cutoff() (cut, width float64, best int) {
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
	if len(s.costs) <= s.least {
		return math.Inf(1), math.Inf(1), best
	}
	if len(s.costs) > maxActive {
		if c := nth(s.costs, maxActive); c < low+beam {
			return c, c - low + beamDelta, best
		}
		s.costs = s.costs[:maxActive]
	}
	if c := nth(s.costs, s.least); c > low+beam {
		return c, c - low + beamDelta, best
	}
	return low + beam, beam, best
}

// nth is the kth smallest of v, from 0, which it moves to v[k], the
// smaller ones before it.
func nth(v []float64, k int) float64 {
	lo, hi := 0, len(v)-1
	for lo < hi {
		pivot := v[(lo+hi)/2]
		i, j := lo, hi
		for i <= j {
			for v[i] < pivot {
				i++
			}
			for v[j] > pivot {
				j--
			}
			if i <= j {
				v[i], v[j] = v[j], v[i]
				i++
				j--
			}
		}
		switch {
		case k <= j:
			hi = j
		case k >= i:
			lo = i
		default:
			return v[k]
		}
	}
	return v[k]
}

// advance reads a frame of log probabilities.
func (s *search) advance(row []float32) {
	g := s.g
	cut, width, best := s.cutoff()
	limit := math.Inf(1)
	if best >= 0 {
		p := s.cur[best]
		for _, a := range g.emit[g.emitAt[p.state]:g.emitAt[p.state+1]] {
			limit = min(limit, float64(a.weight)+p.cost-float64(row[a.label])+width)
		}
	}
	for _, p := range s.cur {
		if p.cost >= cut {
			continue
		}
		for _, a := range g.emit[g.emitAt[p.state]:g.emitAt[p.state+1]] {
			c := float64(a.weight) + p.cost - float64(row[a.label])
			if c >= limit {
				continue
			}
			limit = min(limit, c+width)
			at := s.at[a.next]
			if at == 0 {
				s.next = append(s.next, path{state: a.next})
				at = int32(len(s.next))
				s.at[a.next] = at
			} else if c >= s.next[at-1].cost {
				continue
			}
			s.steps = append(s.steps, step{p.step, a.label})
			s.next[at-1] = path{cost: c, state: a.next, step: int32(len(s.steps) - 1)}
		}
	}
	s.epsilons(limit)
	s.swap()
	s.trim()
}

// minTrim is the fewest steps worth trimming.
const minTrim = 1 << 16

// trim drops the steps that no current path took, once they have doubled.
func (s *search) trim() {
	if len(s.steps) < s.trimAt {
		return
	}
	to := make([]int32, len(s.steps)) // where each step goes; 0 for nowhere
	for _, p := range s.cur {
		for i := p.step; i >= 0 && to[i] == 0; i = s.steps[i].prev {
			to[i] = 1
		}
	}
	n := int32(0)
	for i, st := range s.steps {
		if to[i] == 0 {
			continue
		}
		if st.prev >= 0 {
			st.prev = to[st.prev]
		}
		s.steps[n], to[i] = st, n
		n++
	}
	for i := range s.cur {
		if at := s.cur[i].step; at >= 0 {
			s.cur[i].step = to[at]
		}
	}
	s.steps = s.steps[:n]
	s.trimAt = max(2*len(s.steps), minTrim)
}

// best is the labels of the cheapest path that ends a phrase here, one a
// frame, or false when none does.
func (s *search) best() ([]int32, bool) {
	low, at := math.Inf(1), int32(-1)
	for _, p := range s.cur {
		if c := p.cost + float64(s.g.final[p.state]); c < low {
			low, at = c, p.step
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

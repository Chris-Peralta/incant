package grammar

import (
	"math/rand"
	"strings"
)

// sampleWords fill <text> in sampled phrases.
var sampleWords = []string{"buffer", "window", "next", "line", "value", "file", "list", "name", "error", "test"}

// Sample returns a random phrase in which slot binds entry, or that says
// the literal when slot is a Literal, or false when no template can say
// it. So that phrases stay short, optional parts are said one time in
// five and a rule takes its shortest alternative three times in four;
// slots no phrase can fill are avoided.
func (m *Matcher) Sample(r *rand.Rand, slot, entry string) (string, bool) {
	s := sampler{m: m, r: r, slot: slot, entry: strings.Fields(entry), reach: map[string]bool{}, fill: map[string]bool{}}
	var ok []seq
	for _, t := range m.templates {
		if s.seqReaches(t.seq) && s.seqFills(t.seq) {
			ok = append(ok, t.seq)
		}
	}
	if len(ok) == 0 {
		return "", false
	}
	var words []string
	s.seq(ok[r.Intn(len(ok))], true, &words)
	return strings.Join(words, " "), true
}

type sampler struct {
	m     *Matcher
	r     *rand.Rand
	slot  string
	entry []string
	reach map[string]bool // rules that can bind slot
	fill  map[string]bool // rules some phrase can say
	later map[string]bool // lists the client fills at runtime, taken as filled
}

func (s *sampler) nodeReaches(n node) bool {
	switch {
	case n.isOpt:
		return s.seqReaches(n.optional) && s.seqFills(n.optional)
	case n.slot == s.slot, n.literal != nil && Literal(strings.Join(n.literal, " ")) == s.slot:
		return true
	case n.slot != "":
		alts, ok := s.m.rules[n.slot]
		if !ok {
			return false
		}
		if v, seen := s.reach[n.slot]; seen {
			return v
		}
		s.reach[n.slot] = false
		for _, a := range alts {
			if s.seqReaches(a) && s.seqFills(a) {
				s.reach[n.slot] = true
			}
		}
		return s.reach[n.slot]
	}
	return false
}

func (s *sampler) seqReaches(q seq) bool {
	for _, n := range q {
		if s.nodeReaches(n) {
			return true
		}
	}
	return false
}

func (s *sampler) nodeFills(n node) bool {
	switch {
	case n.isOpt, n.slot == "", n.slot == FreeSlot, n.slot == WordSlot:
		return true
	case n.slot == s.slot:
		return true
	}
	if alts, ok := s.m.rules[n.slot]; ok {
		if v, seen := s.fill[n.slot]; seen {
			return v
		}
		s.fill[n.slot] = false
		for _, a := range alts {
			if s.seqFills(a) {
				s.fill[n.slot] = true
			}
		}
		return s.fill[n.slot]
	}
	return len(s.m.slots[n.slot]) > 0 || s.later[n.slot]
}

func (s *sampler) seqFills(q seq) bool {
	for _, n := range q {
		if !s.nodeFills(n) {
			return false
		}
	}
	return true
}

// seq says q, binding the entry in one node that can when need is set.
func (s *sampler) seq(q seq, need bool, words *[]string) {
	forced := -1
	if need {
		var can []int
		for i, n := range q {
			if s.nodeReaches(n) {
				can = append(can, i)
			}
		}
		forced = can[s.r.Intn(len(can))]
	}
	for i, n := range q {
		s.node(n, i == forced, words)
	}
}

func (s *sampler) node(n node, need bool, words *[]string) {
	switch {
	case n.isOpt:
		if need || (s.seqFills(n.optional) && s.r.Intn(5) == 0) {
			s.seq(n.optional, need, words)
		}
	case n.literal != nil:
		*words = append(*words, n.literal...)
	case n.slot == FreeSlot:
		for range 1 + s.r.Intn(2) {
			*words = append(*words, sampleWords[s.r.Intn(len(sampleWords))])
		}
	case n.slot == WordSlot:
		*words = append(*words, sampleWords[s.r.Intn(len(sampleWords))])
	case need && n.slot == s.slot:
		*words = append(*words, s.entry...)
	case n.slot != "":
		if alts, ok := s.m.rules[n.slot]; ok {
			var can, short []seq
			for _, a := range alts {
				if s.seqFills(a) && (!need || s.seqReaches(a)) {
					can = append(can, a)
				}
			}
			least := -1
			for _, a := range can {
				switch n := s.shortest(a); {
				case least < 0 || n < least:
					least, short = n, []seq{a}
				case n == least:
					short = append(short, a)
				}
			}
			if s.r.Intn(4) > 0 {
				can = short
			}
			s.seq(can[s.r.Intn(len(can))], need, words)
			return
		}
		entries := s.m.slots[n.slot]
		*words = append(*words, entries[s.r.Intn(len(entries))]...)
	default:
		*words = append(*words, n.word)
	}
}

// shortest is the fewest words q can be said in, entries counting one.
func (s *sampler) shortest(q seq) int {
	n := 0
	for _, nd := range q {
		switch {
		case nd.isOpt:
		case nd.slot == "":
			n++
		case nd.slot == FreeSlot, nd.slot == WordSlot:
			n++
		default:
			alts, ok := s.m.rules[nd.slot]
			if !ok {
				n++
				continue
			}
			least := -1
			for _, a := range alts {
				if l := s.shortest(a); s.seqFills(a) && (least < 0 || l < least) {
					least = l
				}
			}
			n += max(least, 0)
		}
	}
	return n
}

// SampleCommand returns a random command of a chained vocabulary, one
// that another may follow when links is set.
func (m *Matcher) SampleCommand(r *rand.Rand, links bool) (string, bool) {
	s := sampler{m: m, r: r, reach: map[string]bool{}, fill: map[string]bool{}}
	var ok []seq
	for _, t := range m.templates {
		if m.chain != nil && !t.alone && (t.links || !links) && s.seqFills(t.seq) {
			ok = append(ok, t.seq)
		}
	}
	if len(ok) == 0 {
		return "", false
	}
	var words []string
	s.seq(ok[r.Intn(len(ok))], false, &words)
	return strings.Join(words, " "), true
}

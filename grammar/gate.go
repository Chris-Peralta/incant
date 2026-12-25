package grammar

import (
	"maps"
	"slices"
	"strings"
)

// A gate labels a word graph's transition into what only some tags turn
// on. It is no word: a decoder passes it, hearing nothing, while GateOn.
const gateMark = "\x00"

// gated is s behind a gate, if it has tags.
func (s seq) gated(grammar string, when []string) seq {
	if len(when) == 0 {
		return s
	}
	label := gateMark + grammar + gateMark + strings.Join(when, gateMark)
	return append(seq{{word: label}}, s...)
}

// IsGate is whether a word graph label is a gate.
func IsGate(label string) bool { return strings.HasPrefix(label, gateMark) }

// GateOn is whether one of the tags on, by the grammar's name, opens the
// gate.
func GateOn(gate string, on map[string][]string) bool {
	parts := strings.Split(gate, gateMark)
	return slices.ContainsFunc(on[parts[1]], func(tag string) bool { return slices.Contains(parts[2:], tag) })
}

// GatedGraph is Graph with a gate before each template and each rule's
// alternative that has tags.
func (m *Matcher) GatedGraph() *Graph {
	g := *m
	g.templates = slices.Clone(m.templates)
	for i, t := range g.templates {
		g.templates[i].seq = t.seq.gated(t.grammar, t.when)
	}
	g.rules = maps.Clone(m.rules)
	for name, r := range m.tagged {
		alts := slices.Clone(m.rules[name])
		for i, a := range alts {
			alts[i] = a.gated(r.grammar, r.when[i])
		}
		g.rules[name] = alts
	}
	return g.Graph()
}

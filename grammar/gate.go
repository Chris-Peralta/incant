package grammar

import "strings"

// A gate labels a word graph's transition into what only some tags turn
// on. It is no word: a decoder takes it for free while GateOn.
const gateMark = "\x00"

func gate(grammar string, when []string) string {
	return gateMark + grammar + gateMark + strings.Join(when, gateMark)
}

// IsGate is whether a word graph label is a gate.
func IsGate(label string) bool { return strings.HasPrefix(label, gateMark) }

// GateOn is whether the tags on open the gate.
func GateOn(label string, on map[string][]string) bool {
	f := strings.Split(label[1:], gateMark)
	for _, tag := range on[f[0]] {
		for _, w := range f[1:] {
			if w == tag {
				return true
			}
		}
	}
	return false
}

// GatedGraph is Graph with a gate before each template and alternative
// that tags turn on.
func (m *Matcher) GatedGraph() *Graph {
	g := *m
	g.gated = true
	return g.Graph()
}

// enter is where what when turns on starts: from, or past its gate.
func (n *nfa) enter(m *Matcher, grammar string, when []string, from int) int {
	if !m.gated || len(when) == 0 {
		return from
	}
	to := n.add()
	label := gate(grammar, when)
	n.next[from][label] = append(n.next[from][label], to)
	return to
}

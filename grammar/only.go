package grammar

import "slices"

// Only is m for a graph: rule "exact" leaves out what is off with the
// tags on; "nofree" only the templates off that can start with free text.
func (m *Matcher) Only(on map[string][]string, rule string) *Matcher {
	s := m.Switched(on)
	if rule == "nofree" {
		s.rules = m.rules
	}
	s.templates = slices.DeleteFunc(slices.Clone(s.templates), func(t compiled) bool {
		return t.off && (rule == "exact" || m.startsFree(t.seq, map[string]bool{}))
	})
	return s
}

func (m *Matcher) startsFree(s seq, seen map[string]bool) bool {
	for _, n := range s {
		if n.isOpt {
			if m.startsFree(n.optional, seen) {
				return true
			}
			continue
		}
		if n.slot == FreeSlot {
			return true
		}
		if alts, ok := m.rules[n.slot]; ok && n.slot != "" && !seen[n.slot] {
			seen[n.slot] = true
			for _, a := range alts {
				if m.startsFree(a, seen) {
					return true
				}
			}
		}
		return false
	}
	return false
}

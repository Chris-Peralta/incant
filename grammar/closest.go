package grammar

import (
	"slices"
	"strings"
)

// Near is the template that takes the most of a phrase's first words:
// its ID and grammar, how many words it takes (Matched), and the first
// word it does not, empty when it takes them all and wants more.
type Near struct {
	ID       string
	Grammar  string
	Matched  int
	Unfitted string
}

// Closest is the template that takes the most of text's first words,
// the earlier one on a tie, or false when none takes one. It walks
// every template, so it costs more than a parse.
func (m *Matcher) Closest(text string) (Near, bool) {
	words := strings.Fields(Normalize(text))
	best, found := Near{}, false
	for i, t := range m.templates {
		if m.isOff(i) {
			continue
		}
		most := 0
		m.reach(t, words, len(words), &most, func([]string) {})
		if most > best.Matched || !found && most > 0 {
			best, found = Near{ID: m.ids[i], Grammar: m.grammars[i], Matched: most}, true
		}
	}
	if !found {
		return Near{}, false
	}
	if best.Grammar == baseScope {
		best.Grammar = ""
	}
	if best.Matched < len(words) {
		best.Unfitted = words[best.Matched]
	}
	return best, true
}

// reach is seq's walk, recording in most the most of the total words
// any path takes, also a path that fails partway through a list entry
// or literal.
func (m *Matcher) reach(s seq, words []string, total int, most *int, k func([]string)) {
	*most = max(*most, total-len(words))
	if len(s) == 0 || len(words) == 0 {
		k(words)
		return
	}
	n, more := s[0], s[1:]
	next := func(rest []string) { m.reach(more, rest, total, most, k) }
	partly := func(entry []string) {
		i := 0
		for i < len(entry) && i < len(words) && words[i] == entry[i] {
			i++
		}
		if i == len(entry) {
			next(words[i:])
		} else {
			*most = max(*most, total-len(words)+i)
		}
	}
	if n.repeat {
		one := n
		one.repeat = false
		var from func(start []string)
		from = func(start []string) {
			m.reach(seq{one}, start, total, most, func(rest []string) {
				next(rest)
				if len(rest) < len(start) {
					from(rest)
				}
			})
		}
		from(words)
		return
	}
	switch {
	case n.isOpt:
		m.reach(n.optional, words, total, most, next)
		next(words)
	case n.literal != nil:
		partly(n.literal)
	case n.slot == WordSlot:
		next(words[1:])
	case n.slot == FreeSlot:
		*most = total
		k(nil)
	case n.slot != "":
		if alts, ok := m.rules[n.slot]; ok {
			for _, a := range alts {
				m.reach(a, words, total, most, next)
			}
			return
		}
		for _, e := range m.slots[n.slot] {
			if len(e) > 0 && (len(words) >= len(e) && slices.Equal(words[:len(e)], e) || words[0] == e[0]) {
				partly(e)
			}
		}
	default:
		partly([]string{n.word})
	}
}

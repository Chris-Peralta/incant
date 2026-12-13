package grammar

import (
	"maps"
	"slices"
	"strings"
)

// Overlap is a phrase two groups of grammars each take as one command
// with as few free words and commands as the other: only the groups'
// order decides it, Winner's template (by ID and grammar) over Loser's.
type Overlap struct {
	Phrase        string
	Winner, Loser int // indexes of the groups
	WinnerID      string
	WinnerGrammar string
	LoserID       string
	LoserGrammar  string
}

// someWord stands for a wildcard both groups take.
const someWord = "something"

// Overlaps finds the phrases of groups, each a list of the client's
// grammars heard together, that only the groups' order decides: a
// phrase one group takes with fewer free words or commands is the
// core's to decide, and not reported. An earlier group wins. It looks
// at single commands, since a chain overlaps only where its commands
// do, and stops at limit phrases for each pair of groups.
func Overlaps(b Base, client map[string]Grammar, groups [][]string, limit int) ([]Overlap, error) {
	b.Sleep, b.Drop = "", ""
	ms := make([]*Matcher, len(groups))
	gs := make([]*Graph, len(groups))
	for i, names := range groups {
		m, err := NewContext(b, client, names...)
		if err != nil {
			return nil, err
		}
		single := *m
		single.chain = nil
		ms[i], gs[i] = m, single.Graph()
	}
	var out []Overlap
	for i := range groups {
		for j := i + 1; j < len(groups); j++ {
			for _, phrase := range sharedPhrases(gs[i], gs[j], limit) {
				if o, ok := tiedOverlap(ms[i], ms[j], phrase); ok {
					o.Winner, o.Loser = i, j
					out = append(out, o)
				}
			}
		}
	}
	return out, nil
}

// tiedOverlap says the phrase is a command of both matchers, with
// neither taking it with fewer free words or commands.
func tiedOverlap(a, b *Matcher, phrase string) (Overlap, bool) {
	words := strings.Fields(phrase)
	pa, pb := a.utterance(words), b.utterance(words)
	if pa.commands == 0 || pb.commands == 0 || pa.better(pb) || pb.better(pa) {
		return Overlap{}, false
	}
	ta, tb := pa.of[0], pb.of[0]
	return Overlap{Phrase: phrase, WinnerID: a.templates[ta].id, WinnerGrammar: a.templates[ta].grammar,
		LoserID: b.templates[tb].id, LoserGrammar: b.templates[tb].grammar}, true
}

// inFree is the state of a graph reading the free words that end a
// template: it takes any word, and ends a phrase.
const inFree = -1

// sharedPhrases are up to limit phrases both graphs, built without
// chaining, take: one for each pair of states they end in together,
// the same for the same graphs.
func sharedPhrases(a, b *Graph, limit int) []string {
	type pair struct{ a, b int }
	type step struct {
		from pair
		word string
	}
	final := func(g *Graph, s int) bool { return s == inFree || g.Final[s] }
	// moves are where g goes from s on label, a word or a wildcard.
	moves := func(g *Graph, s int, label string) []int {
		if s == inFree {
			return []int{inFree}
		}
		var out []int
		if t, ok := g.Next[s][label]; ok {
			out = append(out, t)
		}
		if !IsWildcard(label) {
			for _, w := range []string{AnyWord, AnyWords} {
				if t, ok := g.Next[s][w]; ok {
					out = append(out, t)
				}
			}
		}
		if g.Free[s] {
			out = append(out, inFree)
		}
		return out
	}
	labels := func(g *Graph, s int) []string {
		if s == inFree {
			return nil
		}
		out := slices.Sorted(maps.Keys(g.Next[s]))
		if g.Free[s] {
			out = append(out, someWord)
		}
		return out
	}
	const maxStates = 200000
	start := pair{0, 0}
	came := map[pair]step{start: {}}
	queue := []pair{start}
	var out []string
	for len(queue) > 0 && len(out) < limit && len(came) < maxStates {
		p := queue[0]
		queue = queue[1:]
		if p != start && final(a, p.a) && final(b, p.b) {
			var words []string
			for q := p; q != start; q = came[q].from {
				words = append([]string{came[q].word}, words...)
			}
			out = append(out, strings.Join(words, " "))
		}
		for _, label := range append(labels(a, p.a), labels(b, p.b)...) {
			word := label
			if IsWildcard(word) {
				word = someWord
			}
			for _, ta := range moves(a, p.a, label) {
				for _, tb := range moves(b, p.b, word) {
					q := pair{ta, tb}
					if _, seen := came[q]; !seen {
						came[q] = step{from: p, word: word}
						queue = append(queue, q)
					}
				}
			}
		}
	}
	return out
}

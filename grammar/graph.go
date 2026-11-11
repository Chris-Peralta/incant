package grammar

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Graph is a deterministic automaton over words that accepts exactly the
// phrases of a vocabulary. State 0 is the start. Free states are where a
// template's <text> begins: one or more words of any kind may follow.
type Graph struct {
	Next  []map[string]int
	Final []bool
	Free  []bool
}

type nfa struct {
	next  []map[string][]int
	eps   [][]int
	final []bool
	free  []bool
}

func (n *nfa) add() int {
	n.next = append(n.next, map[string][]int{})
	n.eps = append(n.eps, nil)
	n.final = append(n.final, false)
	n.free = append(n.free, false)
	return len(n.next) - 1
}

func (n *nfa) build(m *Matcher, s seq, from int) int {
	for _, nd := range s {
		to := n.add()
		switch {
		case nd.isOpt:
			n.eps[from] = append(n.eps[from], to)
			end := n.build(m, nd.optional, from)
			n.eps[end] = append(n.eps[end], to)
		case nd.slot != "":
			if alts, ok := m.rules[nd.slot]; ok {
				for _, a := range alts {
					end := n.build(m, a, from)
					n.eps[end] = append(n.eps[end], to)
				}
				break
			}
			for _, e := range m.slots[nd.slot] {
				cur := from
				for i, w := range e {
					next := to
					if i < len(e)-1 {
						next = n.add()
					}
					n.next[cur][w] = append(n.next[cur][w], next)
					cur = next
				}
			}
		default:
			n.next[from][nd.word] = append(n.next[from][nd.word], to)
		}
		from = to
	}
	return from
}

// Graph compiles the templates into a word automaton.
func (m *Matcher) Graph() *Graph {
	var n nfa
	start := n.add()
	for _, t := range m.templates {
		if t.endsFree() {
			n.free[n.build(m, t[:len(t)-1], start)] = true
		} else {
			n.final[n.build(m, t, start)] = true
		}
	}
	return n.determinize(start).prune().minimize()
}

func (n *nfa) closure(states []int) []int {
	seen := map[int]bool{}
	var stack []int
	for _, s := range states {
		if !seen[s] {
			seen[s] = true
			stack = append(stack, s)
		}
	}
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, t := range n.eps[s] {
			if !seen[t] {
				seen[t] = true
				stack = append(stack, t)
			}
		}
	}
	out := make([]int, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func (n *nfa) determinize(start int) *Graph {
	g := &Graph{}
	ids := map[string]int{}
	var sets [][]int
	state := func(set []int) int {
		key := fmt.Sprint(set)
		if id, ok := ids[key]; ok {
			return id
		}
		id := len(sets)
		ids[key] = id
		sets = append(sets, set)
		g.Next = append(g.Next, map[string]int{})
		final, free := false, false
		for _, s := range set {
			final = final || n.final[s]
			free = free || n.free[s]
		}
		g.Final = append(g.Final, final)
		g.Free = append(g.Free, free)
		return id
	}
	state(n.closure([]int{start}))
	for i := 0; i < len(sets); i++ {
		targets := map[string][]int{}
		for _, s := range sets[i] {
			for w, ts := range n.next[s] {
				targets[w] = append(targets[w], ts...)
			}
		}
		for w, ts := range targets {
			g.Next[i][w] = state(n.closure(ts))
		}
	}
	return g
}

// prune drops states from which no phrase can be completed, such as
// those of an empty slot.
func (g *Graph) prune() *Graph {
	alive := make([]bool, len(g.Next))
	for changed := true; changed; {
		changed = false
		for s := range g.Next {
			if alive[s] {
				continue
			}
			ok := g.Final[s] || g.Free[s]
			for _, t := range g.Next[s] {
				ok = ok || alive[t]
			}
			if ok {
				alive[s], changed = true, true
			}
		}
	}
	for s := range g.Next {
		for w, t := range g.Next[s] {
			if !alive[t] {
				delete(g.Next[s], w)
			}
		}
	}
	return g
}

// minimize merges states that accept the same continuations (Moore's
// partition refinement) and drops dead ones. Without it, modifier chains
// with multi-word scopes ("funk name" beside "funk" and "name") keep a
// state per way of having counted the words so far.
func (g *Graph) minimize() *Graph {
	alive := make([]bool, len(g.Next))
	alive[0] = true
	for s := range g.Next {
		alive[s] = alive[s] || g.Final[s] || g.Free[s] || len(g.Next[s]) > 0
	}
	class := make([]int, len(g.Next))
	for count := 0; ; {
		ids := map[string]int{}
		next := make([]int, len(g.Next))
		for s := range g.Next {
			words := slices.Sorted(maps.Keys(g.Next[s]))
			var key strings.Builder
			fmt.Fprint(&key, class[s], g.Final[s], g.Free[s], alive[s])
			for _, w := range words {
				fmt.Fprint(&key, " ", w, ":", class[g.Next[s][w]])
			}
			id, ok := ids[key.String()]
			if !ok {
				id = len(ids)
				ids[key.String()] = id
			}
			next[s] = id
		}
		class = next
		if len(ids) == count {
			break
		}
		count = len(ids)
	}
	out := &Graph{}
	newID := map[int]int{}
	var queue []int
	add := func(s int) int {
		if id, ok := newID[class[s]]; ok {
			return id
		}
		id := len(out.Next)
		newID[class[s]] = id
		out.Next = append(out.Next, map[string]int{})
		out.Final = append(out.Final, g.Final[s])
		out.Free = append(out.Free, g.Free[s])
		queue = append(queue, s)
		return id
	}
	add(0)
	for i := 0; i < len(queue); i++ {
		s := queue[i]
		from := newID[class[s]]
		for w, t := range g.Next[s] {
			if alive[t] {
				out.Next[from][w] = add(t)
			}
		}
	}
	return out
}

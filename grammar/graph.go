package grammar

import (
	"cmp"
	"encoding/binary"
	"slices"
	"strings"
)

// Wildcards label the word graph's transitions for <word>, any one word,
// and for <text> anywhere but at a template's end, any words.
const (
	AnyWord  = "<" + WordSlot + ">"
	AnyWords = "<" + FreeSlot + ">"
)

// IsWildcard is whether a word graph label is AnyWord or AnyWords.
func IsWildcard(label string) bool { return label == AnyWord || label == AnyWords }

// Graph is a deterministic automaton over words, and the Wildcards, that
// accepts exactly the phrases of a vocabulary. State 0 is the start. Free states are where a
// template's <text> begins: one or more words of any kind may follow.
// After a Link state the next command of a chain may begin without the
// separator, as from state Command, which starts every command that can't
// be one word; the jump is left to the recognizer's graph, since making
// it deterministic multiplies every target's continuations by every
// command's start. The free words of an Endable state may end with the
// chain's ender, read from state Ender, which leads to a command that
// can't be one word; Ender is -1 without one.
type Graph struct {
	Next    []map[string]int
	Final   []bool
	Free    []bool
	Endable []bool
	Link    []bool
	Command int
	Ender   int
}

type nfa struct {
	next    []map[string][]int
	eps     [][]int
	final   []bool
	free    []bool
	endable []bool
	link    []bool
}

func (n *nfa) add() int {
	n.next = append(n.next, map[string][]int{})
	n.eps = append(n.eps, nil)
	n.final = append(n.final, false)
	n.free = append(n.free, false)
	n.endable = append(n.endable, false)
	n.link = append(n.link, false)
	return len(n.next) - 1
}

// embed copies the automaton g between from and to.
func (n *nfa) embed(g *Graph, from, to int) {
	ids := make([]int, len(g.Next))
	for s := range g.Next {
		ids[s] = n.add()
		if g.Final[s] {
			n.eps[ids[s]] = append(n.eps[ids[s]], to)
		}
	}
	n.eps[from] = append(n.eps[from], ids[0])
	for s, next := range g.Next {
		for w, t := range next {
			n.next[ids[s]][w] = append(n.next[ids[s]][w], ids[t])
		}
	}
}

// ruleGraph compiles a rule once into a minimal automaton, so that a
// rule used in many places is not expanded again in each.
func (m *Matcher) ruleGraph(name string, cache map[string]*Graph) *Graph {
	if g, ok := cache[name]; ok {
		return g
	}
	var n nfa
	start, end := n.add(), n.add()
	n.final[end] = true
	for i, a := range m.rules[name] {
		from := start
		if r, ok := m.tagged[name]; ok {
			from = n.enter(m, r.grammar, r.when[i], start)
		}
		last := n.build(m, a, from, cache)
		n.eps[last] = append(n.eps[last], end)
	}
	g := n.determinize(start).prune().minimize()
	cache[name] = g
	return g
}

func (n *nfa) build(m *Matcher, s seq, from int, cache map[string]*Graph) int {
	for _, nd := range s {
		to := n.add()
		if nd.repeat {
			one := nd
			one.repeat = false
			again := n.add()
			n.eps[from] = append(n.eps[from], again)
			last := n.build(m, seq{one}, again, cache)
			n.eps[last] = append(n.eps[last], again, to)
			from = to
			continue
		}
		switch {
		case nd.isOpt:
			n.eps[from] = append(n.eps[from], to)
			end := n.build(m, nd.optional, from, cache)
			n.eps[end] = append(n.eps[end], to)
		case nd.literal != nil:
			cur := from
			for i, w := range nd.literal {
				next := to
				if i < len(nd.literal)-1 {
					next = n.add()
				}
				n.next[cur][w] = append(n.next[cur][w], next)
				cur = next
			}
		case nd.slot == WordSlot:
			n.next[from][AnyWord] = append(n.next[from][AnyWord], to)
		case nd.slot == FreeSlot:
			n.next[from][AnyWords] = append(n.next[from][AnyWords], to)
		case nd.slot != "":
			if _, ok := m.rules[nd.slot]; ok {
				n.embed(m.ruleGraph(nd.slot, cache), from, to)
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

// Graph compiles the templates into a word automaton. In a chained
// vocabulary the separator after a command that links leads back to the
// command start, and the end of one that can't be one word is a Link
// state unless the separator is required. The ender after a template's
// free words leads to a command that can't be one word.
func (m *Matcher) Graph() *Graph {
	var n nfa
	start := n.add()
	cache := map[string]*Graph{}
	if m.chain == nil {
		for _, t := range m.templates {
			start := n.enter(m, t.grammar, t.when, start)
			if before, free := m.beforeFree(t.seq); free {
				n.free[n.build(m, before, start, cache)] = true
			} else {
				n.final[n.build(m, t.seq, start, cache)] = true
			}
		}
		return n.determinize(start).prune().minimize()
	}
	command, long, end, link, shortLink, sep, ender := n.add(), n.add(), n.add(), n.add(), n.add(), n.add(), -1
	n.eps[start] = append(n.eps[start], command)
	n.eps[command] = append(n.eps[command], long)
	n.eps[sep] = append(n.eps[sep], command)
	n.final[end] = true
	if drop := strings.Fields(m.chain.Drop); len(drop) > 0 {
		n.final[n.build(m, seq{{literal: drop}}, end, cache)] = true
	}
	if w := m.chain.Ender; w != "" {
		ender = n.add()
		n.next[ender][w] = []int{long}
	}
	n.link[link] = true
	for _, l := range []int{link, shortLink} {
		n.eps[l] = append(n.eps[l], end)
		if w := m.chain.Separator; w != "" {
			n.next[l][w] = append(n.next[l][w], sep)
		}
	}
	for _, t := range m.templates {
		s := t.seq
		from, linked := long, link
		if t.short {
			from, linked = command, shortLink
		}
		if t.alone {
			from = start
		}
		from = n.enter(m, t.grammar, t.when, from)
		switch before, free := m.beforeFree(s); {
		case free:
			last := n.build(m, before, from, cache)
			n.free[last] = true
			n.endable[last] = n.endable[last] || !t.alone && ender >= 0
		case t.alone:
			last := n.build(m, s, from, cache)
			n.final[last] = true
			if m.dropsAfter(t) {
				n.eps[last] = append(n.eps[last], end)
			}
		case t.links:
			last := n.build(m, s, from, cache)
			n.eps[last] = append(n.eps[last], linked)
		default:
			last := n.build(m, s, from, cache)
			n.eps[last] = append(n.eps[last], end)
		}
	}
	return n.determinize(start, long, ender).prune().minimize()
}

// closure is states and those their epsilons reach, sorted. seen holds
// false for every state, before and after.
func (n *nfa) closure(states []int, seen []bool) []int {
	var out []int
	add := func(states []int) {
		for _, s := range states {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	add(states)
	for i := 0; i < len(out); i++ {
		add(n.eps[out[i]])
	}
	for _, s := range out {
		seen[s] = false
	}
	slices.Sort(out)
	return out
}

// appendKey adds n to key, a map key made of numbers.
func appendKey(key []byte, n int) []byte { return binary.LittleEndian.AppendUint32(key, uint32(n)) }

// determinize starts at state 0 from start and, when given, at Command
// from command and at Ender from ender, unless it is -1.
func (n *nfa) determinize(start int, command ...int) *Graph {
	g := &Graph{Ender: -1}
	ids := map[string]int{}
	seen := make([]bool, len(n.next))
	var sets [][]int
	var key []byte
	state := func(from []int) int {
		set := n.closure(from, seen)
		key = key[:0]
		for _, s := range set {
			key = appendKey(key, s)
		}
		if id, ok := ids[string(key)]; ok {
			return id
		}
		id := len(sets)
		ids[string(key)] = id
		sets = append(sets, set)
		g.Next = append(g.Next, map[string]int{})
		final, free, endable, link := false, false, false, false
		for _, s := range set {
			final = final || n.final[s]
			free = free || n.free[s]
			endable = endable || n.endable[s]
			link = link || n.link[s]
		}
		g.Final = append(g.Final, final)
		g.Free = append(g.Free, free)
		g.Endable = append(g.Endable, endable)
		g.Link = append(g.Link, link)
		return id
	}
	state([]int{start})
	if len(command) > 0 {
		g.Command = state(command[:1])
	}
	if len(command) > 1 && command[1] >= 0 {
		g.Ender = state(command[1:2])
	}
	for i := 0; i < len(sets); i++ {
		targets := map[string][]int{}
		for _, s := range sets[i] {
			for w, ts := range n.next[s] {
				targets[w] = append(targets[w], ts...)
			}
		}
		for w, ts := range targets {
			g.Next[i][w] = state(ts)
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
			ok := g.Final[s] || g.Free[s] || g.Link[s]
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
	alive[0], alive[g.Command] = true, true
	if g.Ender >= 0 {
		alive[g.Ender] = true
	}
	for s := range g.Next {
		alive[s] = alive[s] || g.Final[s] || g.Free[s] || g.Link[s] || len(g.Next[s]) > 0
	}
	// Each state's transitions, sorted, its words as numbers.
	type arc struct{ word, to int }
	arcs := make([][]arc, len(g.Next))
	words := map[string]int{}
	class := make([]int, len(g.Next))
	for s, next := range g.Next {
		for w, t := range next {
			id, ok := words[w]
			if !ok {
				id = len(words)
				words[w] = id
			}
			arcs[s] = append(arcs[s], arc{id, t})
		}
		slices.SortFunc(arcs[s], func(a, b arc) int { return cmp.Compare(a.word, b.word) })
		for _, is := range []bool{g.Final[s], g.Free[s], g.Endable[s], g.Link[s], alive[s]} {
			class[s] <<= 1
			if is {
				class[s]++
			}
		}
	}
	var key []byte
	for count := 0; ; {
		ids := map[string]int{}
		next := make([]int, len(g.Next))
		for s := range g.Next {
			key = appendKey(key[:0], class[s])
			for _, a := range arcs[s] {
				key = appendKey(appendKey(key, a.word), class[a.to])
			}
			id, ok := ids[string(key)]
			if !ok {
				id = len(ids)
				ids[string(key)] = id
			}
			next[s] = id
		}
		class = next
		if len(ids) == count {
			break
		}
		count = len(ids)
	}
	out := &Graph{Ender: -1}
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
		out.Endable = append(out.Endable, g.Endable[s])
		out.Link = append(out.Link, g.Link[s])
		queue = append(queue, s)
		return id
	}
	add(0)
	out.Command = add(g.Command)
	if g.Ender >= 0 {
		out.Ender = add(g.Ender)
	}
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

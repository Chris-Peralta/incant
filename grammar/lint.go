package grammar

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// A Warning is what Lint finds: Kind is one of the Lint kinds. A shared
// phrase names the phrase and its two templates, an unheard template
// its one.
type Warning struct {
	Kind      string   `json:"kind"`
	Message   string   `json:"message"`
	Phrase    string   `json:"phrase,omitempty"`
	Templates []string `json:"templates,omitempty"`
}

// The kinds of warning Lint gives.
const (
	LintUnheard = "unheard" // a template no phrase can say, or a list entry with no words
	LintShared  = "shared"  // a phrase two templates take, only their order deciding
	LintAlike   = "alike"   // two words spelled or tokenized alike
	LintShort   = "short"   // a word of one short token
	LintSame    = "same"    // entries of one list heard as the same words
)

// Encoder splits words into a model's tokens.
type Encoder func(words string) ([]string, error)

// LintOptions say what Lint compares.
type LintOptions struct {
	// Encoder, when set, compares words by the model's tokens too and
	// finds short words.
	Encoder Encoder
	// Runtime names the lists the client fills at runtime, empty until
	// then, which count as filled.
	Runtime []string
	// Templates, when set, are the ids of the only templates checked:
	// whether each can be heard and the phrases it shares with any
	// other. Words are then not compared.
	Templates []string
}

// Lint checks a grammar before anything is measured: templates that can
// never be heard, phrases two templates take alike, words of the
// grammar or the base that differ by one letter or tokenize the same,
// entries of a list heard alike, and words of one token of at most shortLetters letters. It warns;
// only measurement decides.
func Lint(b Base, g Grammar, o LintOptions) ([]Warning, error) {
	m, err := NewMatcher(b, g)
	if err != nil {
		return nil, err
	}
	for _, id := range o.Templates {
		if !slices.ContainsFunc(g.Templates, func(t Template) bool { return t.ID == id }) {
			return nil, fmt.Errorf("no template %q", id)
		}
	}
	checked := func(id string) bool { return o.Templates == nil || slices.Contains(o.Templates, id) }
	var out []Warning
	s := sampler{m: m, fill: map[string]bool{}, later: map[string]bool{}}
	for _, l := range o.Runtime {
		s.later[l] = true
	}
	var heard []Template
	for _, t := range m.templates {
		if t.grammar == baseScope {
			continue
		}
		if !s.seqFills(t.seq) {
			if checked(t.id) {
				out = append(out, Warning{Kind: LintUnheard, Templates: []string{t.id},
					Message: fmt.Sprintf("template %q can never be heard: a list it needs is empty", t.id)})
			}
			continue
		}
		i := slices.IndexFunc(g.Templates, func(gt Template) bool { return gt.ID == t.id })
		heard = append(heard, g.Templates[i])
	}
	shared, err := sharedTemplates(b, g, m, heard, checked)
	if err != nil {
		return nil, err
	}
	out = append(out, shared...)
	if o.Templates != nil {
		return out, nil
	}
	out = append(out, listEntries(g)...)
	words, err := lintWords(b, g, o.Encoder)
	if err != nil {
		return nil, err
	}
	return append(out, words...), nil
}

// listEntries are the entries of each list never heard: those with no
// words, and those heard as an earlier entry's words.
func listEntries(g Grammar) []Warning {
	var out []Warning
	for _, name := range slices.Sorted(maps.Keys(g.Lists)) {
		first := map[string]Entry{}
		for _, e := range g.Lists[name] {
			said := Normalize(e.Words)
			if said == "" {
				out = append(out, Warning{Kind: LintUnheard, Message: fmt.Sprintf(
					"list %q: %q is never heard: it has no letters or digits", name, e.Words)})
				continue
			}
			f, ok := first[said]
			if !ok {
				first[said] = e
				continue
			}
			if f.Words != e.Words || string(f.Value) != string(e.Value) {
				out = append(out, Warning{Kind: LintSame, Message: fmt.Sprintf(
					"list %q: %q and %q are both heard %q; the first takes it", name, f.Words, e.Words, said)})
			}
		}
	}
	return out
}

// sharedTemplates are the phrases two of the templates take with as few
// free words and commands each, one for each such pair of which one is
// checked. m is the whole grammar's matcher.
func sharedTemplates(b Base, g Grammar, m *Matcher, ts []Template, checked func(string) bool) ([]Warning, error) {
	b.Sleep, b.Drop = "", ""
	type one struct {
		m     *Matcher
		graph *Graph
	}
	built := map[string]one{}
	build := func(t Template) (one, error) {
		if o, ok := built[t.ID]; ok {
			return o, nil
		}
		single := Grammar{Schema: g.Schema, Lists: g.Lists, Rules: g.Rules,
			Templates: []Template{{ID: t.ID, Text: t.Text, Chain: ChainAlone}}}
		tm, err := NewContext(b, map[string]Grammar{t.ID: single}, t.ID)
		if err != nil {
			return one{}, err
		}
		built[t.ID] = one{tm, tm.Graph()}
		return built[t.ID], nil
	}
	op := opener{m: m, memo: map[string]opening{}}
	starts := map[string]opening{}
	for _, t := range m.templates {
		if t.grammar != baseScope {
			starts[t.id] = op.seq(t.seq)
		}
	}
	var out []Warning
	for i, ti := range ts {
		for _, tj := range ts[i+1:] {
			if !checked(ti.ID) && !checked(tj.ID) || !starts[ti.ID].meets(starts[tj.ID]) {
				continue
			}
			a, err := build(ti)
			if err != nil {
				return nil, err
			}
			b, err := build(tj)
			if err != nil {
				return nil, err
			}
			for _, phrase := range sharedPhrases(a.graph, b.graph, 1) {
				if _, ok := tiedOverlap(a.m, b.m, phrase); ok {
					out = append(out, Warning{Kind: LintShared, Phrase: phrase, Templates: []string{ti.ID, tj.ID},
						Message: fmt.Sprintf("%q is a phrase of templates %q and %q; the first sent takes it", phrase, ti.ID, tj.ID)})
				}
			}
		}
	}
	return out, nil
}

// An opening is the words a phrase can start with.
type opening struct {
	words map[string]bool
	any   bool // any word, as free words
	empty bool // nothing need be said
}

// meets says two phrases might start alike.
func (o opening) meets(p opening) bool {
	if o.any || p.any {
		return true
	}
	for w := range o.words {
		if p.words[w] {
			return true
		}
	}
	return false
}

func (o *opening) add(p opening) {
	maps.Copy(o.words, p.words)
	o.any = o.any || p.any
}

// opener finds openings without building graphs, memo keeping each
// rule's.
type opener struct {
	m    *Matcher
	memo map[string]opening
}

func (op *opener) seq(q seq) opening {
	out := opening{words: map[string]bool{}, empty: true}
	for _, n := range q {
		f := op.node(n)
		out.add(f)
		if !f.empty {
			out.empty = false
			break
		}
	}
	return out
}

func (op *opener) node(n node) opening {
	switch {
	case n.isOpt:
		f := op.seq(n.optional)
		f.empty = true
		return f
	case n.literal != nil:
		return opening{words: map[string]bool{n.literal[0]: true}}
	case n.slot == FreeSlot, n.slot == WordSlot:
		return opening{any: true}
	case n.slot == "":
		return opening{words: map[string]bool{n.word: true}}
	}
	if alts, ok := op.m.rules[n.slot]; ok {
		if f, ok := op.memo[n.slot]; ok {
			return f
		}
		// A rule reached again while finding its own opening adds nothing.
		op.memo[n.slot] = opening{words: map[string]bool{}}
		out := opening{words: map[string]bool{}}
		for _, a := range alts {
			f := op.seq(a)
			out.add(f)
			out.empty = out.empty || f.empty
		}
		op.memo[n.slot] = out
		return out
	}
	entries, ok := op.m.slots[n.slot]
	if !ok {
		return opening{any: true}
	}
	out := opening{words: map[string]bool{}}
	for _, e := range entries {
		if len(e) > 0 {
			out.words[e[0]] = true
		} else {
			out.empty = true
		}
	}
	return out
}

// shortLetters is the most letters of a word Lint calls short when it
// is one token.
const shortLetters = 3

// lintWords compares the words the grammar and the base say: each list
// entry's, each literal and each word of a template or rule.
func lintWords(b Base, g Grammar, enc Encoder) ([]Warning, error) {
	var mine, base []string
	add := func(to *[]string, w string) {
		if w = Normalize(w); w != "" && !slices.Contains(*to, w) {
			*to = append(*to, w)
		}
	}
	addText := func(to *[]string, text string) {
		for _, tok := range Tokens(text) {
			if _, ref := RefName(tok); ref || tok == "[" || tok == "]" {
				continue
			}
			add(to, strings.Trim(strings.TrimSuffix(tok, "+"), "{}"))
		}
	}
	for _, t := range g.Templates {
		addText(&mine, t.Text)
	}
	for _, alts := range g.Rules {
		for _, a := range alts {
			addText(&mine, a.Text)
		}
	}
	for _, es := range g.Lists {
		for _, e := range es {
			add(&mine, e.Words)
		}
	}
	for _, w := range []string{b.Wake, b.Sleep, b.Drop, b.Separator, b.Ender} {
		add(&base, w)
	}
	for _, es := range b.Lists {
		for _, e := range es {
			add(&base, e.Words)
		}
	}
	for _, alts := range b.Rules {
		for _, a := range alts {
			addText(&base, a.Text)
		}
	}
	base = slices.DeleteFunc(base, func(w string) bool { return slices.Contains(mine, w) })
	sort.Strings(mine)
	sort.Strings(base)
	tokens := map[string]string{}
	var out []Warning
	if enc != nil {
		for _, w := range append(slices.Clone(mine), base...) {
			pieces, err := enc(w)
			if err != nil {
				return nil, fmt.Errorf("encoding %q: %w", w, err)
			}
			tokens[w] = strings.Join(pieces, " ")
			if len(pieces) == 1 && len([]rune(w)) <= shortLetters && slices.Contains(mine, w) {
				out = append(out, Warning{Kind: LintShort, Message: fmt.Sprintf("%q is one short token, easily heard in other words", w)})
			}
		}
	}
	alike := func(a, b string) bool {
		if enc != nil && tokens[a] == tokens[b] {
			return true
		}
		return min(len(a), len(b)) >= 3 && oneEdit(a, b)
	}
	for i, a := range mine {
		for _, b := range mine[i+1:] {
			if alike(a, b) {
				out = append(out, Warning{Kind: LintAlike, Message: fmt.Sprintf("%q and %q sound alike", a, b)})
			}
		}
		for _, b := range base {
			if alike(a, b) {
				out = append(out, Warning{Kind: LintAlike, Message: fmt.Sprintf("%q and the base's %q sound alike", a, b)})
			}
		}
	}
	return out, nil
}

// oneEdit says a becomes b by changing, adding or removing one letter.
func oneEdit(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return false
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if len(a) == len(b) {
		return i < len(a) && a[i+1:] == b[i+1:]
	}
	return a[i:] == b[i+1:]
}

package grammar

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// A Warning is what Lint finds: Kind is one of the Lint kinds.
type Warning struct {
	Kind    string
	Message string
}

// The kinds of warning Lint gives.
const (
	LintUnheard = "unheard" // a template no phrase can say
	LintShared  = "shared"  // a phrase two templates take, only their order deciding
	LintAlike   = "alike"   // two words spelled or tokenized alike
	LintShort   = "short"   // a word of one short token
)

// Encoder splits words into a model's tokens.
type Encoder func(words string) ([]string, error)

// Lint checks a grammar before anything is measured: templates that can
// never be heard, phrases two templates take alike, words of the
// grammar or the base that differ by one letter or tokenize the same,
// and words of one token of at most shortLetters letters. Without enc,
// it compares only spellings and finds no short words. The lists named
// in runtime, empty until the client fills them, count as filled. It
// warns; only measurement decides.
func Lint(b Base, g Grammar, enc Encoder, runtime ...string) ([]Warning, error) {
	m, err := NewMatcher(b, g)
	if err != nil {
		return nil, err
	}
	var out []Warning
	s := sampler{m: m, fill: map[string]bool{}, later: map[string]bool{}}
	for _, l := range runtime {
		s.later[l] = true
	}
	var heard []Template
	for _, t := range m.templates {
		if t.grammar == baseScope {
			continue
		}
		if !s.seqFills(t.seq) {
			out = append(out, Warning{LintUnheard, fmt.Sprintf("template %q can never be heard: a list it needs is empty", t.id)})
			continue
		}
		i := slices.IndexFunc(g.Templates, func(gt Template) bool { return gt.ID == t.id })
		heard = append(heard, g.Templates[i])
	}
	shared, err := sharedTemplates(b, g, heard)
	if err != nil {
		return nil, err
	}
	out = append(out, shared...)
	words, err := lintWords(b, g, enc)
	if err != nil {
		return nil, err
	}
	return append(out, words...), nil
}

// sharedTemplates are the phrases two of the templates take with as few
// free words and commands each, one for each such pair.
func sharedTemplates(b Base, g Grammar, ts []Template) ([]Warning, error) {
	b.Sleep, b.Drop = "", ""
	type one struct {
		id    string
		m     *Matcher
		graph *Graph
	}
	var each []one
	for _, t := range ts {
		single := Grammar{Schema: g.Schema, Lists: g.Lists, Rules: g.Rules,
			Templates: []Template{{ID: t.ID, Text: t.Text, Chain: ChainAlone}}}
		m, err := NewContext(b, map[string]Grammar{t.ID: single}, t.ID)
		if err != nil {
			return nil, err
		}
		each = append(each, one{t.ID, m, m.Graph()})
	}
	var out []Warning
	for i := range each {
		for j := i + 1; j < len(each); j++ {
			if !mayShare(each[i].graph, each[j].graph) {
				continue
			}
			for _, phrase := range sharedPhrases(each[i].graph, each[j].graph, 1) {
				if _, ok := tiedOverlap(each[i].m, each[j].m, phrase); ok {
					out = append(out, Warning{LintShared, fmt.Sprintf("%q is a phrase of templates %q and %q; the first sent takes it",
						phrase, each[i].id, each[j].id)})
				}
			}
		}
	}
	return out, nil
}

// mayShare says two graphs might take a phrase both: their first words
// meet, or either starts with a wildcard.
func mayShare(a, b *Graph) bool {
	if a.Free[0] || b.Free[0] {
		return true
	}
	for w := range a.Next[0] {
		if _, ok := b.Next[0][w]; ok || IsWildcard(w) {
			return true
		}
	}
	for w := range b.Next[0] {
		if IsWildcard(w) {
			return true
		}
	}
	return false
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
				out = append(out, Warning{LintShort, fmt.Sprintf("%q is one short token, easily heard in other words", w)})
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
				out = append(out, Warning{LintAlike, fmt.Sprintf("%q and %q sound alike", a, b)})
			}
		}
		for _, b := range base {
			if alike(a, b) {
				out = append(out, Warning{LintAlike, fmt.Sprintf("%q and the base's %q sound alike", a, b)})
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

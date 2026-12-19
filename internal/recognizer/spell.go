package recognizer

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

// spelled is v without the list entries that could never be heard:
// those with no words and, with tv, those its tokens cannot spell. A
// template's or rule's word tv cannot spell is an error, since the
// template could never be heard.
func (v Vocabulary) spelled(tv *tokens.Vocab) (Vocabulary, []Unspelled, error) {
	if tv != nil {
		if err := spellBase(v.Base, tv); err != nil {
			return v, nil, err
		}
	}
	if v.Asleep {
		return v, nil, nil
	}
	if len(v.Listen) == 0 {
		g, left, err := spelledGrammar("", v.Grammar, tv)
		v.Grammar = g
		return v, left, err
	}
	var left []Unspelled
	client := maps.Clone(v.Client)
	for _, n := range v.heard() {
		g, l, err := spelledGrammar(n, client[n], tv)
		if err != nil {
			return v, nil, err
		}
		client[n], left = g, append(left, l...)
	}
	v.Client = client
	return v, left, nil
}

func spelledGrammar(n string, g grammar.Grammar, tv *tokens.Vocab) (grammar.Grammar, []Unspelled, error) {
	if tv != nil {
		where := "the grammar"
		if n != "" {
			where = fmt.Sprintf("grammar %q", n)
		}
		for _, t := range g.Templates {
			if err := spellText(t.Text, tv); err != nil {
				return g, nil, fmt.Errorf("%s: template %q: %w", where, t.Text, err)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(g.Rules)) {
			for _, a := range g.Rules[name] {
				if err := spellText(a.Text, tv); err != nil {
					return g, nil, fmt.Errorf("%s: rule %s %q: %w", where, name, a.Text, err)
				}
			}
		}
	}
	var left []Unspelled
	lists := map[string][]grammar.Entry{}
	for _, name := range slices.Sorted(maps.Keys(g.Lists)) {
		lists[name] = []grammar.Entry{}
		for _, e := range g.Lists[name] {
			if why := unspelled(e.Words, tv); why != "" {
				left = append(left, Unspelled{Grammar: n, List: name, Entry: e.Words, Why: why})
			} else {
				lists[name] = append(lists[name], e)
			}
		}
	}
	g.Lists = lists
	return g, left, nil
}

// unspelled is why words could never be heard, or "".
func unspelled(words string, tv *tokens.Vocab) string {
	said := grammar.Normalize(words)
	if said == "" {
		return "it has no letters or digits"
	}
	if tv == nil {
		return ""
	}
	if _, err := tv.Encode(said); err != nil {
		if inner := errors.Unwrap(err); inner != nil {
			return inner.Error()
		}
		return err.Error()
	}
	return ""
}

// spellText is an error naming the first word of a template or rule
// text the tokens cannot spell.
func spellText(text string, tv *tokens.Vocab) error {
	for _, tok := range grammar.Tokens(text) {
		if _, ref := grammar.RefName(tok); ref || tok == "[" || tok == "]" {
			continue
		}
		if _, err := tv.Encode(strings.Trim(strings.TrimSuffix(tok, "+"), "{}")); err != nil {
			return fmt.Errorf("%w: write it as it sounds, in letters the model has", err)
		}
	}
	return nil
}

// spellBase is an error naming the first of the base's words the tokens
// cannot spell, as the user may have renamed it.
func spellBase(b grammar.Base, tv *tokens.Vocab) error {
	for _, w := range [][2]string{{"wake phrase", b.Wake}, {"sleep words", b.Sleep},
		{"drop phrase", b.Drop}, {"separator", b.Separator}, {"ender", b.Ender}} {
		if _, err := tv.Encode(grammar.Normalize(w[1])); err != nil {
			return fmt.Errorf("the base's %s: %w", w[0], err)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(b.Lists)) {
		for _, e := range b.Lists[name] {
			if _, err := tv.Encode(grammar.Normalize(e.Words)); err != nil {
				return fmt.Errorf("the base's list %q: %w", name, err)
			}
		}
	}
	return nil
}

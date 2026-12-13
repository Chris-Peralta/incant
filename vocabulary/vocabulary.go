// Package vocabulary reads a command set's vocabulary file, the
// grammar/vocabulary.json of its measurement directory, which the
// measurement tools and `incant conformance` read: named vocabularies
// built from templates, lists and rules, and the meanings/1 data each
// grammar sent for them carries.
package vocabulary

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/Chris-Peralta/incant/grammar"
)

// File is a vocabulary file. An empty slot is one the client fills at
// runtime. The slots <text> and <word> are reserved: <text> stands for
// any words, as in dictation, and <word> for any one word.
type File struct {
	Slots map[string][]string `json:"slots"`
	// Copies are slots with another slot's words, so Emacs can empty one
	// without the other.
	Copies   map[string]string `json:"copies"`
	Letters  map[string]string `json:"letters"`
	Ordinals map[string]int    `json:"ordinals"`
	Numbers  map[string]int    `json:"numbers"`
	// Drop ends a command to throw the utterance away.
	Drop string `json:"drop"`
	// Sleep are the base's sleep words.
	Sleep string `json:"sleep"`
	// Mixes name vocabularies made of others: their templates in order,
	// and their rules, the first part's winning.
	Mixes map[string][]string `json:"mixes"`
	Wake  struct {
		Phrase     string   `json:"phrase"`
		Candidates []string `json:"candidates"`
	} `json:"wake"`
	Rules     map[string]map[string][]string `json:"rules"`
	Templates map[string][]string            `json:"templates"`
	// Chain lets the Vocabularies say several commands in one utterance.
	Chain struct {
		Separator    string   `json:"separator"`
		Ender        string   `json:"ender"`
		Vocabularies []string `json:"vocabularies"`
		Ends         []string `json:"ends"`
	} `json:"chain"`
	// sent is the meanings a grammar carries: all but the roles, which
	// only Emacs's target reader reads.
	sent json.RawMessage
}

func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for copy, original := range f.Copies {
		f.Slots[copy] = f.Slots[original]
	}
	var raw struct {
		Meanings map[string]json.RawMessage `json:"meanings"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if raw.Meanings != nil {
		delete(raw.Meanings, "roles")
		f.sent, _ = json.Marshal(raw.Meanings)
	}
	return &f, nil
}

// Vocabulary returns a named vocabulary as the grammar the client sends
// for it: the templates of its parts in order, each once, those of an
// unchained vocabulary alone; the lists and rules they use, the first
// part's rules winning, except the base's, whose names it refers to.
func (f *File) Vocabulary(name string, b grammar.Base) grammar.Grammar {
	parts := f.Mixes[name]
	if parts == nil {
		parts = []string{name}
	}
	var texts []string
	rules := map[string][]string{}
	for _, part := range parts {
		for _, t := range f.Templates[part] {
			if !slices.Contains(texts, t) {
				texts = append(texts, t)
			}
		}
		for r, alts := range f.Rules[part] {
			if _, ok := rules[r]; !ok {
				rules[r] = alts
			}
		}
	}
	chained := slices.Contains(f.Chain.Vocabularies, name)
	g := grammar.Grammar{Schema: grammar.SchemaVersion, Extensions: []string{"meanings/1"}}
	if f.sent != nil {
		g.Data = map[string]json.RawMessage{"meanings": f.sent}
	}
	for _, t := range texts {
		tm := grammar.Template{ID: t, Text: t}
		switch {
		case !chained, t == "<"+grammar.FreeSlot+">", t == f.Drop:
			tm.Chain = grammar.ChainAlone
		case slices.Contains(f.Chain.Ends, t):
			tm.Chain = grammar.ChainEnd
		}
		g.Templates = append(g.Templates, tm)
	}
	reserved := b.Names()
	used := usedNames(texts, rules, reserved)
	for _, r := range used {
		if alts, ok := rules[r]; ok {
			if g.Rules == nil {
				g.Rules = map[string][]grammar.Alternative{}
			}
			g.Rules[r] = grammar.Alternatives(alts...)
		} else if words, ok := f.Slots[r]; ok {
			if g.Lists == nil {
				g.Lists = map[string][]grammar.Entry{}
			}
			g.Lists[r] = grammar.Words(words...)
		}
	}
	return g
}

// usedNames are the names of rules and lists the templates refer to,
// directly or through rules, but the reserved ones.
func usedNames(templates []string, rules map[string][]string, reserved []string) []string {
	var out []string
	var visit func(text string)
	visit = func(text string) {
		for _, tok := range grammar.Tokens(text) {
			name, ok := grammar.RefName(tok)
			if !ok || name == grammar.FreeSlot || name == grammar.WordSlot || slices.Contains(reserved, name) || slices.Contains(out, name) {
				continue
			}
			out = append(out, name)
			for _, a := range rules[name] {
				visit(a)
			}
		}
	}
	for _, t := range templates {
		visit(t)
	}
	return out
}

// Literals returns the {literal} phrases of every template, in order.
func (f *File) Literals() []string {
	var out []string
	names := make([]string, 0, len(f.Templates))
	for name := range f.Templates {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, t := range f.Templates[name] {
			for _, tok := range grammar.Tokens(t) {
				if lit := strings.Trim(tok, "{}"); strings.HasPrefix(tok, "{") && !slices.Contains(out, lit) {
					out = append(out, lit)
				}
			}
		}
	}
	return out
}

// Package grammar matches utterances against vocabulary templates and
// compiles the templates into a word graph for the recognizer.
package grammar

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// File mirrors grammar/vocabulary.json. An empty slot, such as "emacs", is
// filled at runtime by the Emacs side. The slot <text> is reserved: it
// ends a template and stands for any words, as in dictation.
type File struct {
	Slots map[string][]string `json:"slots"`
	// Copies are slots with another slot's words, so Emacs can empty one
	// without the other.
	Copies  map[string]string `json:"copies"`
	Letters map[string]string `json:"letters"`
	Numbers map[string]int    `json:"numbers"`
	// Drop ends a command to throw the utterance away.
	Drop string `json:"drop"`
	// Mixes name vocabularies made of others: their templates in order,
	// and their rules, the first part's winning.
	Mixes map[string][]string `json:"mixes"`
	// Meanings say what a phrase's top-level bindings mean: Actions are
	// the slots whose word is the action; Commands the slots and rules
	// that name the command, the first one bound winning, as the word
	// itself when empty. A template's {literal} names the command too.
	Meanings struct {
		Actions  []string          `json:"actions"`
		Commands map[string]string `json:"commands"`
	} `json:"meanings"`
	Wake struct {
		Phrase     string   `json:"phrase"`
		Candidates []string `json:"candidates"`
	} `json:"wake"`
	Rules     map[string]map[string][]string `json:"rules"`
	Templates map[string][]string            `json:"templates"`
}

// Grammar is one vocabulary. A <name> in a template or rule refers to
// the rule of that name if there is one, and to the slot otherwise.
type Grammar struct {
	Slots     map[string][]string `json:"slots"`
	Rules     map[string][]string `json:"rules,omitempty"`
	Templates []string            `json:"templates"`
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
	return &f, nil
}

// Vocabulary returns a named vocabulary with <wake> replaced by the given
// wake phrase. Commands may end with the drop phrase ("cancel cancel"),
// which throws the utterance away.
func (f *File) Vocabulary(name, wake string) Grammar {
	parts := f.Mixes[name]
	if parts == nil {
		parts = []string{name}
	}
	var raw []string
	var rules map[string][]string
	for _, part := range parts {
		for _, t := range f.Templates[part] {
			if !slices.Contains(raw, t) {
				raw = append(raw, t)
			}
		}
		for r, alts := range f.Rules[part] {
			if rules == nil {
				rules = map[string][]string{}
			}
			if _, ok := rules[r]; !ok {
				rules[r] = alts
			}
		}
	}
	var templates []string
	drop := f.Drop
	for _, t := range raw {
		if drop != "" && t != drop && !strings.Contains(t, "<wake>") && !strings.Contains(t, "<"+FreeSlot+">") {
			t += " [" + drop + "]"
		}
		templates = append(templates, strings.ReplaceAll(t, "<wake>", wake))
	}
	return Grammar{Slots: f.Slots, Rules: rules, Templates: templates}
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
			for _, tok := range tokenize(t) {
				if lit := strings.Trim(tok, "{}"); strings.HasPrefix(tok, "{") && !slices.Contains(out, lit) {
					out = append(out, lit)
				}
			}
		}
	}
	return out
}

// Binding is what one slot, rule or free text matched. A rule's
// bindings are in Sub, in spoken order.
type Binding struct {
	Name  string
	Value string
	Sub   []Binding
}

// Match is a phrase with what it bound. Slots holds the first value of
// each slot, at any depth.
type Match struct {
	Text     string
	Bindings []Binding
	Slots    map[string]string
}

// FreeSlot ends a template and matches one or more words of any kind.
const FreeSlot = "text"

type Matcher struct {
	slots     map[string][][]string
	rules     map[string][]seq
	templates []seq
}

func Normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

func NewMatcher(g Grammar) (*Matcher, error) {
	m := &Matcher{slots: map[string][][]string{}, rules: map[string][]seq{}}
	for name, entries := range g.Slots {
		for _, e := range entries {
			m.slots[name] = append(m.slots[name], strings.Fields(strings.ToLower(e)))
		}
	}
	for name, alts := range g.Rules {
		for _, a := range alts {
			s, err := parseTemplate(a)
			if err != nil {
				return nil, fmt.Errorf("rule %s %q: %w", name, a, err)
			}
			if s.endsFree() {
				return nil, fmt.Errorf("rule %s %q: <%s> only ends a template", name, a, FreeSlot)
			}
			m.rules[name] = append(m.rules[name], s)
		}
	}
	for _, t := range g.Templates {
		s, err := parseTemplate(t)
		if err != nil {
			return nil, fmt.Errorf("template %q: %w", t, err)
		}
		m.templates = append(m.templates, s)
	}
	if err := m.checkRules(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Matcher) checkRules() error {
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(s seq, path []string) error
	visit = func(s seq, path []string) error {
		for _, n := range s {
			if n.isOpt {
				if err := visit(n.optional, path); err != nil {
					return err
				}
				continue
			}
			alts, ok := m.rules[n.slot]
			if !ok {
				continue
			}
			switch state[n.slot] {
			case 1:
				return fmt.Errorf("rule %s refers to itself: %s", n.slot, strings.Join(append(path, n.slot), " > "))
			case 2:
				continue
			}
			state[n.slot] = 1
			for _, a := range alts {
				if err := visit(a, append(path, n.slot)); err != nil {
					return err
				}
			}
			state[n.slot] = 2
		}
		return nil
	}
	for _, t := range m.templates {
		if err := visit(t, nil); err != nil {
			return err
		}
	}
	return nil
}

// Match parses text as one command. A parse without free words wins over
// one with them, and among those the one with the fewest free words.
func (m *Matcher) Match(text string) (Match, bool) {
	text = Normalize(text)
	words := strings.Fields(text)
	var best []Binding
	bestFree := -1 // free words of best; -1 while nothing matched
	for _, t := range m.templates {
		m.seq(t, words, nil, func(rest []string, bs []Binding) {
			if len(rest) > 0 {
				return
			}
			free := 0
			if n := len(bs); n > 0 && bs[n-1].Name == FreeSlot {
				free = len(strings.Fields(bs[n-1].Value))
			}
			if bestFree < 0 || free < bestFree {
				best, bestFree = bs, free
			}
		})
		if bestFree == 0 {
			break
		}
	}
	if bestFree < 0 {
		return Match{}, false
	}
	slots := map[string]string{}
	var flatten func([]Binding)
	flatten = func(bs []Binding) {
		for _, b := range bs {
			if b.Sub != nil {
				flatten(b.Sub)
			} else if _, ok := slots[b.Name]; !ok {
				slots[b.Name] = b.Value
			}
		}
	}
	flatten(best)
	return Match{Text: text, Bindings: best, Slots: slots}, true
}

// seq calls k with every way s can match a prefix of words.
func (m *Matcher) seq(s seq, words []string, bs []Binding, k func([]string, []Binding)) {
	if len(s) == 0 {
		k(words, bs)
		return
	}
	n, more := s[0], s[1:]
	next := func(rest []string, bs []Binding) { m.seq(more, rest, bs, k) }
	bind := func(b Binding) []Binding { return append(bs[:len(bs):len(bs)], b) }
	switch {
	case n.isOpt:
		m.seq(n.optional, words, bs, next)
		next(words, bs)
	case n.literal != nil:
		if len(words) >= len(n.literal) && slices.Equal(words[:len(n.literal)], n.literal) {
			lit := strings.Join(n.literal, " ")
			next(words[len(n.literal):], bind(Binding{Name: Literal(lit), Value: lit}))
		}
	case n.slot == FreeSlot:
		if len(words) > 0 {
			k(nil, bind(Binding{Name: FreeSlot, Value: strings.Join(words, " ")}))
		}
	case n.slot != "":
		if alts, ok := m.rules[n.slot]; ok {
			for _, a := range alts {
				m.seq(a, words, nil, func(rest []string, sub []Binding) {
					next(rest, bind(Binding{Name: n.slot, Sub: append([]Binding{}, sub...)}))
				})
			}
			return
		}
		for _, e := range m.slots[n.slot] {
			if len(e) > 0 && len(words) >= len(e) && slices.Equal(words[:len(e)], e) {
				next(words[len(e):], bind(Binding{Name: n.slot, Value: strings.Join(e, " ")}))
			}
		}
	default:
		if len(words) > 0 && words[0] == n.word {
			next(words[1:], bs)
		}
	}
}

// Phrases returns every phrase without free words, in sorted order. It
// grows with the product of the slot sizes; use it on small vocabularies.
func (m *Matcher) Phrases() []string {
	var out []string
	g := m.Graph()
	var walk func(s int, words []string)
	walk = func(s int, words []string) {
		if g.Final[s] {
			out = append(out, strings.Join(words, " "))
		}
		for w, t := range g.Next[s] {
			walk(t, append(words[:len(words):len(words)], w))
		}
	}
	walk(0, nil)
	sort.Strings(out)
	return out
}

// Words returns every distinct word the templates can produce.
func (m *Matcher) Words() []string {
	seen := map[string]bool{}
	for _, next := range m.Graph().Next {
		for w := range next {
			seen[w] = true
		}
	}
	out := make([]string, 0, len(seen))
	for w := range seen {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

type node struct {
	word     string
	slot     string
	literal  []string // a {renamable literal}'s words
	optional []node
	isOpt    bool
}

// Literal is the binding name of a {renamable literal}: a phrase written
// in the template, which names the command as a slot entry would.
func Literal(words string) string { return "{" + words + "}" }

type seq []node

func (s seq) endsFree() bool {
	return len(s) > 0 && s[len(s)-1].slot == FreeSlot
}

func parseTemplate(t string) (seq, error) {
	toks := tokenize(t)
	s, rest, err := parseSeq(toks)
	if err != nil {
		return nil, err
	}
	if len(rest) > 0 {
		return nil, fmt.Errorf("unexpected %q", rest[0])
	}
	if strings.Count(t, "<"+FreeSlot+">") > 0 && !s.endsFree() {
		return nil, fmt.Errorf("<%s> must end the template", FreeSlot)
	}
	return s, nil
}

// tokenize splits a template into words, brackets, <slots> and
// {literals}, a literal's words joined by single spaces.
func tokenize(t string) []string {
	var toks []string
	for _, part := range literalRE.FindAllString(strings.ToLower(t), -1) {
		if strings.HasPrefix(part, "{") {
			toks = append(toks, Literal(strings.Join(strings.Fields(part[1:len(part)-1]), " ")))
			continue
		}
		part = strings.ReplaceAll(part, "[", " [ ")
		part = strings.ReplaceAll(part, "]", " ] ")
		toks = append(toks, strings.Fields(part)...)
	}
	return toks
}

var literalRE = regexp.MustCompile(`\{[^}]*\}|[^{]+`)

func parseSeq(toks []string) (seq, []string, error) {
	var s seq
	for len(toks) > 0 {
		tok := toks[0]
		switch {
		case tok == "]":
			return s, toks, nil
		case tok == "[":
			inner, rest, err := parseSeq(toks[1:])
			if err != nil {
				return nil, nil, err
			}
			if len(rest) == 0 || rest[0] != "]" {
				return nil, nil, fmt.Errorf("unclosed [")
			}
			s = append(s, node{isOpt: true, optional: inner})
			toks = rest[1:]
		case strings.HasPrefix(tok, "{"):
			s = append(s, node{literal: strings.Fields(tok[1 : len(tok)-1])})
			toks = toks[1:]
		case strings.HasPrefix(tok, "<") && strings.HasSuffix(tok, ">"):
			s = append(s, node{slot: tok[1 : len(tok)-1]})
			toks = toks[1:]
		default:
			s = append(s, node{word: tok})
			toks = toks[1:]
		}
	}
	return s, nil, nil
}

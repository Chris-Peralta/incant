// Package grammar expands vocabulary templates and matches utterances against them.
package grammar

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// File mirrors grammar/vocabulary.json. An empty slot, such as "emacs", is
// filled at runtime by the Emacs side. The slot <text> is reserved: it
// ends a template and stands for any words, as in dictation.
type File struct {
	Slots    map[string][]string `json:"slots"`
	Letters  map[string]string   `json:"letters"`
	Commands map[string]string   `json:"commands"`
	Wake     struct {
		Phrase     string   `json:"phrase"`
		Candidates []string `json:"candidates"`
	} `json:"wake"`
	Templates map[string][]string `json:"templates"`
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
	return &f, nil
}

// Vocabulary returns the slots and templates of a named vocabulary,
// with <wake> replaced by the given wake phrase.
func (f *File) Vocabulary(name, wake string) (map[string][]string, []string) {
	var templates []string
	for _, t := range f.Templates[name] {
		templates = append(templates, strings.ReplaceAll(t, "<wake>", wake))
	}
	return f.Slots, templates
}

// Match is one expanded phrase with the slot values it bound.
type Match struct {
	Text     string
	Template string
	Slots    map[string]string
}

// FreeSlot ends a template and matches one or more words of any kind.
const FreeSlot = "text"

// Matcher maps every phrase a set of templates can produce to its Match.
// Prefixes are the phrases that a template ending in <text> produces
// before the free words.
type Matcher struct {
	phrases  map[string]Match
	prefixes map[string]Match
}

func Normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

func NewMatcher(slots map[string][]string, templates []string) (*Matcher, error) {
	m := &Matcher{phrases: map[string]Match{}, prefixes: map[string]Match{}}
	for _, t := range templates {
		node, err := parseTemplate(t)
		if err != nil {
			return nil, fmt.Errorf("template %q: %w", t, err)
		}
		into := m.phrases
		if node.endsFree() {
			node, into = node[:len(node)-1], m.prefixes
		}
		for _, e := range node.expand(slots) {
			text := strings.Join(e.words, " ")
			if prev, dup := into[text]; dup && prev.Template != t {
				return nil, fmt.Errorf("phrase %q produced by %q and %q", text, prev.Template, t)
			}
			into[text] = Match{Text: text, Template: t, Slots: e.slots}
		}
	}
	return m, nil
}

// Match finds the phrase TEXT is, or the longest prefix it starts with
// followed by free words.
func (m *Matcher) Match(text string) (Match, bool) {
	text = Normalize(text)
	if r, ok := m.phrases[text]; ok {
		return r, true
	}
	words := strings.Fields(text)
	for i := len(words) - 1; i > 0; i-- {
		if p, ok := m.prefixes[strings.Join(words[:i], " ")]; ok {
			slots := map[string]string{FreeSlot: strings.Join(words[i:], " ")}
			for k, v := range p.Slots {
				slots[k] = v
			}
			return Match{Text: text, Template: p.Template, Slots: slots}, true
		}
	}
	return Match{}, false
}

// Prefixes returns, in sorted order, every phrase that free words may follow.
func (m *Matcher) Prefixes() []string {
	out := make([]string, 0, len(m.prefixes))
	for p := range m.prefixes {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// Phrases returns every phrase in sorted order.
func (m *Matcher) Phrases() []string {
	out := make([]string, 0, len(m.phrases))
	for p := range m.phrases {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// Words returns every distinct word the templates can produce.
func (m *Matcher) Words() []string {
	seen := map[string]bool{}
	for p := range m.phrases {
		for _, w := range strings.Fields(p) {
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

type expansion struct {
	words []string
	slots map[string]string
}

type node struct {
	word     string
	slot     string
	optional []node
	isOpt    bool
}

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

func tokenize(t string) []string {
	t = strings.ReplaceAll(t, "[", " [ ")
	t = strings.ReplaceAll(t, "]", " ] ")
	return strings.Fields(strings.ToLower(t))
}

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

func (s seq) expand(slots map[string][]string) []expansion {
	out := []expansion{{slots: map[string]string{}}}
	for _, n := range s {
		var alts []expansion
		switch {
		case n.isOpt:
			alts = append([]expansion{{slots: map[string]string{}}}, seq(n.optional).expand(slots)...)
		case n.slot != "":
			for _, w := range slots[n.slot] {
				alts = append(alts, expansion{words: []string{w}, slots: map[string]string{n.slot: w}})
			}
		default:
			alts = []expansion{{words: []string{n.word}, slots: map[string]string{}}}
		}
		var next []expansion
		for _, a := range out {
			for _, b := range alts {
				next = append(next, a.concat(b))
			}
		}
		out = next
	}
	return out
}

func (a expansion) concat(b expansion) expansion {
	words := append(append([]string{}, a.words...), b.words...)
	slots := map[string]string{}
	for k, v := range a.slots {
		slots[k] = v
	}
	for k, v := range b.slots {
		slots[k] = v
	}
	return expansion{words: words, slots: slots}
}

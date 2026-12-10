// Package grammar matches utterances against vocabulary templates and
// compiles the templates into a word graph for the recognizer.
package grammar

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// File mirrors grammar/vocabulary.json. An empty slot, such as "emacs", is
// filled at runtime by the Emacs side. The slots <text> and <word> are
// reserved: <text> stands for any words, as in dictation, and <word> for
// any one word.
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

// Vocabulary returns a named vocabulary as the grammar Emacs sends for
// it: the templates of its parts in order, each once, those of an
// unchained vocabulary alone; the lists and rules they use, the first
// part's rules winning, except the base's, whose names it refers to.
func (f *File) Vocabulary(name string, b Base) Grammar {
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
	g := Grammar{Schema: SchemaVersion, Extensions: []string{"meanings/1"}, Meanings: f.sent}
	for _, t := range texts {
		tm := Template{ID: t, Text: t}
		switch {
		case !chained, t == "<"+FreeSlot+">", t == f.Drop:
			tm.Chain = ChainAlone
		case slices.Contains(f.Chain.Ends, t):
			tm.Chain = ChainEnd
		}
		g.Templates = append(g.Templates, tm)
	}
	reserved := b.Names()
	used := usedNames(texts, rules, reserved)
	for _, r := range used {
		if alts, ok := rules[r]; ok {
			if g.Rules == nil {
				g.Rules = map[string][]Alternative{}
			}
			g.Rules[r] = Alternatives(alts...)
		} else if words, ok := f.Slots[r]; ok {
			if g.Lists == nil {
				g.Lists = map[string][]Entry{}
			}
			g.Lists[r] = Words(words...)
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
		for _, tok := range tokenize(text) {
			name, ok := refName(tok)
			if !ok || name == FreeSlot || name == WordSlot || slices.Contains(reserved, name) || slices.Contains(out, name) {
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

// refName is the name a token <name>, <name:capture> or either with +
// refers to.
func refName(tok string) (string, bool) {
	tok = strings.TrimSuffix(tok, "+")
	if strings.HasPrefix(tok, "<") && strings.HasSuffix(tok, ">") {
		name, _, _ := strings.Cut(tok[1:len(tok)-1], ":")
		return name, true
	}
	return "", false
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

// Binding is one part of a parse, in spoken order: a capture of a
// list, rule or free words, named Name, referring to Ref, Alt the
// list's entry or the rule's alternative taken, with a rule's parts in
// Sub; a {literal}, named Literal(Value); a word of the template (no
// Name); or an [optional] (Opt), its parts in Sub when Said.
type Binding struct {
	Name  string
	Value string
	Sub   []Binding
	Ref   string
	Alt   int
	Opt   bool
	Said  bool
	key   string // the key of the list or rule referred to
}

// captures is bs without words, a said optional's parts in its place
// and nothing for an optional not said, at every depth.
func captures(bs []Binding) []Binding {
	var out []Binding
	for _, b := range bs {
		switch {
		case b.Opt:
			out = append(out, captures(b.Sub)...)
		case b.Name == "":
		case b.Sub != nil:
			b.Sub, b.key = append([]Binding{}, captures(b.Sub)...), ""
			out = append(out, b)
		default:
			b.key = ""
			out = append(out, b)
		}
	}
	return out
}

// lastCapture is the last capture or literal of bs, as captures has
// them, at its top level.
func lastCapture(bs []Binding) (Binding, bool) {
	for i := len(bs) - 1; i >= 0; i-- {
		switch b := bs[i]; {
		case b.Opt:
			if c, ok := lastCapture(b.Sub); ok {
				return c, true
			}
		case b.Name != "":
			return b, true
		}
	}
	return Binding{}, false
}

// Match is a phrase with what it bound, all of it in Bindings and each
// command's own in Commands, as captures has them, with the id of its
// template in IDs and the grammar that template is from in Grammars.
// Parts are each command's whole parse, and Ranges the words of Text it
// took, as word indexes. Slots holds the first value of each slot, at
// any depth. Spans are where the free words of each command that has
// them start and end.
type Match struct {
	Text     string
	Bindings []Binding
	Slots    map[string]string
	Commands [][]Binding
	Parts    [][]Binding
	Ranges   [][2]int
	IDs      []string
	Grammars []string
	Spans    [][2]int
	of       []int
}

// FreeSlot matches one or more words of any kind.
const FreeSlot = "text"

// WordSlot matches one word of any kind.
const WordSlot = "word"

type Matcher struct {
	slots     map[string][][]string
	values    map[string][]json.RawMessage // each list entry's value, nil for its words
	alts      map[string][]string          // each rule alternative's id
	base      Base
	rules     map[string][]seq
	templates []seq
	ids       []string // each template's id
	grammars  []string // the grammar each template is from
	chain     *chain
	drop      []string // the drop phrase's words
	links     []bool   // a template another command may follow
	alone     []bool   // a template that is the whole utterance
	first     []bool   // a template only the first command may say
	short     []bool   // a template that can be one word, joined only through the separator
	off       []bool   // a template switched off: nothing parses as it
	numbers   map[string]bool
}

// chain makes an utterance one or more commands, Separator between them,
// and Drop optionally after the last. The separator is optional except
// next to a command that can be one word. Templates marked to end a
// chain, and those ending in <text>, only end one, though Ender ends the
// text of one when another command, not one word, follows it; alone
// templates and Drop are a whole utterance.
type chain struct {
	Separator, Ender, Drop string
}

func Normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// NewMatcher matches the commands of one grammar.
func NewMatcher(b Base, g Grammar) (*Matcher, error) {
	return NewContext(b, map[string]Grammar{"": g}, "")
}

// NewContext matches the commands of the client's grammars listen, in
// priority order: on a tie the earlier grammar's template wins. Each
// grammar's names are its own, and those of the grammars it uses.
// An utterance is one command, or several chained, unless every
// template is alone; then the drop phrase may follow each template that
// does not end in free words.
func NewContext(b Base, client map[string]Grammar, listen ...string) (*Matcher, error) {
	m := &Matcher{slots: map[string][][]string{}, values: map[string][]json.RawMessage{}, alts: map[string][]string{},
		rules: map[string][]seq{}, numbers: map[string]bool{}, drop: strings.Fields(b.Drop), base: b}
	base := Grammar{Lists: map[string][]Entry{WakeName: Words(b.Wake)}, Rules: b.Rules}
	maps.Copy(base.Lists, b.Lists)
	r := resolver{m: m, b: b, base: b.Names(), client: client, done: map[string]bool{}}
	if err := r.define(baseScope, base); err != nil {
		return nil, err
	}
	for _, n := range listen {
		g, ok := client[n]
		if !ok {
			return nil, fmt.Errorf("no grammar %q", n)
		}
		if err := g.Check(b); err != nil {
			return nil, fmt.Errorf("%s: %w", grammarName(n), err)
		}
		if err := r.compile(n); err != nil {
			return nil, err
		}
		for _, t := range g.Templates {
			s, err := parseTemplate(t.Text)
			if err != nil {
				return nil, fmt.Errorf("%stemplate %q: %w", inGrammar(n), t.Text, err)
			}
			if err := r.resolve(n, s); err != nil {
				return nil, fmt.Errorf("%stemplate %q: %w", inGrammar(n), t.Text, err)
			}
			m.templates = append(m.templates, s)
			m.ids = append(m.ids, t.ID)
			m.grammars = append(m.grammars, n)
			m.alone = append(m.alone, t.Chain == ChainAlone)
			m.first = append(m.first, t.Chain == ChainStart)
			m.links = append(m.links, (t.Chain == "" || t.Chain == ChainStart) && !s.endsFree())
		}
	}
	if b.Sleep != "" {
		// The sleep words end a chain where there is one.
		s := seq{{literal: strings.Fields(Normalize(b.Sleep))}}
		m.templates = append(m.templates, s)
		m.ids = append(m.ids, SleepID)
		m.grammars = append(m.grammars, baseScope)
		m.alone = append(m.alone, !slices.Contains(m.alone, false))
		m.first = append(m.first, false)
		m.links = append(m.links, false)
	}
	if slices.Contains(m.alone, false) {
		m.chain = &chain{Separator: b.Separator, Ender: b.Ender, Drop: b.Drop}
	} else {
		for i, t := range m.templates {
			if m.dropsAfter(t) {
				m.templates[i] = append(t, node{isOpt: true, hidden: true, optional: seq{{literal: m.drop}}})
			}
		}
	}
	for _, n := range b.NumberWords() {
		m.numbers[n] = true
	}
	if err := m.checkRules(); err != nil {
		return nil, err
	}
	for _, t := range m.templates {
		if m.chain != nil {
			m.short = append(m.short, m.minWords(t, map[string]int{}) == 1)
		}
	}
	return m, nil
}

const baseScope = "\x00base"

// SleepID and WakeID are the IDs of the base's sleep words and wake
// phrase, which the engine hears itself instead of sending commands.
const (
	SleepID = "sleep"
	WakeID  = "wake"
)

// NewAsleep matches only the base's wake phrase, said alone.
func NewAsleep(b Base) (*Matcher, error) {
	b.Sleep = ""
	return NewMatcher(b, Asleep())
}

// Asleep is the grammar heard asleep: the base's wake phrase alone.
func Asleep() Grammar {
	return Grammar{Schema: SchemaVersion, Templates: []Template{{ID: WakeID, Text: "<" + WakeName + ">", Chain: ChainAlone}}}
}

func grammarName(n string) string {
	if n == "" {
		return "the grammar"
	}
	return fmt.Sprintf("grammar %q", n)
}

func inGrammar(n string) string {
	if n == "" {
		return ""
	}
	return grammarName(n) + ": "
}

// resolver gives each reference the key of the list or rule it means:
// its name, qualified by its grammar's when that is not the base or
// the only grammar.
type resolver struct {
	m      *Matcher
	b      Base
	base   []string
	client map[string]Grammar
	done   map[string]bool
}

func key(scope, name string) string {
	if scope == "" || scope == baseScope {
		return name
	}
	return scope + "\x1f" + name
}

// compile defines the lists and rules of the grammar n and of those it
// uses, refusing a name two of them define.
func (r *resolver) compile(n string) error {
	if r.done[n] {
		return nil
	}
	r.done[n] = true
	g := r.client[n]
	for _, u := range g.Uses {
		ug, ok := r.client[u]
		if !ok || u == n {
			return fmt.Errorf("%s uses %s, which this client has not sent", grammarName(n), grammarName(u))
		}
		if err := ug.Check(r.b); err != nil {
			return fmt.Errorf("%s, used by %s: %w", grammarName(u), grammarName(n), err)
		}
		for _, other := range append([]string{n}, g.Uses...) {
			if other == u {
				continue
			}
			for name := range r.client[other].defined() {
				if ug.defined()[name] {
					return fmt.Errorf("<%s> is defined in both %s and %s", name, grammarName(other), grammarName(u))
				}
			}
		}
		if err := r.compile(u); err != nil {
			return err
		}
	}
	return r.define(n, g)
}

func (g Grammar) defined() map[string]bool {
	out := map[string]bool{}
	for n := range g.Lists {
		out[n] = true
	}
	for n := range g.Rules {
		out[n] = true
	}
	return out
}

func (r *resolver) define(n string, g Grammar) error {
	for name, entries := range g.Lists {
		k := key(n, name)
		r.m.slots[k] = [][]string{}
		r.m.values[k] = nil
		for _, e := range entries {
			r.m.slots[k] = append(r.m.slots[k], strings.Fields(strings.ToLower(e.Words)))
			r.m.values[k] = append(r.m.values[k], e.Value)
		}
	}
	for name, alts := range g.Rules {
		for _, a := range alts {
			s, err := parseTemplate(a.Text)
			if err == nil {
				err = r.resolve(n, s)
			}
			if err != nil {
				return fmt.Errorf("%srule %s %q: %w", inGrammar(n), name, a.Text, err)
			}
			r.m.rules[key(n, name)] = append(r.m.rules[key(n, name)], s)
			r.m.alts[key(n, name)] = append(r.m.alts[key(n, name)], a.ID)
		}
	}
	return nil
}

// resolve sets the key of each reference in s, made in the grammar n.
func (r *resolver) resolve(n string, s seq) error {
	for i := range s {
		nd := &s[i]
		if nd.isOpt {
			if err := r.resolve(n, nd.optional); err != nil {
				return err
			}
		}
		if nd.slot == "" || nd.slot == FreeSlot || nd.slot == WordSlot {
			continue
		}
		nd.name = nd.slot
		if nd.capture == "" {
			nd.capture = nd.name
		}
		switch {
		case n == baseScope || slices.Contains(r.base, nd.name):
			if !slices.Contains(r.base, nd.name) {
				return fmt.Errorf("the base has no <%s>", nd.name)
			}
		case r.client[n].defined()[nd.name]:
			nd.slot = key(n, nd.name)
		default:
			found := ""
			for _, u := range r.client[n].Uses {
				if r.client[u].defined()[nd.name] {
					found = u
				}
			}
			if found == "" {
				return fmt.Errorf("<%s> is not defined", nd.name)
			}
			nd.slot = key(found, nd.name)
		}
	}
	return nil
}

// dropsAfter is whether the drop phrase may follow the template t: not
// after free words, the wake phrase or the drop phrase itself.
func (m *Matcher) dropsAfter(t seq) bool {
	return len(m.drop) > 0 && !t.endsFree() && !t.refers(WakeName) && !slices.Equal(t.words(), m.drop)
}

// Chained is whether an utterance may be several commands.
func (m *Matcher) Chained() bool { return m.chain != nil }

// minWords is the length of the shortest phrase of s, beyond any when
// it has none.
func (m *Matcher) minWords(s seq, rules map[string]int) int {
	const none = 1 << 20
	n := 0
	for _, nd := range s {
		switch {
		case nd.isOpt:
		case nd.literal != nil:
			n += len(nd.literal)
		case nd.slot == FreeSlot, nd.slot == WordSlot:
			n++
		case nd.slot != "":
			if alts, ok := m.rules[nd.slot]; ok {
				best, seen := rules[nd.slot]
				if !seen {
					best = none
					for _, a := range alts {
						best = min(best, m.minWords(a, rules))
					}
					rules[nd.slot] = best
				}
				n += best
				continue
			}
			best := none
			for _, e := range m.slots[nd.slot] {
				if len(e) > 0 {
					best = min(best, len(e))
				}
			}
			n += best
		default:
			n++
		}
	}
	return min(n, none)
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
				return fmt.Errorf("rule %s refers to itself: %s", n.name, strings.Join(append(path, n.name), " > "))
			case 2:
				continue
			}
			state[n.slot] = 1
			for _, a := range alts {
				if err := visit(a, append(path, n.name)); err != nil {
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

// Match parses text as one command, or in a chained vocabulary as one or
// more, their bindings in order. A parse without free words wins over
// one with them, among those the one with the fewest free words, and then
// the one with the fewest commands.
func (m *Matcher) Match(text string) (Match, bool) {
	text = Normalize(text)
	p := m.utterance(strings.Fields(text))
	if p.commands == 0 {
		return Match{}, false
	}
	var bs []Binding
	commands := make([][]Binding, len(p.parts))
	for i, c := range p.parts {
		commands[i] = captures(c)
		bs = append(bs, commands[i]...)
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
	flatten(bs)
	match := Match{Text: text, Bindings: bs, Slots: slots, Commands: commands, Parts: p.parts, Ranges: p.ranges, Spans: p.spans, of: p.of}
	for _, t := range p.of {
		match.IDs = append(match.IDs, m.ids[t])
		match.Grammars = append(match.Grammars, m.grammars[t])
	}
	return match, true
}

// Redictated is match's words with the free words of each span replaced
// by heard's, heard being another transcript of the whole utterance. The
// words before each span must line up with heard's, word by word or close
// (soundsLike), after an ender for each span but the first: not ok when
// those before the first span don't, the matched free words when the rest
// don't. The commands after the last span need only as many enders as
// matched, since the model writes them differently ("30" for "thirty").
func (m *Matcher) Redictated(match Match, heard []string) (string, bool) {
	words := strings.Fields(match.Text)
	spans := match.Spans
	if len(spans) == 0 {
		return match.Text, true
	}
	rest, ok := m.lineUp(heard, words[:spans[0][0]])
	if !ok || len(rest) == 0 {
		return "", false
	}
	// texts finds the heard free words of spans[i:] in rest.
	var texts func(i int, rest []string) [][]string
	texts = func(i int, rest []string) [][]string {
		if spans[i][1] == len(words) {
			return [][]string{rest}
		}
		if i+1 == len(spans) {
			enders := m.enders(words[spans[i][1]+1:])
			for e := len(rest) - 2; e >= 1; e-- {
				if rest[e] == m.chain.Ender && m.enders(rest[e+1:]) == enders {
					return [][]string{rest[:e]}
				}
			}
			return nil
		}
		for e := 1; e+1 < len(rest); e++ {
			if rest[e] != m.chain.Ender {
				continue
			}
			if after, ok := m.lineUp(rest[e+1:], words[spans[i][1]+1:spans[i+1][0]]); ok {
				if more := texts(i+1, after); more != nil {
					return append([][]string{rest[:e]}, more...)
				}
			}
		}
		return nil
	}
	found := texts(0, rest)
	out := slices.Clone(words[:spans[0][0]])
	for i, s := range spans {
		text := words[s[0]:s[1]]
		if found != nil {
			text = found[i]
		}
		next := len(words)
		if i+1 < len(spans) {
			next = spans[i+1][0]
		}
		out = append(append(out, text...), words[s[1]:next]...)
	}
	return strings.Join(out, " "), true
}

func (m *Matcher) enders(words []string) int {
	n := 0
	for _, w := range words {
		if w == m.chain.Ender {
			n++
		}
	}
	return n
}

// lineUp is heard after words, if its first words sound like them. A
// heard word may run two of them together ("macrostop"), the last into
// the next heard word ("camelfetch" for "camel fetch"), and digits may
// stand for up to four number words ("39" for "three nine", "f4" for "f
// four").
func (m *Matcher) lineUp(heard, words []string) ([]string, bool) {
	if len(words) == 0 {
		return heard, true
	}
	if len(heard) == 0 {
		return nil, false
	}
	h, w := heard[0], words[0]
	if soundsLike(h, w) {
		if rest, ok := m.lineUp(heard[1:], words[1:]); ok {
			return rest, true
		}
	}
	if len(words) > 1 && soundsLike(h, w+words[1]) {
		if rest, ok := m.lineUp(heard[1:], words[2:]); ok {
			return rest, true
		}
	}
	if i := strings.IndexFunc(h, unicode.IsDigit); i > 0 && !strings.ContainsFunc(h[i:], unicode.IsLetter) {
		return m.lineUp(append([]string{h[:i], h[i:]}, heard[1:]...), words)
	}
	if strings.ContainsFunc(h, unicode.IsDigit) && !strings.ContainsFunc(h, unicode.IsLetter) {
		for n := 1; n <= min(4, len(words)) && m.numbers[words[n-1]]; n++ {
			if rest, ok := m.lineUp(heard[1:], words[n:]); ok {
				return rest, true
			}
		}
	}
	if len(words) == 1 && len(h) > len(w) && strings.HasPrefix(h, w) {
		return append([]string{h[len(w):]}, heard[1:]...), true
	}
	return nil, false
}

// soundsLike accepts a transcribed word within a third of its length in
// letter edits of a matched word, as "zay" for "say" or "titled" for
// "title". Half its length let ordinary speech through as dictation (60
// times in 105 minutes, against none).
func soundsLike(heard, word string) bool {
	return editDistance(heard, word) <= max(1, len(word)/3)
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

// parse is the best way found to say some words: each command's bindings,
// how many free words they have and where, and how many commands; none
// when commands is 0.
type parse struct {
	parts    [][]Binding
	of       []int    // the template of each command
	ranges   [][2]int // the words each command took
	free     int
	spans    [][2]int
	commands int
}

func (p parse) better(q parse) bool {
	return q.commands == 0 || p.commands > 0 && (p.free < q.free || p.free == q.free && p.commands < q.commands)
}

// freeWords is how many words of bs end it as free words.
func freeWords(bs []Binding) int {
	if b, ok := lastCapture(bs); ok && b.Name == FreeSlot {
		return len(strings.Fields(b.Value))
	}
	return 0
}

// anyWords is how many words of bs, at any depth, are free words or
// <word>s.
func anyWords(bs []Binding) int {
	n := 0
	for _, b := range bs {
		switch {
		case b.Sub != nil:
			n += anyWords(b.Sub)
		case b.Name == FreeSlot, b.Name == WordSlot:
			n += len(strings.Fields(b.Value))
		}
	}
	return n
}

// Switched is m with the templates off names switched off, which no
// phrase then parses as: off holds the ids of each grammar's, by the
// grammar's name. The graph is m's still.
func (m *Matcher) Switched(off map[string][]string) *Matcher {
	s := *m
	s.off = make([]bool, len(m.templates))
	any := false
	for i := range m.templates {
		s.off[i] = slices.Contains(off[m.grammars[i]], m.ids[i])
		any = any || s.off[i]
	}
	if !any {
		return m
	}
	return &s
}

func (m *Matcher) isOff(t int) bool { return m.off != nil && m.off[t] }

// utterance parses all of words.
func (m *Matcher) utterance(words []string) parse {
	var best parse
	whole := func(t int, bs []Binding) {
		p := parse{parts: [][]Binding{bs}, of: []int{t}, ranges: [][2]int{{0, len(words)}}, free: anyWords(bs), commands: 1}
		if n := freeWords(bs); n > 0 {
			p.spans = [][2]int{{len(words) - n, len(words)}}
		}
		if p.better(best) {
			best = p
		}
	}
	if m.chain == nil {
		for i, t := range m.templates {
			if m.isOff(i) {
				continue
			}
			m.seq(t, words, nil, func(rest []string, bs []Binding) {
				if len(rest) == 0 {
					whole(i, bs)
				}
			})
			if best.commands > 0 && best.free == 0 {
				break
			}
		}
		return best
	}
	drop := m.drop
	for i, t := range m.templates {
		if m.alone[i] && !m.isOff(i) {
			m.seq(t, words, nil, func(rest []string, bs []Binding) {
				if len(rest) == 0 || m.dropsAfter(t) && slices.Equal(rest, drop) {
					whole(i, bs)
				}
			})
		}
	}
	memo := map[int]parse{}
	if p := m.chained(words, 0, false, memo); p.better(best) {
		best = p
	}
	if len(drop) > 0 && len(words) > len(drop) && slices.Equal(words[len(words)-len(drop):], drop) {
		p := m.chained(words[:len(words)-len(drop)], 0, false, map[int]parse{})
		if p.commands > 0 && freeWords(p.parts[len(p.parts)-1]) == 0 && p.better(best) {
			best = p
		}
	}
	return best
}

// chained parses words[i:] as one or more commands, none alone, the
// first not short when joined without the separator.
func (m *Matcher) chained(words []string, i int, joined bool, memo map[int]parse) parse {
	key := 2 * i
	if joined {
		key++
	}
	if p, ok := memo[key]; ok {
		return p
	}
	var best parse
	for t, tm := range m.templates {
		if m.alone[t] || joined && m.short[t] || m.first[t] && i > 0 || m.isOff(t) {
			continue
		}
		m.seq(tm, words[i:], nil, func(rest []string, bs []Binding) {
			j := len(words) - len(rest)
			if j == i {
				return
			}
			try := func(after parse) {
				p := parse{parts: append([][]Binding{bs}, after.parts...), of: append([]int{t}, after.of...), spans: after.spans,
					ranges: append([][2]int{{i, j}}, after.ranges...), free: after.free + anyWords(bs), commands: after.commands + 1}
				if n := freeWords(bs); n > 0 {
					p.spans = append([][2]int{{j - n, j}}, p.spans...)
				}
				if p.better(best) {
					best = p
				}
			}
			if j == len(words) {
				try(parse{})
				return
			}
			if tm.endsFree() {
				if words[j] == m.chain.Ender && j+1 < len(words) {
					if after := m.chained(words, j+1, true, memo); after.commands > 0 {
						try(after)
					}
				}
				return
			}
			if !m.links[t] {
				return
			}
			if !m.short[t] {
				if after := m.chained(words, j, true, memo); after.commands > 0 {
					try(after)
				}
			}
			if sep := m.chain.Separator; sep != "" && words[j] == sep && j+1 < len(words) {
				if after := m.chained(words, j+1, false, memo); after.commands > 0 {
					try(after)
				}
			}
		})
	}
	memo[key] = best
	return best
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
	if n.repeat {
		one := n
		one.repeat = false
		// Repeat only after a repetition that took words, or an empty
		// one would repeat forever.
		var from func(start []string, bs []Binding)
		from = func(start []string, bs []Binding) {
			m.seq(seq{one}, start, bs, func(rest []string, bs []Binding) {
				next(rest, bs)
				if len(rest) < len(start) {
					from(rest, bs)
				}
			})
		}
		from(words, bs)
		return
	}
	switch {
	case n.isOpt && n.hidden:
		m.seq(n.optional, words, bs, next)
		next(words, bs)
	case n.isOpt:
		m.seq(n.optional, words, nil, func(rest []string, sub []Binding) {
			next(rest, bind(Binding{Opt: true, Said: true, Sub: append([]Binding{}, sub...)}))
		})
		next(words, bind(Binding{Opt: true}))
	case n.literal != nil:
		if len(words) >= len(n.literal) && slices.Equal(words[:len(n.literal)], n.literal) {
			lit := strings.Join(n.literal, " ")
			next(words[len(n.literal):], bind(Binding{Name: Literal(lit), Value: lit}))
		}
	case n.slot == WordSlot:
		if len(words) > 0 {
			next(words[1:], bind(Binding{Name: WordSlot, Ref: WordSlot, Value: words[0]}))
		}
	case n.slot == FreeSlot:
		for i := len(words); i >= 1; i-- {
			next(words[i:], bind(Binding{Name: FreeSlot, Ref: FreeSlot, Value: strings.Join(words[:i], " ")}))
		}
	case n.slot != "":
		if alts, ok := m.rules[n.slot]; ok {
			for i, a := range alts {
				m.seq(a, words, nil, func(rest []string, sub []Binding) {
					next(rest, bind(Binding{Name: n.capture, Ref: n.name, key: n.slot, Alt: i, Sub: append([]Binding{}, sub...)}))
				})
			}
			return
		}
		for i, e := range m.slots[n.slot] {
			if len(e) > 0 && len(words) >= len(e) && slices.Equal(words[:len(e)], e) {
				next(words[len(e):], bind(Binding{Name: n.capture, Ref: n.name, key: n.slot, Alt: i, Value: strings.Join(e, " ")}))
			}
		}
	default:
		if len(words) > 0 && words[0] == n.word {
			next(words[1:], bind(Binding{Value: n.word}))
		}
	}
}

// Phrases returns every phrase without free words or <word>, in sorted
// order, each one command. It grows with the product of the slot sizes; use it on
// small vocabularies.
func (m *Matcher) Phrases() []string {
	var out []string
	single := *m
	single.chain = nil
	g := single.Graph()
	var walk func(s int, words []string)
	walk = func(s int, words []string) {
		if g.Final[s] {
			out = append(out, strings.Join(words, " "))
		}
		for w, t := range g.Next[s] {
			if !IsWildcard(w) {
				walk(t, append(words[:len(words):len(words)], w))
			}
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
			seen[w] = !IsWildcard(w)
		}
	}
	out := make([]string, 0, len(seen))
	for w, ok := range seen {
		if ok {
			out = append(out, w)
		}
	}
	sort.Strings(out)
	return out
}

type node struct {
	word     string
	slot     string   // the key of the list or rule referred to, or <text> or <word>
	name     string   // the name it was referred to by
	capture  string   // the name its binding takes, from <rule:capture>
	literal  []string // a {renamable literal}'s words
	optional seq
	isOpt    bool
	hidden   bool // an optional the matcher adds, bound as its parts
	repeat   bool // said one or more times, written word+ or <slot>+
}

// Literal is the binding name of a {renamable literal}: a phrase written
// in the template, which names the command as a slot entry would.
func Literal(words string) string { return "{" + words + "}" }

type seq []node

func (s seq) endsFree() bool {
	return len(s) > 0 && s[len(s)-1].slot == FreeSlot
}

// refers is whether s refers to the base's name directly.
func (s seq) refers(name string) bool {
	return slices.ContainsFunc(s, func(n node) bool { return n.name == name || n.isOpt && n.optional.refers(name) })
}

// words is s's words, when it is only words.
func (s seq) words() []string {
	var out []string
	for _, n := range s {
		switch {
		case n.literal != nil:
			out = append(out, n.literal...)
		case n.word != "" && !n.repeat:
			out = append(out, n.word)
		default:
			return nil
		}
	}
	return out
}

// parseTemplate parses a template as the template language
// (schema/template-language.md) writes it.
func parseTemplate(t string) (seq, error) {
	if outside := literalRE.ReplaceAllStringFunc(t, func(m string) string {
		if strings.HasPrefix(m, "{") {
			return ""
		}
		return m
	}); strings.Contains(outside, "}") {
		return nil, fmt.Errorf("unmatched }")
	} else if strings.Contains(outside, "{") {
		return nil, fmt.Errorf("unclosed {")
	}
	toks := tokenize(t)
	s, rest, err := parseSeq(toks)
	if err != nil {
		return nil, err
	}
	if len(rest) > 0 {
		return nil, fmt.Errorf("unexpected %q", rest[0])
	}
	return s, nil
}

// tokenize splits a template into words, brackets, <slots> and
// {literals}, a literal's words joined by single spaces.
// Words are lower-cased; names keep their case, as clients define them.
func tokenize(t string) []string {
	var toks []string
	for _, part := range literalRE.FindAllString(t, -1) {
		if strings.HasPrefix(part, "{") {
			toks = append(toks, Literal(strings.Join(strings.Fields(strings.ToLower(part[1:len(part)-1])), " ")))
			continue
		}
		part = strings.ReplaceAll(part, "[", " [ ")
		part = strings.ReplaceAll(part, "]", " ] ")
		for _, tok := range strings.Fields(part) {
			if _, ok := refName(tok); !ok {
				tok = strings.ToLower(tok)
			}
			toks = append(toks, tok)
		}
	}
	return toks
}

var literalRE = regexp.MustCompile(`\{[^{}]*\}|[^{]+`)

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
			words := strings.Fields(tok[1 : len(tok)-1])
			if len(words) == 0 {
				return nil, nil, fmt.Errorf("empty {}")
			}
			s = append(s, node{literal: words})
			toks = toks[1:]
		default:
			word, repeat := strings.CutSuffix(tok, "+")
			if !repeat || word == "" {
				word, repeat = tok, false
			}
			if strings.HasPrefix(word, "<") && strings.HasSuffix(word, ">") {
				ref, capture, named := strings.Cut(word[1:len(word)-1], ":")
				if ref == "" || named && capture == "" || strings.ContainsAny(capture, ":<>") {
					return nil, nil, fmt.Errorf("bad reference %q", word)
				}
				if named && (ref == FreeSlot || ref == WordSlot) {
					return nil, nil, fmt.Errorf("%q: <%s> takes no capture name", word, ref)
				}
				s = append(s, node{slot: ref, capture: capture, repeat: repeat})
			} else if strings.ContainsAny(word, "<>") {
				return nil, nil, fmt.Errorf("bad reference %q", word)
			} else {
				s = append(s, node{word: word, repeat: repeat})
			}
			toks = toks[1:]
		}
	}
	return s, nil, nil
}

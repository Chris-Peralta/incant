package grammar

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Command is the core's report of one command: the ID of the template
// it matched, the grammar that template is from, the template's parse
// in order (Parts) and its captures by name (Values). Extensions add
// their reading under their own name. Confidence and Margin are for a
// command heard, when the recognizer scores it.
type Command struct {
	ID         string                     `json:"id"`
	Grammar    string                     `json:"grammar,omitempty"`
	Parts      []Part                     `json:"parts"`
	Values     map[string]any             `json:"values"`
	Confidence *float64                   `json:"confidence,omitempty"`
	Margin     *float64                   `json:"margin,omitempty"`
	Extensions map[string]json.RawMessage `json:"-"`
	// Base is set on the base's sleep words, which are no client's.
	Base bool `json:"-"`
}

// MarshalJSON writes each extension's reading as a key of its own.
func (c Command) MarshalJSON() ([]byte, error) {
	type core Command
	data, err := json.Marshal(core(c))
	if err != nil || len(c.Extensions) == 0 {
		return data, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	for k, v := range c.Extensions {
		all[k] = v
	}
	return json.Marshal(all)
}

// Part is one piece of a parse: a Word of the template, a {Literal}, a
// Capture with the list or rule it refers to (Ref) and the Words it
// took, its value in Values under the name Capture, or an [optional]
// with whether it was said (Optional) and, when it was, its Parts.
type Part struct {
	Word     string `json:"word,omitempty"`
	Literal  string `json:"literal,omitempty"`
	Capture  string `json:"capture,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Words    string `json:"words,omitempty"`
	Optional *bool  `json:"optional,omitempty"`
	Parts    []Part `json:"parts,omitempty"`
}

// Rule is the value of a rule's capture: the alternative that matched
// (Alt, from 0, and its ID when it has one), with its own parts and
// values.
type Rule struct {
	Alt    int            `json:"alt"`
	ID     string         `json:"id,omitempty"`
	Parts  []Part         `json:"parts"`
	Values map[string]any `json:"values"`
}

// Spoken is a command and the words of the utterance it took.
type Spoken struct {
	Words   string  `json:"words"`
	Command Command `json:"command"`
}

// DropID is the reserved ID of the drop phrase, which throws the
// utterance away.
const DropID = "drop"

// Parse is the commands text says, in order, or false when it says
// none. An utterance ending with the drop phrase is one command, DropID.
func (m *Matcher) Parse(text string) ([]Spoken, bool) {
	match, ok := m.Match(text)
	if !ok {
		return nil, false
	}
	words := strings.Fields(match.Text)
	if drop := strings.Join(m.drop, " "); drop != "" && (match.Text == drop || strings.HasSuffix(match.Text, " "+drop)) {
		return []Spoken{{Words: match.Text, Command: Command{ID: DropID, Parts: wordParts(words), Values: map[string]any{}}}}, true
	}
	out := make([]Spoken, len(match.Parts))
	for i, bs := range match.Parts {
		parts, values := m.core(bs)
		r := match.Ranges[i]
		c := Command{ID: match.IDs[i], Grammar: match.Grammars[i], Parts: parts, Values: values}
		if c.Grammar == baseScope {
			c.Grammar, c.Base = "", true
		}
		out[i] = Spoken{Words: strings.Join(words[r[0]:r[1]], " "), Command: c}
	}
	return out, true
}

// Sleeps is said without the base's sleep words, which end it when
// sleep is true.
func Sleeps(said []Spoken) (rest []Spoken, sleep bool) {
	if n := len(said); n > 0 && said[n-1].Command.Base && said[n-1].Command.ID == SleepID {
		return said[:n-1], true
	}
	return said, false
}

func wordParts(words []string) []Part {
	out := make([]Part, len(words))
	for i, w := range words {
		out[i] = Part{Word: w}
	}
	return out
}

// core is the parts and values of bs, one level of a parse. A name
// captured more than once at a level is numbered from 1, as name_1.
func (m *Matcher) core(bs []Binding) ([]Part, map[string]any) {
	count := map[string]int{}
	var tally func([]Binding)
	tally = func(bs []Binding) {
		for _, b := range bs {
			switch {
			case b.Opt:
				tally(b.Sub)
			case b.Name != "" && b.Ref != "":
				count[b.Name]++
			}
		}
	}
	tally(bs)
	seen := map[string]int{}
	values := map[string]any{}
	var parts func([]Binding) []Part
	parts = func(bs []Binding) []Part {
		out := []Part{}
		for _, b := range bs {
			switch {
			case b.Opt:
				said := b.Said
				p := Part{Optional: &said}
				if said {
					p.Parts = parts(b.Sub)
				}
				out = append(out, p)
			case b.Name == "":
				out = append(out, Part{Word: b.Value})
			case b.Ref == "":
				out = append(out, Part{Literal: b.Value})
			default:
				name := b.Name
				if count[name] > 1 {
					seen[name]++
					name += "_" + strconv.Itoa(seen[name])
				}
				values[name] = m.value(b)
				out = append(out, Part{Capture: name, Ref: b.Ref, Words: said(b)})
			}
		}
		return out
	}
	return parts(bs), values
}

// level is the captures of bs at its own level, a said optional's in
// its place.
func level(bs []Binding) []Binding {
	var out []Binding
	for _, b := range bs {
		switch {
		case b.Opt:
			out = append(out, level(b.Sub)...)
		case b.Name != "":
			out = append(out, b)
		}
	}
	return out
}

// said is the words a binding took.
func said(b Binding) string {
	if b.Sub == nil {
		return b.Value
	}
	var out []string
	for _, s := range b.Sub {
		if w := said(s); w != "" {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

// value is a capture's value: a list entry's, or its words when it has
// none; a base rule's (baseValue); or a rule's Rule.
func (m *Matcher) value(b Binding) any {
	key := b.Ref
	if b.Sub == nil {
		if vs := m.values[m.keyOf(b)]; b.Alt < len(vs) && vs[b.Alt] != nil {
			return vs[b.Alt]
		}
		return b.Value
	}
	if m.isBase(key) {
		if v, ok := m.baseValue(b); ok {
			return v
		}
		return said(b)
	}
	r := Rule{Alt: b.Alt}
	if ids := m.alts[m.keyOf(b)]; b.Alt < len(ids) {
		r.ID = ids[b.Alt]
	}
	r.Parts, r.Values = m.core(b.Sub)
	return r
}

// keyOf is the key of the list or rule b refers to.
func (m *Matcher) keyOf(b Binding) string { return b.key }

func (m *Matcher) isBase(name string) bool {
	return name == WakeName || m.base.Lists[name] != nil || m.base.Rules[name] != nil
}

// baseValue is what a capture of the base's number rules stands for:
// <small> a whole number, <number> its digits as a string ("105" for
// "one hundred five", "01" for "zero one"), <digits> its digits, and
// <quantity> and its parts a number.
func (m *Matcher) baseValue(b Binding) (any, bool) {
	num := func(b Binding) (float64, bool) {
		vs := m.values[b.key]
		var n float64
		if b.Alt >= len(vs) || json.Unmarshal(vs[b.Alt], &n) != nil {
			return 0, false
		}
		return n, true
	}
	small := func(b Binding) (int, bool) {
		total := 0
		for _, c := range level(b.Sub) {
			n, ok := num(c)
			if !ok {
				return 0, false
			}
			total += int(n)
		}
		return total, true
	}
	switch b.Ref {
	case "small":
		return small(b)
	case "number":
		subs := level(b.Sub)
		if len(subs) > 0 && subs[0].Ref == "unit" {
			hundreds, ok := num(subs[0])
			rest := 0
			if len(subs) > 1 {
				rest, _ = small(subs[1])
			}
			return strconv.Itoa(int(hundreds)*100 + rest), ok
		}
		var out strings.Builder
		for _, s := range subs {
			n, ok := small(s)
			if !ok {
				return nil, false
			}
			out.WriteString(strconv.Itoa(n))
		}
		return out.String(), true
	case "digits":
		return Digits(m.base, said(b))
	case "quantity", "quantitythousands", "quantityhundreds":
		return Quantity(m.base, said(b))
	}
	return nil, false
}

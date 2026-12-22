package grammar

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// SchemaVersion is the grammar schema this package reads, versioned
// apart from the protocol.
const SchemaVersion = 2

// Grammar is one grammar a client sends: its templates, and the lists
// and rules they refer to as <name>. Its names are its own: another
// grammar's are reached only through Uses, which names grammars of the
// same client. <text>, <word> and the base's names are reserved.
type Grammar struct {
	Schema     int                      `json:"schema"`
	Extensions []string                 `json:"extensions,omitempty"`
	Uses       []string                 `json:"uses,omitempty"`
	Templates  []Template               `json:"templates"`
	Lists      map[string][]Entry       `json:"lists,omitempty"`
	Rules      map[string][]Alternative `json:"rules,omitempty"`
	// Data is each extension's data, by its key (DataKey).
	Data map[string]json.RawMessage `json:"-"`
}

// Template is a command's words, as the template language writes them,
// and the ID the client dispatches on. Chain is "" (it may be chained),
// ChainAlone (never in a chain), ChainStart (it starts one) or ChainEnd
// (it ends one). With When, tags of the client's choosing, no phrase
// parses as it while none of them is on (Switched).
type Template struct {
	ID    string   `json:"id"`
	Text  string   `json:"text"`
	Chain string   `json:"chain,omitempty"`
	When  []string `json:"when,omitempty"`
}

const (
	ChainAlone = "alone"
	ChainStart = "start"
	ChainEnd   = "end"
)

// Entry is a list's words and the value they stand for, any JSON value;
// without one, the words are the value. Written as a JSON string when
// it has no value.
type Entry struct {
	Words string
	Value json.RawMessage
}

func (e Entry) MarshalJSON() ([]byte, error) {
	if e.Value == nil {
		return json.Marshal(e.Words)
	}
	return json.Marshal(struct {
		Words string          `json:"words"`
		Value json.RawMessage `json:"value"`
	}{e.Words, e.Value})
}

func (e *Entry) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte(`"`)) {
		*e = Entry{}
		return json.Unmarshal(data, &e.Words)
	}
	var o struct {
		Words *string         `json:"words"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(data, &o); err != nil {
		return err
	}
	if o.Words == nil {
		return fmt.Errorf("list entry %s has no words", data)
	}
	*e = Entry{Words: *o.Words, Value: o.Value}
	return nil
}

// Alternative is one way to say a rule, and an ID naming it when the
// client gives one. When is as a Template's. Written as a JSON string
// when it has only its text.
type Alternative struct {
	Text string
	ID   string
	When []string
}

func (a Alternative) MarshalJSON() ([]byte, error) {
	if a.ID == "" && len(a.When) == 0 {
		return json.Marshal(a.Text)
	}
	return json.Marshal(struct {
		Text string   `json:"text"`
		ID   string   `json:"id,omitempty"`
		When []string `json:"when,omitempty"`
	}{a.Text, a.ID, a.When})
}

func (a *Alternative) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte(`"`)) {
		*a = Alternative{}
		return json.Unmarshal(data, &a.Text)
	}
	var o struct {
		Text *string  `json:"text"`
		ID   string   `json:"id"`
		When []string `json:"when"`
	}
	if err := json.Unmarshal(data, &o); err != nil {
		return err
	}
	if o.Text == nil {
		return fmt.Errorf("rule alternative %s has no text", data)
	}
	*a = Alternative{Text: *o.Text, ID: o.ID, When: o.When}
	return nil
}

// Words makes list entries of plain words.
func Words(words ...string) []Entry {
	out := make([]Entry, len(words))
	for i, w := range words {
		out[i] = Entry{Words: w}
	}
	return out
}

// Alternatives makes rule alternatives without IDs.
func Alternatives(texts ...string) []Alternative {
	out := make([]Alternative, len(texts))
	for i, t := range texts {
		out[i] = Alternative{Text: t}
	}
	return out
}

// Templates makes templates whose IDs are their text, chained alike.
func Templates(chain string, texts ...string) []Template {
	out := make([]Template, len(texts))
	for i, t := range texts {
		out[i] = Template{ID: t, Text: t, Chain: chain}
	}
	return out
}

// Base is the vocabulary every grammar shares: the wake phrase, the
// sleep words, the drop phrase, the chain's separator and ender, and
// lists and rules, such as <letter> and <number>, that any grammar may
// refer to and none may define. The words <wake> refers to are Wake.
// Every context hears Sleep after its own templates (NewContext), and
// asleep only Wake is heard (NewAsleep).
type Base struct {
	Version   int    `json:"version"`
	Wake      string `json:"wake"`
	Sleep     string `json:"sleep"`
	Drop      string `json:"drop"`
	Separator string `json:"separator"`
	Ender     string `json:"ender"`
	// OptionalSeparator lets a one-word command join a chain, and follow
	// the ender, without the separator.
	OptionalSeparator bool                     `json:"optionalSeparator,omitempty"`
	Lists             map[string][]Entry       `json:"lists"`
	Rules             map[string][]Alternative `json:"rules"`
}

// WakeName is the base's name for its wake phrase.
const WakeName = "wake"

// Names are the names the base defines, sorted.
func (b Base) Names() []string {
	names := append(slices.Collect(maps.Keys(b.Lists)), slices.Collect(maps.Keys(b.Rules))...)
	return slices.Sorted(slices.Values(append(names, WakeName)))
}

// BaseChange is the user's change to the base: another wake phrase, and
// words said in place of others (Rename), as in Emacs's
// incant-spoken-forms. A renamed entry keeps its value.
// OptionalSeparator, when set, replaces the base's.
type BaseChange struct {
	Wake              string            `json:"wake,omitempty"`
	Rename            map[string]string `json:"rename,omitempty"`
	OptionalSeparator *bool             `json:"optionalSeparator,omitempty"`
}

// Changed is b with c applied.
func (b Base) Changed(c BaseChange) Base {
	rename := func(w string) string {
		if to, ok := c.Rename[w]; ok {
			return Normalize(to)
		}
		return w
	}
	out := b
	if c.Wake != "" {
		out.Wake = Normalize(c.Wake)
	}
	if c.OptionalSeparator != nil {
		out.OptionalSeparator = *c.OptionalSeparator
	}
	out.Sleep, out.Drop, out.Separator, out.Ender = rename(b.Sleep), rename(b.Drop), rename(b.Separator), rename(b.Ender)
	out.Lists = map[string][]Entry{}
	for name, entries := range b.Lists {
		renamed := make([]Entry, len(entries))
		for i, e := range entries {
			renamed[i] = Entry{Words: rename(e.Words), Value: e.Value}
			if renamed[i].Words != e.Words && e.Value == nil {
				renamed[i].Value, _ = json.Marshal(e.Words)
			}
		}
		out.Lists[name] = renamed
	}
	return out
}

// NumberWords are the words of the base's number lists, which a
// transcript may write as digits.
func (b Base) NumberWords() []string {
	var out []string
	for _, name := range []string{"zero", "unit", "teen", "tens"} {
		for _, e := range b.Lists[name] {
			out = append(out, e.Words)
		}
	}
	slices.Sort(out)
	return out
}

// Tags are the tags of g's templates and rules, sorted.
func (g Grammar) Tags() []string {
	tags := map[string]bool{}
	add := func(when []string) {
		for _, tag := range when {
			tags[tag] = true
		}
	}
	for _, t := range g.Templates {
		add(t.When)
	}
	for _, alts := range g.Rules {
		for _, a := range alts {
			add(a.When)
		}
	}
	return slices.Sorted(maps.Keys(tags))
}

// Check refuses a grammar this package cannot read: another schema
// version, a template without an ID or with an ID used twice, an
// unknown chain mark, a name the base or the template language
// reserves, or what Readers refuses.
func (g Grammar) Check(b Base) error {
	if g.Schema != SchemaVersion {
		return fmt.Errorf("grammar schema %d: this engine reads schema %d", g.Schema, SchemaVersion)
	}
	ids := map[string]bool{}
	for _, t := range g.Templates {
		switch {
		case t.ID == "":
			return fmt.Errorf("template %q has no id", t.Text)
		case ids[t.ID]:
			return fmt.Errorf("template id %q is used twice", t.ID)
		case t.Chain != "" && t.Chain != ChainAlone && t.Chain != ChainStart && t.Chain != ChainEnd:
			return fmt.Errorf("template %q: unknown chain mark %q", t.ID, t.Chain)
		}
		ids[t.ID] = true
	}
	reserved := append(b.Names(), FreeSlot, WordSlot)
	for _, names := range [][]string{slices.Collect(maps.Keys(g.Lists)), slices.Collect(maps.Keys(g.Rules))} {
		for _, n := range names {
			if slices.Contains(reserved, n) {
				return fmt.Errorf("<%s> is the base's or reserved: a grammar may refer to it, not define it", n)
			}
			if _, both := g.Lists[n]; both && g.Rules[n] != nil {
				return fmt.Errorf("<%s> is both a list and a rule", n)
			}
		}
	}
	_, err := g.Readers(b)
	return err
}

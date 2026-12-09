// Package meanings is the meanings/1 extension: a grammar's meanings
// say which captures name a command's action or command and which fill
// its fields or are its targets, and this package reads them from the
// core's parts and values alone.
package meanings

import (
	"encoding/json"
	"fmt"

	"voxmacs/helper/internal/grammar"
)

// Name is the extension's name and version, as a grammar declares it.
const Name = "meanings/1"

// Meanings is what a grammar's meanings key declares, by the name of a
// list or rule: Actions name the action with their value; Commands name
// the command, with their value when empty; Fields fill a field;
// Targets are targets, or with a name, targets searching for the words
// of that capture, which then fills no field. Literals give the name a
// {literal} said otherwise stands for, as a renamed one.
type Meanings struct {
	Actions  []string          `json:"actions"`
	Commands map[string]string `json:"commands"`
	Fields   map[string]string `json:"fields"`
	Targets  map[string]string `json:"targets"`
	Literals map[string]string `json:"literals"`
}

// Meaning is a command's reading: its Action, or else its Command, the
// capture in the command's values that fills each field, and the
// captures that are its targets, in order.
type Meaning struct {
	Action  string            `json:"action,omitempty"`
	Command string            `json:"command,omitempty"`
	Fields  map[string]string `json:"fields,omitempty"`
	Targets []string          `json:"targets,omitempty"`
}

// Read reads a grammar's meanings key, or none when raw is empty.
func Read(raw json.RawMessage) (*Meanings, error) {
	var ms Meanings
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &ms); err != nil {
			return nil, fmt.Errorf("meanings: %w", err)
		}
	}
	return &ms, nil
}

// Prose is the command of a command that is only free words.
const Prose = "prose"

// Of is what the command s means, or false when it names no action or
// command: the drop phrase drop, only free words prose, and the wake
// phrase, said alone and naming nothing else, wake. The first action
// and the first command named win; a field filled twice takes the last.
func (ms *Meanings) Of(s grammar.Spoken, wake, drop string) (Meaning, bool) {
	c := s.Command
	if c.ID == grammar.DropID {
		return Meaning{Command: drop}, true
	}
	if text, ok := c.Values[grammar.FreeSlot].(string); ok && text == s.Words {
		return Meaning{Command: Prose, Fields: map[string]string{"text": grammar.FreeSlot}}, true
	}
	var m Meaning
	named := false
	taken := map[string]bool{}
	for _, p := range flat(c.Parts) {
		if p.Literal != "" {
			if !named {
				m.Command, named = p.Literal, true
				if name, ok := ms.Literals[p.Literal]; ok {
					m.Command = name
				}
			}
			continue
		}
		if take, ok := ms.Targets[p.Ref]; ok {
			m.Targets = append(m.Targets, p.Capture)
			if take != "" {
				taken[take] = true
			}
		}
		if m.Action == "" && contains(ms.Actions, p.Ref) {
			m.Action = text(c.Values[p.Capture], p.Words)
		}
		if head, ok := ms.Commands[p.Ref]; ok && !named {
			m.Command, named = head, true
			if head == "" {
				m.Command = text(c.Values[p.Capture], p.Words)
			}
		}
		if field, ok := ms.Fields[p.Ref]; ok && !taken[p.Ref] {
			if m.Fields == nil {
				m.Fields = map[string]string{}
			}
			m.Fields[field] = p.Capture
		}
	}
	switch {
	case m.Action != "":
		m.Command = ""
	case m.Command != "":
		m.Targets = nil
	case s.Words == wake:
		return Meaning{Command: "wake"}, true
	default:
		return Meaning{}, false
	}
	return m, true
}

// flat is the captures and literals of parts, a said optional's in its
// place.
func flat(parts []grammar.Part) []grammar.Part {
	var out []grammar.Part
	for _, p := range parts {
		switch {
		case p.Optional != nil:
			out = append(out, flat(p.Parts)...)
		case p.Capture != "", p.Literal != "":
			out = append(out, p)
		}
	}
	return out
}

// text is a list capture's value as text, or its words.
func text(v any, words string) string {
	switch v := v.(type) {
	case string:
		return v
	case json.RawMessage:
		var s string
		if json.Unmarshal(v, &s) == nil {
			return s
		}
	}
	return words
}

func contains(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// Apply adds each command's meaning under the extension's name, for a
// grammar that declares it; a command it reads no meaning from gets
// none.
func (ms *Meanings) Apply(said []grammar.Spoken, wake, drop string) {
	for i := range said {
		m, ok := ms.Of(said[i], wake, drop)
		if !ok {
			continue
		}
		data, _ := json.Marshal(m)
		if said[i].Command.Extensions == nil {
			said[i].Command.Extensions = map[string]json.RawMessage{}
		}
		said[i].Command.Extensions["meanings"] = data
	}
}

// For is the meanings of a grammar that declares the extension, or nil.
func For(g grammar.Grammar) (*Meanings, error) {
	if !contains(g.Extensions, Name) {
		return nil, nil
	}
	return Read(g.Meanings)
}

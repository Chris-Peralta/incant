package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/meanings"
	"github.com/Chris-Peralta/incant/vocabulary"
)

const conformanceUsage = `usage: incant conformance [-sent FILE] [VOCABULARY] CASES

With a vocabulary file, parses each of its CASES with the vocabulary the
case names and checks the meanings/1 reading: the action or command, the
fields filled and how many targets. Without one, CASES are the template
language's: each a template, with the lists and rules it refers to, and
the phrases it accepts and rejects. Prints each mismatch and fails on any.
`

func runConformance(args []string) int {
	return conformance(args, os.Stdout, os.Stderr)
}

func conformance(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("conformance", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, conformanceUsage); fs.PrintDefaults() }
	sent := fs.String("sent", "", "a JSON object of grammars by vocabulary name, as a client sends them, each to be the one VOCABULARY gives")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var failures []string
	var err error
	switch {
	case fs.NArg() == 1 && *sent == "":
		failures, err = templateCases(fs.Arg(0))
	case fs.NArg() == 2:
		var f *vocabulary.File
		if f, err = vocabulary.Load(fs.Arg(0)); err != nil {
			break
		}
		if *sent != "" {
			if failures, err = sentGrammars(f, *sent); err != nil {
				break
			}
		}
		var more []string
		more, err = vocabularyCases(f, fs.Arg(1))
		failures = append(failures, more...)
	default:
		fs.Usage()
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "incant conformance: %v\n", err)
		return 1
	}
	for _, f := range failures {
		fmt.Fprintln(stdout, f)
	}
	if len(failures) > 0 {
		fmt.Fprintf(stdout, "%d mismatches\n", len(failures))
		return 1
	}
	return 0
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func templateCases(path string) ([]string, error) {
	var conf struct {
		Cases []struct {
			Template string
			Lists    map[string][]string
			Rules    map[string][]string
			Accepts  []string
			Rejects  []string
			Error    string
		}
	}
	if err := readJSON(path, &conf); err != nil {
		return nil, err
	}
	b := base.Default()
	b.Drop, b.Separator, b.Ender = "", "", ""
	var out []string
	for _, c := range conf.Cases {
		g := grammar.Grammar{Schema: grammar.SchemaVersion, Templates: grammar.Templates(grammar.ChainAlone, c.Template),
			Lists: map[string][]grammar.Entry{}, Rules: map[string][]grammar.Alternative{}}
		for n, ws := range c.Lists {
			g.Lists[n] = grammar.Words(ws...)
		}
		for n, alts := range c.Rules {
			g.Rules[n] = grammar.Alternatives(alts...)
		}
		m, err := grammar.NewMatcher(b, g)
		switch {
		case c.Error != "" && (err == nil || !strings.Contains(err.Error(), c.Error)):
			out = append(out, fmt.Sprintf("%q: want an error saying %q, got %v", c.Template, c.Error, err))
			continue
		case c.Error != "":
			continue
		case err != nil:
			out = append(out, fmt.Sprintf("%q: %v", c.Template, err))
			continue
		}
		for _, p := range c.Accepts {
			if _, ok := m.Match(p); !ok {
				out = append(out, fmt.Sprintf("%q rejects %q", c.Template, p))
			}
		}
		for _, p := range c.Rejects {
			if _, ok := m.Match(p); ok {
				out = append(out, fmt.Sprintf("%q accepts %q", c.Template, p))
			}
		}
	}
	return out, nil
}

// expected is a case's expectation of one command: its action or
// command, its fields, and keys a client reads its targets from.
type expected map[string]any

// reading is the part of e meanings/1 gives: the action or command, the
// fields filled, and how many targets.
func (e expected) reading(fields map[string]bool) (action, command string, filled []string, targets int) {
	action, _ = e["action"].(string)
	command, _ = e["command"].(string)
	for k := range e {
		if fields[k] {
			filled = append(filled, k)
		}
	}
	if action != "" {
		targets = 1
		if _, ok := e["destination"]; ok {
			targets = 2
		}
	}
	slices.Sort(filled)
	return action, command, filled, targets
}

func vocabularyCases(f *vocabulary.File, path string) ([]string, error) {
	var conf struct {
		RuntimeSlots map[string][]string `json:"runtime_slots"`
		Cases        []struct {
			Vocabulary string              `json:"vocabulary"`
			Slots      map[string][]string `json:"slots"` // runtime slots of this case alone
			Input      string              `json:"input"`
			Expect     expected            `json:"expect"`
			Then       []expected          `json:"then"`
			State      string              `json:"state"`   // the state the words change the engine to
			Dropped    bool                `json:"dropped"` // the drop phrase threw the utterance away
		} `json:"cases"`
	}
	if err := readJSON(path, &conf); err != nil {
		return nil, err
	}
	if f.Slots == nil {
		f.Slots = map[string][]string{}
	}
	maps.Copy(f.Slots, conf.RuntimeSlots)
	b := base.Default()
	var out []string
	fail := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	for _, c := range conf.Cases {
		if c.Vocabulary == "asleep" {
			m, err := grammar.NewAsleep(b)
			if err != nil {
				return nil, err
			}
			if _, ok := m.Parse(c.Input); ok != (c.State == "awake") || c.Expect != nil {
				fail("asleep %q: woke %v, want state %q", c.Input, ok, c.State)
			}
			continue
		}
		g := *f
		g.Slots = maps.Clone(f.Slots)
		maps.Copy(g.Slots, c.Slots)
		vocab := g.Vocabulary(c.Vocabulary, b)
		m, err := grammar.NewMatcher(b, vocab)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.Vocabulary, err)
		}
		ms, err := meanings.Read(vocab.Data[grammar.DataKey(meanings.Name)])
		if err != nil {
			return nil, err
		}
		fields := map[string]bool{"text": true}
		for _, field := range ms.Fields {
			fields[field] = true
		}
		said, ok := m.Parse(c.Input)
		dropped := ok && len(said) == 1 && said[0].Command.ID == grammar.DropID && said[0].Command.Grammar == ""
		if dropped != c.Dropped {
			fail("%s %q: dropped %v, want %v", c.Vocabulary, c.Input, dropped, c.Dropped)
		}
		if dropped {
			continue
		}
		said, sleep := grammar.Sleeps(said)
		if ok && sleep != (c.State == "asleep") {
			fail("%s %q: sleeps %v, want state %q", c.Vocabulary, c.Input, sleep, c.State)
		}
		if len(said) == 0 && c.Expect == nil {
			ok = false
		}
		var got []meanings.Meaning
		for _, s := range said {
			r, named := ms.Of(s)
			if !named {
				ok = false
			}
			got = append(got, r)
		}
		want := append([]expected{c.Expect}, c.Then...)
		switch {
		case c.Expect == nil && ok:
			fail("%s %q: want rejection, got %+v", c.Vocabulary, c.Input, got)
		case c.Expect != nil && !ok:
			fail("%s %q: want %v, got rejection", c.Vocabulary, c.Input, c.Expect)
		case c.Expect != nil && len(got) != len(want):
			fail("%s %q: want %d commands, got %+v", c.Vocabulary, c.Input, len(want), got)
		case c.Expect != nil:
			for i, w := range want {
				action, command, filled, targets := w.reading(fields)
				g := got[i]
				gotFields := slices.Sorted(maps.Keys(g.Fields))
				// An action without a target is at the cursor, as one with "this".
				if g.Action != action || action == "" && g.Command != command ||
					len(gotFields)+len(filled) > 0 && !reflect.DeepEqual(gotFields, filled) ||
					len(g.Targets) != targets && !(targets == 1 && len(g.Targets) == 0) {
					fail("%s %q, command %d: want %v, got %+v", c.Vocabulary, c.Input, i+1, w, g)
				}
			}
		}
	}
	return out, nil
}

// sentGrammars compares each grammar in the file at path, by vocabulary
// name, with the one f gives for that name, key for key.
func sentGrammars(f *vocabulary.File, path string) ([]string, error) {
	var sent map[string]json.RawMessage
	if err := readJSON(path, &sent); err != nil {
		return nil, err
	}
	generic := func(v any) map[string]any {
		data, _ := json.Marshal(v)
		var out map[string]any
		json.Unmarshal(data, &out)
		return out
	}
	b := base.Default()
	var out []string
	for _, name := range slices.Sorted(maps.Keys(sent)) {
		var got grammar.Grammar
		if err := json.Unmarshal(sent[name], &got); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := got.Check(b); err != nil {
			out = append(out, fmt.Sprintf("%s: %v", name, err))
		}
		gotJSON, wantJSON := generic(got), generic(f.Vocabulary(name, b))
		for _, k := range slices.Sorted(maps.Keys(union(gotJSON, wantJSON))) {
			if !reflect.DeepEqual(gotJSON[k], wantJSON[k]) {
				out = append(out, fmt.Sprintf("%s: %s differs:\nsent %v\nfile %v", name, k, gotJSON[k], wantJSON[k]))
			}
		}
	}
	return out, nil
}

func union(a, b map[string]any) map[string]any {
	out := maps.Clone(a)
	maps.Copy(out, b)
	return out
}

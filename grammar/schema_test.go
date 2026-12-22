package grammar_test

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/fixture"
	_ "github.com/Chris-Peralta/incant/meanings" // registers meanings/1
	"github.com/Chris-Peralta/incant/vocabulary"
)

// core is a grammar of the core schema alone, from JSON as a client in
// another language would send it.
func core(t *testing.T, text string) grammar.Grammar {
	t.Helper()
	var g grammar.Grammar
	if err := json.Unmarshal([]byte(text), &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func accepts(t *testing.T, m *grammar.Matcher, phrases ...string) {
	t.Helper()
	for _, p := range phrases {
		if _, ok := m.Match(p); !ok {
			t.Errorf("%q not heard", p)
		}
	}
}

func rejects(t *testing.T, m *grammar.Matcher, phrases ...string) {
	t.Helper()
	for _, p := range phrases {
		if got, ok := m.Match(p); ok {
			t.Errorf("%q heard: %+v", p, got)
		}
	}
}

func TestCoreGrammarIsHeardWithTheBase(t *testing.T) {
	m, err := grammar.NewMatcher(base.Default(), core(t, `{"schema": 2, "templates": [
		{"id": "press", "text": "press <letter>"},
		{"id": "go", "text": "go <number> <measure>"},
		{"id": "scroll", "text": "scroll <way>"}],
		"lists": {"measure": ["lines", {"words": "pages", "value": {"page": true}}]},
		"rules": {"way": ["up", {"text": "down", "id": "down"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "press air", "go one hundred five pages", "scroll down", "press air then scroll up", "scroll up cancel cancel")
	rejects(t, m, "press a", "go pages")
	got, _ := m.Match("press air then scroll up")
	if !reflect.DeepEqual(got.IDs, []string{"press", "scroll"}) {
		t.Errorf("a chain of two commands: ids %v", got.IDs)
	}
}

func TestAloneTemplatesAreNotChained(t *testing.T) {
	m, err := grammar.NewMatcher(base.Default(), core(t, `{"schema": 2, "templates": [
		{"id": "a", "text": "go home"},
		{"id": "b", "text": "stop now", "chain": "alone"},
		{"id": "c", "text": "sleep", "chain": "end"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "go home then go home", "stop now", "go home then sleep", "stop now cancel cancel")
	rejects(t, m, "go home then stop now", "stop now then go home", "sleep then go home")
}

func TestStartTemplatesOnlyStartAChain(t *testing.T) {
	m, err := grammar.NewMatcher(base.Default(), core(t, `{"schema": 2, "templates": [
		{"id": "a", "text": "go home"}, {"id": "b", "text": "begin", "chain": "start"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "begin", "begin then go home")
	rejects(t, m, "go home then begin", "begin then begin")
}

func TestRefusedGrammars(t *testing.T) {
	for _, c := range []struct{ grammar, error string }{
		{`{"schema": 1, "templates": []}`, "grammar schema 1: this engine reads schema 2"},
		{`{"schema": 2, "extensions": ["targets/1"], "templates": []}`, `unknown extension "targets/1"`},
		{`{"schema": 2, "meanings": {}, "templates": []}`, `undeclared extension: "meanings" is read under meanings/1`},
		{`{"schema": 2, "templates": [], "list": {"place": ["home"]}}`, `unknown key "list"`},
		{`{"schema": 2, "templates": [{"id": "", "text": "go"}]}`, "has no id"},
		{`{"schema": 2, "templates": [{"id": "x", "text": "go"}, {"id": "x", "text": "come"}]}`, "used twice"},
		{`{"schema": 2, "templates": [{"id": "x", "text": "go", "chain": "last"}]}`, "unknown chain mark"},
		{`{"schema": 2, "templates": [], "lists": {"letter": ["a"]}}`, "<letter> is the base's"},
		{`{"schema": 2, "templates": [], "rules": {"number": ["one"]}}`, "<number> is the base's"},
		{`{"schema": 2, "templates": [], "lists": {"text": ["a"]}}`, "<text> is the base's or reserved"},
	} {
		_, err := grammar.NewMatcher(base.Default(), core(t, c.grammar))
		if err == nil || !strings.Contains(err.Error(), c.error) {
			t.Errorf("%s: got %v, want an error saying %q", c.grammar, err, c.error)
		}
	}
}

func TestContextHearsEachGrammarWithItsOwnNames(t *testing.T) {
	client := map[string]grammar.Grammar{
		"editor": core(t, `{"schema": 2, "templates": [{"id": "take", "text": "take <target>"}, {"id": "go", "text": "go home"}],
			"rules": {"target": ["<color>"]}, "lists": {"color": ["red"]}}`),
		"browser": core(t, `{"schema": 2, "templates": [{"id": "open", "text": "open <target>"}, {"id": "home", "text": "go home"}],
			"rules": {"target": ["tab <number>"]}}`),
	}
	m, err := grammar.NewContext(base.Default(), client, "editor", "browser")
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "take red", "open tab five", "take red then open tab two")
	rejects(t, m, "take tab five", "open red")
	got, _ := m.Match("take red then open tab two")
	if !reflect.DeepEqual(got.Grammars, []string{"editor", "browser"}) {
		t.Errorf("each command's grammar: %v", got.Grammars)
	}
	for listen, want := range map[string][]string{"editor": {"go"}, "browser": {"home"}} {
		m, err := grammar.NewContext(base.Default(), client, listen, map[string]string{"editor": "browser", "browser": "editor"}[listen])
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := m.Match("go home"); !reflect.DeepEqual(got.IDs, want) {
			t.Errorf("listening with %s first: the tie went to %v, want %v", listen, got.IDs, want)
		}
	}
}

func TestGrammarUsesAnotherOfItsClient(t *testing.T) {
	client := map[string]grammar.Grammar{
		"global":  core(t, `{"schema": 2, "templates": [{"id": "focus", "text": "focus <app>"}], "lists": {"app": ["chrome", "terminal"]}}`),
		"browser": core(t, `{"schema": 2, "uses": ["global"], "templates": [{"id": "send", "text": "send to <app>"}]}`),
	}
	m, err := grammar.NewContext(base.Default(), client, "browser")
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "send to chrome")
	rejects(t, m, "focus chrome")

	client["browser"] = core(t, `{"schema": 2, "uses": ["global"], "templates": [], "lists": {"app": ["firefox"]}}`)
	if _, err := grammar.NewContext(base.Default(), client, "browser"); err == nil || !strings.Contains(err.Error(), "<app> is defined in both") {
		t.Errorf("a name defined in both: got %v", err)
	}
	client["browser"] = core(t, `{"schema": 2, "uses": ["other"], "templates": []}`)
	if _, err := grammar.NewContext(base.Default(), client, "browser"); err == nil || !strings.Contains(err.Error(), "has not sent") {
		t.Errorf("using a grammar the client has not sent: got %v", err)
	}
}

func TestCapturesAreNamed(t *testing.T) {
	m, err := grammar.NewMatcher(base.Default(), core(t, `{"schema": 2,
		"templates": [{"id": "bring", "text": "bring <target> to <target:destination>"}],
		"rules": {"target": ["<letter>"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	said, _ := m.Parse("bring air to bomb")
	var names []string
	for _, p := range said[0].Command.Parts {
		if p.Capture != "" {
			names = append(names, p.Capture)
		}
	}
	if !reflect.DeepEqual(names, []string{"target", "destination"}) {
		t.Errorf("bindings %v", names)
	}
}

func TestDigitsAndQuantity(t *testing.T) {
	m, err := grammar.NewMatcher(base.Default(), core(t, `{"schema": 2, "templates": [
		{"id": "pin", "text": "pin <digits>"}, {"id": "volume", "text": "volume <quantity>"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for words, want := range map[string]float64{
		"fifteen hundred": 1500, "one thousand five hundred": 1500, "one point five": 1.5,
		"two million three hundred thousand": 2300000, "twelve": 12,
	} {
		if got := value(t, m, "volume "+words, "quantity"); got != want {
			t.Errorf("volume %s: %v, want %v", words, got, want)
		}
	}
	if got := value(t, m, "pin zero four five one", "digits"); got != "0451" {
		t.Errorf("pin zero four five one: %v", got)
	}
}

// value is the value of the capture name in the one command text says,
// as a client reads it.
func value(t *testing.T, m *grammar.Matcher, text, name string) any {
	t.Helper()
	got, ok := m.Parse(text)
	if !ok || len(got) != 1 {
		t.Fatalf("%q: %v, %v", text, got, ok)
	}
	return decoded(t, got[0].Command)["values"].(map[string]any)[name]
}

// decoded is c as a client decodes its JSON.
func decoded(t *testing.T, c grammar.Command) map[string]any {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestQuantityAndDigitsEnterOnlyTheGraphsThatUseThem(t *testing.T) {
	t.Parallel()
	f, err := vocabulary.Load(fixture.Path("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	with := base.Default()
	without := with
	without.Rules = maps.Clone(with.Rules)
	for _, n := range []string{"digits", "quantity", "quantitythousands", "quantityhundreds"} {
		delete(without.Rules, n)
	}
	for _, vocab := range []string{"awake", "dictation"} {
		a, err := grammar.NewMatcher(with, f.Vocabulary(vocab, with))
		if err != nil {
			t.Fatal(err)
		}
		b, err := grammar.NewMatcher(without, f.Vocabulary(vocab, without))
		if err != nil {
			t.Fatal(err)
		}
		if err := grammar.SameGraph(a.Graph(), b.Graph()); err != nil {
			t.Errorf("%s: %v", vocab, err)
		}
	}
}

func TestChangedBaseIsHeard(t *testing.T) {
	b := base.Default().Changed(grammar.BaseChange{Wake: "Hey Computer", Rename: map[string]string{"air": "alpha", "cancel cancel": "never mind"}})
	m, err := grammar.NewMatcher(b, core(t, `{"schema": 2, "templates": [{"id": "press", "text": "press <letter>"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "press alpha", "press alpha never mind")
	rejects(t, m, "press air", "press alpha cancel cancel")
	asleep, err := grammar.NewMatcher(b, core(t, `{"schema": 2, "templates": [{"id": "wake", "text": "<wake>", "chain": "alone"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, asleep, "hey computer")
	rejects(t, asleep, "wake up", "hey computer never mind")
}

func TestAnOptionalSeparatorChainsOneWordCommandsWithoutIt(t *testing.T) {
	g := core(t, `{"schema": 2, "templates": [{"id": "undo", "text": "undo"}, {"id": "press", "text": "press <letter>"}]}`)
	m, err := grammar.NewMatcher(base.Default(), g)
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "press air then undo", "undo then press air")
	rejects(t, m, "press air undo", "undo press air")
	on := true
	m, err = grammar.NewMatcher(base.Default().Changed(grammar.BaseChange{OptionalSeparator: &on}), g)
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "press air then undo", "press air undo", "undo press air", "undo undo")
}

// TestSchemaFileDescribesTheGrammar checks schema/grammar.schema.json
// names the keys and values the Go types read.
func TestSchemaFileDescribesTheGrammar(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "schema", "grammar.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	type object struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	var schema struct {
		object
		Defs map[string]struct {
			object
			OneOf []object `json:"oneOf"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	keys := func(v any) []string {
		data, _ := json.Marshal(v)
		var m map[string]any
		json.Unmarshal(data, &m)
		return slices.Sorted(maps.Keys(m))
	}
	full := grammar.Grammar{Extensions: []string{"x"}, Uses: []string{"x"}, Templates: []grammar.Template{{}},
		Lists: map[string][]grammar.Entry{"x": nil}, Rules: map[string][]grammar.Alternative{"x": nil},
		Data: map[string]json.RawMessage{}}
	for _, name := range grammar.Registered() {
		full.Data[grammar.DataKey(name)] = json.RawMessage(`{}`)
	}
	for _, c := range []struct {
		name   string
		schema []string
		goKeys []string
	}{
		{"grammar", slices.Sorted(maps.Keys(schema.Properties)), keys(full)},
		{"template", slices.Sorted(maps.Keys(schema.Defs["template"].Properties)), keys(grammar.Template{Chain: "x", When: []string{"x"}})},
		{"entry", slices.Sorted(maps.Keys(schema.Defs["entry"].OneOf[1].Properties)), keys(grammar.Entry{Value: json.RawMessage("1")})},
		{"alternative", slices.Sorted(maps.Keys(schema.Defs["alternative"].OneOf[1].Properties)), keys(grammar.Alternative{ID: "x", When: []string{"x"}})},
	} {
		if !slices.Equal(c.schema, c.goKeys) {
			t.Errorf("%s: schema has %v, Go writes %v", c.name, c.schema, c.goKeys)
		}
	}
	var props struct {
		Schema     struct{ Const int } `json:"schema"`
		Extensions struct {
			Items struct{ Enum []string }
		} `json:"extensions"`
	}
	raw, _ := json.Marshal(schema.Properties)
	json.Unmarshal(raw, &props)
	if props.Schema.Const != grammar.SchemaVersion || !slices.Equal(props.Extensions.Items.Enum, grammar.Registered()) {
		t.Errorf("schema version %d and extensions %v, Go has %d and %v",
			props.Schema.Const, props.Extensions.Items.Enum, grammar.SchemaVersion, grammar.Registered())
	}
	var chain struct{ Enum []string }
	json.Unmarshal(schema.Defs["template"].Properties["chain"], &chain)
	if !slices.Equal(chain.Enum, []string{grammar.ChainAlone, grammar.ChainStart, grammar.ChainEnd}) {
		t.Errorf("chain marks %v", chain.Enum)
	}
}

func TestNamesKeepTheirCase(t *testing.T) {
	m, err := grammar.NewMatcher(base.Default(), core(t, `{"schema": 2,
		"templates": [{"id": "greet", "text": "Greet <user-My-Friends>"}],
		"lists": {"user-My-Friends": ["Sue Ellen"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "greet sue ellen")
}

func TestUsedGrammarsAreChecked(t *testing.T) {
	client := map[string]grammar.Grammar{
		"main": core(t, `{"schema": 2, "uses": ["lib"], "templates": [{"id": "go", "text": "go <place>"}]}`),
		"lib":  core(t, `{"schema": 2, "templates": [], "lists": {"place": ["home"], "letter": ["a"]}}`),
	}
	if _, err := grammar.NewContext(base.Default(), client, "main"); err == nil || !strings.Contains(err.Error(), "<letter> is the base's") {
		t.Errorf("a used grammar defining a base name: got %v", err)
	}
}

func TestVocabularySendsWhatACaptureRefersTo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vocabulary.json")
	if err := os.WriteFile(path, []byte(`{"slots": {"color": ["red"]}, "rules": {"awake": {"spot": ["<color>"]}},
		"templates": {"awake": ["bring <spot:from> to <spot:to>"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := vocabulary.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	g := f.Vocabulary("awake", base.Default())
	if g.Data != nil {
		t.Errorf("a file without meanings gave extension data %s", g.Data)
	}
	m, err := grammar.NewMatcher(base.Default(), g)
	if err != nil {
		t.Fatal(err)
	}
	accepts(t, m, "bring red to red")
}

// TestCoreConformance reads the core's conformance file: a grammar of
// the core alone, and each input's commands as a client decodes them.
func TestCoreConformance(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "schema", "core-conformance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var conf struct {
		Grammar grammar.Grammar `json:"grammar"`
		Cases   []struct {
			Input    string `json:"input"`
			Commands any    `json:"commands"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &conf); err != nil {
		t.Fatal(err)
	}
	m, err := grammar.NewMatcher(base.Default(), conf.Grammar)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range conf.Cases {
		said, ok := m.Parse(c.Input)
		if !ok {
			said = nil
		}
		data, err := json.Marshal(said)
		if err != nil {
			t.Fatal(err)
		}
		var got any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, c.Commands) {
			t.Errorf("%q: got %s", c.Input, data)
		}
	}
}

func TestAListEntryIsHeardAsItsWordsAndValuedAsWritten(t *testing.T) {
	m, err := grammar.NewMatcher(base.Default(), core(t, `{"schema": 2,
		"templates": [{"id": "say", "text": "say <term>"}],
		"lists": {"term": ["Pseudo-Device", "Kripke frame", {"words": "big-endian", "value": "BE"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		"say pseudo device": "pseudo-device",
		"say kripke frame":  "kripke frame", "say big endian": "BE",
	} {
		if got := value(t, m, text, "term"); got != want {
			t.Errorf("%q: %v, want %q", text, got, want)
		}
	}
}

func TestAListEntryWithNoWordsIsNeverHeard(t *testing.T) {
	m, err := grammar.NewMatcher(base.Default(), core(t, `{"schema": 2,
		"templates": [{"id": "say", "text": "say <term>"}],
		"lists": {"term": ["++", "mail"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m.Parse("say"); ok {
		t.Errorf("heard %v with nothing said for the entry", got)
	}
	if got := value(t, m, "say mail", "term"); got != "mail" {
		t.Errorf("say mail: %v", got)
	}
}

func TestATemplateWordTheRecognizerNeverWritesIsRefusedSayingHowToWriteIt(t *testing.T) {
	for g, want := range map[string]string{
		`"templates": [{"id": "t", "text": "open pseudo-device"}]`:                         `template "open pseudo-device": "pseudo-device" is invalid write it as: "pseudo device"`,
		`"templates": [{"id": "t", "text": "run {c-compiler}"}]`:                           `write it as: "c compiler"`,
		`"templates": [{"id": "t", "text": "send <kind>"}], "rules": {"kind": ["e-mail"]}`: `rule kind "e-mail": "e-mail" is invalid`,
	} {
		_, err := grammar.NewMatcher(base.Default(), core(t, `{"schema": 2, `+g+`}`))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want it to say %s", g, err, want)
		}
	}
}

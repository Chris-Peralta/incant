package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/internal/fixture"
)

func runConformanceArgs(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errs bytes.Buffer
	code := conformance(args, &out, &errs)
	return code, out.String() + errs.String()
}

func TestConformanceOfTheFixture(t *testing.T) {
	if code, out := runConformanceArgs(t, fixture.Path("vocabulary.json"), fixture.Path("conformance.json")); code != 0 {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestConformanceOfTheTemplateLanguage(t *testing.T) {
	if code, out := runConformanceArgs(t, filepath.Join("..", "..", "schema", "template-conformance.json")); code != 0 {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func writeTemp(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConformanceFailsOnAMismatch(t *testing.T) {
	cases := writeTemp(t, "cases.json", `{"cases": [
		{"vocabulary": "awake", "input": "chuck air", "expect": {"command": "no such command"}},
		{"vocabulary": "awake", "input": "chuck air bomb cap drum", "expect": {"action": "chuck"}}]}`)
	code, out := runConformanceArgs(t, fixture.Path("vocabulary.json"), cases)
	if code != 1 || !strings.Contains(out, `"chuck air"`) || !strings.Contains(out, `"chuck air bomb cap drum"`) {
		t.Errorf("exit %d:\n%s", code, out)
	}
	templates := writeTemp(t, "templates.json", `{"cases": [{"template": "go home", "accepts": ["go"]}]}`)
	if code, out := runConformanceArgs(t, templates); code != 1 || !strings.Contains(out, `"go home" rejects "go"`) {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestConformanceComparesSentGrammars(t *testing.T) {
	data, err := os.ReadFile(fixture.Path("awake.json"))
	if err != nil {
		t.Fatal(err)
	}
	var params struct {
		Name    string          `json:"name"`
		Grammar json.RawMessage `json:"grammar"`
	}
	if err := json.Unmarshal(data, &params); err != nil {
		t.Fatal(err)
	}
	sent := func(g json.RawMessage) string {
		data, _ := json.Marshal(map[string]json.RawMessage{params.Name: g})
		return writeTemp(t, "sent.json", string(data))
	}
	cases := writeTemp(t, "cases.json", `{"cases": []}`)
	if code, out := runConformanceArgs(t, "-sent", sent(params.Grammar), fixture.Path("vocabulary.json"), cases); code != 0 {
		t.Errorf("the fixture's own grammar: exit %d:\n%s", code, out)
	}
	var g map[string]any
	json.Unmarshal(params.Grammar, &g)
	g["templates"] = g["templates"].([]any)[1:]
	changed, _ := json.Marshal(g)
	if code, out := runConformanceArgs(t, "-sent", sent(changed), fixture.Path("vocabulary.json"), cases); code != 1 || !strings.Contains(out, "templates differs") {
		t.Errorf("a template left out: exit %d:\n%s", code, out)
	}
}

func TestConformanceFillsRuntimeSlotsOfAVocabularyWithoutSlots(t *testing.T) {
	vocab := writeTemp(t, "vocabulary.json", `{"version": 1, "templates": {"awake": ["{mute}"]}}`)
	cases := writeTemp(t, "cases.json", `{"runtime_slots": {"app": ["mail"]}, "cases": [
		{"vocabulary": "awake", "slots": {"contact": ["dana"]}, "input": "mute", "expect": {"command": "mute"}}]}`)
	if code, out := runConformanceArgs(t, vocab, cases); code != 0 {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

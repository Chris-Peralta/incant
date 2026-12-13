package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/fixture"
)

func runLintArgs(t *testing.T, args ...string) (int, string) {
	t.Helper()
	return runLintInput(t, "", args...)
}

func runLintInput(t *testing.T, input string, args ...string) (int, string) {
	t.Helper()
	if os.Getenv("INCANT_CONFIG_DIR") == "" {
		t.Setenv("INCANT_CONFIG_DIR", t.TempDir())
	}
	var out, errs strings.Builder
	code := lint(args, strings.NewReader(input), &out, &errs)
	return code, out.String() + errs.String()
}

func TestLintWarnsAndPasses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "g.json")
	os.WriteFile(path, []byte(`{"schema": 1, "templates": [{"id": "open", "text": "open <app>"}], "lists": {"app": []}}`), 0o644)
	if code, out := runLintArgs(t, "-model", "none", path); code != 0 || !strings.Contains(out, `unheard: template "open"`) {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestLintChecksAVocabularyOfAFile(t *testing.T) {
	if code, out := runLintArgs(t, "-model", "none", "-vocabulary", "awake", fixture.Path("vocabulary.json")); code != 0 || !strings.Contains(out, "alike: ") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestLintFailsOnAGrammarIncantRefuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "g.json")
	os.WriteFile(path, []byte(`{"schema": 1, "templates": [{"id": "open", "text": "open <app>"}]}`), 0o644)
	if code, out := runLintArgs(t, "-model", "none", path); code != 1 {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestLintTakesAVocabularyFilesEmptySlotsAsFilledAtRuntime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vocabulary.json")
	os.WriteFile(path, []byte(`{"version": 1, "slots": {"app": [], "room": []},
		"templates": {"awake": ["open <app>", "{lights} <room>"]}}`), 0o644)
	code, out := runLintArgs(t, "-model", "none", "-vocabulary", "awake", path)
	if code != 0 || strings.Contains(out, "unheard") || !strings.Contains(out, "filled at runtime, not checked: app, room") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestLintChecksTheTemplatesNamedOfAGrammarOnItsInput(t *testing.T) {
	g := `{"schema": 1, "lists": {"app": ["mail", "browser"]}, "templates": [
		{"id": "mine", "text": "open mail"}, {"id": "open", "text": "open <app>"},
		{"id": "show", "text": "show <app>"}, {"id": "also", "text": "show mail"}]}`
	code, out := runLintInput(t, g, "-templates", "mine", "-json", "-")
	want := `[{"kind":"shared","message":"\"open mail\" is a phrase of templates \"mine\" and \"open\"; the first sent takes it","phrase":"open mail","templates":["mine","open"]}]` + "\n"
	if code != 0 || out != want {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if code, out := runLintInput(t, g, "-templates", "none", "-"); code != 1 || !strings.Contains(out, `no template "none"`) {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestLintOfTemplatesHearsTheBaseWithTheUsersChangeThenTheClients(t *testing.T) {
	t.Setenv("INCANT_CONFIG_DIR", t.TempDir())
	if err := updateConfig(func(c *config) { c.Base.Rename = map[string]string{"air": "arch"} }); err != nil {
		t.Fatal(err)
	}
	g := `{"schema": 1, "templates": [{"id": "arch", "text": "pick arch"}, {"id": "bend", "text": "pick bend"},
		{"id": "pick", "text": "pick <letter>"}]}`
	shared := func(args ...string) []string {
		code, out := runLintInput(t, g, append(args, "-templates", "arch,bend", "-json", "-")...)
		var ws []grammar.Warning
		if code != 0 || json.Unmarshal([]byte(out), &ws) != nil {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		var phrases []string
		for _, w := range ws {
			phrases = append(phrases, w.Phrase)
		}
		return phrases
	}
	if got := shared(); !slices.Equal(got, []string{"pick arch"}) {
		t.Errorf("with the user's change: %q", got)
	}
	if got := shared("-base", `{"rename": {"bomb": "bend"}}`); !slices.Equal(got, []string{"pick arch", "pick bend"}) {
		t.Errorf("with the client's too: %q", got)
	}
	if code, out := runLintInput(t, g, "-base", "{", "-templates", "arch", "-"); code != 1 || !strings.Contains(out, "-base") {
		t.Errorf("a bad change: exit %d:\n%s", code, out)
	}
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voxmacs/helper/internal/fixture"
)

func runLintArgs(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errs strings.Builder
	code := lint(args, &out, &errs)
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

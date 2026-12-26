package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Chris-Peralta/incant/vocabulary"
)

func TestCISetDecodesEachClipWithItsVocabulary(t *testing.T) {
	dir := t.TempDir()
	ci := filepath.Join(dir, "testdata", "ci")
	if err := os.MkdirAll(ci, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"path":"a.wav","kind":"command","text":"take air","vocabulary":"awake"}
{"path":"b.wav","kind":"command","text":"chuck line air","vocabulary":"code"}
{"path":"c.wav","kind":"command","text":"voxmacs resume","vocabulary":"asleep"}
`
	if err := os.WriteFile(filepath.Join(ci, "manifest.jsonl"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	*commands, *set = dir, "ci"
	jobs, err := buildJobs(&vocabulary.File{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"take air": "awake", "chuck line air": "code", "voxmacs resume": "asleep:voxmacs resume"}
	for _, j := range jobs {
		if j.vocab != want[j.clip.Text] {
			t.Errorf("%q decoded with %q, want %q", j.clip.Text, j.vocab, want[j.clip.Text])
		}
	}
}

func TestARunFailsWhenItsWakeModelCannotHearTheWakePhrase(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none")
	if err := checkWakeModel(missing, []job{{vocab: "awake"}, {vocab: "asleep:wake up"}}); err == nil {
		t.Error("a missing wake model passed")
	}
	if err := checkWakeModel("", []job{{vocab: "asleep:wake up"}}); err != nil {
		t.Errorf("without a wake model: %v", err)
	}
}

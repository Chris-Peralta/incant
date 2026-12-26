package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/testset"
)

// measured is a command set's directory with gates and a baseline, and a
// run of the ci set: two command clips, one heard right, and a negative
// with one false command and wakes false wakes.
func measured(t *testing.T, gates string, wakes int) (dir, results string) {
	t.Helper()
	dir = t.TempDir()
	os.MkdirAll(filepath.Join(dir, "testdata", "ci"), 0o755)
	os.WriteFile(filepath.Join(dir, "testdata", "gates.json"), []byte(gates), 0o644)
	os.WriteFile(filepath.Join(dir, "testdata", "ci", "baseline.json"), []byte(`{"config": "c", "fill": {"apps": "apps.txt"}, "accuracy": 0.9}`), 0o644)
	records := []Record{
		{Clip: testset.Clip{Kind: "command", Text: "open file"}, Vocabulary: "awake", Emissions: []Emission{{Text: "open file", Final: true}}},
		{Clip: testset.Clip{Kind: "command", Text: "close file"}, Vocabulary: "awake", Emissions: []Emission{{Text: "close", Final: true}, {Text: "file", Final: true, Rejected: true}}},
		{Clip: testset.Clip{Kind: "negative"}, Vocabulary: "awake", Emissions: []Emission{{Text: "open file", Final: true}}},
	}
	neg := Record{Clip: testset.Clip{Kind: "negative"}, Vocabulary: "asleep:hey there"}
	for range wakes {
		neg.Emissions = append(neg.Emissions, Emission{Text: "hey there", Final: true})
	}
	records = append(records, neg)
	results = filepath.Join(dir, "run.jsonl")
	f, _ := os.Create(results)
	enc := json.NewEncoder(f)
	for _, r := range records {
		enc.Encode(r)
	}
	f.Close()
	return dir, results
}

func runGate(t *testing.T, dir, set, results string, update bool) (bool, string) {
	t.Helper()
	var out strings.Builder
	ok, err := gate(dir, "c", false, set, results, update, &out)
	if err != nil {
		t.Fatal(err)
	}
	return ok, out.String()
}

func TestGatesPassAndReport(t *testing.T) {
	dir, results := measured(t, `{"min_accuracy": 0.5, "max_accuracy_drop": 0.5, "max_false_wakes": 0}`, 0)
	ok, out := runGate(t, dir, "ci", results, false)
	if !ok || !strings.Contains(out, "accuracy 0.5, on negatives: false commands awake 1, false wakes 0") {
		t.Errorf("got %v:\n%s", ok, out)
	}
}

func TestEachGateFails(t *testing.T) {
	for _, c := range []struct{ gates, want string }{
		{`{"max_false_wakes": 1}`, "2 false wakes, at most 1"},
		{`{"min_accuracy": 0.6}`, "accuracy 0.5 under 0.6"},
		{`{"max_accuracy_drop": 0.3}`, "accuracy 0.5 more than 0.3 below baseline 0.9"},
	} {
		dir, results := measured(t, c.gates, 2)
		if ok, out := runGate(t, dir, "ci", results, false); ok || !strings.Contains(out, "FAIL: "+c.want) {
			t.Errorf("%s: got %v:\n%s", c.gates, ok, out)
		}
	}
}

func TestBaselineDropOnlyGatesTheCISet(t *testing.T) {
	dir, results := measured(t, `{"max_accuracy_drop": 0.1}`, 0)
	if ok, out := runGate(t, dir, "commands-tts", results, false); !ok {
		t.Errorf("a rendered set has no baseline to drop from:\n%s", out)
	}
}

func TestUpdateKeepsTheBaselinesFill(t *testing.T) {
	dir, results := measured(t, `{"min_accuracy": 1}`, 0)
	if ok, _ := runGate(t, dir, "ci", results, true); !ok {
		t.Fatal("update gates nothing")
	}
	var b Baseline
	if err := readJSON(filepath.Join(dir, "testdata", "ci", "baseline.json"), &b); err != nil {
		t.Fatal(err)
	}
	if b.Accuracy != 0.5 || b.Config != "c" || b.Fill["apps"] != "apps.txt" {
		t.Errorf("baseline %+v", b)
	}
}

func TestUpdateWritesAFirstBaselineWithTheConfigMeasured(t *testing.T) {
	dir, results := measured(t, `{}`, 0)
	path := filepath.Join(dir, "testdata", "ci", "baseline.json")
	os.Remove(path)
	var out strings.Builder
	if ok, err := gate(dir, "new", false, "ci", results, true, &out); !ok || err != nil {
		t.Fatalf("ok %v, err %v", ok, err)
	}
	var b Baseline
	if err := readJSON(path, &b); err != nil {
		t.Fatal(err)
	}
	if b.Accuracy != 0.5 || b.Config != "new" {
		t.Errorf("baseline %+v", b)
	}
}

func TestAWakeModelHasGatesOfItsOwn(t *testing.T) {
	for gates, pass := range map[string]bool{
		`"min_wake_model_accuracy": 0.5, "max_wake_model_false_wakes": 2`: true,
		`"min_wake_model_accuracy": 0.6, "max_wake_model_false_wakes": 2`: false,
		`"min_wake_model_accuracy": 0.5, "max_wake_model_false_wakes": 1`: false,
	} {
		dir, results := measured(t, `{"max_false_wakes": 0, "min_accuracy": 0.9, `+gates+`}`, 2)
		var out strings.Builder
		if ok, err := gate(dir, "c", true, "ci", results, false, &out); err != nil || ok != pass {
			t.Errorf("%s: %v, %v:\n%s", gates, ok, err, out.String())
		}
	}
}

func TestARunWithNoClipsPassesTheGates(t *testing.T) {
	dir, results := measured(t, `{"min_wake_model_accuracy": 0.9, "max_wake_model_false_wakes": 0}`, 0)
	os.WriteFile(results, nil, 0o644)
	var out strings.Builder
	if ok, err := gate(dir, "c", true, "ci", results, false, &out); err != nil || !ok {
		t.Errorf("%v, %v:\n%s", ok, err, out.String())
	}
}

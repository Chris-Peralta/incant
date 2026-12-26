package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Gates is a command set's testdata/gates.json; a gate left out is not
// checked.
type Gates struct {
	// MinAccuracy is the least share of command clips heard right.
	MinAccuracy *float64 `json:"min_accuracy,omitempty"`
	// MaxAccuracyDrop is how far accuracy on the CI clips may fall
	// under testdata/ci/baseline.json's.
	MaxAccuracyDrop *float64 `json:"max_accuracy_drop,omitempty"`
	// MaxFalseWakes is the most wake phrases heard in the negatives.
	MaxFalseWakes *int `json:"max_false_wakes,omitempty"`
	// The gates of a config with a wake model, in place of those above:
	// the least share of wake phrases heard, and the most false wakes.
	MinWakeModelAccuracy   *float64 `json:"min_wake_model_accuracy,omitempty"`
	MaxWakeModelFalseWakes *int     `json:"max_wake_model_false_wakes,omitempty"`
}

// Baseline is testdata/ci/baseline.json: what the CI clips were last
// measured with, and their accuracy.
type Baseline struct {
	Config   string            `json:"config"`
	Fill     map[string]string `json:"fill,omitempty"`
	Accuracy float64           `json:"accuracy"`
}

// Score is what the gates read from a run.
type Score struct {
	Commands      int // command clips
	Accuracy      float64
	FalseCommands int // awake, on negatives: reported only
	FalseWakes    int
}

// score is a run's accuracy, a command clip right when it was heard as
// one command saying its text, and its accepted emissions on negatives.
func score(records []Record) Score {
	var s Score
	var right int
	for _, r := range records {
		texts := make([]string, 0, len(r.Emissions))
		for _, e := range r.Emissions {
			if !e.Rejected {
				texts = append(texts, e.Text)
			}
		}
		switch r.Clip.Kind {
		case "command":
			s.Commands++
			if strings.Join(texts, "|") == r.Clip.Text {
				right++
			}
		case "negative":
			if strings.HasPrefix(r.Vocabulary, "asleep:") {
				s.FalseWakes += len(texts)
			} else {
				s.FalseCommands += len(texts)
			}
		}
	}
	if s.Commands > 0 {
		s.Accuracy = float64(right) / float64(s.Commands)
	}
	return s
}

// gate scores a run and checks it against dir's gates, comparing the
// CI set's accuracy with dir's baseline, or with update records this
// run's config and accuracy as the baseline, writing it if missing. It writes what it measured and each
// gate that fails, and returns whether all passed.
func gate(dir, config string, wakeModel bool, set, results string, update bool, w io.Writer) (bool, error) {
	records, err := readRecords(results)
	if err != nil {
		return false, err
	}
	s := score(records)
	fmt.Fprintf(w, "config %s: accuracy %v, on negatives: false commands awake %d, false wakes %d\n",
		config, s.Accuracy, s.FalseCommands, s.FalseWakes)
	baselinePath := filepath.Join(dir, "testdata", "ci", "baseline.json")
	var baseline Baseline
	if set == "ci" {
		err := readJSON(baselinePath, &baseline)
		if err != nil && !(update && errors.Is(err, fs.ErrNotExist)) {
			return false, err
		}
	}
	if update {
		if set != "ci" {
			return false, fmt.Errorf("only the ci set has a baseline")
		}
		baseline.Config, baseline.Accuracy = config, s.Accuracy
		data, _ := json.MarshalIndent(baseline, "", "  ")
		if err := os.WriteFile(baselinePath, append(data, '\n'), 0o644); err != nil {
			return false, err
		}
		fmt.Fprintln(w, "baseline updated")
		return true, nil
	}
	var g Gates
	if err := readJSON(filepath.Join(dir, "testdata", "gates.json"), &g); err != nil {
		return false, err
	}
	if wakeModel {
		g = Gates{MinAccuracy: g.MinWakeModelAccuracy, MaxFalseWakes: g.MaxWakeModelFalseWakes}
	}
	ok := true
	fail := func(format string, args ...any) {
		fmt.Fprintf(w, "FAIL: "+format+"\n", args...)
		ok = false
	}
	if g.MaxFalseWakes != nil && s.FalseWakes > *g.MaxFalseWakes {
		fail("%d false wakes, at most %d", s.FalseWakes, *g.MaxFalseWakes)
	}
	if g.MinAccuracy != nil && s.Commands > 0 && s.Accuracy < *g.MinAccuracy {
		fail("accuracy %v under %v", s.Accuracy, *g.MinAccuracy)
	}
	if g.MaxAccuracyDrop != nil && set == "ci" && s.Accuracy < baseline.Accuracy-*g.MaxAccuracyDrop {
		fail("accuracy %v more than %v below baseline %v", s.Accuracy, *g.MaxAccuracyDrop, baseline.Accuracy)
	}
	return ok, nil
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

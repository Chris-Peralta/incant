// Package testset describes generated test audio: the command script and
// the manifests of each test set.
package testset

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Command is one line of the command script.
type Command struct {
	ID         int    `json:"id"`
	Text       string `json:"text"`
	Vocabulary string `json:"vocabulary"` // awake or asleep
}

type Script struct {
	Seed     int64     `json:"seed"`
	Commands []Command `json:"commands"`
}

// Clip is one manifest line. Command clips carry the expected text;
// negatives carry none and are run under every vocabulary.
type Clip struct {
	Path       string  `json:"path"`
	Set        string  `json:"set"`
	Kind       string  `json:"kind"` // command or negative
	CommandID  int     `json:"command_id,omitempty"`
	Text       string  `json:"text,omitempty"`
	Vocabulary string  `json:"vocabulary,omitempty"`
	Condition  string  `json:"condition,omitempty"`
	Speaker    string  `json:"speaker,omitempty"`
	Speed      float64 `json:"speed,omitempty"`
	Source     string  `json:"source,omitempty"`
	SpeechEnd  float64 `json:"speech_end_s,omitempty"` // end of speech in the clip
	Duration   float64 `json:"duration_s"`
}

// Set is an entry of testdata/sets.json, the generated command sets:
// testaudio writes NAME-script.json and renders NAME-tts.
type Set struct {
	Name   string  `json:"name"`
	Covers string  `json:"covers"`
	Sample *Sample `json:"sample,omitempty"`
}

// Sample writes a set's script from phrases sampled from the grammar
// instead of a hand-written generator: PerEntry phrases for each entry of
// each slot in Entries (all its entries when the list is empty), in
// Vocabulary (awake by default). Fill names a JSON file under testdata
// mapping runtime slots to words, as the bake-off's -slots fills them.
type Sample struct {
	Vocabulary string              `json:"vocabulary,omitempty"`
	Entries    map[string][]string `json:"entries"`
	PerEntry   int                 `json:"per_entry"`
	Fill       string              `json:"fill,omitempty"`
}

// ReadSlots reads a JSON file mapping slot names to words.
func ReadSlots(path string) (map[string][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var slots map[string][]string
	return slots, json.Unmarshal(data, &slots)
}

func ReadSets(root string) ([]Set, error) {
	data, err := os.ReadFile(filepath.Join(root, "testdata", "sets.json"))
	if err != nil {
		return nil, err
	}
	var sets []Set
	return sets, json.Unmarshal(data, &sets)
}

func ReadScript(path string) (*Script, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Script
	return &s, json.Unmarshal(data, &s)
}

// ReadManifest returns the clips of a manifest with paths made absolute.
func ReadManifest(path string) ([]Clip, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Clip
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var c Clip
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			return nil, err
		}
		if !filepath.IsAbs(c.Path) {
			c.Path = filepath.Join(filepath.Dir(path), c.Path)
		}
		out = append(out, c)
	}
	return out, sc.Err()
}

func WriteManifest(path string, clips []Clip) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, c := range clips {
		if err := enc.Encode(c); err != nil {
			f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// ReadLines returns the non-empty lines of path that are not # comments.
func ReadLines(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out, nil
}

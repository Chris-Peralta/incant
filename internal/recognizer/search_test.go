package recognizer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/fixture"
	"github.com/Chris-Peralta/incant/vocabulary"
)

// ctcModels are a streaming model and one that scores whole segments, by
// the mode each runs.
var ctcModels = map[string]string{
	"ctc":     "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms",
	"offline": "sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8",
}

func ctcListener(t *testing.T, mode, cache string) Recognizer {
	t.Helper()
	name := ctcModels[mode]
	need(t, name)
	r, err := New(Config{Mode: mode, ModelDir: filepath.Join(models, name), VADModel: filepath.Join(models, "silero_vad.onnx"),
		Threads: 1, TrailingSilence: 0.9, Int8: true, GraphCache: cache})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

// hears is what r accepts of samples with v.
func hears(t *testing.T, r Recognizer, v Vocabulary, samples []float32) []string {
	t.Helper()
	if err := r.SetVocabulary(v); err != nil {
		t.Fatal(err)
	}
	var out []string
	play(t, r, samples, func(res Result) {
		if !res.Rejected {
			out = append(out, res.Text)
		}
	})
	return out
}

func TestRecognizersWithDifferentVocabulariesDoNotAffectEachOther(t *testing.T) {
	awake, asleep := vocabularies(t)
	for mode := range ctcModels {
		t.Run(mode, func(t *testing.T) {
			a, b := ctcListener(t, mode, ""), ctcListener(t, mode, "")
			if err := a.SetVocabulary(awake); err != nil {
				t.Fatal(err)
			}
			if err := b.SetVocabulary(asleep); err != nil {
				t.Fatal(err)
			}
			samples := clip(t)
			var heard []string
			for i := 0; i < len(samples); i += Rate / 10 {
				part := samples[i:min(i+Rate/10, len(samples))]
				play(t, a, part, func(res Result) { heard = append(heard, res.Text) })
				play(t, b, part, func(res Result) {
					if !res.Rejected {
						t.Errorf("asleep, heard %q", res.Text)
					}
				})
			}
			if len(heard) != 1 || heard[0] != "front pink sun" {
				t.Errorf("awake, heard %q", heard)
			}
		})
	}
}

func TestVocabulariesOfOneRecognizerEachHearTheirOwn(t *testing.T) {
	awake, asleep := vocabularies(t)
	for mode := range ctcModels {
		t.Run(mode, func(t *testing.T) {
			r := ctcListener(t, mode, "")
			for range 2 {
				if got := hears(t, r, awake, clip(t)); len(got) != 1 || got[0] != "front pink sun" {
					t.Errorf("awake, heard %q", got)
				}
				if got := hears(t, r, asleep, clip(t)); len(got) != 0 {
					t.Errorf("asleep, heard %q", got)
				}
			}
		})
	}
}

func TestAGraphFromTheCacheHearsTheSameAndADamagedOneIsBuiltAgain(t *testing.T) {
	awake, _ := vocabularies(t)
	cache := t.TempDir()
	for _, c := range []struct {
		name   string
		before func(path string) error
		cached bool
	}{
		{"built", nil, false},
		{"cached", nil, true},
		{"cut off", func(p string) error { return os.Truncate(p, 1000) }, false},
		{"built again", nil, true},
		{"garbled", garble, false},
	} {
		if c.before != nil {
			files, _ := filepath.Glob(filepath.Join(cache, "*.fst"))
			if len(files) != 1 {
				t.Fatalf("cached %q", files)
			}
			if err := c.before(files[0]); err != nil {
				t.Fatal(err)
			}
		}
		r := ctcListener(t, "ctc", cache)
		b, err := r.(Builder).Build(awake)
		if err != nil || b.GraphCached != c.cached {
			t.Errorf("%s: %+v, %v", c.name, b, err)
		}
		if got := hears(t, r, awake, clip(t)); len(got) != 1 || got[0] != "front pink sun" {
			t.Errorf("%s: heard %q", c.name, got)
		}
	}
}

func TestAModelRunsOnlyItsOwnMode(t *testing.T) {
	for mode, other := range map[string]string{"ctc": "offline", "offline": "ctc"} {
		need(t, ctcModels[mode])
		r, err := New(Config{Mode: other, ModelDir: filepath.Join(models, ctcModels[mode]), VADModel: filepath.Join(models, "silero_vad.onnx"), Int8: true})
		if err == nil {
			r.Close()
			t.Errorf("%s ran the %s mode", ctcModels[mode], other)
		}
	}
}

// garble zeroes a part of the file at p.
func garble(p string) error {
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteAt(make([]byte, 4096), 5000)
	return err
}

// rowsOf are the scores of a model sure of each label.
func rowsOf(size int, labels []int32) [][]float32 {
	var rows [][]float32
	for _, l := range labels {
		row := make([]float32, size)
		for i := range row {
			row[i] = -20
		}
		row[l-1] = 0 // a graph's label is its token's id and one
		rows = append(rows, row)
	}
	return rows
}

func dictationGraph(t *testing.T) ctcDecoder {
	t.Helper()
	tv := ctcTokens(t)
	f, err := vocabulary.Load(fixture.Path("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := base.Default()
	m, err := grammar.NewMatcher(b, f.Vocabulary("awake", b))
	if err != nil {
		t.Fatal(err)
	}
	g, err := buildCtcGraph(m.Graph(), tv, 8, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return ctcDecoder{ctcModel: &ctcModel{}, g: newSearchGraph(g), tv: tv, blank: blankOf(tv)}
}

// TestSpeechThatNeverPausesIsHeardWholeInLittleMemory dictates for an
// hour without a pause.
func TestSpeechThatNeverPausesIsHeardWholeInLittleMemory(t *testing.T) {
	d := dictationGraph(t)
	s := newSearch(d.g, d.g.opened(nil))
	say := rowsOf(d.tv.Size(), frames(t, d.tv, "say"))
	words := rowsOf(d.tv.Size(), frames(t, d.tv, "hello world"))
	for _, r := range say {
		s.advance(r)
	}
	n, most := 0, 0
	for f := 0; f < 3600*25/2; f += len(words) {
		for _, r := range words {
			s.advance(r)
		}
		n++
		most = max(most, cap(s.steps))
	}
	h, ok := d.heard(s)
	if want := grammar.Normalize("say " + strings.Repeat("hello world ", n)); !ok || h.text != want {
		t.Errorf("heard %d letters of %d", len(h.text), len(want))
	}
	if most > 1<<20 {
		t.Errorf("kept %d steps", most)
	}
}

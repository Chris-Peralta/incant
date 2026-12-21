package recognizer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/internal/fixture"
	"github.com/Chris-Peralta/incant/internal/wav"
	_ "github.com/Chris-Peralta/incant/meanings"
	"github.com/Chris-Peralta/incant/vocabulary"
)

// TestASwitchHearsNothingOfTheCommandThatSwitched plays "mixed mode",
// a pause and "chuck blue queen", switching to the mixed vocabulary on
// the first, as the engine does. Leading silence of each length moves
// the speech across the model's chunks.
func TestASwitchHearsNothingOfTheCommandThatSwitched(t *testing.T) {
	external := filepath.Join("..", "..", "testdata", "external")
	models := filepath.Join(external, "models")
	clip := filepath.Join(external, "sets", "sessions", "mixed-mode.wav")
	audio, err := wav.Read(clip)
	if err != nil {
		t.Skip("session audio not rendered:", err)
	}
	if _, err := os.Stat(filepath.Join(models, "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8")); err != nil {
		t.Skip("models not downloaded:", err)
	}
	f, err := vocabulary.Load(fixture.Path("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := base.Default()
	awake := Vocabulary{Seq: 1, Grammar: f.Vocabulary("awake", b), Base: b}
	mixed := Vocabulary{Seq: 2, Grammar: f.Vocabulary("mixed", b), Base: b}
	r, err := New(Config{Mode: "ctc", ModelDir: filepath.Join(models, "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms"),
		VADModel: filepath.Join(models, "silero_vad.onnx"), Threads: 2, TrailingSilence: 0.9, SwitchMargin: 0.05,
		FrontEnd: "normalize", DictationModel: filepath.Join(models, "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8")})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// The clip's last command is "command mode"; stop before it.
	speech := audio.Samples[:min(len(audio.Samples), 6*Rate)]
	for lead := 0; lead < 480; lead += 40 {
		if err := r.SetVocabulary(awake); err != nil {
			t.Fatal(err)
		}
		samples := append(make([]float32, lead*Rate/1000+Rate), speech...)
		var heard []string
		for i := 0; i < len(samples); i += Rate / 10 {
			results, err := AcceptAll(r, samples[i:min(i+Rate/10, len(samples))])
			if err != nil {
				t.Fatal(err)
			}
			for _, res := range results {
				if !res.Final {
					continue
				}
				heard = append(heard, res.Text)
				if res.Text == "mixed mode" {
					if err := r.SetVocabulary(mixed); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		if len(heard) < 2 || heard[0] != "mixed mode" || strings.Contains(strings.Join(heard[1:], " "), "mode") {
			t.Errorf("%d ms of lead: heard %q", lead, heard)
		}
		// Silence ends anything pending before the next lead.
		AcceptAll(r, make([]float32, 2*Rate))
	}
}

// TestDictationKeepsItsFormatter plays "say hello world", a pause and
// "snake new name". Each is redictated whole, the formatter included,
// however late the model stamps its tokens.
func TestDictationKeepsItsFormatter(t *testing.T) {
	external := filepath.Join("..", "..", "testdata", "external")
	models := filepath.Join(external, "models")
	audio, err := wav.Read(filepath.Join(external, "sets", "sessions", "dictate.wav"))
	if err != nil {
		t.Skip("session audio not rendered:", err)
	}
	dictation := filepath.Join(models, "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8")
	if _, err := os.Stat(dictation); err != nil {
		t.Skip("models not downloaded:", err)
	}
	f, err := vocabulary.Load(fixture.Path("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := base.Default()
	r, err := New(Config{Mode: "ctc", ModelDir: filepath.Join(models, "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms"),
		VADModel: filepath.Join(models, "silero_vad.onnx"), Threads: 2, TrailingSilence: 0.9,
		FrontEnd: "normalize", DictationModel: dictation})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.SetVocabulary(Vocabulary{Seq: 1, Grammar: f.Vocabulary("awake", b), Base: b}); err != nil {
		t.Fatal(err)
	}
	var heard []string
	play(t, r, append(audio.Samples, make([]float32, 2*Rate)...), func(res Result) {
		if !res.Rejected {
			heard = append(heard, res.Text)
		}
	})
	if want := []string{"say hello world", "snake new name"}; strings.Join(heard, "|") != strings.Join(want, "|") {
		t.Errorf("heard %q, want %q", heard, want)
	}
}

// TestAWordBeforeDictationIsNotTranscribed plays a quiet word the graph
// hears as nothing, two seconds before "say hello world": redictation
// must not hear it.
func TestAWordBeforeDictationIsNotTranscribed(t *testing.T) {
	external := filepath.Join("..", "..", "testdata", "external")
	models := filepath.Join(external, "models")
	audio, err := wav.Read(filepath.Join(external, "sets", "sessions", "dictate.wav"))
	if err != nil {
		t.Skip("session audio not rendered:", err)
	}
	dictation := filepath.Join(models, "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8")
	if _, err := os.Stat(dictation); err != nil {
		t.Skip("models not downloaded:", err)
	}
	f, err := vocabulary.Load(fixture.Path("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := base.Default()
	r, err := New(Config{Mode: "ctc", ModelDir: filepath.Join(models, "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms"),
		VADModel: filepath.Join(models, "silero_vad.onnx"), Threads: 2, TrailingSilence: 0.9,
		FrontEnd: "normalize", DictationModel: dictation})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, word := range []string{"house/00970ce1_nohash_0", "learn/00970ce1_nohash_0", "sheila/00761705_nohash_0",
		"tree/00b01445_nohash_0", "visual/012187a4_nohash_0"} {
		w, err := wav.Read(filepath.Join(external, "datasets", "speech_commands", word+".wav"))
		if err != nil {
			t.Skip("speech commands not downloaded:", err)
		}
		if err := r.SetVocabulary(Vocabulary{Seq: 1, Grammar: f.Vocabulary("awake", b), Base: b}); err != nil {
			t.Fatal(err)
		}
		samples := make([]float32, Rate/2)
		for _, s := range w.Samples[:min(len(w.Samples), Rate*3/2)] {
			samples = append(samples, s/2)
		}
		samples = append(append(samples, make([]float32, 2*Rate)...), audio.Samples...)
		var heard []string
		play(t, r, append(samples, make([]float32, 2*Rate)...), func(res Result) {
			if res.Rejected {
				res.Text = "rejected: " + res.Text
			}
			heard = append(heard, res.Text)
		})
		if want := []string{"say hello world", "snake new name"}; strings.Join(heard, "|") != strings.Join(want, "|") {
			t.Errorf("after %s heard %q, want %q", word, heard, want)
		}
	}
}

// TestTheWakePhrasesEndIsNotTheReplayMargin plays the wake phrase while
// asleep: where it is reported to end does not move with SwitchMargin.
func TestTheWakePhrasesEndIsNotTheReplayMargin(t *testing.T) {
	external := filepath.Join("..", "..", "testdata", "external")
	models := filepath.Join(external, "models")
	audio, err := wav.Read(filepath.Join(external, "sets", "sessions", "quick-wake.wav"))
	if err != nil {
		t.Skip("session audio not rendered:", err)
	}
	model := filepath.Join(models, "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms")
	if _, err := os.Stat(model); err != nil {
		t.Skip("models not downloaded:", err)
	}
	b := base.Default()
	var ends []Result
	for _, margin := range []float32{0.05, -0.5} {
		r, err := New(Config{Mode: "ctc", ModelDir: model, VADModel: filepath.Join(models, "silero_vad.onnx"),
			Threads: 2, TrailingSilence: 0.9, FrontEnd: "normalize", SwitchMargin: margin})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.SetVocabulary(Vocabulary{Seq: 1, Asleep: true, Base: b}); err != nil {
			t.Fatal(err)
		}
		var wake *Result
		play(t, r, audio.Samples, func(res Result) {
			if wake == nil && !res.Rejected && res.Text == b.Wake {
				wake = &res
			}
		})
		r.Close()
		if wake == nil {
			t.Fatalf("margin %v: the wake phrase was not heard", margin)
		}
		ends = append(ends, *wake)
	}
	if ends[0].StartMs != ends[1].StartMs || ends[0].EndMs != ends[1].EndMs || ends[1].EndMs < ends[1].StartMs {
		t.Errorf("the wake phrase spans %d-%d ms at margin 0.05, %d-%d ms at -0.5", ends[0].StartMs, ends[0].EndMs, ends[1].StartMs, ends[1].EndMs)
	}
}

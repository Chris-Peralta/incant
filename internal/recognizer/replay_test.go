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

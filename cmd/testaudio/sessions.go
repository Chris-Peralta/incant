package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/Chris-Peralta/incant/internal/wav"
)

// Session is a hand-written end-to-end scenario in testdata/sessions.
type Session struct {
	Description string          `json:"description"`
	Voice       string          `json:"voice"`
	Point       string          `json:"point"`
	Hats        [][]any         `json:"hats"`
	Steps       []SessionStep   `json:"steps"`
	Expect      json.RawMessage `json:"expect"`
	// Setup is Elisp the end-to-end run evaluates before the client starts listening.
	Setup string `json:"setup,omitempty"`
	// Filled in when rendered.
	Wake  string        `json:"wake,omitempty"`
	Audio string        `json:"audio,omitempty"`
	Said  []SpokenEvent `json:"said,omitempty"`
}

type SessionStep struct {
	Say    string  `json:"say,omitempty"`
	Pause  float64 `json:"pause,omitempty"`
	Speech float64 `json:"speech,omitempty"` // seconds of LibriSpeech conversation
}

type SpokenEvent struct {
	Text  string  `json:"text"`
	Start float64 `json:"start_s"`
	End   float64 `json:"end_s"`
}

func buildSessions() error {
	g, err := loadGrammar()
	if err != nil {
		return err
	}
	specs, err := filepath.Glob(filepath.Join(*commands, "testdata", "sessions", "*.json"))
	if err != nil {
		return err
	}
	out := ext("sets", "sessions")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	speech, err := conversationPool()
	if err != nil {
		return err
	}
	engines := map[string]*sherpa.OfflineTts{}
	defer func() {
		for _, t := range engines {
			sherpa.DeleteOfflineTts(t)
		}
	}()
	for _, spec := range specs {
		var s Session
		data, err := os.ReadFile(spec)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("%s: %w", spec, err)
		}
		name := strings.TrimSuffix(filepath.Base(spec), ".json")
		engine, sidText, _ := strings.Cut(s.Voice, ":")
		sid, _ := strconv.Atoi(sidText)
		if engines[engine] == nil {
			engines[engine] = newTTS(engine)
		}
		r := rand.New(rand.NewSource(*seed + int64(len(name))))
		s.Wake = g.Wake.Phrase
		var samples []float32
		for _, st := range s.Steps {
			switch {
			case st.Say != "":
				text := strings.ReplaceAll(st.Say, "<wake>", g.Wake.Phrase)
				a := engines[engine].Generate(text, sid, 1.0)
				if a == nil {
					return fmt.Errorf("%s: TTS failed for %q", name, text)
				}
				said := trimSilence(wav.Resample(wav.Audio{Rate: a.SampleRate, Samples: a.Samples}, wav.Rate).Samples)
				start := float64(len(samples)) / wav.Rate
				samples = append(samples, said...)
				s.Said = append(s.Said, SpokenEvent{text, start, float64(len(samples)) / wav.Rate})
			case st.Pause > 0:
				samples = append(samples, silence(st.Pause)...)
			case st.Speech > 0:
				samples = append(samples, speech(r, st.Speech)...)
			}
		}
		s.Audio = name + ".wav"
		if err := wav.Write(filepath.Join(out, s.Audio), wav.Audio{Rate: wav.Rate, Samples: wav.Limit(samples)}); err != nil {
			return err
		}
		data, _ = json.MarshalIndent(s, "", " ")
		if err := os.WriteFile(filepath.Join(out, name+".json"), data, 0o644); err != nil {
			return err
		}
		log.Printf("session %s: %.1f s", name, float64(len(samples))/wav.Rate)
	}
	return nil
}

// conversationPool returns a function that cuts n seconds of continuous
// dev-clean speech, which neither the negatives nor the splices use.
func conversationPool() (func(*rand.Rand, float64) []float32, error) {
	flacs, err := filepath.Glob(ext("datasets", "LibriSpeech", "dev-clean", "*", "*", "*.flac"))
	if err != nil || len(flacs) == 0 {
		return nil, fmt.Errorf("LibriSpeech dev-clean not found")
	}
	sort.Strings(flacs)
	return func(r *rand.Rand, seconds float64) []float32 {
		var out []float32
		for float64(len(out)) < seconds*wav.Rate {
			a, err := decode(flacs[r.Intn(len(flacs))])
			if err != nil {
				log.Fatal(err)
			}
			out = append(out, a...)
		}
		return fade(out[:int(seconds*wav.Rate)], 0.02)
	}, nil
}

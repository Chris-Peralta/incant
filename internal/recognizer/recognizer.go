// Package recognizer turns audio into whole-utterance command results.
// Each Sherpa-ONNX mode lives in its own file.
package recognizer

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"voxmacs/helper/internal/grammar"
)

const Rate = 16000

// Vocabulary is a grammar to listen with and the base it is heard with.
type Vocabulary struct {
	Seq  int64
	Name string
	grammar.Grammar
	Base grammar.Base
}

// key identifies the content of a vocabulary, ignoring Seq and Name, so a
// reused vocabulary reuses its compiled recognizer. JSON writes map keys
// sorted.
func (v Vocabulary) key() string {
	b, _ := json.Marshal([]any{v.Grammar, v.Base})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (v Vocabulary) matcher() (*grammar.Matcher, error) {
	return grammar.NewMatcher(v.Base, v.Grammar)
}

// literalOnly reports whether every template is fixed text, as in the
// wake-only vocabulary, the base's wake phrase being fixed text.
func (v Vocabulary) literalOnly() bool {
	for _, t := range v.Templates {
		if strings.ContainsAny(strings.ReplaceAll(t.Text, "<"+grammar.WakeName+">", ""), "<[") {
			return false
		}
	}
	return true
}

type Result struct {
	Text         string
	Final        bool
	Rejected     bool
	Seq          int64 // vocabulary the utterance started under
	StartMs      int64
	EndMs        int64
	Confidence   float32
	Alternatives []string
}

type Recognizer interface {
	SetVocabulary(v Vocabulary) error // must not drop audio
	Accept(samples []float32) ([]Result, error)
	Close() error
}

// Restarter is implemented by recognizers that can forget buffered audio,
// so one instance can be reused across independent test clips. A clip's
// results then do not depend on which clips the instance ran before.
type Restarter interface {
	Restart()
}

// Warmer is implemented by recognizers that can build a vocabulary's
// recognizer in the background, ahead of a switch to it, so the switch
// is immediate.
type Warmer interface {
	Warm(v Vocabulary)
}

// Idler is implemented by recognizers that can tell when more silence
// cannot produce a result.
type Idler interface {
	Idle() bool
}

// Config selects a mode and model. Zero values pick defaults.
type Config struct {
	Mode     string // hotwords, kws or ctc
	ModelDir string
	BPEModel string // sentencepiece model, when the model directory lacks bpe.model
	VADModel string // Silero VAD model, for the hotwords and ctc modes
	Int8     bool   // prefer int8 model files
	Threads  int

	// Endpointing for the hotwords and ctc modes.
	TrailingSilence float32 // seconds of silence that end an utterance after speech

	HotwordsScore    float32 // hotwords
	KeywordsScore    float32 // kws
	Threshold        float32 // kws trigger threshold
	GarbageCost      float32 // ctc: per-token cost of the non-command path while asleep (default 4)
	AwakeGarbageCost float32 // ctc: the same for vocabularies with slots (default 8)
	FreeCost         float32 // ctc: per-token cost of dictated words (default 2)

	// DictationModel is a Parakeet or Moonshine model directory. When set,
	// dictated words are transcribed by it instead of the command graph.
	DictationModel string

	// Seconds after a phrase's last token where audio replay starts when
	// the vocabulary switches.
	SwitchMargin float32

	// FrontEnd processes input before anything hears it, for the ctc and
	// hotwords modes: "highpass", "normalize", both joined by "+", or none.
	FrontEnd string
}

func New(cfg Config) (Recognizer, error) {
	if cfg.Threads == 0 {
		cfg.Threads = 1
	}
	if cfg.TrailingSilence == 0 {
		cfg.TrailingSilence = 0.6
	}
	switch cfg.Mode {
	case "hotwords":
		return newASR(cfg, hotwordsEngine)
	case "ctc":
		return newASR(cfg, ctcEngine)
	case "kws":
		return newKWS(cfg)
	}
	return nil, fmt.Errorf("unknown recognizer mode %q", cfg.Mode)
}

// ring keeps the most recent audio, addressed by absolute sample index.
type ring struct {
	buf   []float32
	total int64 // samples ever written
}

func newRing(seconds int) *ring { return &ring{buf: make([]float32, seconds*Rate)} }

func (r *ring) write(s []float32) {
	for _, v := range s {
		r.buf[r.total%int64(len(r.buf))] = v
		r.total++
	}
}

// since returns the samples from absolute index from to now, clipped to
// what the buffer still holds.
func (r *ring) since(from int64) []float32 {
	from = max(from, r.total-int64(len(r.buf)), 0)
	out := make([]float32, 0, r.total-from)
	for i := from; i < r.total; i++ {
		out = append(out, r.buf[i%int64(len(r.buf))])
	}
	return out
}

func ms(samples int64) int64 { return samples * 1000 / Rate }

// Package protocol defines the JSON-lines messages between voiced and Emacs.
package protocol

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"

	"voxmacs/helper/internal/grammar"
)

const Version = 1

// Out is any message from the helper. Zero fields are omitted.
type Out struct {
	Type         string       `json:"type"`
	Protocol     int          `json:"protocol,omitempty"`
	Recognizer   string       `json:"recognizer,omitempty"`
	Mode         string       `json:"mode,omitempty"`
	Version      string       `json:"version,omitempty"`
	Dictation    bool         `json:"dictation,omitempty"` // hello: a dictation model is loaded
	Text         string       `json:"text,omitempty"`
	Seq          *int64       `json:"seq,omitempty"`
	StartMs      *int64       `json:"start_ms,omitempty"`
	EndMs        *int64       `json:"end_ms,omitempty"`
	LatencyMs    *int64       `json:"latency_ms,omitempty"`
	Confidence   float32      `json:"confidence,omitempty"`
	Alternatives []string     `json:"alternatives,omitempty"`
	Code         string       `json:"code,omitempty"`
	Message      string       `json:"message,omitempty"`
	Level        *LevelReport `json:"level,omitempty"` // audio_level
}

// LevelReport is how loud the input was, in dB relative to full scale.
// Problems name what would hurt recognition: "quiet", "clipping",
// "noisy", or "no_speech" when the stretch held no speech to judge the
// level by.
type LevelReport struct {
	PeakDB   float64  `json:"peak_db"`
	SpeechDB float64  `json:"speech_db"`
	NoiseDB  float64  `json:"noise_db"`
	Clipped  float64  `json:"clipped"` // fraction of samples at full scale
	Problems []string `json:"problems,omitempty"`
}

func Int(v int64) *int64 { return &v }

// Grammar is the vocabulary payload of set_vocabulary.
type Grammar = grammar.Grammar

// In is any message from Emacs. set_base carries Base, the user's
// change to the base vocabulary, which later grammars are heard with.
type In struct {
	Type    string              `json:"type"`
	Seq     int64               `json:"seq"`
	Name    string              `json:"name"`
	Grammar Grammar             `json:"grammar"`
	Base    *grammar.BaseChange `json:"base,omitempty"`
}

type Writer struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func NewWriter(w io.Writer) *Writer { return &Writer{enc: json.NewEncoder(w)} }

func (w *Writer) Send(m Out) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.enc.Encode(m)
}

// Read decodes lines from r until EOF. Lines that are not valid JSON are
// passed on as messages of type "invalid"; unknown types and fields are
// left for the caller to ignore.
func Read(r io.Reader, out chan<- In) {
	defer close(out)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m In
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			m = In{Type: "invalid", Name: err.Error()}
		}
		out <- m
	}
}

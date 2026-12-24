// Package recognizer turns audio into whole-utterance command results.
// Each Sherpa-ONNX mode lives in its own file.
package recognizer

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Chris-Peralta/incant/grammar"
)

const Rate = 16000

// Vocabulary is what to listen with: a grammar, or the client's
// grammars listed in Listen heard together, or, Asleep, only the wake
// phrase; and the base it is heard with.
type Vocabulary struct {
	Seq  int64
	Name string
	grammar.Grammar
	Client map[string]grammar.Grammar
	Listen []string
	Asleep bool
	Base   grammar.Base
	Rule   string
	Tags   map[string][]string
}

// key identifies the content of a vocabulary, ignoring Seq and every
// name, so a reused vocabulary reuses its compiled recognizer however
// its grammars are named: a grammar is known by its place among those
// heard. Tags change nothing of what is built, so they are left out. JSON
// writes map keys sorted.
func (v Vocabulary) key() string {
	parts := []any{untagged(v.Grammar), v.Base}
	if v.Asleep {
		parts = []any{"asleep", v.Base}
	} else if len(v.Listen) > 0 {
		heard := v.heard()
		place := func(n string) int { return slices.Index(heard, n) }
		var grammars []any
		for _, n := range heard {
			g := untagged(v.Client[n])
			uses := make([]int, len(g.Uses))
			for i, u := range g.Uses {
				uses[i] = place(u)
			}
			g.Uses = nil
			grammars = append(grammars, []any{g, uses})
		}
		listen := make([]int, len(v.Listen))
		for i, n := range v.Listen {
			listen[i] = place(n)
		}
		parts = []any{listen, grammars, v.Base}
	}
	if v.Rule != "" {
		parts = append(parts, v.Rule, v.Tags)
	}
	b, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// untagged is g without its tags.
func untagged(g grammar.Grammar) grammar.Grammar {
	g.Templates = slices.Clone(g.Templates)
	for i := range g.Templates {
		g.Templates[i].When = nil
	}
	g.Rules = maps.Clone(g.Rules)
	for name, alts := range g.Rules {
		alts = slices.Clone(alts)
		for i := range alts {
			alts[i].When = nil
		}
		g.Rules[name] = alts
	}
	return g
}

// heard are the grammars listened with and those they use, in order.
func (v Vocabulary) heard() []string {
	var out []string
	var add func(string)
	add = func(n string) {
		if slices.Contains(out, n) {
			return
		}
		out = append(out, n)
		for _, u := range v.Client[n].Uses {
			add(u)
		}
	}
	for _, n := range v.Listen {
		add(n)
	}
	return out
}

func (v Vocabulary) matcher() (*grammar.Matcher, error) {
	switch {
	case v.Asleep:
		return grammar.NewAsleep(v.Base)
	case len(v.Listen) > 0:
		return grammar.NewContext(v.Base, v.Client, v.Listen...)
	}
	return grammar.NewMatcher(v.Base, v.Grammar)
}

// taggedMatcher is the matcher of the vocabulary listened with, on
// matching only what the tags that are on allow.
type taggedMatcher struct {
	every, on *grammar.Matcher
	tags      map[string][]string // nil until told
}

func (t *taggedMatcher) set(m *grammar.Matcher) {
	t.every, t.on = m, m
	if t.tags != nil {
		t.on = m.Switched(t.tags)
	}
}

func (t *taggedMatcher) setTags(on map[string][]string) {
	t.tags = on
	if t.every != nil {
		t.set(t.every)
	}
}

// match is how text matches with the tags on, else with every tag, and
// the matcher that matched it.
func (t taggedMatcher) match(text string) (*grammar.Matcher, grammar.Match, bool) {
	if m, ok := t.on.Match(text); ok {
		return t.on, m, true
	}
	m, ok := t.every.Match(text)
	return t.every, m, ok
}

// literalOnly reports whether every template is fixed text, as in the
// wake-only vocabulary, the base's wake phrase being fixed text.
func (v Vocabulary) literalOnly() bool {
	if v.Asleep {
		return true
	}
	templates := slices.Clone(v.Templates)
	for _, n := range v.Listen {
		templates = append(templates, v.Client[n].Templates...)
	}
	for _, t := range templates {
		if strings.ContainsAny(strings.ReplaceAll(t.Text, "<"+grammar.WakeName+">", ""), "<[") {
			return false
		}
	}
	return true
}

type Result struct {
	Text     string
	Final    bool
	Rejected bool
	Seq      int64 // vocabulary the utterance started under
	StartMs  int64
	EndMs    int64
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

// Tagger is implemented by recognizers that prefer what is on, as
// grammar.Matcher's Switched has it, to what is off: every tag is on
// until told. What only something off matches is not rejected, as it may
// be on once its turn comes. It is told on the goroutine that listens,
// and builds nothing.
type Tagger interface {
	SetTags(on map[string][]string)
}

// Builder is implemented by recognizers that build a vocabulary's
// recognizer ahead of listening with it, and say how they got it. Build
// may run on another goroutine while the recognizer listens; Ready says
// whether SetVocabulary would switch to v without building.
type Builder interface {
	Build(v Vocabulary) (Build, error)
	Ready(v Vocabulary) bool
}

// Build is how a vocabulary's recognizer was got: Reused when it was
// built already; else built in Took, from a graph an earlier process
// built when GraphCached. Unspelled are the list entries left out,
// which could never be heard.
type Build struct {
	Reused      bool
	GraphCached bool
	Took        time.Duration
	Unspelled   []Unspelled
}

// Unspelled is a list entry left out of a vocabulary and why: it has no
// words, or the model cannot spell them. Grammar is empty for a
// vocabulary of one grammar.
type Unspelled struct {
	Grammar, List, Entry, Why string
}

// A Speller is a recognizer that is no Builder and tells the list
// entries the vocabulary it was last set to left out.
type Speller interface {
	Unspelled() []Unspelled
}

// Idler is implemented by recognizers that can tell when more silence
// cannot produce a result.
type Idler interface {
	Idle() bool
}

// Config selects a mode and model. Zero values pick defaults.
type Config struct {
	Mode     string // hotwords, kws, ctc or offline
	ModelDir string
	BPEModel string // sentencepiece model, when the model directory lacks bpe.model
	VADModel string // Silero VAD model, for the hotwords, ctc and offline modes
	Int8     bool   // prefer int8 model files
	Threads  int

	// Endpointing for the hotwords, ctc and offline modes.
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

	// When the vocabulary switches, audio replays from the end of the
	// last phrase: where its silence began, and at least SwitchMargin
	// seconds after its last token. A streaming model stamps a token
	// after its sound, so a negative margin starts the replay before the
	// next phrase does.
	SwitchMargin float32

	// FrontEnd processes input before anything hears it, for the ctc, offline and
	// hotwords modes: "highpass", "normalize", both joined by "+", or none.
	FrontEnd string

	// GraphCache is a directory keeping the ctc mode's built graphs
	// across processes, the GraphCacheKeep (default 4) used last; none
	// when empty.
	GraphCache     string
	GraphCacheKeep int

	// Log, when set, says what the recognizer chose that its caller did
	// not. Not part of a config's record.
	Log func(format string, args ...any) `json:"-"`

	// Rule is which rules a graph has: "" every one, "exact" those on,
	// "nofree" all but those off that can start with free text.
	Rule string

	// ahead: the build is of a vocabulary not listened with yet.
	ahead bool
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
		return newASR(cfg, hotwordsEngine, nil)
	case "ctc":
		if s := os.Getenv("SEARCH"); s != "" {
			sh := &searcher{gated: s == "gate"}
			return newASR(cfg, sh.engine, sh.close)
		}
		sh := &sharedCTC{}
		return newASR(cfg, sh.engine, sh.close)
	case "offline":
		return newOffline(cfg)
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

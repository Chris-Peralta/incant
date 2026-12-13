package recognizer

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

// engineFactory builds a streaming recognizer specialised to a vocabulary.
// cached is whether a graph built earlier was used.
type engineFactory func(cfg Config, v Vocabulary, m *grammar.Matcher, tv *tokens.Vocab, dir string) (rec *sherpa.OnlineRecognizer, cached bool, err error)

type asrEngine struct {
	rec     *sherpa.OnlineRecognizer
	matcher *grammar.Matcher
	dir     string
	// early emits a phrase as soon as a partial matches, without waiting
	// for the endpoint. Used for the wake-only vocabulary, so a command
	// spoken right after the wake phrase is not glued onto it.
	early bool
	built Build
}

// asr runs the hotwords and ctc modes, which share streaming, endpointing
// and the final template match.
type asr struct {
	cfg     Config
	factory engineFactory
	tv      *tokens.Vocab
	dir     string
	lock    *os.File // held while dir is in use

	// mu guards engines, warmed and cur, since Build and warming add
	// engines off the goroutine that listens. Warmed engines are kept
	// apart, so they never evict one in use; switching to one moves it
	// to engines.
	mu        sync.Mutex
	engines   *cache[*asrEngine]
	warmed    *cache[*asrEngine]
	warmQueue chan Vocabulary
	warmDone  chan struct{}
	builds    sync.WaitGroup // Build calls running
	closed    bool           // Build refuses once Close began

	cur    *asrEngine
	seq    int64
	stream *sherpa.OnlineStream
	ring   *ring
	dither *ditherer
	front  frontEnd // kept across Restart: it follows the microphone
	vad    *vad
	dict   *dictation // nil without a dictation model

	streamStart int64 // absolute sample where the stream's audio begins
	fed         int64 // samples fed to the stream
	segStart    int64 // stream sample where the current utterance segment begins
	partial     string
	phraseEnd   int64 // absolute sample just after the last emitted phrase
}

// maxEngines keeps every shipped vocabulary built (asleep, awake, code,
// dictation, mixed, mixed-code) with room for a changed runtime slot.
const maxEngines = 8

// maxWarm is how many vocabularies are kept built ahead of use.
const maxWarm = 3

func closeEngine(e *asrEngine) {
	sherpa.DeleteOnlineRecognizer(e.rec)
	os.RemoveAll(e.dir)
}

func newASR(cfg Config, factory engineFactory) (*asr, error) {
	tv, err := loadVocab(cfg)
	if err != nil {
		return nil, err
	}
	front, err := newFrontEnd(cfg.FrontEnd)
	if err != nil {
		return nil, err
	}
	dir, lock, err := workDir()
	if err != nil {
		return nil, err
	}
	v, err := newVAD(cfg.VADModel)
	if err != nil {
		return nil, err
	}
	a := &asr{front: front, cfg: cfg, factory: factory, tv: tv, dir: dir, lock: lock,
		warmed: newCache(maxWarm, closeEngine), warmQueue: make(chan Vocabulary, maxWarm), warmDone: make(chan struct{}),
		ring: newRing(ringSeconds), dither: newDitherer(), vad: v}
	a.engines = newCache(maxEngines, closeEngine)
	a.engines.keep = func(e *asrEngine) bool { return e == a.cur }
	go a.warmLoop()
	if cfg.DictationModel != "" {
		if a.dict, err = newDictation(cfg.DictationModel, cfg.Threads); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// engine returns v's engine, built unless it was.
func (a *asr) engine(v Vocabulary) (*asrEngine, Build, error) {
	k := v.key()
	if e, ok := a.built(k); ok {
		return e, Build{Reused: true}, nil
	}
	e, err := a.build(v, false)
	if err != nil {
		return nil, Build{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if old, ok := a.engines.get(k); ok {
		// Built meanwhile on another goroutine.
		closeEngine(e)
		return old, Build{Reused: true}, nil
	}
	if old, ok := a.warmed.take(k); ok {
		closeEngine(e)
		a.engines.put(k, old)
		return old, Build{Reused: true}, nil
	}
	a.engines.put(k, e)
	return e, e.built, nil
}

// built returns the engine for key k, moving a warmed one to engines.
func (a *asr) built(k string) (*asrEngine, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e, ok := a.engines.get(k); ok {
		return e, true
	}
	if e, ok := a.warmed.take(k); ok {
		a.engines.put(k, e)
		return e, true
	}
	return nil, false
}

func (a *asr) Build(v Vocabulary) (Build, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return Build{}, fmt.Errorf("the recognizer is closed")
	}
	a.builds.Add(1)
	a.mu.Unlock()
	defer a.builds.Done()
	_, b, err := a.engine(v)
	return b, err
}

// has reports whether k's engine is built or warmed.
func (a *asr) has(k string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.engines.values[k]
	if !ok {
		_, ok = a.warmed.values[k]
	}
	return ok
}

// Ready moves a warmed engine to engines, so warming cannot drop it
// before the switch.
func (a *asr) Ready(v Vocabulary) bool {
	_, ok := a.built(v.key())
	return ok
}

// build builds v's engine, at a lower priority when ahead of use.
func (a *asr) build(v Vocabulary, ahead bool) (*asrEngine, error) {
	m, err := v.matcher()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(a.dir, "vocab-")
	if err != nil {
		return nil, err
	}
	start := time.Now()
	cfg := a.cfg
	cfg.ahead = ahead
	rec, cached, err := a.factory(cfg, v, m, a.tv, dir)
	if err != nil {
		return nil, err
	}
	return &asrEngine{rec: rec, matcher: m, dir: dir, early: v.literalOnly(),
		built: Build{GraphCached: cached, Took: time.Since(start)}}, nil
}

// Warm queues building the recognizer for v in the background, unless it
// is built or the queue is full. It never delays recognition.
func (a *asr) Warm(v Vocabulary) {
	if a.has(v.key()) {
		return
	}
	select {
	case a.warmQueue <- v:
	default:
	}
}

func (a *asr) warmLoop() {
	defer close(a.warmDone)
	for v := range a.warmQueue {
		if a.has(v.key()) {
			continue
		}
		// A failed build is reported when the vocabulary is switched to.
		e, err := a.build(v, true)
		if err != nil {
			continue
		}
		k := v.key()
		a.mu.Lock()
		if _, ok := a.engines.values[k]; ok {
			closeEngine(e)
		} else if _, ok := a.warmed.values[k]; ok {
			closeEngine(e)
		} else {
			a.warmed.put(k, e)
		}
		a.mu.Unlock()
	}
}

// SetVocabulary switches to a recognizer built for v and replays buffered
// audio from the end of the last phrase, so speech that followed it is
// decoded under the new vocabulary.
func (a *asr) SetVocabulary(v Vocabulary) error {
	e, _, err := a.engine(v)
	if err != nil {
		return err
	}
	if a.stream != nil {
		sherpa.DeleteOnlineStream(a.stream)
	}
	a.mu.Lock()
	a.cur, a.seq = e, v.Seq
	a.mu.Unlock()
	a.stream = sherpa.NewOnlineStream(e.rec)
	from := a.ring.total
	if a.phraseEnd > 0 && a.phraseEnd < from {
		from = a.phraseEnd
	}
	replay := a.ring.since(max(from, a.ring.total-replayLimit*Rate))
	a.streamStart = a.ring.total - int64(len(replay))
	a.fed, a.segStart, a.partial = 0, 0, ""
	a.phraseEnd = 0
	a.vad.reset()
	_, err = a.feed(replay)
	return err
}

func (a *asr) Accept(samples []float32) ([]Result, error) {
	if a.cur == nil {
		return nil, fmt.Errorf("no vocabulary set")
	}
	samples = a.dither.apply(a.front.apply(samples))
	a.ring.write(samples)
	return a.feed(samples)
}

func (a *asr) feed(samples []float32) ([]Result, error) {
	if len(samples) == 0 {
		return nil, nil
	}
	a.stream.AcceptWaveform(Rate, samples)
	a.fed += int64(len(samples))
	a.vad.accept(samples)
	rec := a.cur.rec
	for rec.IsReady(a.stream) {
		rec.Decode(a.stream)
	}
	res := rec.GetResult(a.stream)
	text := clean(res.Text)
	var out []Result
	if text != "" && text != a.partial {
		out = append(out, Result{Text: text, Seq: a.seq, StartMs: ms(a.uttStart(res)), EndMs: ms(a.streamStart + a.fed)})
	}
	a.partial = text
	if a.cur.early && text != "" {
		if m, ok := a.cur.matcher.Match(text); ok {
			end := a.lastToken(res) + int64(a.cfg.SwitchMargin*Rate)
			out = append(out, Result{Text: m.Text, Final: true, Seq: a.seq, StartMs: ms(a.uttStart(res)), EndMs: ms(end)})
			a.phraseEnd = end
			a.reset()
			return out, nil
		}
	}
	silent := a.vad.silentFor()
	switch {
	case text != "" && silent >= int64(a.cfg.TrailingSilence*Rate):
		r := Result{Text: text, Final: true, Seq: a.seq, StartMs: ms(a.uttStart(res)), EndMs: ms(a.lastToken(res))}
		if m, ok := a.cur.matcher.Match(text); ok {
			r.Text = m.Text
			if len(m.Spans) > 0 && a.dict != nil {
				r.Text, r.Rejected = a.redictate(res, m)
			}
			if !r.Rejected {
				// A token fires near the start of its sound, so the
				// phrase's sound ends where the silence began.
				a.phraseEnd = max(a.lastToken(res)+int64(a.cfg.SwitchMargin*Rate), a.streamStart+a.fed-silent)
			}
		} else {
			r.Rejected = true
		}
		out = append(out, r)
		a.reset()
	case text == "" && silent >= Rate && a.fed-a.segStart > idleReset*Rate:
		// Keep decoder state bounded through long silences.
		a.reset()
	}
	return out, nil
}

// idleReset is how long a stream may run without text before it is reset
// during silence.
const idleReset = 8

func (a *asr) reset() {
	a.cur.rec.Reset(a.stream)
	a.segStart = a.fed
	a.partial = ""
}

// ringSeconds of audio are kept: enough for a long dictation. A vocabulary
// switch replays at most replayLimit seconds of it.
const (
	ringSeconds = 30
	replayLimit = 4
)

// redictate replaces the dictated words of phrase, the graph's guess, by
// the dictation model's transcription of the whole utterance, where the
// words around them line up. The model is more accurate given the whole
// utterance than a cut. Speech whose transcript does not start with the
// words before the dictation, or something close, is not dictation, and
// is rejected. Without that check any speech while awake would be typed,
// since the graph only needs to fake one word. In dictation mode, where
// the whole utterance may be prose, the model's reading wins, even when
// it heard a command. Awake, it wins only with as many commands as the
// graph heard, so that dictation the model hears as a chain runs nothing.
func (a *asr) redictate(res *sherpa.OnlineRecognizerResult, phrase grammar.Match) (string, bool) {
	from := a.uttStart(res) - int64(utteranceLead*Rate)
	text := a.dict.transcribe(a.ring.since(from))
	last := phrase.Spans[len(phrase.Spans)-1][1] == len(strings.Fields(phrase.Text))
	if m, ok := a.cur.matcher.Match(text); ok && last && (phrase.Spans[0][0] == 0 || len(m.Spans) > 0 && len(m.Commands) == len(phrase.Commands)) {
		return m.Text, false
	}
	out, ok := a.cur.matcher.Redictated(phrase, strings.Fields(text))
	if !ok {
		return text, true
	}
	return out, false
}

// utteranceLead is how far before the first token's timestamp dictation
// audio starts, since a CTC token fires after its sound begins.
const utteranceLead = 0.3

// Token timestamps are seconds from the start of the current segment.
func (a *asr) uttStart(res *sherpa.OnlineRecognizerResult) int64 {
	if len(res.Timestamps) == 0 {
		return a.streamStart + a.fed
	}
	return a.streamStart + a.segStart + int64(res.Timestamps[0]*Rate)
}

func (a *asr) lastToken(res *sherpa.OnlineRecognizerResult) int64 {
	if len(res.Timestamps) == 0 {
		return a.streamStart + a.fed
	}
	return a.streamStart + a.segStart + int64(res.Timestamps[len(res.Timestamps)-1]*Rate)
}

func (a *asr) Close() error {
	if a.stream != nil {
		sherpa.DeleteOnlineStream(a.stream)
	}
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	close(a.warmQueue)
	<-a.warmDone
	a.builds.Wait()
	a.warmed.clear()
	a.engines.clear()
	a.vad.close()
	if a.dict != nil {
		a.dict.close()
	}
	defer a.lock.Close()
	return os.RemoveAll(a.dir)
}

func onlineConfig(cfg Config) (sherpa.OnlineRecognizerConfig, error) {
	m, err := modelConfig(cfg)
	if err != nil {
		return sherpa.OnlineRecognizerConfig{}, err
	}
	return sherpa.OnlineRecognizerConfig{
		FeatConfig:     sherpa.FeatureConfig{SampleRate: Rate, FeatureDim: 80},
		ModelConfig:    m,
		DecodingMethod: "greedy_search",
		MaxActivePaths: 4,
		EnableEndpoint: 0, // endpointing is done with the VAD
	}, nil
}

// Idle reports that no utterance is pending and the VAD has heard at
// least the endpoint's trailing silence.
func (a *asr) Idle() bool {
	return a.partial == "" && a.vad.silentFor() >= int64(a.cfg.TrailingSilence*Rate)
}

func (a *asr) Restart() {
	a.ring = newRing(ringSeconds)
	a.dither = newDitherer()
	a.phraseEnd = 0
	a.vad.reset()
}

// clean lowercases recognizer text and drops punctuation, keeping
// apostrophes inside words.
func clean(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'':
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	return grammar.Normalize(b.String())
}

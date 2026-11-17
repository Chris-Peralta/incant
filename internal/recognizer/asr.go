package recognizer

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"unicode"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/tokens"
)

// engineFactory builds a streaming recognizer specialised to a vocabulary.
type engineFactory func(cfg Config, v Vocabulary, m *grammar.Matcher, tv *tokens.Vocab, dir string) (*sherpa.OnlineRecognizer, error)

type asrEngine struct {
	rec     *sherpa.OnlineRecognizer
	matcher *grammar.Matcher
	dir     string
	// early emits a phrase as soon as a partial matches, without waiting
	// for the endpoint. Used for the wake-only vocabulary, so a command
	// spoken right after the wake phrase is not glued onto it.
	early bool
}

// asr runs the hotwords and ctc modes, which share streaming, endpointing
// and the final template match.
type asr struct {
	cfg     Config
	factory engineFactory
	tv      *tokens.Vocab
	dir     string
	lock    *os.File // held while dir is in use
	engines *cache[*asrEngine]

	// Warmed engines are built off the main loop and kept apart, so they
	// never evict an engine in use; switching to one moves it to engines.
	warmMu    sync.Mutex
	warmed    *cache[*asrEngine]
	warmQueue chan Vocabulary
	warmDone  chan struct{}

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
	a := &asr{front: front, cfg: cfg, factory: factory, tv: tv, dir: dir, lock: lock, engines: newCache(maxEngines, closeEngine),
		warmed: newCache(maxWarm, closeEngine), warmQueue: make(chan Vocabulary, maxWarm), warmDone: make(chan struct{}),
		ring: newRing(ringSeconds), dither: newDitherer(), vad: v}
	go a.warmLoop()
	if cfg.DictationModel != "" {
		if a.dict, err = newDictation(cfg.DictationModel, cfg.Threads); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func (a *asr) engine(v Vocabulary) (*asrEngine, error) {
	k := v.key()
	if e, ok := a.engines.get(k); ok {
		return e, nil
	}
	a.warmMu.Lock()
	e, ok := a.warmed.take(k)
	a.warmMu.Unlock()
	if !ok {
		var err error
		if e, err = a.build(v); err != nil {
			return nil, err
		}
	}
	a.engines.put(k, e)
	return e, nil
}

func (a *asr) build(v Vocabulary) (*asrEngine, error) {
	m, err := v.matcher()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(a.dir, "vocab-")
	if err != nil {
		return nil, err
	}
	rec, err := a.factory(a.cfg, v, m, a.tv, dir)
	if err != nil {
		return nil, err
	}
	return &asrEngine{rec: rec, matcher: m, dir: dir, early: v.literalOnly()}, nil
}

// Warm queues building the recognizer for v in the background, unless it
// is built or the queue is full. It never delays recognition.
func (a *asr) Warm(v Vocabulary) {
	if _, ok := a.engines.values[v.key()]; ok {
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
		k := v.key()
		a.warmMu.Lock()
		_, ok := a.warmed.values[k]
		a.warmMu.Unlock()
		if ok {
			continue
		}
		// A failed build is reported when the vocabulary is switched to.
		e, err := a.build(v)
		if err != nil {
			continue
		}
		a.warmMu.Lock()
		if _, ok := a.warmed.values[k]; ok {
			closeEngine(e)
		} else {
			a.warmed.put(k, e)
		}
		a.warmMu.Unlock()
	}
}

// SetVocabulary switches to a recognizer built for v and replays buffered
// audio from the end of the last phrase, so speech that followed it is
// decoded under the new vocabulary.
func (a *asr) SetVocabulary(v Vocabulary) error {
	e, err := a.engine(v)
	if err != nil {
		return err
	}
	if a.stream != nil {
		sherpa.DeleteOnlineStream(a.stream)
	}
	a.cur, a.seq = e, v.Seq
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
			if words, ok := m.Slots[grammar.FreeSlot]; ok && a.dict != nil {
				r.Text, r.Rejected = a.redictate(res, r.Text, words)
			}
			if !r.Rejected {
				a.phraseEnd = a.lastToken(res) + int64(a.cfg.SwitchMargin*Rate)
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
// the dictation model's transcription of the whole utterance, less as many
// leading words as the prefix has. The model is more accurate given the
// whole utterance than a cut. It also checks the prefix: speech whose
// transcript does not start with it, or something close, is not
// dictation, and is rejected. Without that check any speech while awake
// would be typed, since the graph only needs to fake one word. In
// dictation mode, where the whole utterance may be prose, the model's
// reading wins, even when it heard a command.
func (a *asr) redictate(res *sherpa.OnlineRecognizerResult, phrase, words string) (string, bool) {
	prefix := strings.Fields(strings.TrimSuffix(phrase, words))
	from := a.uttStart(res) - int64(utteranceLead*Rate)
	text := a.dict.transcribe(a.ring.since(from))
	if m, ok := a.cur.matcher.Match(text); ok && (m.Slots[grammar.FreeSlot] != "" || len(prefix) == 0) {
		return m.Text, false
	}
	heard := strings.Fields(text)
	if n := len(prefix); n > 0 && len(heard) >= n {
		// "camelfetch": the model ran the formatter into the next word.
		if last, w := prefix[n-1], heard[n-1]; len(w) > len(last) && strings.HasPrefix(w, last) {
			split := append(append([]string{}, heard[:n-1]...), last, w[len(last):])
			heard = append(split, heard[n:]...)
		}
	}
	if len(heard) <= len(prefix) {
		return phrase, true
	}
	for i, w := range prefix {
		if !soundsLike(heard[i], w) {
			return text, true
		}
	}
	return strings.Join(append(prefix, heard[len(prefix):]...), " "), false
}

// soundsLike accepts a transcribed word within a third of its length in
// letter edits of a prefix word, as "zay" for "say" or "titled" for
// "title". Half its length let ordinary speech through as dictation (60
// times in 105 minutes, against none).
func soundsLike(heard, word string) bool {
	return editDistance(heard, word) <= max(1, len(word)/3)
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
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
	close(a.warmQueue)
	<-a.warmDone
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

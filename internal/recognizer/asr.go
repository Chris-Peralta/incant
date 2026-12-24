package recognizer

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

// engineFactory builds a decoder specialised to a vocabulary. cached is
// whether a graph built earlier was used.
type engineFactory func(cfg Config, v Vocabulary, m *grammar.Matcher, tv *tokens.Vocab, dir string) (dec decoder, cached bool, err error)

type asrEngine struct {
	dec decoder
	dir string
	// early emits a phrase as soon as it matches, without waiting for
	// the rest of the utterance. Used for the wake-only vocabulary, so a
	// command spoken right after the wake phrase is not glued onto it.
	early bool
	built Build
}

func (e *asrEngine) reused() Build { return Build{Reused: true, Unspelled: e.built.Unspelled} }

// asr segments audio into utterances for a decoder: the hotwords, ctc
// and offline modes share it. It keeps the front end, the audio ring,
// the endpoint, replay after a vocabulary switch, redictation and the
// built decoders.
type asr struct {
	cfg     Config
	factory engineFactory
	release func() // frees what the factory shares between decoders
	tv      *tokens.Vocab
	spells  bool // decodes against a CTC graph, which needs every word spelled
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
	tagged taggedMatcher // the vocabulary's own: others with other tags share cur
	seq    int64
	stream segment
	out    *results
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
	// carry is what followed the wake phrase in an utterance decoded
	// whole, heard with the vocabulary switched to in answer to the wake
	// phrase: before any more audio, and after the phrase was taken.
	carry *utterance

	v     Vocabulary // as set, without a rule
	full  *asrEngine
	want  string // key of the graph for the tags on, until switched to
	queue chan Vocabulary
	Stats Stats
}

// Stats is what the graphs for the tags on cost.
type Stats struct {
	Switches, ToFull, Late int
	SwitchMs               []float64
	ReplayS                []float64
}

// maxEngines keeps every shipped vocabulary built (asleep, awake, code,
// dictation, mixed, mixed-code) with room for a changed runtime slot.
const maxEngines = 8

// maxWarm is how many vocabularies are kept built ahead of use.
const maxWarm = 3

func closeEngine(e *asrEngine) {
	e.dec.close()
	os.RemoveAll(e.dir)
}

func newASR(cfg Config, factory engineFactory, release func()) (*asr, error) {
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
	a := &asr{front: front, cfg: cfg, factory: factory, release: release, tv: tv, spells: cfg.Mode == "ctc", dir: dir, lock: lock, out: newResults(),
		warmed: newCache(maxWarm, closeEngine), warmQueue: make(chan Vocabulary, maxWarm), warmDone: make(chan struct{}),
		ring: newRing(ringSeconds), dither: newDitherer(), vad: v}
	a.engines = newCache(maxEngines, closeEngine)
	a.engines.keep = func(e *asrEngine) bool { return e == a.cur || e == a.full }
	go a.warmLoop()
	a.queue = make(chan Vocabulary, 1)
	a.builds.Add(1)
	go a.exactLoop()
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
		return e, e.reused(), nil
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
		return old, old.reused(), nil
	}
	if old, ok := a.warmed.take(k); ok {
		closeEngine(e)
		a.engines.put(k, old)
		return old, old.reused(), nil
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
	var tv *tokens.Vocab
	if a.spells {
		tv = a.tv
	}
	v, unspelled, err := v.spelled(tv)
	if err != nil {
		return nil, err
	}
	m, err := v.matcher()
	if err != nil {
		return nil, err
	}
	if v.Rule != "" {
		m = m.Only(v.Tags, v.Rule)
	}
	dir, err := os.MkdirTemp(a.dir, "vocab-")
	if err != nil {
		return nil, err
	}
	start := time.Now()
	cfg := a.cfg
	cfg.ahead = ahead
	dec, cached, err := a.factory(cfg, v, m, a.tv, dir)
	if err != nil {
		return nil, err
	}
	return &asrEngine{dec: dec, dir: dir, early: v.literalOnly(),
		built: Build{GraphCached: cached, Took: time.Since(start), Unspelled: unspelled}}, nil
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
// decoded under the new vocabulary. Decodes begun finish first, as where
// their phrases end decides what replays.
func (a *asr) SetVocabulary(v Vocabulary) error {
	e, _, err := a.engine(v)
	if err != nil {
		return err
	}
	var tv *tokens.Vocab
	if a.spells {
		tv = a.tv
	}
	spelled, _, err := v.spelled(tv)
	if err != nil {
		return err
	}
	m, err := spelled.matcher()
	if err != nil {
		return err
	}
	a.tagged.set(m)
	c := a.carry
	a.out.settle()
	a.carry = nil
	if a.stream != nil {
		a.stream.close()
	}
	a.mu.Lock()
	a.cur, a.seq = e, v.Seq
	a.v, a.full, a.want = v, e, ""
	a.mu.Unlock()
	a.stream = e.dec.newStream()
	if c != nil {
		c.e, c.tagged, c.seq = e, a.tagged, v.Seq
		rs, apply := c.judge(c.h)
		a.out.add(rs...)
		apply()
		a.out.signal()
	}
	from := a.ring.total
	if a.phraseEnd > 0 && a.phraseEnd < from {
		from = a.phraseEnd
	}
	replay := a.ring.since(max(from, a.ring.total-replayLimit*Rate))
	a.streamStart = a.ring.total - int64(len(replay))
	a.fed, a.segStart, a.partial = 0, 0, ""
	a.phraseEnd = 0
	a.vad.reset()
	// What the replay alone gives is not heard.
	kept := len(a.out.queue)
	a.feed(replay)
	a.out.queue = a.out.queue[:kept]
	a.retag()
	return nil
}

func (a *asr) SetTags(on map[string][]string) {
	a.tagged.setTags(on)
	a.retag()
}

// retag listens with the graph for the tags on, or with the full one
// while that is built.
func (a *asr) retag() {
	if g, ok := a.stream.(*searchSegment); ok && len(g.d.g.gates) > 0 {
		t := time.Now()
		g.setTags(a.tagged.tags)
		a.Stats.Switches++
		a.Stats.SwitchMs = append(a.Stats.SwitchMs, float64(time.Since(t).Microseconds())/1000)
		a.Stats.ReplayS = append(a.Stats.ReplayS, 0)
		return
	}
	if a.cfg.Rule == "" || a.full == nil || a.tagged.tags == nil {
		return
	}
	v := a.v
	v.Rule, v.Tags = a.cfg.Rule, a.tagged.tags
	k := v.key()
	if e, ok := a.built(k); ok {
		a.want = ""
		a.switchTo(e)
		return
	}
	a.want = k
	if a.cur != a.full {
		a.Stats.ToFull++
		a.switchTo(a.full)
	}
	select { // only the last tags matter
	case <-a.queue:
	default:
	}
	a.queue <- v
}

func (a *asr) exactLoop() {
	defer a.builds.Done()
	for v := range a.queue {
		e, err := a.build(v, true)
		if err != nil {
			panic(err)
		}
		a.mu.Lock()
		if _, ok := a.engines.values[v.key()]; ok {
			closeEngine(e)
		} else {
			a.engines.put(v.key(), e)
		}
		a.mu.Unlock()
	}
}

// switchTo listens with e, hearing again what was said since the last
// utterance ended.
func (a *asr) switchTo(e *asrEngine) {
	if e == a.cur {
		return
	}
	t := time.Now()
	from := a.ring.total - Rate/4
	if a.partial != "" || a.vad.sinceOnset() >= 0 {
		from = a.streamStart + a.segStart
	}
	a.mu.Lock()
	a.cur = e
	a.mu.Unlock()
	a.stream.close()
	a.stream = e.dec.newStream()
	replay := a.ring.since(max(from, a.ring.total-replayLimit*Rate))
	a.streamStart = a.ring.total - int64(len(replay))
	a.fed, a.segStart, a.partial = 0, 0, ""
	a.vad.reset()
	a.feed(replay)
	a.Stats.Switches++
	a.Stats.SwitchMs = append(a.Stats.SwitchMs, float64(time.Since(t).Microseconds())/1000)
	a.Stats.ReplayS = append(a.Stats.ReplayS, float64(len(replay))/Rate)
}

// CostOf is a's Stats.
func CostOf(r Recognizer) Stats { return r.(*asr).Stats }

func (a *asr) Accept(samples []float32) ([]Result, error) {
	if a.cur == nil {
		return nil, fmt.Errorf("no vocabulary set")
	}
	if a.want != "" && a.partial == "" && a.vad.sinceOnset() < 0 {
		if e, ok := a.built(a.want); ok {
			a.want = ""
			a.Stats.Late++
			a.switchTo(e)
		}
	}
	if len(samples) > 0 {
		a.carry = nil
		samples = a.dither.apply(a.front.apply(samples))
		a.ring.write(samples)
		a.feed(samples)
	}
	return a.out.take(), nil
}

func (a *asr) Done() <-chan struct{} { return a.out.ready }

func (a *asr) Flush() []Result { return a.out.wait() }

func (a *asr) feed(samples []float32) {
	if len(samples) == 0 {
		return
	}
	a.stream.accept(samples)
	a.fed += int64(len(samples))
	a.vad.accept(samples)
	h := a.stream.heard()
	u := a.utterance(0)
	if h.text != "" && h.text != a.partial {
		a.out.add(Result{Text: h.text, Seq: a.seq, StartMs: ms(u.first(h)), EndMs: ms(u.end)})
	}
	a.partial = h.text
	if a.cur.early && h.text != "" {
		if m, ok := a.tagged.on.Match(h.text); ok {
			a.out.add(Result{Text: m.Text, Final: true, Seq: a.seq, StartMs: ms(u.first(h)), EndMs: ms(u.last(h))})
			a.phraseEnd = u.last(h) + int64(a.cfg.SwitchMargin*Rate)
			a.reset()
			return
		}
	}
	silent := a.vad.silentFor()
	spoke := a.spoke()
	switch {
	case spoke && silent >= int64(a.cfg.TrailingSilence*Rate):
		a.endpoint(silent)
	case spoke && !a.cur.dec.partials() && a.fed-a.segStart >= maxSegment*Rate:
		// Speech, or noise heard as speech, that never ends is decoded
		// in parts.
		a.endpoint(silent)
	case !spoke && silent >= Rate && a.fed-a.segStart > idleReset*Rate:
		// Keep decoder state bounded through long silences.
		a.reset()
	}
}

// spoke reports whether the current segment holds speech to decode.
func (a *asr) spoke() bool {
	if a.cur.dec.partials() {
		return a.partial != ""
	}
	return a.vad.spokeWithin(a.fed - a.segStart)
}

// endpoint ends the current segment, silent samples after its speech.
// A decoder without partials decodes it off the audio path, as does
// redictation.
func (a *asr) endpoint(silent int64) {
	u := a.utterance(silent)
	var skip int64
	if since := a.vad.sinceOnset(); since >= 0 && !u.e.dec.partials() {
		// Decoded whole, the silence before the speech is not heard.
		skip = max(a.fed-since-int64(speechLead*Rate)-a.segStart, 0)
		u.start += skip
	}
	decode := a.stream.end(skip, silent)
	a.reset()
	if !u.e.dec.partials() {
		a.out.later(func() ([]Result, func()) { return u.judge(decode()) })
		return
	}
	h := decode()
	if _, m, ok := u.tagged.match(h.text); ok && len(m.Spans) > 0 && a.dict != nil {
		a.out.later(func() ([]Result, func()) { return u.judge(h) })
		return
	}
	rs, apply := u.judge(h)
	a.out.add(rs...)
	apply()
}

// utterance is the current segment, as it stands silent samples after
// its speech, with the audio redictation may need.
func (a *asr) utterance(silent int64) *utterance {
	u := &utterance{a: a, e: a.cur, tagged: a.tagged, seq: a.seq, start: a.streamStart + a.segStart, end: a.streamStart + a.fed, silent: silent}
	if silent > 0 && a.dict != nil {
		// From where the VAD first heard speech, not a token's time, which
		// each model places after its sound by its own delay.
		from := u.start
		if since := a.vad.sinceOnset(); since >= 0 {
			from = a.streamStart + a.fed - since
		}
		u.audio = a.ring.since(max(from-int64(speechLead*Rate), u.start))
		u.audioFrom = a.ring.total - int64(len(u.audio))
	}
	return u
}

// utterance is an ended segment, judged against its vocabulary once
// decoded, on any goroutine. Times are absolute samples.
type utterance struct {
	a          *asr
	e          *asrEngine
	tagged     taggedMatcher // with the tags on when it ended
	seq        int64
	start, end int64
	silent     int64
	audio      []float32  // the speech and what led into it, for redictation
	audioFrom  int64      // where audio starts
	h          hypothesis // set when carried
}

// first is where h's first token fired; without times, the segment's start.
func (u *utterance) first(h hypothesis) int64 {
	if len(h.times) == 0 {
		return u.start
	}
	return u.start + int64(h.times[0]*Rate)
}

// last is where h's last token fired; without times, where silence began.
func (u *utterance) last(h hypothesis) int64 {
	if len(h.times) == 0 {
		return u.end - u.silent
	}
	return u.start + int64(h.times[len(h.times)-1]*Rate)
}

// judge matches h, the utterance's words, returning its result and what
// to apply to the recognizer on the goroutine listening when the result
// is taken. An utterance decoded whole under the wake-only vocabulary
// that starts with the wake phrase gives it, and carries the rest to
// the vocabulary switched to next.
func (u *utterance) judge(h hypothesis) ([]Result, func()) {
	a := u.a
	none := func() {}
	if h.text == "" {
		return nil, none
	}
	r := Result{Text: h.text, Final: true, Seq: u.seq, StartMs: ms(u.first(h)), EndMs: ms(u.last(h))}
	ended := func() {
		// A token fires near the start of its sound, so the phrase's
		// sound ends where the silence began.
		a.phraseEnd = max(u.last(h)+int64(a.cfg.SwitchMargin*Rate), u.end-u.silent)
	}
	matcher, m, ok := u.tagged.match(h.text)
	if !ok && u.e.early {
		if wake, rest, ok := wakePrefix(matcher, h.text); ok {
			r.Text = wake.Text
			// Its words are the model's own, so not redictated.
			carry := *u
			carry.h, carry.audio = hypothesis{text: rest}, nil
			return []Result{r}, func() {
				ended()
				a.carry = &carry
			}
		}
	}
	if !ok {
		r.Rejected = true
		return []Result{r}, none
	}
	r.Text = m.Text
	if len(m.Spans) > 0 && a.dict != nil && u.audio != nil {
		r.Text, r.Rejected = u.redictate(matcher, m, h)
	}
	if r.Rejected {
		return []Result{r}, none
	}
	return []Result{r}, ended
}

// wakePrefix splits text after its first words m matches, when words
// follow them.
func wakePrefix(m *grammar.Matcher, text string) (grammar.Match, string, bool) {
	words := strings.Fields(text)
	for i := 1; i < len(words); i++ {
		if w, ok := m.Match(strings.Join(words[:i], " ")); ok {
			return w, strings.Join(words[i:], " "), true
		}
	}
	return grammar.Match{}, "", false
}

// idleReset is how long a stream may run without text before it is reset
// during silence.
const idleReset = 8

func (a *asr) reset() {
	a.stream.reset()
	a.vad.mark()
	a.segStart = a.fed
	a.partial = ""
}

// speechLead is how far before the VAD first heard speech a segment
// decoded whole starts, as the VAD hears speech after its sound begins.
const speechLead = 0.5

// maxSegment is the most seconds a segment decoded whole may hold: the
// VAD's longest speech, and the audio kept.
const maxSegment = ringSeconds

// ringSeconds of audio are kept: enough for a long dictation. A vocabulary
// switch replays at most replayLimit seconds of it.
const (
	ringSeconds = 30
	replayLimit = 4
)

// tokenDelay is the most seconds a streaming model stamps a phrase's
// first token after its sound begins.
const tokenDelay = 1.0

// speech is the audio redictation hears: from where the VAD first heard
// speech, but no earlier than h's first token allows, so that a sound
// the model heard as nothing does not lead the transcript.
func (u *utterance) speech(h hypothesis) []float32 {
	if len(h.times) == 0 {
		return u.audio
	}
	cut := u.first(h) - int64((tokenDelay+speechLead)*Rate) - u.audioFrom
	return u.audio[min(max(cut, 0), int64(len(u.audio))):]
}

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
func (u *utterance) redictate(matcher *grammar.Matcher, phrase grammar.Match, h hypothesis) (string, bool) {
	text := u.a.dict.transcribe(u.speech(h))
	last := phrase.Spans[len(phrase.Spans)-1][1] == len(strings.Fields(phrase.Text))
	if m, ok := matcher.Match(text); ok && last && (phrase.Spans[0][0] == 0 || len(m.Spans) > 0 && len(m.Commands) == len(phrase.Commands)) {
		return m.Text, false
	}
	out, ok := matcher.Redictated(phrase, strings.Fields(text))
	if !ok {
		return text, true
	}
	return out, false
}

func (a *asr) Close() error {
	a.out.close()
	if a.stream != nil {
		a.stream.close()
	}
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	close(a.warmQueue)
	close(a.queue)
	<-a.warmDone
	a.builds.Wait()
	a.warmed.clear()
	a.engines.clear()
	if a.release != nil {
		a.release()
	}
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

// Idle reports that no utterance is pending or decoding, and the VAD has heard at
// least the endpoint's trailing silence.
func (a *asr) Idle() bool {
	return !a.spoke() && !a.out.busy() && a.vad.silentFor() >= int64(a.cfg.TrailingSilence*Rate)
}

// Restart forgets buffered audio, and the results of what was heard.
func (a *asr) Restart() {
	a.out.wait()
	a.carry = nil
	a.ring = newRing(ringSeconds)
	a.dither = newDitherer()
	a.phraseEnd = 0
	a.vad.reset()
}

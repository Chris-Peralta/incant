package recognizer

import (
	"fmt"
	"os"
	"strings"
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
	engines map[string]*asrEngine

	cur    *asrEngine
	seq    int64
	stream *sherpa.OnlineStream
	ring   *ring
	dither *ditherer
	vad    *vad

	streamStart int64 // absolute sample where the stream's audio begins
	fed         int64 // samples fed to the stream
	segStart    int64 // stream sample where the current utterance segment begins
	partial     string
	phraseEnd   int64 // absolute sample just after the last emitted phrase
}

func newASR(cfg Config, factory engineFactory) (*asr, error) {
	tv, err := loadVocab(cfg)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "voiced-")
	if err != nil {
		return nil, err
	}
	v, err := newVAD(cfg.VADModel)
	if err != nil {
		return nil, err
	}
	return &asr{cfg: cfg, factory: factory, tv: tv, dir: dir, engines: map[string]*asrEngine{}, ring: newRing(4), dither: newDitherer(), vad: v}, nil
}

func (a *asr) engine(v Vocabulary) (*asrEngine, error) {
	k := v.key()
	if e, ok := a.engines[k]; ok {
		return e, nil
	}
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
	e := &asrEngine{rec: rec, matcher: m, early: v.literalOnly()}
	a.engines[k] = e
	return e, nil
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
	replay := a.ring.since(from)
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
	samples = a.dither.apply(samples)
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
			a.phraseEnd = a.lastToken(res) + int64(a.cfg.SwitchMargin*Rate)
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
	for _, e := range a.engines {
		sherpa.DeleteOnlineRecognizer(e.rec)
	}
	a.vad.close()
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

func (a *asr) Restart() {
	a.ring = newRing(4)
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

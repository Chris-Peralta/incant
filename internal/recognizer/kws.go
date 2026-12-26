package recognizer

import (
	"fmt"
	"strings"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

// kws spots the vocabulary's templates expanded into whole phrases, so each
// detection is already a complete command. Vocabularies switch by opening a
// stream with new keywords on the same spotter.
type kws struct {
	cfg     Config
	tv      *tokens.Vocab
	spotter *sherpa.KeywordSpotter
	words   map[string]string // vocabulary key -> keywords string
	left    []Unspelled       // the entries the vocabulary set last left out
	matcher *grammar.Matcher
	seq     int64
	stream  *sherpa.OnlineStream
	ring    *ring
	dither  *ditherer

	streamStart int64
	fed         int64
	phraseEnd   int64
	pausedAt    int64 // nothing before this is heard again
}

func newKWS(cfg Config) (*kws, error) {
	tv, err := loadVocab(cfg)
	if err != nil {
		return nil, err
	}
	m, err := transducerConfig(cfg)
	if err != nil {
		return nil, err
	}
	// The spotter needs some keyword at creation, which every stream hears
	// beside its own: this one is no phrase's, at a threshold no
	// probability reaches.
	const placeholder = "<unk> #2\n"
	c := sherpa.KeywordSpotterConfig{
		FeatConfig:        sherpa.FeatureConfig{SampleRate: Rate, FeatureDim: 80},
		ModelConfig:       m,
		MaxActivePaths:    4,
		KeywordsScore:     orDefault(cfg.KeywordsScore, 1.0),
		KeywordsThreshold: orDefault(cfg.Threshold, 0.25),
		KeywordsBuf:       placeholder,
	}
	c.KeywordsBufSize = len(c.KeywordsBuf)
	sp := sherpa.NewKeywordSpotter(&c)
	if sp == nil {
		return nil, fmt.Errorf("cannot create keyword spotter for %s", cfg.ModelDir)
	}
	return &kws{cfg: cfg, tv: tv, spotter: sp, words: map[string]string{}, ring: newRing(4), dither: newDitherer()}, nil
}

func orDefault(v, d float32) float32 {
	if v == 0 {
		return d
	}
	return v
}

func (k *kws) keywords(v Vocabulary, m *grammar.Matcher) (string, error) {
	key := v.key()
	if s, ok := k.words[key]; ok {
		return s, nil
	}
	var lines []string
	for _, p := range m.Phrases() {
		pieces, err := k.tv.Encode(p)
		if err != nil {
			return "", err
		}
		lines = append(lines, strings.Join(pieces, " ")+" @"+strings.ReplaceAll(p, " ", "_"))
	}
	s := strings.Join(lines, "/")
	k.words[key] = s
	return s, nil
}

func (k *kws) Unspelled() []Unspelled { return k.left }

func (k *kws) SetVocabulary(v Vocabulary) error {
	v, left, err := v.spelled(k.tv)
	if err != nil {
		return err
	}
	m, err := v.matcher()
	if err != nil {
		return err
	}
	words, err := k.keywords(v, m)
	if err != nil {
		return err
	}
	if k.stream != nil {
		sherpa.DeleteOnlineStream(k.stream)
	}
	k.stream = sherpa.NewKeywordStreamWithKeywords(k.spotter, words)
	if k.stream == nil {
		return fmt.Errorf("cannot create keyword stream for vocabulary %q", v.Name)
	}
	k.matcher, k.seq, k.left = m, v.Seq, left
	from := k.ring.total
	if k.phraseEnd > 0 && k.phraseEnd < from {
		from = k.phraseEnd
	}
	replay := k.ring.since(max(from, k.pausedAt))
	k.streamStart = k.ring.total - int64(len(replay))
	k.fed, k.phraseEnd = 0, 0
	_, err = k.feed(replay)
	return err
}

func (k *kws) Accept(samples []float32) ([]Result, error) {
	if k.stream == nil {
		return nil, fmt.Errorf("no vocabulary set")
	}
	samples = k.dither.apply(samples)
	k.ring.write(samples)
	return k.feed(samples)
}

func (k *kws) feed(samples []float32) ([]Result, error) {
	if len(samples) == 0 {
		return nil, nil
	}
	k.stream.AcceptWaveform(Rate, samples)
	k.fed += int64(len(samples))
	var out []Result
	for k.spotter.IsReady(k.stream) {
		k.spotter.Decode(k.stream)
		r := k.spotter.GetResult(k.stream)
		if r.Keyword == "" {
			continue
		}
		k.spotter.Reset(k.stream)
		text := strings.ReplaceAll(r.Keyword, "_", " ")
		end := k.streamStart + k.fed
		res := Result{Text: text, Final: true, Seq: k.seq, StartMs: ms(end), EndMs: ms(end)}
		if _, ok := k.matcher.Match(text); !ok {
			res.Rejected = true
		} else {
			k.phraseEnd = end
		}
		out = append(out, res)
	}
	return out, nil
}

func (k *kws) Close() error {
	if k.stream != nil {
		sherpa.DeleteOnlineStream(k.stream)
	}
	sherpa.DeleteKeywordSpotter(k.spotter)
	return nil
}

func (k *kws) Restart() {
	k.ring = newRing(4)
	k.dither = newDitherer()
	k.phraseEnd, k.pausedAt = 0, 0
}

func (k *kws) Paused() {
	k.pausedAt = k.ring.total
	if k.stream != nil {
		k.spotter.Reset(k.stream)
	}
}

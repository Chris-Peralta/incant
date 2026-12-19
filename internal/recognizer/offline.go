package recognizer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

// offlineModel fills in the files of the non-streaming model in dir: a
// transducer (such as Parakeet), or Moonshine in either of its layouts.
func offlineModel(dir string, threads int, int8 bool) (m sherpa.OfflineModelConfig, transducer bool, err error) {
	m = sherpa.OfflineModelConfig{Tokens: filepath.Join(dir, "tokens.txt"), NumThreads: threads, Provider: "cpu"}
	type file struct {
		dst  *string
		name string
	}
	files := func(fs ...file) error {
		for _, f := range fs {
			if *f.dst, err = pick(dir, f.name, int8); err != nil {
				return err
			}
		}
		return nil
	}
	switch t, mo := &m.Transducer, &m.Moonshine; {
	case hasPrefix(dir, "joiner"):
		return m, true, files(file{&t.Encoder, "encoder"}, file{&t.Decoder, "decoder"}, file{&t.Joiner, "joiner"})
	case hasPrefix(dir, "preprocess"):
		return m, false, files(file{&mo.Preprocessor, "preprocess"}, file{&mo.Encoder, "encode"},
			file{&mo.UncachedDecoder, "uncached_decode"}, file{&mo.CachedDecoder, "cached_decode"})
	case exists(filepath.Join(dir, "decoder_model_merged.ort")):
		mo.Encoder, mo.MergedDecoder = filepath.Join(dir, "encoder_model.ort"), filepath.Join(dir, "decoder_model_merged.ort")
		return m, false, nil
	}
	return m, false, fmt.Errorf("%s: not a transducer or Moonshine model", dir)
}

// offlineEngines decodes each endpointed utterance whole, with a
// non-streaming model. A transducer whose tokenizer is known hears the
// vocabulary's words as hotwords, needing a recognizer per vocabulary;
// other models decode freely, with one recognizer for every vocabulary.
// Either way the words must then match a template, as in the hotwords
// mode.
type offlineEngines struct {
	cfg      Config
	model    sherpa.OfflineModelConfig
	hotwords bool

	mu   sync.Mutex
	free *sherpa.OfflineRecognizer
}

func newOfflineEngines(cfg Config, tv *tokens.Vocab) (*offlineEngines, error) {
	m, transducer, err := offlineModel(cfg.ModelDir, cfg.Threads, cfg.Int8)
	if err != nil {
		return nil, err
	}
	o := &offlineEngines{cfg: cfg, model: m, hotwords: transducer && tv.Exact}
	if transducer && !tv.Exact && cfg.Log != nil {
		cfg.Log("the offline mode decodes %s freely: without its sentencepiece model (bpe.model, or -bpe-model) hotwords would be split unlike the model splits them", cfg.ModelDir)
	}
	return o, nil
}

func (o *offlineEngines) build(cfg Config, v Vocabulary, m *grammar.Matcher, tv *tokens.Vocab, dir string) (decoder, bool, error) {
	if !o.hotwords {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.free == nil {
			c := o.config()
			if o.free = sherpa.NewOfflineRecognizer(&c); o.free == nil {
				return nil, false, fmt.Errorf("cannot load %s", cfg.ModelDir)
			}
		}
		return offline{rec: o.free, shared: true}, false, nil
	}
	c := o.config()
	c.ModelConfig.ModelingUnit = "bpe"
	c.ModelConfig.BpeVocab = filepath.Join(dir, "bpe.vocab")
	if err := tv.WriteSentencepieceVocab(c.ModelConfig.BpeVocab); err != nil {
		return nil, false, err
	}
	var lines []string
	for _, w := range m.Words() {
		lines = append(lines, tv.Case(w))
	}
	c.HotwordsFile = filepath.Join(dir, "hotwords.txt")
	if err := os.WriteFile(c.HotwordsFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return nil, false, err
	}
	c.DecodingMethod, c.MaxActivePaths = "modified_beam_search", 4
	c.HotwordsScore = cfg.HotwordsScore
	if c.HotwordsScore == 0 {
		c.HotwordsScore = 1.5
	}
	rec := sherpa.NewOfflineRecognizer(&c)
	if rec == nil {
		return nil, false, fmt.Errorf("cannot load %s", cfg.ModelDir)
	}
	return offline{rec: rec}, false, nil
}

func (o *offlineEngines) config() sherpa.OfflineRecognizerConfig {
	return sherpa.OfflineRecognizerConfig{
		FeatConfig:     sherpa.FeatureConfig{SampleRate: Rate, FeatureDim: 80},
		ModelConfig:    o.model,
		DecodingMethod: "greedy_search",
	}
}

func (o *offlineEngines) release() {
	if o.free != nil {
		sherpa.DeleteOfflineRecognizer(o.free)
	}
}

// offline decodes a segment only once it ends.
type offline struct {
	rec    *sherpa.OfflineRecognizer
	shared bool // with other vocabularies, so not closed with one
}

func (o offline) newStream() segment { return &offlineSegment{rec: o.rec} }
func (offline) partials() bool       { return false }

func (o offline) close() {
	if !o.shared {
		sherpa.DeleteOfflineRecognizer(o.rec)
	}
}

type offlineSegment struct {
	rec   *sherpa.OfflineRecognizer
	audio []float32
}

func (s *offlineSegment) accept(samples []float32) { s.audio = append(s.audio, samples...) }
func (s *offlineSegment) heard() hypothesis        { return hypothesis{} }

// end decodes the segment from skip samples in up to offlineTail seconds
// into the silence that ended it: a model given the whole silence may
// hear words in it.
func (s *offlineSegment) end(skip, silent int64) func() hypothesis {
	keep := max(int64(len(s.audio))-silent+int64(offlineTail*Rate), 0)
	audio, rec := s.audio[min(skip, keep):min(keep, int64(len(s.audio)))], s.rec
	return func() hypothesis {
		st := sherpa.NewOfflineStream(rec)
		defer sherpa.DeleteOfflineStream(st)
		st.AcceptWaveform(Rate, audio)
		rec.Decode(st)
		res := st.GetResult()
		return hypothesis{text: grammar.Normalize(res.Text), times: res.Timestamps}
	}
}

const offlineTail = 0.1

func (s *offlineSegment) reset() { s.audio = nil }
func (s *offlineSegment) close() {}

func newOffline(cfg Config) (Recognizer, error) {
	tv, err := loadVocab(cfg)
	if err != nil {
		return nil, err
	}
	o, err := newOfflineEngines(cfg, tv)
	if err != nil {
		return nil, err
	}
	return newASR(cfg, o.build, o.release)
}

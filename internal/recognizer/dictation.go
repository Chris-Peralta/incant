package recognizer

import (
	"fmt"
	"path/filepath"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
)

// dictation transcribes dictated speech with a non-streaming model that,
// unlike the command graph, knows English words.
type dictation struct {
	rec *sherpa.OfflineRecognizer
}

// newDictation loads a NeMo transducer (Parakeet) or a Moonshine model
// from dir, whichever its files are.
func newDictation(dir string, threads int) (*dictation, error) {
	m := sherpa.OfflineModelConfig{
		Tokens:     filepath.Join(dir, "tokens.txt"),
		NumThreads: threads,
		Provider:   "cpu",
	}
	var err error
	switch {
	case hasPrefix(dir, "joiner"):
		t := &m.Transducer
		if t.Encoder, err = pick(dir, "encoder", true); err != nil {
			return nil, err
		}
		if t.Decoder, err = pick(dir, "decoder", true); err != nil {
			return nil, err
		}
		if t.Joiner, err = pick(dir, "joiner", true); err != nil {
			return nil, err
		}
		m.ModelType = "nemo_transducer"
	case hasPrefix(dir, "preprocess"):
		mo := &m.Moonshine
		for _, f := range []struct {
			dst  *string
			name string
		}{{&mo.Preprocessor, "preprocess"}, {&mo.Encoder, "encode"}, {&mo.UncachedDecoder, "uncached_decode"}, {&mo.CachedDecoder, "cached_decode"}} {
			if *f.dst, err = pick(dir, f.name, true); err != nil {
				return nil, err
			}
		}
	default:
		return nil, fmt.Errorf("%s: not a Parakeet or Moonshine model", dir)
	}
	rec := sherpa.NewOfflineRecognizer(&sherpa.OfflineRecognizerConfig{
		FeatConfig:     sherpa.FeatureConfig{SampleRate: Rate, FeatureDim: 80},
		ModelConfig:    m,
		DecodingMethod: "greedy_search",
	})
	if rec == nil {
		return nil, fmt.Errorf("cannot load dictation model %s", dir)
	}
	return &dictation{rec: rec}, nil
}

func (d *dictation) transcribe(samples []float32) string {
	s := sherpa.NewOfflineStream(d.rec)
	defer sherpa.DeleteOfflineStream(s)
	s.AcceptWaveform(Rate, samples)
	d.rec.Decode(s)
	return clean(s.GetResult().Text)
}

func (d *dictation) close() { sherpa.DeleteOfflineRecognizer(d.rec) }

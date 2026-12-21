package recognizer

import (
	"fmt"

	"github.com/Chris-Peralta/incant/grammar"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// dictation transcribes dictated speech with a non-streaming model that,
// unlike the command graph, knows English words.
type dictation struct {
	rec *sherpa.OfflineRecognizer
}

// newDictation loads a NeMo transducer (Parakeet) or a Moonshine model
// from dir, whichever its files are.
func newDictation(dir string, threads int) (*dictation, error) {
	m, kind, err := offlineModel(dir, threads, true)
	if err != nil {
		return nil, err
	}
	switch kind {
	case offlineTransducer:
		m.ModelType = "nemo_transducer"
	case offlineCtc:
		return nil, fmt.Errorf("%s: a CTC model is not a dictation model", dir)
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
	return grammar.Normalize(s.GetResult().Text)
}

func (d *dictation) close() { sherpa.DeleteOfflineRecognizer(d.rec) }

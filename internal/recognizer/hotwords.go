package recognizer

import (
	"fmt"
	"path/filepath"
	"strings"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

// hotwordsEngine decodes open-vocabulary with every vocabulary word boosted.
// The final text still has to match a template exactly.
func hotwordsEngine(cfg Config, v Vocabulary, m *grammar.Matcher, tv *tokens.Vocab, dir string) (*sherpa.OnlineRecognizer, bool, error) {
	c, err := onlineConfig(cfg)
	if err != nil {
		return nil, false, err
	}
	if c.ModelConfig.Transducer.Encoder == "" {
		return nil, false, fmt.Errorf("hotwords need a transducer model, %s is not one", cfg.ModelDir)
	}
	vocabFile := filepath.Join(dir, "bpe.vocab")
	if err := tv.WriteSentencepieceVocab(vocabFile); err != nil {
		return nil, false, err
	}
	var lines []string
	for _, w := range m.Words() {
		lines = append(lines, tv.Case(w))
	}
	c.DecodingMethod = "modified_beam_search"
	c.ModelConfig.ModelingUnit = "bpe"
	c.ModelConfig.BpeVocab = vocabFile
	c.HotwordsBuf = strings.Join(lines, "\n") + "\n"
	c.HotwordsBufSize = len(c.HotwordsBuf)
	c.HotwordsScore = cfg.HotwordsScore
	if c.HotwordsScore == 0 {
		c.HotwordsScore = 1.5
	}
	rec := sherpa.NewOnlineRecognizer(&c)
	if rec == nil {
		return nil, false, fmt.Errorf("cannot create recognizer for %s", cfg.ModelDir)
	}
	return rec, false, nil
}

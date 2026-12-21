package recognizer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/Chris-Peralta/incant/internal/tokens"
)

// pick returns the one file in dir matching prefix*.onnx, preferring the
// int8 variant when int8 is set and the float one otherwise.
func pick(dir, prefix string, int8 bool) (string, error) {
	all, _ := filepath.Glob(filepath.Join(dir, prefix+"*.onnx"))
	var plain, quant []string
	for _, f := range all {
		if strings.Contains(filepath.Base(f), ".int8.") {
			quant = append(quant, f)
		} else {
			plain = append(plain, f)
		}
	}
	first, second := plain, quant
	if int8 {
		first, second = quant, plain
	}
	for _, c := range [][]string{first, second} {
		if len(c) == 1 {
			return c[0], nil
		}
	}
	return "", fmt.Errorf("no single %s*.onnx in %s", prefix, dir)
}

// modelConfig fills in the model files found in cfg.ModelDir.
func modelConfig(cfg Config) (sherpa.OnlineModelConfig, error) {
	m := sherpa.OnlineModelConfig{
		Tokens:     filepath.Join(cfg.ModelDir, "tokens.txt"),
		NumThreads: cfg.Threads,
		Provider:   "cpu",
	}
	if _, err := os.Stat(filepath.Join(cfg.ModelDir, "encoder.onnx")); err == nil || hasPrefix(cfg.ModelDir, "encoder") {
		var err error
		t := &m.Transducer
		if t.Encoder, err = pick(cfg.ModelDir, "encoder", cfg.Int8); err != nil {
			return m, err
		}
		if t.Decoder, err = pick(cfg.ModelDir, "decoder", cfg.Int8); err != nil {
			return m, err
		}
		if t.Joiner, err = pick(cfg.ModelDir, "joiner", cfg.Int8); err != nil {
			return m, err
		}
		return m, nil
	}
	if hasPrefix(cfg.ModelDir, "ctc") {
		// An icefall streaming Zipformer CTC model.
		model, err := pick(cfg.ModelDir, "ctc", cfg.Int8)
		m.Zipformer2Ctc.Model = model
		return m, err
	}
	model, err := pick(cfg.ModelDir, "model", true)
	if err != nil {
		return m, err
	}
	m.NemoCtc.Model = model
	return m, nil
}

func hasPrefix(dir, prefix string) bool {
	all, _ := filepath.Glob(filepath.Join(dir, prefix+"*.onnx"))
	return len(all) > 0
}

func loadVocab(cfg Config) (*tokens.Vocab, error) {
	spm := cfg.BPEModel
	if spm == "" {
		if p := filepath.Join(cfg.ModelDir, "bpe.model"); exists(p) {
			spm = p
		}
	}
	return tokens.Load(filepath.Join(cfg.ModelDir, "tokens.txt"), spm)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

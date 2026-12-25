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

// transducerConfig fills in the files of the transducer in cfg.ModelDir.
func transducerConfig(cfg Config) (sherpa.OnlineModelConfig, error) {
	m := sherpa.OnlineModelConfig{
		Tokens:     filepath.Join(cfg.ModelDir, "tokens.txt"),
		NumThreads: cfg.Threads,
		Provider:   "cpu",
	}
	t := &m.Transducer
	for dst, name := range map[*string]string{&t.Encoder: "encoder", &t.Decoder: "decoder", &t.Joiner: "joiner"} {
		var err error
		if *dst, err = pick(cfg.ModelDir, name, cfg.Int8); err != nil {
			return m, fmt.Errorf("the %s mode needs a transducer model: %w", cfg.Mode, err)
		}
	}
	return m, nil
}

// CTCModel is the file of the CTC model in dir.
func CTCModel(dir string, int8 bool) (string, error) { return pick(dir, "model", int8) }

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

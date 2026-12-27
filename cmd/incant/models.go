package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Chris-Peralta/incant/internal/recognizer"
	"github.com/Chris-Peralta/incant/internal/scorer"
)

// vadName is the VAD's file, which every command mode needs.
const vadName = "silero_vad.onnx"

// checked are the models measured with commands, dictation or the wake
// phrase.
var checked = append([]string{
	"sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000",
	"sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8",
	"sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01",
	"sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms",
	"sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8",
}, offlineChecked...)

// offlineChecked are the offline mode's checked models, which its
// compatibility checks decode with.
var offlineChecked = []string{
	"sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8",
	"sherpa-onnx-moonshine-tiny-en-quantized-2026-02-27",
}

// commandModes are the modes a user may set a command model to run.
var commandModes = []string{"ctc", "hotwords", "offline"}

// model is a directory in a models directory, or the VAD's file.
type model struct {
	name, path string
	// layout is what its files are: ctc, transducer, moonshine, kws,
	// vad or unknown.
	layout string
	// modes are those its layout may run; mode the one its name picks,
	// if it does.
	modes []string
	mode  string
	size  int64
	why   error // it is no CTC model Incant can run, if it looks like one
}

// layoutFiles name what a layout needs, for a refusal.
var layoutFiles = map[string]string{
	"ctc":        "model*.onnx of a NeMo CTC model, and tokens.txt",
	"transducer": "encoder*.onnx, decoder*.onnx, joiner*.onnx and tokens.txt",
	"moonshine":  "preprocess*.onnx, encode*.onnx, uncached_decode*.onnx, cached_decode*.onnx and tokens.txt, or encoder_model.ort, decoder_model_merged.ort and tokens.txt",
}

func readModel(path string) model {
	m := model{name: filepath.Base(path), path: path, layout: "unknown"}
	info, err := os.Stat(path)
	if err != nil {
		return m
	}
	m.size = diskSize(path)
	if !info.IsDir() {
		if m.name == vadName {
			m.layout = "vad"
		}
		return m
	}
	has := func(prefix string) bool {
		all, _ := filepath.Glob(filepath.Join(path, prefix+"*.onnx"))
		return len(all) > 0
	}
	file := func(name string) bool { return exists(filepath.Join(path, name)) }
	lower := strings.ToLower(m.name)
	streaming := strings.Contains(lower, "streaming") && !strings.Contains(lower, "non-streaming")
	switch {
	case !file("tokens.txt"):
	case strings.Contains(lower, "kws"):
		m.layout, m.modes = "kws", []string{"kws"}
	case has("encoder") && has("decoder") && has("joiner"):
		m.layout, m.modes = "transducer", []string{"hotwords", "offline", "dictation"}
	case has("preprocess") && has("encode") && has("uncached_decode") && has("cached_decode"),
		file("encoder_model.ort") && file("decoder_model_merged.ort"):
		m.layout, m.modes = "moonshine", []string{"offline", "dictation"}
	case has("model"):
		p, err := recognizer.CTCModel(path, true)
		if err == nil {
			_, err = scorer.Describe(p)
		}
		if err != nil {
			m.why = err
		} else {
			m.layout, m.modes = "ctc", []string{"ctc"}
		}
	}
	switch {
	case len(m.modes) == 1:
		m.mode = m.modes[0]
	case slices.Contains(offlineChecked, m.name):
		m.mode = "offline"
	case m.layout == "transducer" && strings.Contains(lower, "parakeet"):
		m.mode = "dictation"
	case m.layout == "transducer" && streaming:
		m.mode = "hotwords"
	}
	return m
}

func diskSize(path string) int64 {
	var n int64
	filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// commandMode is the mode m runs as a command model: mode when given,
// else the one its name or layout picks.
func (m model) commandMode(mode string) (string, error) {
	if m.layout == "unknown" || m.layout == "vad" {
		why := ""
		if m.why != nil {
			why = fmt.Sprintf(" (%v)", m.why)
		}
		return "", fmt.Errorf("incant %s has no mode for %s, which a newer Incant may run%s: a command model has %s; a transducer (%s) or Moonshine (%s)",
			version, m.path, why, layoutFiles["ctc"], layoutFiles["transducer"], layoutFiles["moonshine"])
	}
	can := slices.DeleteFunc(slices.Clone(m.modes), func(s string) bool { return !slices.Contains(commandModes, s) })
	switch {
	case mode != "" && !slices.Contains(can, mode):
		if len(can) == 0 {
			return "", fmt.Errorf("%s cannot be a command model", m.name)
		}
		return "", fmt.Errorf("%s cannot run the %s mode, only %s", m.name, mode, strings.Join(can, " or "))
	case mode != "":
		return mode, nil
	case slices.Contains(can, m.mode):
		return m.mode, nil
	case len(can) == 1:
		return can[0], nil
	case len(can) == 0:
		return "", fmt.Errorf("%s cannot be a command model", m.name)
	}
	return "", fmt.Errorf("%s may run %s: choose with -mode", m.name, strings.Join(can, " or "))
}

// fitsDictation says why m cannot be the dictation model, or nil.
func (m model) fitsDictation() error {
	if !slices.Contains(m.modes, "dictation") {
		return fmt.Errorf("%s cannot be the dictation model: it is a transducer (%s) or Moonshine (%s)",
			m.name, layoutFiles["transducer"], layoutFiles["moonshine"])
	}
	return nil
}

// hearsCommands says m may be the command model.
func (m model) hearsCommands() bool {
	return slices.ContainsFunc(m.modes, func(mode string) bool { return slices.Contains(commandModes, mode) })
}

// fitsWake says why m cannot hear the wake phrase, or nil.
func (m model) fitsWake() error {
	if m.layout != "kws" {
		return fmt.Errorf("%s cannot be the wake model: it is a keyword spotting model of Sherpa-ONNX's kws-models release (incant model search kws lists them)", m.name)
	}
	return nil
}

// installedModels are the models in each models directory, the one
// beside the binary first.
func installedModels() map[string][]model {
	out := map[string][]model{}
	for _, dir := range modelsDirs() {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") || (!e.IsDir() && e.Name() != vadName) {
				continue
			}
			out[dir] = append(out[dir], readModel(filepath.Join(dir, e.Name())))
		}
	}
	return out
}

// installed is the model named in a models directory, or false.
func installed(name string) (model, bool) {
	p := modelPath(name)
	if !exists(p) {
		return model{}, false
	}
	return readModel(p), true
}

// choice is what the config chooses: the command model, its mode, the
// dictation model and the wake model, each empty when none is set.
type choice struct{ model, mode, dictation, wake string }

// none, set as the dictation or wake model, keeps incant model add from
// setting one.
const none = "none"

func (c config) chosen() choice {
	ch := choice{model: c.Model, mode: c.Mode, dictation: c.Dictation, wake: c.Wake}
	// Configs saved before the ctc mode ran every CTC model say offline.
	if ch.model != "" && ch.mode == "offline" && readModel(modelPath(ch.model)).layout == "ctc" {
		ch.mode = "ctc"
	}
	if ch.dictation == none {
		ch.dictation = ""
	}
	if ch.wake == none {
		ch.wake = ""
	}
	return ch
}

// noModel is the error of a command model not chosen or not installed.
func noModel(name string) error {
	if name == "" {
		return fmt.Errorf("you have not chosen a command model. To see what is installed: incant model list. To download one: incant model add NAME")
	}
	return fmt.Errorf("the command model %s is not installed: run incant model add %s", name, name)
}

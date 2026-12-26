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

// The models chosen when the config names none, if installed: the
// command model that measured best, the dictation model, and the
// keyword spotting model that hears the wake phrase.
const (
	defaultModel     = "sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000"
	defaultMode      = "ctc"
	defaultDictation = "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8"
	defaultWake      = "sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01"
	vadName          = "silero_vad.onnx"
)

// checked are the models measured with commands, dictation or the wake
// phrase.
var checked = append([]string{
	defaultModel, defaultDictation, defaultWake,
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

// choice is what the config chooses, or the defaults where it names
// none: the command model, its mode, the dictation model and the wake
// model, these two empty when set to none, or not set nor installed.
type choice struct{ model, mode, dictation, wake string }

// none, set as the dictation or wake model, keeps the default from being
// chosen.
const none = "none"

func (c config) chosen() choice {
	ch := choice{model: c.Model, mode: c.Mode, dictation: c.Dictation, wake: c.Wake}
	if ch.model == "" {
		ch.model, ch.mode = defaultModel, defaultMode
	}
	// Configs saved before the ctc mode ran every CTC model say offline.
	if ch.mode == "offline" && readModel(modelPath(ch.model)).layout == "ctc" {
		ch.mode = "ctc"
	}
	if ch.dictation == "" && exists(modelPath(defaultDictation)) {
		ch.dictation = defaultDictation
	}
	if ch.wake == "" && exists(modelPath(defaultWake)) {
		ch.wake = defaultWake
	}
	if ch.dictation == none {
		ch.dictation = ""
	}
	if ch.wake == none {
		ch.wake = ""
	}
	return ch
}

// pinned are the SHA-256s of the files the README has users add, which
// no release or mirror can change.
var pinned = map[string]string{
	defaultModel + ".tar.bz2":     "c3305c7f9ca024ede34c091dba69a2970152553af49c68035f72a942bbfbe645",
	defaultDictation + ".tar.bz2": "32138e576b4f074155bb3c51f3a7c242c741948b5fce2c6e670cfbf43ccd4775",
	defaultWake + ".tar.bz2":      "f170013b4716e41b62b9bfd809687c207cef798ef9bc6534d524e17af9b6561a",
	vadName:                       "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6",
}

// noModel is the error of a command model not installed.
func noModel(name string) error {
	return fmt.Errorf("the command model %s is not installed: run incant model add %s", name, name)
}

package main

import (
	"fmt"
	"math"

	"github.com/Chris-Peralta/incant/internal/recognizer"
	"github.com/Chris-Peralta/incant/internal/scorer"
)

const (
	// offlineSilence is Talon's default voice activity timeout.
	offlineSilence = 0.3
	// streamingSilence is for a streaming model whose file does not say
	// how much audio it takes at a time.
	streamingSilence = 0.9
	// windowMargin is measured: the silence past a streaming model's
	// window that lets it finish the last word.
	windowMargin = 0.25
)

// streams says whether the model in dir hears audio as it arrives in this
// mode, and the seconds it takes at a time, 0 if unknown.
func streams(mode, dir string) (window float64, streaming bool) {
	switch mode {
	case "hotwords":
		return 0, true
	case "ctc":
		file, err := recognizer.CTCModel(dir, true)
		if err != nil {
			return 0, true
		}
		info, err := scorer.Describe(file)
		if err != nil {
			return 0, true
		}
		return info.WindowSeconds, info.Streaming
	}
	return 0, false
}

// silenceNeeded is the seconds of trailing silence the model in dir needs
// to hear the ends of commands in this mode.
func silenceNeeded(mode, dir string) float64 {
	window, streaming := streams(mode, dir)
	switch {
	case !streaming:
		return offlineSilence
	case window == 0:
		return streamingSilence
	}
	return math.Round((window+windowMargin)*100) / 100
}

// trailingSilence is the flag's, else what the model needs.
func (o *options) trailingSilence(mode, dir string) float64 {
	if o.silence != nil {
		return *o.silence
	}
	return silenceNeeded(mode, dir)
}

// shortSilence warns that the flag ends utterances too soon for a
// streaming model, or is "".
func (o *options) shortSilence(mode, dir string) string {
	if _, streaming := streams(mode, dir); !streaming {
		return ""
	}
	silence, need := o.trailingSilence(mode, dir), silenceNeeded(mode, dir)
	if silence >= need {
		return ""
	}
	return fmt.Sprintf("this is a streaming model, and the trailing silence is %g s. A streaming model needs more trailing silence, try %g", silence, need)
}

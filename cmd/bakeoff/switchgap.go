package main

import (
	"fmt"
	"math/rand"

	"github.com/Chris-Peralta/incant/internal/wav"
	"github.com/Chris-Peralta/incant/testset"
)

var gaps = []int{150, 300}

const leadSilence = 0.3 // matches testaudio

// switchGapJobs joins a clean wake-phrase clip and a clean command clip by
// the same voice, with the command starting a short gap after the wake
// phrase ends. A mode passes when it recognizes the command after waking.
func switchGapJobs() ([]job, error) {
	clips, err := manifest("commands-tts")
	if err != nil {
		return nil, err
	}
	var wakes []testset.Clip
	commands := map[string][]testset.Clip{}
	for _, c := range clips {
		if c.Condition != "clean" {
			continue
		}
		if c.Vocabulary == "asleep" {
			wakes = append(wakes, c)
		} else if len(c.Text) > 6 { // not the shortest commands
			commands[c.Speaker] = append(commands[c.Speaker], c)
		}
	}
	r := rand.New(rand.NewSource(7))
	var jobs []job
	for _, w := range wakes {
		pool := commands[w.Speaker]
		if len(pool) == 0 {
			continue
		}
		cmd := pool[r.Intn(len(pool))]
		wa, err := wav.Read(w.Path)
		if err != nil {
			return nil, err
		}
		ca, err := wav.Read(cmd.Path)
		if err != nil {
			return nil, err
		}
		for _, gap := range gaps {
			s := append([]float32{}, wa.Samples[:int(w.SpeechEnd*wav.Rate)]...)
			s = append(s, make([]float32, gap*wav.Rate/1000)...)
			s = append(s, ca.Samples[int(leadSilence*wav.Rate):]...)
			c := w
			c.Set = "switch-gap"
			c.Path = fmt.Sprintf("%s+%d+%s", w.Path, gap, cmd.Path)
			c.Duration = float64(len(s)) / wav.Rate
			jobs = append(jobs, job{clip: c, vocab: "asleep:" + w.Text, samples: s, command: cmd.Text, gapMs: gap})
		}
	}
	return jobs, nil
}

package main

import (
	"fmt"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"voxmacs/helper/internal/testset"
	"voxmacs/helper/internal/wav"
)

const (
	librispeechHours = 24.0
	commandWords     = 7200
	streamMinutes    = 10.0
)

// buildNegatives writes long streams of audio that contain no command:
// continuous LibriSpeech speech, isolated Speech Commands words outside
// the vocabulary, and environmental noise.
func buildNegatives() error {
	out := ext("sets", "negatives")
	g, err := loadGrammar()
	if err != nil {
		return err
	}
	vocab := map[string]bool{}
	for _, ws := range g.Slots {
		for _, w := range ws {
			vocab[w] = true
		}
	}
	for _, w := range g.Commands {
		vocab[w] = true
	}
	var clips []testset.Clip
	for _, b := range []func(string, map[string]bool) ([]testset.Clip, error){librispeechNegatives, speechCommandNegatives, noiseNegatives} {
		c, err := b(out, vocab)
		if err != nil {
			return err
		}
		clips = append(clips, c...)
	}
	var hours float64
	for _, c := range clips {
		hours += c.Duration / 3600
	}
	log.Printf("negatives: %d streams, %.1f hours", len(clips), hours)
	return testset.WriteManifest(filepath.Join(out, "manifest.jsonl"), clips)
}

func writeStream(out, sub, name, source string, samples []float32) (testset.Clip, error) {
	dir := filepath.Join(out, sub)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return testset.Clip{}, err
	}
	if err := wav.Write(filepath.Join(dir, name), wav.Audio{Rate: wav.Rate, Samples: samples}); err != nil {
		return testset.Clip{}, err
	}
	return testset.Clip{Path: filepath.Join(sub, name), Set: "negatives", Kind: "negative", Source: source,
		Duration: float64(len(samples)) / wav.Rate}, nil
}

// librispeechNegatives concatenates whole train-clean-100 chapters, in a
// seeded order, until enough hours are collected.
func librispeechNegatives(out string, _ map[string]bool) ([]testset.Clip, error) {
	chapters, err := filepath.Glob(ext("datasets", "LibriSpeech", "train-clean-100", "*", "*"))
	if err != nil {
		return nil, err
	}
	if len(chapters) == 0 {
		return nil, fmt.Errorf("LibriSpeech train-clean-100 not found")
	}
	sort.Strings(chapters)
	r := rand.New(rand.NewSource(*seed + 3))
	r.Shuffle(len(chapters), func(i, j int) { chapters[i], chapters[j] = chapters[j], chapters[i] })
	type result struct {
		clip testset.Clip
		err  error
	}
	results := make([]result, len(chapters))
	var total float64
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, *workers)
	for i, ch := range chapters {
		mu.Lock()
		enough := total >= librispeechHours*3600
		mu.Unlock()
		if enough {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, ch string) {
			defer wg.Done()
			defer func() { <-sem }()
			flacs, _ := filepath.Glob(filepath.Join(ch, "*.flac"))
			sort.Strings(flacs)
			cr := rand.New(rand.NewSource(*seed + int64(i)))
			var s []float32
			for _, f := range flacs {
				a, err := decode(f)
				if err != nil {
					results[i].err = err
					return
				}
				s = append(append(s, a...), silence(0.2+0.6*cr.Float64())...)
			}
			parts := strings.Split(ch, string(filepath.Separator))
			id := parts[len(parts)-2] + "-" + parts[len(parts)-1]
			c, err := writeStream(out, "librispeech", id+".wav", "librispeech/"+id, s)
			results[i] = result{c, err}
			mu.Lock()
			total += c.Duration
			mu.Unlock()
		}(i, ch)
	}
	wg.Wait()
	var clips []testset.Clip
	for _, res := range results {
		if res.err != nil {
			return nil, res.err
		}
		if res.clip.Path != "" {
			clips = append(clips, res.clip)
		}
	}
	return clips, nil
}

func speechCommandNegatives(out string, vocab map[string]bool) ([]testset.Clip, error) {
	all, err := filepath.Glob(ext("datasets", "speech_commands", "*", "*.wav"))
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range all {
		word := filepath.Base(filepath.Dir(f))
		if !strings.HasPrefix(word, "_") && !vocab[word] {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	r := rand.New(rand.NewSource(*seed + 4))
	r.Shuffle(len(files), func(i, j int) { files[i], files[j] = files[j], files[i] })
	files = files[:min(commandWords, len(files))]
	return concatStreams(out, "speech_commands", files, r, 0.3, 1.2)
}

func noiseNegatives(out string, _ map[string]bool) ([]testset.Clip, error) {
	esc, _ := filepath.Glob(ext("datasets", "ESC-50-master", "audio", "*.wav"))
	pn, _ := filepath.Glob(ext("datasets", "RIRS_NOISES", "pointsource_noises", "*.wav"))
	sort.Strings(esc)
	sort.Strings(pn)
	r := rand.New(rand.NewSource(*seed + 5))
	a, err := concatStreams(out, "esc50", esc, r, 0.2, 1.0)
	if err != nil {
		return nil, err
	}
	b, err := concatStreams(out, "rirs_noises", pn, r, 0.2, 1.0)
	return append(a, b...), err
}

// concatStreams joins files with random gaps into streams of about
// streamMinutes each.
func concatStreams(out, sub string, files []string, r *rand.Rand, gapMin, gapMax float64) ([]testset.Clip, error) {
	var clips []testset.Clip
	var s []float32
	flush := func() error {
		if len(s) == 0 {
			return nil
		}
		c, err := writeStream(out, sub, fmt.Sprintf("%s-%03d.wav", sub, len(clips)), sub, s)
		clips = append(clips, c)
		s = nil
		return err
	}
	for _, f := range files {
		a, err := wav.Read(f)
		if err != nil {
			return nil, err
		}
		s = append(append(s, wav.Resample(a, wav.Rate).Samples...), silence(gapMin+(gapMax-gapMin)*r.Float64())...)
		if float64(len(s)) >= streamMinutes*60*wav.Rate {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	return clips, flush()
}

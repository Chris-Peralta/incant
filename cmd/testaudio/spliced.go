package main

import (
	"bufio"
	"fmt"
	"log"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"voxmacs/helper/internal/testset"
	"voxmacs/helper/internal/wav"
)

type occurrence struct {
	flac       string
	start, end float64
	speaker    string
}

// alignedWords indexes every word in the LibriSpeech alignments, except
// chapters that the negatives set uses.
func alignedWords() (map[string][]occurrence, error) {
	files, err := filepath.Glob(ext("datasets", "alignments", "LibriSpeech", "*-clean*", "*", "*", "*.alignment.txt"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	negatives, err := testset.ReadManifest(ext("sets", "negatives", "manifest.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("build negatives first: %w", err)
	}
	used := map[string]bool{}
	for _, c := range negatives {
		used[c.Source] = true
	}
	out := map[string][]occurrence{}
	for _, f := range files {
		rel, _ := filepath.Rel(ext("datasets", "alignments"), filepath.Dir(f))
		parts := strings.Split(rel, string(filepath.Separator))
		if used["librispeech/"+parts[len(parts)-2]+"-"+parts[len(parts)-1]] {
			continue
		}
		audioDir := ext("datasets", rel)
		fh, err := os.Open(f)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			parts := strings.Fields(sc.Text())
			if len(parts) != 3 {
				continue
			}
			words := strings.Split(strings.Trim(parts[1], `"`), ",")
			ends := strings.Split(strings.Trim(parts[2], `"`), ",")
			if len(words) != len(ends) {
				continue
			}
			prev := 0.0
			for i, w := range words {
				end, err := strconv.ParseFloat(ends[i], 64)
				if err != nil {
					break
				}
				if w != "" {
					out[strings.ToLower(w)] = append(out[strings.ToLower(w)], occurrence{
						flac: filepath.Join(audioDir, parts[0]+".flac"), start: prev, end: end,
						speaker: strings.SplitN(parts[0], "-", 2)[0],
					})
				}
				prev = end
			}
		}
		fh.Close()
	}
	return out, nil
}

type flacCache struct {
	mu sync.Mutex
	m  map[string][]float32
}

func (c *flacCache) get(path string) ([]float32, error) {
	c.mu.Lock()
	s, ok := c.m[path]
	c.mu.Unlock()
	if ok {
		return s, nil
	}
	s, err := decode(path)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.m[path] = s
	c.mu.Unlock()
	return s, nil
}

const (
	splicedRenders = 2
	wordPad        = 0.03
	wordGap        = 0.08
	targetPower    = 0.01
)

func buildSpliced() error {
	script, err := readScript()
	if err != nil {
		return err
	}
	g, err := loadGrammar()
	if err != nil {
		return err
	}
	occ, err := alignedWords()
	if err != nil {
		return err
	}
	var vocabWords []string
	for _, ws := range g.Slots {
		vocabWords = append(vocabWords, ws...)
	}
	vocabWords = append(vocabWords, strings.Fields(g.Commands["undo"]+" "+g.Commands["sleep"])...)
	for _, c := range g.Wake.Candidates {
		vocabWords = append(vocabWords, strings.Fields(c)...)
	}
	sort.Strings(vocabWords)
	var found, missing []string
	for _, w := range uniq(vocabWords) {
		if len(occ[w]) > 0 {
			found = append(found, fmt.Sprintf("%s(%d)", w, len(occ[w])))
		} else {
			missing = append(missing, w)
		}
	}
	out := ext("sets", "commands-spliced")
	if err := os.MkdirAll(filepath.Join(out, "clips"), 0o755); err != nil {
		return err
	}
	cov := fmt.Sprintf("coverage: %d of %d vocabulary words found in LibriSpeech (dev-clean, test-clean, train-clean-100 minus negatives)\nfound: %s\nmissing: %s\n",
		len(found), len(found)+len(missing), strings.Join(found, " "), strings.Join(missing, " "))
	log.Print(cov)
	if err := os.WriteFile(filepath.Join(out, "coverage.txt"), []byte(cov), 0o644); err != nil {
		return err
	}
	cache := &flacCache{m: map[string][]float32{}}
	r := rand.New(rand.NewSource(*seed + 2))
	var clips []testset.Clip
	skipped := 0
	for _, c := range script.Commands {
		words := strings.Fields(c.Text)
		usable := true
		for _, w := range words {
			if len(occ[w]) == 0 {
				usable = false
			}
		}
		if !usable {
			skipped++
			continue
		}
		for k := 0; k < splicedRenders; k++ {
			speech := []float32{}
			var speakers []string
			for i, w := range words {
				o := occ[w][r.Intn(len(occ[w]))]
				audio, err := cache.get(o.flac)
				if err != nil {
					return err
				}
				lo := max(0, int((o.start-wordPad)*wav.Rate))
				hi := min(len(audio), int((o.end+wordPad)*wav.Rate))
				seg := append([]float32{}, audio[lo:hi]...)
				if p := voicedPower(seg); p > 0 {
					gain := float32(math.Sqrt(targetPower / p))
					for j := range seg {
						seg[j] *= gain
					}
				}
				if i > 0 {
					speech = append(speech, silence(wordGap)...)
				}
				speech = append(speech, fade(seg, 0.005)...)
				speakers = append(speakers, o.speaker)
			}
			samples := wav.Limit(pad(speech))
			name := fmt.Sprintf("%03d-%d.wav", c.ID, k)
			if err := wav.Write(filepath.Join(out, "clips", name), wav.Audio{Rate: wav.Rate, Samples: samples}); err != nil {
				return err
			}
			clips = append(clips, testset.Clip{
				Path: filepath.Join("clips", name), Set: "commands-spliced", Kind: "command",
				CommandID: c.ID, Text: c.Text, Vocabulary: c.Vocabulary, Condition: "clean",
				Speaker:   "librispeech:" + strings.Join(speakers, "+"),
				SpeechEnd: leadSilence + float64(len(speech))/wav.Rate, Duration: float64(len(samples)) / wav.Rate,
			})
		}
	}
	log.Printf("commands-spliced: %d clips; %d of %d commands skipped for missing words", len(clips), skipped, len(script.Commands))
	return testset.WriteManifest(filepath.Join(out, "manifest.jsonl"), clips)
}

func uniq(s []string) []string {
	var out []string
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

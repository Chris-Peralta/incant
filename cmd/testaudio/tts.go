package main

import (
	"fmt"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/Chris-Peralta/incant/internal/wav"
	"github.com/Chris-Peralta/incant/testset"
)

const (
	leadSilence  = 0.3
	trailSilence = 1.0
	rendersPer   = 3
)

var speeds = []float64{0.85, 1.0, 1.2}

type voice struct {
	engine string
	sid    int
}

func (v voice) String() string { return fmt.Sprintf("%s:%d", v.engine, v.sid) }

// English Kokoro v1.0 voices (American and British, female and male) and
// all eight KittenTTS voices.
func voices() []voice {
	var out []voice
	for _, sid := range []int{0, 2, 3, 5, 6, 9, 10, 11, 13, 15, 16, 17, 20, 21, 24, 26} {
		out = append(out, voice{"kokoro", sid})
	}
	for sid := 0; sid < 8; sid++ {
		out = append(out, voice{"kitten", sid})
	}
	return out
}

func newTTS(engine string) *sherpa.OfflineTts {
	cfg := sherpa.OfflineTtsConfig{MaxNumSentences: 1}
	cfg.Model.NumThreads = 2
	switch engine {
	case "kokoro":
		dir := ext("models", "kokoro-multi-lang-v1_0")
		cfg.Model.Kokoro = sherpa.OfflineTtsKokoroModelConfig{
			Model: filepath.Join(dir, "model.onnx"), Voices: filepath.Join(dir, "voices.bin"),
			Tokens: filepath.Join(dir, "tokens.txt"), DataDir: filepath.Join(dir, "espeak-ng-data"),
			Lexicon: filepath.Join(dir, "lexicon-us-en.txt"), Lang: "en-us", LengthScale: 1,
		}
	case "kitten":
		dir := ext("models", "kitten-nano-en-v0_8-int8")
		cfg.Model.Kitten = sherpa.OfflineTtsKittenModelConfig{
			Model: filepath.Join(dir, "model.int8.onnx"), Voices: filepath.Join(dir, "voices.bin"),
			Tokens: filepath.Join(dir, "tokens.txt"), DataDir: filepath.Join(dir, "espeak-ng-data"), LengthScale: 1,
		}
	}
	tts := sherpa.NewOfflineTts(&cfg)
	if tts == nil {
		log.Fatalf("cannot load %s TTS", engine)
	}
	return tts
}

// trimSilence cuts leading and trailing frames quieter than 40 dB below the
// loudest frame.
func trimSilence(s []float32) []float32 {
	const frame = wav.Rate / 100
	var powers []float64
	peak := 0.0
	for i := 0; i+frame <= len(s); i += frame {
		p := wav.Power(s[i : i+frame])
		powers = append(powers, p)
		peak = max(peak, p)
	}
	first, last := -1, -1
	for i, p := range powers {
		if p > peak*1e-4 {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return s
	}
	lo := max(0, (first-2)*frame)
	hi := min(len(s), (last+3)*frame)
	return s[lo:hi]
}

// voicedPower is the mean power of frames within 30 dB of the loudest one.
func voicedPower(s []float32) float64 {
	const frame = wav.Rate / 100
	var ps []float64
	for i := 0; i+frame <= len(s); i += frame {
		ps = append(ps, wav.Power(s[i:i+frame]))
	}
	sort.Float64s(ps)
	if len(ps) == 0 {
		return 0
	}
	top := ps[len(ps)-1]
	var sum float64
	n := 0
	for _, p := range ps {
		if p > top*1e-3 {
			sum += p
			n++
		}
	}
	return sum / float64(n)
}

func pad(speech []float32) []float32 {
	lead := make([]float32, int(leadSilence*wav.Rate))
	trail := make([]float32, int(trailSilence*wav.Rate))
	return append(append(lead, speech...), trail...)
}

type render struct {
	cmd   testset.Command
	k     int
	voice voice
	speed float64
}

func renderTTS(script *testset.Script, set string) error {
	out := ext("sets", set)
	if err := os.MkdirAll(filepath.Join(out, "clips"), 0o755); err != nil {
		return err
	}
	conds := conditions
	if *only != "" {
		conds = strings.Split(*only, ",")
		for _, c := range conds {
			if !slices.Contains(conditions, c) {
				return fmt.Errorf("-conditions: no condition %q", c)
			}
		}
	}
	var aug *augmentation
	if slices.ContainsFunc(conds, func(c string) bool { return c != "clean" }) {
		var err error
		if aug, err = loadAugmentation(); err != nil {
			return err
		}
	}
	vs := voices()
	r := rand.New(rand.NewSource(*seed + 1))
	perm := r.Perm(len(vs))
	var jobs []render
	for i, c := range script.Commands {
		for k := 0; k < rendersPer; k++ {
			n := i*rendersPer + k
			jobs = append(jobs, render{c, k, vs[perm[n%len(vs)]], speeds[(n/len(vs)+k)%len(speeds)]})
			if n%len(vs) == len(vs)-1 {
				perm = r.Perm(len(vs))
			}
		}
	}
	byEngine := map[string][]int{}
	for i, j := range jobs {
		byEngine[j.voice.engine] = append(byEngine[j.voice.engine], i)
	}
	results := make([][]testset.Clip, len(jobs))
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for engine, idx := range byEngine {
		n := max(1, *workers/len(byEngine))
		for w := 0; w < n; w++ {
			wg.Add(1)
			go func(engine string, idx []int) {
				defer wg.Done()
				tts := newTTS(engine)
				defer sherpa.DeleteOfflineTts(tts)
				for _, i := range idx {
					clips, err := renderOne(tts, jobs[i], aug, conds, out, set)
					mu.Lock()
					if err != nil && firstErr == nil {
						firstErr = err
					}
					results[i] = clips
					mu.Unlock()
				}
			}(engine, stride(idx, w, n))
		}
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	var all []testset.Clip
	for _, c := range results {
		all = append(all, c...)
	}
	log.Printf("%s: %d clips", set, len(all))
	return testset.WriteManifest(filepath.Join(out, "manifest.jsonl"), all)
}

func stride(idx []int, w, n int) []int {
	var out []int
	for i := w; i < len(idx); i += n {
		out = append(out, idx[i])
	}
	return out
}

func renderOne(tts *sherpa.OfflineTts, j render, aug *augmentation, conds []string, out, set string) ([]testset.Clip, error) {
	audio := tts.Generate(j.cmd.Text, j.voice.sid, float32(j.speed))
	if audio == nil || len(audio.Samples) == 0 {
		return nil, fmt.Errorf("TTS produced nothing for %q with %s", j.cmd.Text, j.voice)
	}
	speech := trimSilence(wav.Resample(wav.Audio{Rate: audio.SampleRate, Samples: audio.Samples}, wav.Rate).Samples)
	clean := pad(speech)
	sp := voicedPower(speech)
	// Each clip gets its own generator so its noise does not depend on scheduling.
	r := rand.New(rand.NewSource(*seed + int64(j.cmd.ID*10+j.k)))
	speechEnd := leadSilence + float64(len(speech))/wav.Rate
	var clips []testset.Clip
	for _, cond := range conds {
		samples, source := clean, ""
		if cond != "clean" {
			samples, source = aug.apply(cond, clean, sp, r)
		}
		name := fmt.Sprintf("%03d-%d-%s.wav", j.cmd.ID, j.k, cond)
		if err := wav.Write(filepath.Join(out, "clips", name), wav.Audio{Rate: wav.Rate, Samples: samples}); err != nil {
			return nil, err
		}
		clips = append(clips, testset.Clip{
			Path: filepath.Join("clips", name), Set: set, Kind: "command",
			CommandID: j.cmd.ID, Text: j.cmd.Text, Vocabulary: j.cmd.Vocabulary,
			Condition: cond, Speaker: j.voice.String(), Speed: j.speed, Source: source,
			SpeechEnd: speechEnd, Duration: float64(len(samples)) / wav.Rate,
		})
	}
	return clips, nil
}

var conditions = []string{"clean", "snr20", "snr10", "snr5", "reverb", "snr40"}

type augmentation struct {
	noises []string
	rirs   []string
	mu     sync.Mutex
	cache  map[string][]float32
}

func loadAugmentation() (*augmentation, error) {
	a := &augmentation{cache: map[string][]float32{}}
	ds := ext("datasets")
	pn, err := filepath.Glob(filepath.Join(ds, "RIRS_NOISES", "pointsource_noises", "*.wav"))
	if err != nil {
		return nil, err
	}
	esc, err := filepath.Glob(filepath.Join(ds, "ESC-50-master", "audio", "*.wav"))
	if err != nil {
		return nil, err
	}
	a.noises = append(pn, esc...)
	for _, room := range []string{"smallroom", "mediumroom"} {
		rs, err := filepath.Glob(filepath.Join(ds, "RIRS_NOISES", "simulated_rirs", room, "Room0[0-2]*", "*.wav"))
		if err != nil {
			return nil, err
		}
		a.rirs = append(a.rirs, rs...)
	}
	sort.Strings(a.noises)
	sort.Strings(a.rirs)
	if len(a.noises) == 0 || len(a.rirs) == 0 {
		return nil, fmt.Errorf("noise or RIR files missing under %s: run tools/fetch-testdata/fetch.sh datasets", ds)
	}
	return a, nil
}

func (a *augmentation) load(path string) []float32 {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.cache[path]; ok {
		return s
	}
	au, err := wav.Read(path)
	if err != nil {
		log.Fatal(err)
	}
	s := wav.Resample(au, wav.Rate).Samples
	a.cache[path] = s
	return s
}

func (a *augmentation) apply(cond string, clean []float32, speechPower float64, r *rand.Rand) ([]float32, string) {
	switch {
	case cond == "clean":
		return clean, ""
	case cond == "reverb":
		path := a.rirs[r.Intn(len(a.rirs))]
		return wav.Convolve(clean, a.load(path)), rel(path)
	default:
		var snr float64
		fmt.Sscanf(strings.TrimPrefix(cond, "snr"), "%g", &snr)
		path := a.noises[r.Intn(len(a.noises))]
		noise := a.load(path)
		if len(noise) > len(clean) {
			off := r.Intn(len(noise) - len(clean))
			noise = noise[off : off+len(clean)]
		}
		return wav.MixAtSNR(clean, speechPower, noise, snr), rel(path)
	}
}

func rel(path string) string {
	if r, err := filepath.Rel(ext("datasets"), path); err == nil {
		return r
	}
	return path
}

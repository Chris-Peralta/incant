// Command bakeoff measures recognizer modes on the generated test sets.
//
//	bakeoff -config hotwords-20m -set commands-tts -out DIR
//
// Each run writes DIR/<config>/<set>.jsonl with one record per clip (and
// per vocabulary for negatives); `bakeoff report` summarizes them.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/recognizer"
	"voxmacs/helper/internal/testset"
	"voxmacs/helper/internal/wav"
)

var (
	root        = flag.String("root", "..", "repository root")
	configFile  = flag.String("configs", "", "config file (default ROOT/tools/bakeoff/configs.json)")
	configName  = flag.String("config", "", "config name")
	set         = flag.String("set", "commands-tts", "test set: commands-tts, commands-spliced, negatives, switch-gap")
	outDir      = flag.String("out", "", "results directory (default ROOT/testdata/external/bakeoff)")
	workers     = flag.Int("workers", max(1, runtime.NumCPU()/2), "parallel recognizers; half the cores by default, since saturating every core has hung the author's machine")
	limit       = flag.Int("limit", 0, "only the first N clips")
	conditions  = flag.String("conditions", "", "comma-separated conditions to keep (default all)")
	override    = flag.String("set-param", "", "JSON object merged into the config, e.g. {\"TrailingSilence\":0.4}")
	tag         = flag.String("tag", "", "suffix for the output file name")
	match       = flag.String("match", "", "only clips whose path contains this")
	leadIn      = flag.Float64("lead-in", 3, "seconds of silence fed before each clip, as if the stream had been running")
	grammarFile = flag.String("grammar", "", "vocabulary file, to measure candidate words (default ROOT/grammar/vocabulary.json)")
	awakeVocab  = flag.String("vocabulary", "awake", "vocabulary for awake clips and negatives: awake or code; clips marked code always use code")
	emacsCmds   = flag.String("emacs-commands", "", "file of spoken Emacs command names (tools/emacs-commands.sh) filling the emacs slot, as Emacs does at runtime")
)

const chunk = recognizer.Rate / 20 // 50 ms, about what a microphone callback delivers

type namedConfig struct {
	Name string
	recognizer.Config
}

func main() {
	log.SetFlags(0)
	flag.Parse()
	if *outDir == "" {
		*outDir = filepath.Join(*root, "testdata", "external", "bakeoff")
	}
	if flag.Arg(0) == "report" {
		if err := report(); err != nil {
			log.Fatal(err)
		}
		return
	}
	unlock, err := testset.LockHeavy(*root)
	if err != nil {
		log.Fatal(err)
	}
	defer unlock()
	cfg, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	if err := run(cfg); err != nil {
		log.Fatal(err)
	}
}

func loadConfig() (namedConfig, error) {
	path := *configFile
	if path == "" {
		path = filepath.Join(*root, "tools", "bakeoff", "configs.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return namedConfig{}, err
	}
	var all []namedConfig
	if err := json.Unmarshal(data, &all); err != nil {
		return namedConfig{}, err
	}
	for _, c := range all {
		if c.Name == *configName {
			if *override != "" {
				if err := json.Unmarshal([]byte(*override), &c.Config); err != nil {
					return c, err
				}
			}
			for _, p := range []*string{&c.ModelDir, &c.BPEModel, &c.VADModel} {
				if *p != "" && !filepath.IsAbs(*p) {
					*p = filepath.Join(*root, *p)
				}
			}
			return c, nil
		}
	}
	return namedConfig{}, fmt.Errorf("no config %q in %s", *configName, path)
}

// Emission is a result as the harness saw it.
type Emission struct {
	Text      string  `json:"text"`
	Final     bool    `json:"final,omitempty"`
	Rejected  bool    `json:"rejected,omitempty"`
	StartMs   int64   `json:"start_ms"`
	EndMs     int64   `json:"end_ms"`
	EmittedMs int64   `json:"emitted_ms"` // stream time when Accept returned it
	ComputeMs float64 `json:"compute_ms"` // wall time of that Accept call
}

type Record struct {
	Clip       testset.Clip `json:"clip"`
	Vocabulary string       `json:"vocabulary"` // awake or asleep:<wake phrase>
	Emissions  []Emission   `json:"emissions"`
	AudioS     float64      `json:"audio_s"`
	CPUS       float64      `json:"cpu_s"`
	// switch-gap only
	Command string `json:"command,omitempty"`
	GapMs   int    `json:"gap_ms,omitempty"`
}

type vocabs struct {
	g   *grammar.File
	seq int64
	mu  sync.Mutex
}

func (v *vocabs) get(name string) recognizer.Vocabulary {
	v.mu.Lock()
	v.seq++
	seq := v.seq
	v.mu.Unlock()
	wake, asleep := strings.CutPrefix(name, "asleep:")
	if !asleep {
		slots, templates := v.g.Vocabulary(name, v.g.Wake.Phrase)
		return recognizer.Vocabulary{Seq: seq, Name: name, Slots: slots, Templates: templates}
	}
	_, templates := v.g.Vocabulary("asleep", wake)
	return recognizer.Vocabulary{Seq: seq, Name: name, Templates: templates}
}

type job struct {
	clip    testset.Clip
	vocab   string
	samples []float32 // set for synthetic switch-gap clips
	command string
	gapMs   int
}

func run(cfg namedConfig) error {
	vocabFile := *grammarFile
	if vocabFile == "" {
		vocabFile = filepath.Join(*root, "grammar", "vocabulary.json")
	}
	g, err := grammar.Load(vocabFile)
	if err != nil {
		return err
	}
	if *emacsCmds != "" {
		names, err := testset.ReadLines(*emacsCmds)
		if err != nil {
			return err
		}
		g.Slots["emacs"] = names
	}
	jobs, err := buildJobs(g)
	if err != nil {
		return err
	}
	if *match != "" {
		var kept []job
		for _, j := range jobs {
			if strings.Contains(j.clip.Path, *match) {
				kept = append(kept, j)
			}
		}
		jobs = kept
	}
	if *limit > 0 && len(jobs) > *limit {
		jobs = jobs[:*limit]
	}
	dir := filepath.Join(*outDir, cfg.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	name := *set
	if *tag != "" {
		name += "-" + *tag
	}
	out, err := os.Create(filepath.Join(dir, name+".jsonl"))
	if err != nil {
		return err
	}
	defer out.Close()
	enc := json.NewEncoder(out)

	v := &vocabs{g: g}
	ch := make(chan job)
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	start := time.Now()
	cpu0 := cpuTime()
	done := 0
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runtime.LockOSThread()
			rec, err := recognizer.New(cfg.Config)
			if err != nil {
				mu.Lock()
				firstErr = err
				mu.Unlock()
				for range ch {
				}
				return
			}
			defer rec.Close()
			for j := range ch {
				r, err := runJob(rec, v, j)
				mu.Lock()
				if err != nil && firstErr == nil {
					firstErr = err
				}
				if err == nil {
					enc.Encode(r)
				}
				done++
				if done%500 == 0 {
					log.Printf("%s %s: %d/%d", cfg.Name, *set, done, len(jobs))
				}
				mu.Unlock()
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	var audio float64
	for _, j := range jobs {
		audio += j.clip.Duration + *leadIn + 2 // what was actually fed
	}
	cpu := cpuTime() - cpu0
	meta := map[string]any{
		"config": cfg, "set": *set, "tag": *tag, "clips": len(jobs), "audio_s": audio,
		"wall_s": time.Since(start).Seconds(), "cpu_s": cpu, "cpu_per_audio": cpu / audio,
		"date": time.Now().Format(time.RFC3339),
	}
	data, _ := json.MarshalIndent(meta, "", " ")
	log.Printf("%s %s: %d clips, %.0f s audio, cpu/audio %.3f", cfg.Name, *set, len(jobs), audio, cpu/audio)
	return os.WriteFile(filepath.Join(dir, name+".meta.json"), data, 0o644)
}

func cpuTime() float64 {
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return float64(ru.Utime.Nano()+ru.Stime.Nano()) / 1e9
}

func threadCPU() float64 {
	var ru syscall.Rusage
	syscall.Getrusage(1 /* RUSAGE_THREAD */, &ru)
	return float64(ru.Utime.Nano()+ru.Stime.Nano()) / 1e9
}

func manifest(name string) ([]testset.Clip, error) {
	return testset.ReadManifest(filepath.Join(*root, "testdata", "external", "sets", name, "manifest.jsonl"))
}

func keepCondition(c testset.Clip) bool {
	if *conditions == "" {
		return true
	}
	for _, k := range strings.Split(*conditions, ",") {
		if k == c.Condition {
			return true
		}
	}
	return false
}

func buildJobs(g *grammar.File) ([]job, error) {
	switch *set {
	case "commands-tts", "commands-spliced", "run-tts", "confirm-tts", "marks-tts", "letters-tts", "alpha-cur-tts", "alpha-syl1-tts", "dictate-tts", "fmt-tts", "letters2-tts", "letters3-tts", "alpha-syl2-tts":
		clips, err := manifest(*set)
		if err != nil {
			return nil, err
		}
		var jobs []job
		for _, c := range clips {
			if !keepCondition(c) {
				continue
			}
			vocab := *awakeVocab
			switch c.Vocabulary {
			case "asleep":
				vocab = "asleep:" + c.Text
			case "code":
				vocab = "code"
			}
			jobs = append(jobs, job{clip: c, vocab: vocab})
		}
		return jobs, nil
	case "negatives":
		clips, err := manifest("negatives")
		if err != nil {
			return nil, err
		}
		var jobs []job
		for _, c := range clips {
			jobs = append(jobs, job{clip: c, vocab: *awakeVocab})
			for _, w := range g.Wake.Candidates {
				jobs = append(jobs, job{clip: c, vocab: "asleep:" + w})
			}
		}
		// Longest first keeps all workers busy to the end.
		sort.SliceStable(jobs, func(i, k int) bool { return jobs[i].clip.Duration > jobs[k].clip.Duration })
		return jobs, nil
	case "switch-gap":
		return switchGapJobs()
	case "ci":
		clips, err := testset.ReadManifest(filepath.Join(*root, "testdata", "ci", "manifest.jsonl"))
		if err != nil {
			return nil, err
		}
		var jobs []job
		for _, c := range clips {
			switch {
			case c.Kind == "negative":
				jobs = append(jobs, job{clip: c, vocab: *awakeVocab})
				jobs = append(jobs, job{clip: c, vocab: "asleep:" + g.Wake.Phrase})
			case c.Vocabulary == "asleep":
				jobs = append(jobs, job{clip: c, vocab: "asleep:" + c.Text})
			default:
				jobs = append(jobs, job{clip: c, vocab: *awakeVocab})
			}
		}
		return jobs, nil
	}
	return nil, fmt.Errorf("unknown set %q", *set)
}

func runJob(rec recognizer.Recognizer, v *vocabs, j job) (Record, error) {
	if r, ok := rec.(recognizer.Restarter); ok {
		r.Restart()
	}
	samples := j.samples
	if samples == nil {
		a, err := wav.Read(j.clip.Path)
		if err != nil {
			return Record{}, err
		}
		samples = a.Samples
	}
	// Extra silence lets long endpoint settings fire before the clip ends.
	lead := int(*leadIn * recognizer.Rate)
	samples = append(append(make([]float32, lead), samples...), make([]float32, 2*recognizer.Rate)...)
	cpu0 := threadCPU()
	if err := rec.SetVocabulary(v.get(j.vocab)); err != nil {
		return Record{}, err
	}
	rec0 := Record{Clip: j.clip, Vocabulary: j.vocab, Command: j.command, GapMs: j.gapMs}
	switchPending := false
	for off := 0; off < len(samples); off += chunk {
		if switchPending {
			if err := rec.SetVocabulary(v.get(*awakeVocab)); err != nil {
				return Record{}, err
			}
			switchPending = false
		}
		t0 := time.Now()
		res, err := rec.Accept(samples[off:min(off+chunk, len(samples))])
		if err != nil {
			return Record{}, err
		}
		compute := float64(time.Since(t0).Microseconds()) / 1000
		emitted := int64(min(off+chunk, len(samples))-lead) * 1000 / recognizer.Rate
		for _, r := range res {
			if !r.Final {
				continue
			}
			rec0.Emissions = append(rec0.Emissions, Emission{
				Text: r.Text, Final: r.Final, Rejected: r.Rejected, StartMs: r.StartMs, EndMs: r.EndMs,
				EmittedMs: emitted, ComputeMs: compute,
			})
			// Emulate Emacs answering a wake phrase with the command vocabulary.
			if j.command != "" && !r.Rejected && strings.HasPrefix(j.vocab, "asleep:") {
				switchPending = true
			}
		}
	}
	rec0.AudioS = float64(len(samples)) / recognizer.Rate
	rec0.CPUS = threadCPU() - cpu0
	return rec0, nil
}

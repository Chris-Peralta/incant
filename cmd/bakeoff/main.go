// Command bakeoff measures recognizer modes on the generated test sets.
//
//	bakeoff -config hotwords-20m -set commands-tts -out DIR
//
// Each run writes DIR/<config>/<set>[-<mic>][-<tag>].jsonl with one record
// per clip (and per vocabulary for negatives); `bakeoff report` summarizes
// them, given the mic and tag as -report-tag, and `bakeoff gate`, given
// the same flags as the run, checks one against the command set's gates
// (`gate update` rewrites the ci set's baseline accuracy instead).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/internal/recognizer"
	"github.com/Chris-Peralta/incant/internal/wav"
	"github.com/Chris-Peralta/incant/testset"
	"github.com/Chris-Peralta/incant/vocabulary"
)

var (
	root        = flag.String("root", ".", "Incant's directory")
	commands    = flag.String("commands", "", "the command set's measurement directory (required)")
	configFile  = flag.String("configs", "", "config file (default ROOT/tools/bakeoff/configs.json)")
	configName  = flag.String("config", "", "config name")
	set         = flag.String("set", "commands-tts", "test set: NAME-tts for a set in testdata/sets.json, commands-spliced, negatives, switch-gap, ci")
	outDir      = flag.String("out", "", "results directory (default ROOT/testdata/external/bakeoff)")
	workers     = flag.Int("workers", testset.HeavyThreads(), "parallel recognizers, one thread each")
	limit       = flag.Int("limit", 0, "only the first N clips")
	conditions  = flag.String("conditions", "", "comma-separated conditions to keep (default all)")
	override    = flag.String("set-param", "", "JSON object merged into the config, e.g. {\"TrailingSilence\":0.4}")
	tag         = flag.String("tag", "", "suffix for the output file name")
	match       = flag.String("match", "", "only clips whose path contains this")
	leadIn      = flag.Float64("lead-in", 1, "seconds of silence fed before each clip, as if the stream had been running")
	grammarFile = flag.String("grammar", "", "vocabulary file, to measure candidate words (default COMMANDS/grammar/vocabulary.json)")
	awakeVocab  = flag.String("vocabulary", "awake", "vocabulary for awake clips and negatives, such as code or dictation; clips marked with another vocabulary use theirs")
	fills       = fillFlag{}
	templates   = flag.String("templates", "", "JSON file of templates added to the awake vocabulary, as a client's user adds them at runtime")
	slotsFile   = flag.String("slots", "", "JSON file mapping runtime slots to words, added to them, as a client fills them at runtime")
	awakeNeg    = flag.Bool("awake", true, "run the awake vocabulary on the negatives, and the ci set's commands (false to measure only wakes)")
	asleepWake  = flag.String("asleep", "phrase", "negatives: wake vocabularies to run, phrase (the chosen one), candidates (all) or none")
	earlyStop   = flag.Bool("early-stop", true, "stop feeding a clip's trailing silence once the recognizer is idle")
	sample      = flag.Float64("sample", 1, "keep this fraction of each source's clips, the same ones every run")
	mic         = flag.String("mic", "", "pass each clip through a simulated poor microphone: band, agc, clip, quiet or cheap (band then agc)")
)

func init() {
	flag.Var(fills, "fill", "SLOT=FILE: the slot's words are FILE's lines, as a client fills it at runtime; repeatable")
}

// fillFlag maps a slot to the file of lines -fill fills it with.
type fillFlag map[string]string

func (f fillFlag) String() string { return fmt.Sprint(map[string]string(f)) }

func (f fillFlag) Set(v string) error {
	slot, file, ok := strings.Cut(v, "=")
	if !ok || slot == "" || file == "" {
		return fmt.Errorf("want SLOT=FILE, not %q", v)
	}
	f[slot] = file
	return nil
}

const chunk = recognizer.Rate / 20 // 50 ms, about what a microphone callback delivers

type namedConfig struct {
	Name string
	recognizer.Config
}

func main() {
	log.SetFlags(0)
	flag.Parse()
	if *commands == "" {
		log.Fatal("-commands DIR is required: the command set's measurement directory")
	}
	if *outDir == "" {
		*outDir = filepath.Join(*root, "testdata", "external", "bakeoff")
	}
	if flag.Arg(0) == "report" {
		if err := report(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if flag.Arg(0) == "gate" {
		// The run's file, as run names it.
		name := *set
		for _, s := range []string{*mic, *tag} {
			if s != "" {
				name += "-" + s
			}
		}
		cfg, err := loadConfig()
		if err != nil {
			log.Fatal(err)
		}
		ok, err := gate(*commands, *configName, cfg.WakeModel != "", *set, filepath.Join(*outDir, *configName, name+".jsonl"), flag.Arg(1) == "update", os.Stdout)
		if err != nil {
			log.Fatal(err)
		}
		if !ok {
			os.Exit(1)
		}
		return
	}
	if flag.Arg(0) == "meanings" {
		if err := meaningScore(flag.Args()[1:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if flag.Arg(0) == "switched" {
		if err := switched(flag.Args()[1:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if flag.Arg(0) == "builds" || flag.Arg(0) == "switches" {
		cfg, err := loadConfig()
		if err == nil && flag.Arg(0) == "builds" {
			err = builds(cfg, flag.Args()[1:])
		} else if err == nil {
			err = switches(cfg)
		}
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if _, ok := wav.Mics[*mic]; *mic != "" && !ok {
		log.Fatalf("-mic must be band, agc, clip, quiet or cheap, not %q", *mic)
	}
	if *sample <= 0 || *sample > 1 {
		log.Fatalf("-sample must be in (0, 1], not %g", *sample)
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
			for _, p := range []*string{&c.ModelDir, &c.BPEModel, &c.VADModel, &c.DictationModel, &c.WakeModel} {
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
	g   *vocabulary.File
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
		return recognizer.Vocabulary{Seq: seq, Name: name, Grammar: v.g.Vocabulary(name, base.Default()), Base: base.Default()}
	}
	b := base.Default()
	b.Wake = wake
	return recognizer.Vocabulary{Seq: seq, Name: name, Asleep: true, Base: b}
}

type job struct {
	clip    testset.Clip
	vocab   string
	samples []float32 // set for synthetic switch-gap clips
	command string
	gapMs   int
}

// vocabFile is the vocabulary file -grammar names, or the command set's.
func vocabFile() string {
	if *grammarFile != "" {
		return *grammarFile
	}
	return filepath.Join(*commands, "grammar", "vocabulary.json")
}

// loadGrammar is the vocabulary file, with the runtime slots and
// templates the flags fill.
func loadGrammar() (*vocabulary.File, error) {
	g, err := vocabulary.Load(vocabFile())
	if err != nil {
		return nil, err
	}
	for _, slot := range slices.Sorted(maps.Keys(fills)) {
		words, err := testset.ReadLines(fills[slot])
		if err != nil {
			return nil, err
		}
		g.Slots[slot] = words
	}
	if *slotsFile != "" {
		fill, err := testset.ReadSlots(*slotsFile)
		if err != nil {
			return nil, err
		}
		for slot, words := range fill {
			g.Slots[slot] = append(g.Slots[slot], words...)
		}
	}
	if *templates != "" {
		data, err := os.ReadFile(*templates)
		if err != nil {
			return nil, err
		}
		var extra []string
		if err := json.Unmarshal(data, &extra); err != nil {
			return nil, fmt.Errorf("%s: %w", *templates, err)
		}
		g.Templates["awake"] = append(slices.Clone(g.Templates["awake"]), extra...)
	}
	return g, nil
}

func run(cfg namedConfig) error {
	g, err := loadGrammar()
	if err != nil {
		return err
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
	if err := checkWakeModel(cfg.WakeModel, jobs); err != nil {
		return err
	}
	dir := filepath.Join(*outDir, cfg.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	name := *set
	for _, s := range []string{*mic, *tag} {
		if s != "" {
			name += "-" + s
		}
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
	var audio float64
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
					audio += r.AudioS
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
	cpu := cpuTime() - cpu0
	perAudio := 0.0
	if audio > 0 {
		perAudio = cpu / audio
	}
	meta := map[string]any{
		"config": cfg, "set": *set, "mic": *mic, "tag": *tag, "clips": len(jobs), "audio_s": audio,
		"sample": *sample, "asleep": *asleepWake, "awake": *awakeNeg, "early_stop": *earlyStop,
		"wall_s": time.Since(start).Seconds(), "cpu_s": cpu, "cpu_per_audio": perAudio,
		"date": time.Now().Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(meta, "", " ")
	if err != nil {
		return err
	}
	log.Printf("%s %s: %d clips, %.0f s audio, cpu/audio %.3f", cfg.Name, *set, len(jobs), audio, perAudio)
	return os.WriteFile(filepath.Join(dir, name+".meta.json"), data, 0o644)
}

// checkWakeModel fails when the wake model in dir cannot hear a wake phrase
// of jobs, which the recognizer would leave to the command model.
func checkWakeModel(dir string, jobs []job) error {
	if dir == "" {
		return nil
	}
	checked := map[string]bool{}
	for _, j := range jobs {
		wake, asleep := strings.CutPrefix(j.vocab, "asleep:")
		if !asleep || checked[wake] {
			continue
		}
		checked[wake] = true
		if err := recognizer.CheckWake(dir, wake); err != nil {
			return fmt.Errorf("the wake model cannot hear %q: %w", wake, err)
		}
	}
	return nil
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

func buildJobs(g *vocabulary.File) ([]job, error) {
	switch *set {
	case "negatives":
		clips, err := manifest("negatives")
		if err != nil {
			return nil, err
		}
		var wakes []string
		switch *asleepWake {
		case "phrase":
			wakes = []string{g.Wake.Phrase}
		case "candidates":
			wakes = g.Wake.Candidates
		case "none":
		default:
			return nil, fmt.Errorf("-asleep must be phrase, candidates or none, not %q", *asleepWake)
		}
		var jobs []job
		for _, c := range sampleClips(clips, *sample) {
			if *awakeNeg {
				jobs = append(jobs, job{clip: c, vocab: *awakeVocab})
			}
			for _, w := range wakes {
				jobs = append(jobs, job{clip: c, vocab: "asleep:" + w})
			}
		}
		// Longest first keeps all workers busy to the end.
		sort.SliceStable(jobs, func(i, k int) bool { return jobs[i].clip.Duration > jobs[k].clip.Duration })
		return jobs, nil
	case "switch-gap":
		return switchGapJobs()
	case "ci":
		clips, err := testset.ReadManifest(filepath.Join(*commands, "testdata", "ci", "manifest.jsonl"))
		if err != nil {
			return nil, err
		}
		var jobs []job
		for _, c := range clips {
			vocabs := []string{clipVocab(c)}
			if c.Kind == "negative" {
				vocabs = []string{*awakeVocab, "asleep:" + g.Wake.Phrase}
			}
			for _, v := range vocabs {
				if *awakeNeg || strings.HasPrefix(v, "asleep:") {
					jobs = append(jobs, job{clip: c, vocab: v})
				}
			}
		}
		return jobs, nil
	default: // a generated set, as testaudio renders it
		clips, err := manifest(*set)
		if err != nil {
			return nil, err
		}
		var jobs []job
		for _, c := range sampleClips(clips, *sample) {
			if !keepCondition(c) {
				continue
			}
			jobs = append(jobs, job{clip: c, vocab: clipVocab(c)})
		}
		return jobs, nil
	}
}

// clipVocab is the vocabulary a command clip was written for.
func clipVocab(c testset.Clip) string {
	switch c.Vocabulary {
	case "asleep":
		return "asleep:" + c.Text
	case "", "awake":
		return *awakeVocab
	}
	return c.Vocabulary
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
	if *mic != "" {
		samples = wav.Mics[*mic](samples)
	}
	// Extra silence lets long endpoint settings fire before the clip ends.
	lead := int(*leadIn * recognizer.Rate)
	samples = append(append(make([]float32, lead), samples...), make([]float32, 2*recognizer.Rate)...)
	cpu0 := threadCPU()
	if err := rec.SetVocabulary(v.get(j.vocab)); err != nil {
		return Record{}, err
	}
	rec0 := Record{Clip: j.clip, Vocabulary: j.vocab, Command: j.command, GapMs: j.gapMs}
	clipEnd := len(samples) - 2*recognizer.Rate
	idler, _ := rec.(recognizer.Idler)
	switchPending := false
	off := 0
	for ; off < len(samples); off += chunk {
		// Before a final the model may still hold the clip's last chunk.
		// Switch-gap jobs need the tail: the command follows the wake phrase.
		if off >= clipEnd && len(rec0.Emissions) > 0 && j.command == "" && *earlyStop && idler != nil && idler.Idle() {
			break
		}
		if switchPending {
			if err := rec.SetVocabulary(v.get(*awakeVocab)); err != nil {
				return Record{}, err
			}
			switchPending = false
		}
		t0 := time.Now()
		res, err := recognizer.AcceptAll(rec, samples[off:min(off+chunk, len(samples))])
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
	rec0.AudioS = float64(min(off, len(samples))) / recognizer.Rate
	rec0.CPUS = threadCPU() - cpu0
	return rec0, nil
}

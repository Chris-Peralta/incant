package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"voxmacs/helper/base"
	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/meanings"
	"voxmacs/helper/internal/testset"
)

var (
	accuracyTarget = flag.Float64("accuracy", 0.90, "gate: minimum exact-match accuracy")
	awakeTarget    = flag.Float64("awake-fa", 1, "gate: maximum executable false commands per hour (95% upper bound)")
	asleepTarget   = flag.Float64("asleep-fa", 0.25, "gate: maximum false wakes per hour (95% upper bound)")
	reportTag      = flag.String("report-tag", "", "only report files with this tag")
)

func readRecords(path string) ([]Record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var r Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

func accepted(r Record) []Emission {
	var out []Emission
	for _, e := range r.Emissions {
		if e.Final && !e.Rejected {
			out = append(out, e)
		}
	}
	return out
}

func correct(r Record) bool {
	a := accepted(r)
	return len(a) == 1 && a[0].Text == grammar.Normalize(r.Clip.Text)
}

func hypothesis(r Record) string {
	var words []string
	for _, e := range r.Emissions {
		if e.Final {
			words = append(words, e.Text)
		}
	}
	return strings.Join(words, " ")
}

func editDistance(a, b []string) int {
	d := make([]int, len(b)+1)
	for j := range d {
		d[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := d[0]
		d[0] = i
		for j := 1; j <= len(b); j++ {
			cur := d[j]
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[j] = min(d[j]+1, d[j-1]+1, prev+cost)
			prev = cur
		}
	}
	return d[len(b)]
}

func percentile(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	s := append([]float64{}, xs...)
	sort.Float64s(s)
	return s[min(len(s)-1, int(p*float64(len(s))))]
}

// poissonUpper is the one-sided 95% upper bound on a Poisson mean after
// observing k events.
func poissonUpper(k int) float64 {
	cdf := func(lambda float64) float64 {
		// In log space: e^-lambda underflows past about 745.
		sum := 0.0
		for i := 0; i <= k; i++ {
			lg, _ := math.Lgamma(float64(i + 1))
			sum += math.Exp(-lambda + float64(i)*math.Log(lambda) - lg)
		}
		return sum
	}
	lo, hi := 0.0, float64(k+1)*10+10
	for i := 0; i < 100; i++ {
		mid := (lo + hi) / 2
		if cdf(mid) > 0.05 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return hi
}

type commandStats struct {
	N, Correct    int
	Errors, Words int
	Latencies     []float64
}

func (s *commandStats) add(r Record) {
	s.N++
	if correct(r) {
		s.Correct++
		e := accepted(r)[0]
		s.Latencies = append(s.Latencies, float64(e.EmittedMs)+e.ComputeMs-r.Clip.SpeechEnd*1000)
	}
	ref := strings.Fields(grammar.Normalize(r.Clip.Text))
	s.Errors += editDistance(ref, strings.Fields(hypothesis(r)))
	s.Words += len(ref)
}

func (s *commandStats) acc() float64 { return float64(s.Correct) / math.Max(1, float64(s.N)) }
func (s *commandStats) wer() float64 { return float64(s.Errors) / math.Max(1, float64(s.Words)) }

type Summary struct {
	Config    string                       `json:"config"`
	Commands  map[string]map[string]Metric `json:"commands"`  // set -> condition -> metric
	Wake      map[string]map[string]Metric `json:"wake"`      // set -> candidate -> metric
	Negatives map[string]FalseAccepts      `json:"negatives"` // vocabulary -> rates
	SwitchGap map[string]Metric            `json:"switch_gap"`
	CPU       map[string]float64           `json:"cpu_per_audio"`
	Sample    map[string]float64           `json:"sample,omitempty"` // set -> fraction kept, when below 1
	Words     map[string]float64           `json:"word_error_rates"` // expected word -> share of its clips wrong
}

type Metric struct {
	N        int     `json:"n"`
	Accuracy float64 `json:"accuracy"`
	WER      float64 `json:"wer"`
	P50      float64 `json:"latency_p50_ms"`
	P95      float64 `json:"latency_p95_ms"`
}

// FalseAccepts counts results on negatives. In a vocabulary that types
// any speech (dictation and mixed modes), typed prose is Typed, and only
// commands are Events.
type FalseAccepts struct {
	Hours    float64        `json:"hours"`
	Events   int            `json:"events"`
	Typed    int            `json:"typed,omitempty"`
	Raw      int            `json:"raw_emissions"`
	Rate     float64        `json:"per_hour"`
	Upper95  float64        `json:"upper95_per_hour"`
	BySource map[string]int `json:"by_source"`
	Examples []string       `json:"examples"`
}

func metric(s *commandStats) Metric {
	return Metric{N: s.N, Accuracy: s.acc(), WER: s.wer(), P50: percentile(s.Latencies, 0.5), P95: percentile(s.Latencies, 0.95)}
}

// proseCheck tells typed prose from commands in vocabularies with a bare
// <text> template.
type proseCheck struct {
	file    *grammar.File
	parsers map[string]*meanings.Parser
}

func (p *proseCheck) prose(vocab, text string) bool {
	parser, ok := p.parsers[vocab]
	if !ok {
		if g := p.file.Vocabulary(vocab, base.Default()); slices.ContainsFunc(g.Templates, func(t grammar.Template) bool { return t.Text == "<"+grammar.FreeSlot+">" }) {
			parser, _ = meanings.NewParser(p.file, base.Default(), vocab)
		}
		p.parsers[vocab] = parser
	}
	if parser == nil {
		return false
	}
	c, ok := parser.Parse(text)
	return ok && c.Command == "prose"
}

func summarize(dir string) (Summary, error) {
	sum := Summary{Config: filepath.Base(dir), Commands: map[string]map[string]Metric{}, Wake: map[string]map[string]Metric{},
		Negatives: map[string]FalseAccepts{}, SwitchGap: map[string]Metric{}, CPU: map[string]float64{}, Sample: map[string]float64{}, Words: map[string]float64{}}
	wordBad, wordAll := map[string]int{}, map[string]int{}
	sets := []string{"commands-spliced", "negatives", "switch-gap"}
	listed, err := testset.ReadSets(*commands)
	if err != nil {
		return sum, err
	}
	for _, s := range listed {
		sets = append(sets, s.Name+"-tts")
	}
	for _, set := range sets {
		name := set
		if *reportTag != "" {
			name += "-" + *reportTag
		}
		recs, err := readRecords(filepath.Join(dir, name+".jsonl"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return sum, err
		}
		if meta, err := os.ReadFile(filepath.Join(dir, name+".meta.json")); err == nil {
			var m struct {
				CPU    float64  `json:"cpu_per_audio"`
				Sample *float64 `json:"sample"`
			}
			json.Unmarshal(meta, &m)
			sum.CPU[set] = m.CPU
			if m.Sample != nil && *m.Sample < 1 {
				sum.Sample[set] = *m.Sample
			}
		}
		switch set {
		case "negatives":
			vocabFile := *grammarFile
			if vocabFile == "" {
				vocabFile = filepath.Join(*commands, "grammar", "vocabulary.json")
			}
			g, err := grammar.Load(vocabFile)
			if err != nil {
				return sum, err
			}
			check := &proseCheck{file: g, parsers: map[string]*meanings.Parser{}}
			fa := map[string]*FalseAccepts{}
			for _, r := range recs {
				f := fa[r.Vocabulary]
				if f == nil {
					f = &FalseAccepts{BySource: map[string]int{}}
					fa[r.Vocabulary] = f
				}
				f.Hours += r.Clip.Duration / 3600
				for _, e := range r.Emissions {
					if !e.Final {
						continue
					}
					f.Raw++
					if !e.Rejected && check.prose(r.Vocabulary, e.Text) {
						f.Typed++
					} else if !e.Rejected {
						f.Events++
						src := strings.SplitN(r.Clip.Source, "/", 2)[0]
						f.BySource[src]++
						if len(f.Examples) < 10 {
							f.Examples = append(f.Examples, fmt.Sprintf("%q in %s at %.1fs", e.Text, filepath.Base(r.Clip.Path), float64(e.EndMs)/1000))
						}
					}
				}
			}
			for v, f := range fa {
				f.Rate = float64(f.Events) / f.Hours
				f.Upper95 = poissonUpper(f.Events) / f.Hours
				sum.Negatives[v] = *f
			}
		case "switch-gap":
			by := map[int]*commandStats{}
			for _, r := range recs {
				s := by[r.GapMs]
				if s == nil {
					s = &commandStats{}
					by[r.GapMs] = s
				}
				s.N++
				a := accepted(r)
				if len(a) == 2 && a[1].Text == grammar.Normalize(r.Command) {
					s.Correct++
				}
			}
			for gap, s := range by {
				sum.SwitchGap[fmt.Sprintf("%dms", gap)] = metric(s)
			}
		default:
			cond := map[string]*commandStats{}
			wake := map[string]*commandStats{}
			for _, r := range recs {
				key := r.Clip.Condition
				if key == "" {
					key = "clean"
				}
				if r.Clip.Vocabulary == "asleep" {
					key = r.Clip.Text + "/" + key
					wake[key] = orNew(wake[key])
					wake[key].add(r)
				} else {
					cond[key] = orNew(cond[key])
					cond[key].add(r)
					cond["all"] = orNew(cond["all"])
					cond["all"].add(r)
				}
				if r.Clip.Vocabulary != "asleep" && (set == "commands-tts" || set == "commands-spliced") {
					ok := correct(r)
					for _, w := range strings.Fields(r.Clip.Text) {
						wordAll[w]++
						if !ok {
							wordBad[w]++
						}
					}
				}
			}
			sum.Commands[set] = map[string]Metric{}
			for k, s := range cond {
				sum.Commands[set][k] = metric(s)
			}
			sum.Wake[set] = map[string]Metric{}
			for k, s := range wake {
				sum.Wake[set][k] = metric(s)
			}
		}
	}
	for w, n := range wordAll {
		sum.Words[w] = float64(wordBad[w]) / float64(n)
	}
	return sum, nil
}

func orNew(s *commandStats) *commandStats {
	if s == nil {
		return &commandStats{}
	}
	return s
}

func report() error {
	dirs, err := filepath.Glob(filepath.Join(*outDir, "*"))
	if err != nil {
		return err
	}
	var sums []Summary
	for _, d := range dirs {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			continue
		}
		s, err := summarize(d)
		if err != nil {
			return err
		}
		if len(s.Commands)+len(s.Negatives)+len(s.SwitchGap) > 0 {
			sums = append(sums, s)
		}
	}
	data, _ := json.MarshalIndent(sums, "", " ")
	name := "summary"
	if *reportTag != "" {
		name += "-" + *reportTag
	}
	if err := os.WriteFile(filepath.Join(*outDir, name+".json"), data, 0o644); err != nil {
		return err
	}
	printMarkdown(sums)
	return nil
}

func printMarkdown(sums []Summary) {
	for _, s := range sums {
		for _, set := range sortedKeys(s.Sample) {
			fmt.Printf("**%s %s is a %.0f%% sample: compare it only with runs of the same sample; its false-wake bounds are not gate-grade.**\n\n", s.Config, set, 100*s.Sample[set])
		}
	}
	fmt.Println("### Commands (exact-match accuracy, WER, latency p50/p95 ms)")
	fmt.Println()
	fmt.Println("| config | set | condition | n | accuracy | WER | p50 | p95 |")
	fmt.Println("|---|---|---|---|---|---|---|---|")
	for _, s := range sums {
		for _, set := range sortedKeys(s.Commands) {
			for _, c := range sortedKeys(s.Commands[set]) {
				m := s.Commands[set][c]
				fmt.Printf("| %s | %s | %s | %d | %.1f%% | %.1f%% | %.0f | %.0f |\n", s.Config, set, c, m.N, 100*m.Accuracy, 100*m.WER, m.P50, m.P95)
			}
			for _, c := range sortedKeys(s.Wake[set]) {
				m := s.Wake[set][c]
				fmt.Printf("| %s | %s | wake: %s | %d | %.1f%% | %.1f%% | %.0f | %.0f |\n", s.Config, set, c, m.N, 100*m.Accuracy, 100*m.WER, m.P50, m.P95)
			}
		}
	}
	fmt.Println()
	fmt.Println("### False accepts on negatives")
	fmt.Println()
	fmt.Println("| config | vocabulary | hours | events | typed | raw | per hour | 95% upper | by source |")
	fmt.Println("|---|---|---|---|---|---|---|---|---|")
	for _, s := range sums {
		for _, v := range sortedKeys(s.Negatives) {
			f := s.Negatives[v]
			fmt.Printf("| %s | %s | %.1f | %d | %d | %d | %.2f | %.2f | %v |\n", s.Config, v, f.Hours, f.Events, f.Typed, f.Raw, f.Rate, f.Upper95, f.BySource)
		}
	}
	fmt.Println()
	fmt.Println("### Switch gap (command recognized after the wake phrase)")
	fmt.Println()
	fmt.Println("| config | gap | n | recognized |")
	fmt.Println("|---|---|---|---|")
	for _, s := range sums {
		for _, g := range sortedKeys(s.SwitchGap) {
			m := s.SwitchGap[g]
			fmt.Printf("| %s | %s | %d | %.1f%% |\n", s.Config, g, m.N, 100*m.Accuracy)
		}
	}
	fmt.Println()
	fmt.Println("### CPU (core-seconds per audio second)")
	fmt.Println()
	for _, s := range sums {
		fmt.Printf("- %s: %v\n", s.Config, s.CPU)
	}
	fmt.Println()
	fmt.Println("### Worst words (share of awake clips containing the word that failed, commands-tts + spliced)")
	fmt.Println()
	for _, s := range sums {
		type wr struct {
			w string
			r float64
		}
		var ws []wr
		for w, r := range s.Words {
			ws = append(ws, wr{w, r})
		}
		sort.Slice(ws, func(i, j int) bool { return ws[i].r > ws[j].r || ws[i].r == ws[j].r && ws[i].w < ws[j].w })
		var parts []string
		for _, x := range ws[:min(8, len(ws))] {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", x.w, 100*x.r))
		}
		fmt.Printf("- %s: %s\n", s.Config, strings.Join(parts, ", "))
	}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

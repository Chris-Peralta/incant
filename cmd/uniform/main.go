// uniform tries graphs of only the rules that are on.
//
//	uniform builds DATA.json           cost of each buffer's graph
//	uniform clips DATA.json RULE OUT   each clip alone, in "scratch text"
//	uniform session DATA.json RULE cold|warm OUT  clips in a row, changing buffers, in real time
package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/recognizer"
	"github.com/Chris-Peralta/incant/internal/wav"
	_ "github.com/Chris-Peralta/incant/meanings"
)

var main_ = os.Getenv("INCANT")

type tagset struct {
	Name      string
	Dictation bool
	On        []string
}
type data struct {
	Vocabulary grammar.Grammar
	Tags       []tagset
}
type clip struct {
	Path, Text, Set string
	End             float64 `json:"speech_end_s"`
	Condition       string
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func load(p string) (d data) {
	if err := json.Unmarshal(must(os.ReadFile(p)), &d); err != nil {
		panic(err)
	}
	return
}
func (d data) vocab() recognizer.Vocabulary {
	return recognizer.Vocabulary{Seq: 1, Name: "awake", Client: map[string]grammar.Grammar{"awake": d.Vocabulary}, Listen: []string{"awake"}, Base: base.Default()}
}
func (t tagset) on() map[string][]string { return map[string][]string{"awake": t.On} }

// clips reads the sets SETS names, "name:n" being every nth clip of one.
func clips() (out []clip) {
	for _, set := range strings.Split(cmp.Or(os.Getenv("SETS"), "biggrammar-tts"), ",") {
		name, step, _ := strings.Cut(set, ":")
		out = append(out, readSet(name, must(strconv.Atoi(cmp.Or(step, "1"))))...)
	}
	return
}

func readSet(name string, step int) (out []clip) {
	dir := filepath.Join(main_, "testdata/external/sets", name)
	i := -1
	for l := range strings.Lines(string(must(os.ReadFile(filepath.Join(dir, "manifest.jsonl"))))) {
		if i++; i%step != 0 {
			continue
		}
		var c clip
		if err := json.Unmarshal([]byte(l), &c); err != nil {
			panic(err)
		}
		c.Path, c.Set = filepath.Join(dir, c.Path), name
		out = append(out, c)
	}
	return
}

func config(rule, cache string) recognizer.Config {
	c := recognizer.Config{Mode: "ctc", ModelDir: filepath.Join(main_, "testdata/external/models/sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms"),
		VADModel: filepath.Join(main_, "testdata/external/models/silero_vad.onnx"), TrailingSilence: 0.9, GarbageCost: 4, SwitchMargin: -0.5, FrontEnd: "normalize", Threads: must(strconv.Atoi(cmp.Or(os.Getenv("THREADS"), "0"))),
		Rule: rule, GraphCache: cache, GraphCacheKeep: 100}
	if g := os.Getenv("G"); g != "" {
		c.AwakeGarbageCost = float32(must(strconv.ParseFloat(g, 32)))
	}
	if d := os.Getenv("DICT"); d != "" {
		c.DictationModel = filepath.Join(main_, "testdata/external/models", d)
	}
	return c
}

func rss() float64 {
	for l := range strings.Lines(string(must(os.ReadFile("/proc/self/status")))) {
		if v, ok := strings.CutPrefix(l, "RssAnon:"); ok {
			return float64(must(strconv.Atoi(strings.Fields(v)[0]))) / 1024
		}
	}
	return 0
}

func builds(d data) {
	cache := must(os.MkdirTemp("", "uniform-"))
	defer os.RemoveAll(cache)
	r := must(recognizer.New(config("exact", cache)))
	defer r.Close()
	b := r.(recognizer.Builder)
	v := d.vocab()
	x := must(b.Build(v))
	fmt.Printf("full: %.2f s, %.0f MB, unspelled %d\n", x.Took.Seconds(), rss(), len(x.Unspelled))
	for _, t := range d.Tags {
		if t.Dictation && t.Name != "org" {
			continue
		}
		e := v
		e.Rule, e.Tags = "exact", t.on()
		x := must(b.Build(e))
		n, size := 0, int64(0)
		for _, f := range must(os.ReadDir(cache)) {
			n++
			size += must(f.Info()).Size()
		}
		fmt.Printf("%-18s dict=%-5v on=%d build+load %.2f s  reused=%v rss %.0f MB  disk %d graphs %.0f MB\n", t.Name, t.Dictation, len(t.On), x.Took.Seconds(), x.Reused, rss(), n, float64(size)/1e6)
	}
	// loading one again from disk
	r2 := must(recognizer.New(config("exact", cache)))
	defer r2.Close()
	b2 := r2.(recognizer.Builder)
	must(b2.Build(v))
	for _, t := range d.Tags[:6] {
		if !t.Dictation {
			e := v
			e.Rule, e.Tags = "exact", t.on()
			fmt.Printf("from disk %s: %.3f s\n", t.Name, must(b2.Build(e)).Took.Seconds())
		}
	}
}

type outcome struct {
	Path, Text, Heard, Buffer, What string
	Set                             string `json:",omitempty"`
	Switched                        bool   // a buffer change came just before it
}

func judge(m *grammar.Matcher, c clip, heard []string) (string, string) {
	var ok []string
	for _, h := range heard {
		if x, on := m.Match(h); on {
			ok = append(ok, x.Text)
		}
	}
	all := strings.Join(heard, " | ")
	switch {
	case len(ok) == 1 && ok[0] == grammar.Normalize(c.Text):
		return "right", all
	case len(ok) > 0:
		return "wrong", all
	}
	return "refused", all
}

func matcher(d data, t tagset) *grammar.Matcher {
	v := d.vocab()
	return must(grammar.NewContext(v.Base, v.Client, "awake")).Switched(t.on())
}

func write(path string, out []outcome) {
	f := must(os.Create(path))
	defer f.Close()
	n := map[string]int{}
	for _, o := range out {
		n[strings.TrimSpace(o.Set+" "+o.What)]++
		json.NewEncoder(f).Encode(o)
	}
	fmt.Println(filepath.Base(path), len(out), n)
}

const chunk = recognizer.Rate / 20

func isolated(d data, rule, path string) {
	cs := clips()
	if n := os.Getenv("LIMIT"); n != "" {
		cs = cs[:must(strconv.Atoi(n))]
	}
	t := d.Tags[0]
	if os.Getenv("DICTATING") != "" {
		t = d.Tags[1]
	}
	m := matcher(d, t)
	out := make([]outcome, len(cs))
	cache := must(os.MkdirTemp("", "uniform-"))
	defer os.RemoveAll(cache)
	var wg sync.WaitGroup
	n := must(strconv.Atoi(cmp.Or(os.Getenv("WORKERS"), "4")))
	for w := range n {
		wg.Go(func() {
			r := must(recognizer.New(config(rule, cache)))
			defer r.Close()
			v := d.vocab()
			if rule != "" {
				e := v
				e.Rule, e.Tags = rule, t.on()
				must(r.(recognizer.Builder).Build(e))
			}
			r.(recognizer.Tagger).SetTags(t.on())
			for i := w; i < len(cs); i += n {
				r.(recognizer.Restarter).Restart()
				if err := r.SetVocabulary(v); err != nil {
					panic(err)
				}
				a := must(wav.Read(cs[i].Path))
				a.Samples = a.Samples[:min(len(a.Samples), 40*recognizer.Rate)]
				s := append(append(make([]float32, recognizer.Rate), a.Samples...), make([]float32, 2*recognizer.Rate)...)
				var heard []string
				for o := 0; o < len(s); o += chunk {
					if o > len(s)-2*recognizer.Rate && r.(recognizer.Idler).Idle() {
						break
					}
					for _, x := range must(recognizer.AcceptAll(r, s[o:min(o+chunk, len(s))])) {
						if x.Final && !x.Rejected {
							heard = append(heard, x.Text)
						}
					}
				}
				what, all := judge(m, cs[i], heard)
				out[i] = outcome{Path: filepath.Base(cs[i].Path), Text: cs[i].Text, Heard: all, What: what, Set: cs[i].Set}
			}
		})
	}
	wg.Wait()
	if f := recognizer.SearchFrames.Load(); f > 0 {
		fmt.Printf("build %.1f s; per frame: search %.0f us, model %.0f us, %d active; rss %.0f MB\n", float64(recognizer.BuildNs.Load())/1e9,
			float64(recognizer.SearchNs.Load()-0)/float64(f)/1e3, float64(recognizer.ModelNs.Load())/float64(f)/1e3, recognizer.SearchTokens.Load()/f, rss())
	}
	write(path, out)
}

// A day's work is mostly these.
var usual = []string{"elisp", "python + lsp", "org", "magit status", "commit message", "dired", "minibuffer", "eshell"}

func session(d data, rule, start, path string) {
	cs := clips()
	var buffers []tagset
	ms := map[string]*grammar.Matcher{}
	for _, t := range d.Tags {
		if !t.Dictation {
			buffers = append(buffers, t)
			ms[t.Name] = matcher(d, t)
		}
	}
	rand.New(rand.NewSource(1)).Shuffle(len(cs), func(i, j int) { cs[i], cs[j] = cs[j], cs[i] })
	var mu sync.Mutex
	var out []outcome
	var wg sync.WaitGroup
	const n = 4
	for w := range n {
		wg.Go(func() {
			rnd := rand.New(rand.NewSource(int64(w)))
			cache := must(os.MkdirTemp("", "uniform-"))
			defer os.RemoveAll(cache)
			v := d.vocab()
			if start == "warm" {
				r := must(recognizer.New(config(rule, cache)))
				for _, t := range buffers {
					e := v
					e.Rule, e.Tags = rule, t.on()
					must(r.(recognizer.Builder).Build(e))
				}
				r.Close()
			}
			r := must(recognizer.New(config(rule, cache)))
			defer r.Close()
			if err := r.SetVocabulary(v); err != nil {
				panic(err)
			}
			// Lay the clips out, a buffer change every two.
			type event struct {
				at int64
				t  tagset
			}
			type said struct {
				c        clip
				from, to int64
				t        tagset
				switched bool
			}
			var audio []float32
			var events []event
			var all []said
			sec := func(s float64) int64 { return int64(s * recognizer.Rate) }
			audio = make([]float32, recognizer.Rate)
			cur := buffers[0]
			events = append(events, event{0, cur})
			for i, k := w, 0; i < len(cs); i, k = i+n, k+1 {
				switched := false
				if k > 0 && k%2 == 0 {
					old := cur.Name
					for cur.Name == old {
						if rnd.Float64() < 0.8 {
							name := usual[rnd.Intn(len(usual))]
							cur = buffers[slices.IndexFunc(buffers, func(t tagset) bool { return t.Name == name })]
						} else {
							cur = buffers[rnd.Intn(len(buffers))]
						}
					}
					// The phrase ends 0.9 s after its speech, and Emacs
					// answers a little later.
					events = append(events, event{all[len(all)-1].to + sec(0.95+0.3*rnd.Float64()), cur})
					switched = true
				}
				if len(all) > 0 {
					next := all[len(all)-1].to + sec(1.0+0.6*rnd.Float64())
					audio = append(audio, make([]float32, max(next-int64(len(audio)), 0))...)
				}
				if _, ok := ms[cur.Name].Match(grammar.Normalize(cs[i].Text)); !ok {
					// Not a command here: say one that is off as silence.
					all = append(all, said{cs[i], int64(len(audio)), int64(len(audio)), cur, false})
					continue
				}
				a := must(wav.Read(cs[i].Path))
				from := int64(len(audio))
				audio = append(audio, a.Samples[:min(int(sec(cs[i].End)), len(a.Samples))]...)
				all = append(all, said{cs[i], from, int64(len(audio)), cur, switched})
			}
			audio = append(audio, make([]float32, 3*recognizer.Rate)...)

			heard := make([][]string, len(all))
			extra, late := 0, 0.0
			t0 := time.Now()
			for o := 0; o < len(audio); o += chunk {
				if d := time.Until(t0.Add(time.Duration(o) * time.Second / recognizer.Rate)); d > 0 {
					time.Sleep(d)
				} else {
					late = max(late, -d.Seconds())
				}
				for len(events) > 0 && events[0].at <= int64(o) {
					r.(recognizer.Tagger).SetTags(events[0].t.on())
					events = events[1:]
				}
				for _, x := range must(recognizer.AcceptAll(r, audio[o:min(o+chunk, len(audio))])) {
					if !x.Final || x.Rejected {
						continue
					}
					mid := (x.StartMs + x.EndMs) / 2 * recognizer.Rate / 1000
					k := -1
					for j, s := range all {
						if s.to > s.from && mid >= s.from && mid <= s.to+sec(0.9) {
							k = j
						}
					}
					if k < 0 {
						extra++
						continue
					}
					heard[k] = append(heard[k], x.Text)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			st := recognizer.CostOf(r)
			slices.Sort(st.SwitchMs)
			var sum float64
			for _, x := range st.ReplayS {
				sum += x
			}
			if len(st.ReplayS) > 0 {
				fmt.Printf("worker %d: %d switches, %d to the full graph, %d late; ms median %.0f max %.0f; replay mean %.2f s; most behind real time %.2f s; extra %d; rss %.0f MB\n", w, st.Switches, st.ToFull, st.Late,
					st.SwitchMs[len(st.SwitchMs)/2], st.SwitchMs[len(st.SwitchMs)-1], sum/float64(len(st.ReplayS)), late, extra, rss())
			} else {
				fmt.Printf("worker %d: behind %.2f s extra %d\n", w, late, extra)
			}
			for i, s := range all {
				if s.to > s.from {
					what, h := judge(ms[s.t.Name], s.c, heard[i])
					out = append(out, outcome{Path: filepath.Base(s.c.Path), Text: s.c.Text, Heard: h, Buffer: s.t.Name, What: what, Switched: s.switched})
				}
			}
		})
	}
	wg.Wait()
	write(path, out)
}

func main() {
	if p := os.Getenv("PROF"); p != "" {
		pprof.StartCPUProfile(must(os.Create(p)))
		defer pprof.StopCPUProfile()
	}
	d := load(os.Args[2])
	switch os.Args[1] {
	case "builds":
		builds(d)
	case "clips":
		isolated(d, os.Args[3], os.Args[4])
	case "session":
		session(d, os.Args[3], os.Args[4], os.Args[5])
	}
}

package recognizer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	_ "github.com/Chris-Peralta/incant/meanings"
)

func TestSize(t *testing.T) {
	for _, f := range []string{"solo", "tome"} {
		var d struct {
			Vocabulary grammar.Grammar
			Tags       []struct{ On []string }
		}
		b, err := os.ReadFile("../../../data/" + f + ".json")
		if err != nil {
			t.Skip(err)
		}
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		tv, err := loadVocab(Config{Mode: "ctc", ModelDir: filepath.Join(os.Getenv("INCANT"), "testdata/external/models/sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms")})
		if err != nil {
			t.Fatal(err)
		}
		v := Vocabulary{Name: "awake", Client: map[string]grammar.Grammar{"awake": d.Vocabulary}, Listen: []string{"awake"}, Base: base.Default()}
		v, _, _ = v.spelled(tv)
		m, err := v.matcher()
		if err != nil {
			t.Fatal(err)
		}
		for name, words := range map[string]func() *grammar.Graph{"full": m.Graph, "gated": m.GatedGraph} {
			at := time.Now()
			fs, err := buildCtcGraph(words(), tv, 8, 0)
			if err != nil {
				t.Fatal(err)
			}
			g := newSearchGraph(fs, tv)
			took := time.Since(at)
			fs = nil
			runtime.GC()
			size := len(g.final)*12 + (len(g.emit)+len(g.eps))*12
			s := &searchSegment{d: searchDecoder{g: g}, open: make([]bool, len(g.gates)+1), size: tv.Size()}
			s.search = newSearch(g, s.open)
			s.scores = make([]float32, 25*s.size) // 2 s
			for i := range s.scores {
				s.scores[i] = -7
			}
			var worst time.Duration
			for _, tags := range d.Tags {
				at := time.Now()
				s.setTags(map[string][]string{"awake": tags.On})
				worst = max(worst, time.Since(at))
			}
			fmt.Printf("%s %s: %d states, %d arcs, %d gates, %d MB, built in %.1f s, worst switch over 2 s of speech %.1f ms\n", f, name, len(g.final), len(g.emit)+len(g.eps), len(g.gates), size>>20, took.Seconds(), float64(worst.Microseconds())/1000)
		}
	}
}

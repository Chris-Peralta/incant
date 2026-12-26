package scorer

import (
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/Chris-Peralta/incant/internal/fixture"
	"github.com/Chris-Peralta/incant/internal/wav"
)

const (
	streaming    = "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms"
	parakeet     = "sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000"
	parakeetInt8 = parakeet + "-int8"
)

func config(t *testing.T, name string) Config {
	t.Helper()
	dir := filepath.Join("..", "..", "testdata", "external", "models", name)
	files, _ := filepath.Glob(filepath.Join(dir, "model*.onnx"))
	if len(files) != 1 {
		t.Skip("model not downloaded:", name)
	}
	return Config{Model: files[0], Tokens: filepath.Join(dir, "tokens.txt"), Threads: 1}
}

func open(t *testing.T, name string) Model {
	t.Helper()
	m, err := Open(config(t, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func newStream(t *testing.T, m Model) Stream {
	t.Helper()
	s, err := m.NewStream()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func accept(t *testing.T, s Stream, samples []float32) [][]float32 {
	t.Helper()
	rows, err := s.Accept(samples)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func score(t *testing.T, m Model, samples []float32) [][]float32 {
	t.Helper()
	rows, err := m.Score(samples)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// clips are the fixture's, or those SCORER_CLIPS matches, each with a
// second of silence after it.
func clips(t *testing.T) map[string][]float32 {
	t.Helper()
	pattern := os.Getenv("SCORER_CLIPS")
	if pattern == "" {
		pattern = fixture.Path("clips", "*.wav")
	}
	paths, _ := filepath.Glob(pattern)
	if len(paths) == 0 {
		t.Fatal("no clips at", pattern)
	}
	out := map[string][]float32{}
	for _, p := range paths {
		a, err := wav.Read(p)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(p)] = append(a.Samples, make([]float32, rate)...)
	}
	return out
}

// text is the greedy reading of rows.
func text(t *testing.T, c Config, rows [][]float32) string {
	t.Helper()
	b, err := os.ReadFile(c.Tokens)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	lines, prev := strings.Split(strings.TrimSpace(string(b)), "\n"), -1
	for _, r := range rows {
		best := slices.Index(r, slices.Max(r))
		if piece := lines[best][:strings.LastIndex(lines[best], " ")]; best != prev && piece != "<blk>" {
			out.WriteString(piece)
		}
		prev = best
	}
	return strings.TrimSpace(strings.ReplaceAll(out.String(), "▁", " "))
}

func same(a, b [][]float32) bool {
	return slices.EqualFunc(a, b, func(x, y []float32) bool {
		return slices.EqualFunc(x, y, func(p, q float32) bool { return math.Abs(float64(p-q)) < 1e-4 })
	})
}

// A difference here means that sherpa-onnx's features, or what it feeds
// the model, and ours have parted.
func TestAStreamingModelReadsAsInSherpaOnnx(t *testing.T) {
	c := config(t, streaming)
	m := open(t, streaming)
	var cfg sherpa.OnlineRecognizerConfig
	cfg.FeatConfig, cfg.DecodingMethod = sherpa.FeatureConfig{SampleRate: rate, FeatureDim: 80}, "greedy_search"
	cfg.ModelConfig.Tokens, cfg.ModelConfig.NumThreads, cfg.ModelConfig.NemoCtc.Model = c.Tokens, 1, c.Model
	rec := sherpa.NewOnlineRecognizer(&cfg)
	defer sherpa.DeleteOnlineRecognizer(rec)
	for name, samples := range clips(t) {
		theirs := sherpa.NewOnlineStream(rec)
		s := newStream(t, m)
		// Again after a reset, which keeps the audio not yet read.
		for range 2 {
			theirs.AcceptWaveform(rate, samples)
			for rec.IsReady(theirs) {
				rec.Decode(theirs)
			}
			want := strings.TrimSpace(rec.GetResult(theirs).Text)
			if got := text(t, c, accept(t, s, samples)); got != want {
				t.Errorf("%s: %q, sherpa-onnx %q", name, got, want)
			}
			rec.Reset(theirs)
			s.Reset()
		}
		sherpa.DeleteOnlineStream(theirs)
	}
}

func TestASegmentReadsAsInSherpaOnnx(t *testing.T) {
	c := config(t, parakeet)
	m := open(t, parakeet)
	var cfg sherpa.OfflineRecognizerConfig
	cfg.FeatConfig, cfg.DecodingMethod = sherpa.FeatureConfig{SampleRate: rate, FeatureDim: 80}, "greedy_search"
	cfg.ModelConfig.Tokens, cfg.ModelConfig.NumThreads, cfg.ModelConfig.NemoCTC.Model = c.Tokens, 1, c.Model
	rec := sherpa.NewOfflineRecognizer(&cfg)
	defer sherpa.DeleteOfflineRecognizer(rec)
	for name, samples := range clips(t) {
		theirs := sherpa.NewOfflineStream(rec)
		theirs.AcceptWaveform(rate, samples)
		rec.Decode(theirs)
		want := strings.TrimSpace(theirs.GetResult().Text)
		sherpa.DeleteOfflineStream(theirs)
		if got := text(t, c, score(t, m, samples)); got != want {
			t.Errorf("%s: %q, sherpa-onnx %q", name, got, want)
		}
	}
}

func TestAModelWithTheTokensOfAnotherIsRefused(t *testing.T) {
	for _, name := range []string{streaming, parakeetInt8} {
		c := config(t, name)
		c.Tokens = filepath.Join(t.TempDir(), "tokens.txt")
		if err := os.WriteFile(c.Tokens, []byte("a 0\nb 1\n<blk> 2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if m, err := Open(c); err == nil {
			m.Close()
			t.Errorf("%s opened with 3 tokens", name)
		}
	}
}

func TestAudioTooShortGivesNoRows(t *testing.T) {
	for _, n := range []int{0, 1, 100, 1000} {
		if rows := score(t, open(t, parakeetInt8), make([]float32, n)); len(rows) != 0 {
			t.Errorf("%d samples gave %d rows of a segment", n, len(rows))
		}
		if rows := accept(t, newStream(t, open(t, streaming)), make([]float32, n)); len(rows) != 0 {
			t.Errorf("%d samples gave %d rows of a stream", n, len(rows))
		}
	}
}

func TestStepsOfAStreamScoreAsTheWhole(t *testing.T) {
	m := open(t, streaming)
	for name, samples := range clips(t) {
		var steps [][]float32
		s := newStream(t, m)
		for part := range slices.Chunk(samples, rate/10) {
			steps = append(steps, accept(t, s, part)...)
		}
		if whole := accept(t, newStream(t, m), samples); len(whole) == 0 || !same(steps, whole) {
			t.Errorf("%s: %d rows in steps differ from %d at once", name, len(steps), len(whole))
		}
	}
}

func TestStreamsDoNotAffectEachOther(t *testing.T) {
	m := open(t, streaming)
	for name, samples := range clips(t) {
		alone := accept(t, newStream(t, m), samples)
		other := slices.Clone(samples)
		slices.Reverse(other)
		a, b := newStream(t, m), newStream(t, m)
		var beside sync.WaitGroup
		beside.Go(func() {
			for part := range slices.Chunk(other, rate/10) {
				if _, err := b.Accept(part); err != nil {
					t.Error(err)
				}
			}
		})
		var rows [][]float32
		for part := range slices.Chunk(samples, rate/10) {
			rows = append(rows, accept(t, a, part)...)
		}
		beside.Wait()
		if !same(rows, alone) {
			t.Errorf("%s: scored otherwise beside another stream", name)
		}
	}
}

func TestModelsAreToldApart(t *testing.T) {
	segment, streams := fixture.CTCMetadata(false), fixture.CTCMetadata(true)
	with := func(m map[string]string, k, v string) map[string]string {
		out := maps.Clone(m)
		out[k] = v
		if v == "-" {
			delete(out, k)
		}
		return out
	}
	file := func(content []byte) string {
		p := filepath.Join(t.TempDir(), "model.onnx")
		if err := os.WriteFile(p, content, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, c := range map[string]struct {
		metadata map[string]string
		want     Info
		refused  bool
	}{
		"segments":             {metadata: segment, want: Info{FrameSeconds: 0.04}},
		"unnormalized":         {metadata: with(segment, "normalize_type", "NA"), want: Info{FrameSeconds: 0.04}},
		"streaming":            {metadata: streams, want: Info{Streaming: true, FrameSeconds: 0.08, WindowSeconds: 0.65}},
		"another kind":         {metadata: with(segment, "model_type", "zipformer2"), refused: true},
		"no kind":              {metadata: with(segment, "model_type", "-"), refused: true},
		"GigaAM":               {metadata: with(segment, "is_giga_am", "1"), refused: true},
		"another normalizing":  {metadata: with(segment, "normalize_type", "all_features"), refused: true},
		"no subsampling":       {metadata: with(segment, "subsampling_factor", "-"), refused: true},
		"a cache size missing": {metadata: with(streams, "cache_last_time_dim2", "-"), refused: true},
		"no shift":             {metadata: with(streams, "chunk_shift", "-"), refused: true},
	} {
		got, err := Describe(file(fixture.ONNX(c.metadata)))
		if (err != nil) != c.refused || !c.refused && got != c.want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for _, content := range []string{"not a model", "\x3a\xff\xff\xff\x7f"} {
		if _, err := Describe(file([]byte(content))); err == nil {
			t.Errorf("%q was taken for a model", content)
		}
	}
}

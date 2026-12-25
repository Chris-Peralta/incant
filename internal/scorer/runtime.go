package scorer

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"

	ort "github.com/yalue/onnxruntime_go"

	// Loads the ONNX Runtime library that library names.
	_ "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// library names ONNX Runtime as sherpa-onnx's library loads it, so that
// both use the one copy.
func library() string {
	if runtime.GOOS == "darwin" {
		return "@rpath/libonnxruntime.dylib"
	}
	return "libonnxruntime.so"
}

var start = sync.OnceValue(func() error {
	ort.SetSharedLibraryPath(library())
	if err := ort.InitializeEnvironment(ort.WithLogLevelWarning()); err != nil {
		return fmt.Errorf("cannot start sherpa-onnx's ONNX Runtime, which must be no older than onnxruntime_go's: %w", err)
	}
	return nil
})

// minFrames is the fewest feature frames of a segment worth a run.
const minFrames = 9

type model struct {
	shape
	session *ort.DynamicAdvancedSession
	outputs int
	tokens  int
}

// Open loads a model, refusing those Describe does.
func Open(c Config) (Model, error) {
	h, err := readHeader(c.Model, true)
	if err != nil {
		return nil, err
	}
	s, err := h.shape(c.Model)
	if err != nil {
		return nil, err
	}
	inputs, outputs := 2, 1
	if s.window > 0 {
		inputs, outputs = 5, 5
	}
	if len(h.inputs) != inputs || len(h.outputs) < outputs {
		return nil, fmt.Errorf("%s has inputs %q and outputs %q, not a NeMo CTC model's", c.Model, h.inputs, h.outputs)
	}
	tokens, err := os.ReadFile(c.Tokens)
	if err != nil {
		return nil, err
	}
	if err := start(); err != nil {
		return nil, err
	}
	o, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer o.Destroy()
	threads := max(c.Threads, 1)
	if err := errors.Join(o.SetIntraOpNumThreads(threads), o.SetInterOpNumThreads(threads)); err != nil {
		return nil, err
	}
	session, err := ort.NewDynamicAdvancedSession(c.Model, h.inputs, h.outputs[:outputs], o)
	if err != nil {
		return nil, fmt.Errorf("cannot load %s: %w", c.Model, err)
	}
	m := &model{shape: s, session: session, outputs: outputs, tokens: len(bytes.Split(bytes.TrimSpace(tokens), []byte("\n")))}
	if err := m.try(); err != nil {
		m.Close()
		return nil, fmt.Errorf("cannot run %s: %w", c.Model, err)
	}
	return m, nil
}

// try runs the model once, on nothing, to fail now rather than on speech.
func (m *model) try() error {
	if m.window == 0 {
		_, _, err := m.run(make([][mels]float32, minFrames))
		return err
	}
	state, err := m.initial()
	if err != nil {
		return err
	}
	defer destroy(state...)
	_, next, err := m.run(make([][mels]float32, m.window), state...)
	destroy(next...)
	return err
}

func (m *model) Close() { m.session.Destroy() }

// destroy frees tensors, those that are nil too.
func destroy(tensors ...ort.Value) {
	for _, t := range tensors {
		if t != nil {
			t.Destroy()
		}
	}
}

// run scores frames, returning the model's other outputs.
func (m *model) run(frames [][mels]float32, state ...ort.Value) (rows [][]float32, next []ort.Value, err error) {
	x := make([]float32, mels*len(frames))
	for t := range frames {
		for b, v := range frames[t] {
			x[b*len(frames)+t] = v
		}
	}
	signal, err := ort.NewTensor(ort.NewShape(1, mels, int64(len(frames))), x)
	if err != nil {
		return nil, nil, err
	}
	defer destroy(signal)
	length, err := ort.NewTensor(ort.NewShape(1), []int64{int64(len(frames))})
	if err != nil {
		return nil, nil, err
	}
	defer destroy(length)
	out := make([]ort.Value, m.outputs)
	if err := m.session.Run(append([]ort.Value{signal, length}, state...), out); err != nil {
		return nil, nil, err
	}
	defer destroy(out[0])
	scores, ok := out[0].(*ort.Tensor[float32])
	if !ok || len(scores.GetShape()) != 3 || scores.GetShape()[2] != int64(m.tokens) {
		destroy(out[1:]...)
		return nil, nil, fmt.Errorf("the model scores %v, not the %d tokens of its tokens.txt", out[0].GetShape(), m.tokens)
	}
	p := append([]float32(nil), scores.GetData()...)
	for ; len(p) >= m.tokens; p = p[m.tokens:] {
		rows = append(rows, p[:m.tokens:m.tokens])
	}
	return rows, out[1:], nil
}

func (m *model) Score(samples []float32) ([][]float32, error) {
	if m.window > 0 {
		return nil, errors.New("a streaming model scores no whole segments")
	}
	frames := segmentFeatures(samples)
	if len(frames) < minFrames {
		return nil, nil
	}
	if m.perFeature {
		normalize(frames)
	}
	rows, _, err := m.run(frames)
	// A last row of fewer frames than the others is unsure of what it
	// hears. sherpa-onnx drops it too.
	return rows[:min(len(rows), len(frames)/m.subsampling)], err
}

func (m *model) NewStream() (Stream, error) {
	if m.window == 0 {
		return nil, errors.New("the model is not streaming")
	}
	return &stream{m: m}, nil
}

type stream struct {
	m        *model
	features features
	frames   [][mels]float32 // from where the next run starts
	state    []ort.Value     // the model's caches; none before the first run
}

func (s *stream) Accept(samples []float32) (rows [][]float32, err error) {
	s.frames = append(s.frames, s.features.accept(samples)...)
	// sherpa-onnx waits for a frame past the window.
	for len(s.frames) > s.m.window {
		if s.state == nil {
			if s.state, err = s.m.initial(); err != nil {
				return rows, err
			}
		}
		r, next, err := s.m.run(s.frames[:s.m.window], s.state...)
		s.frames = append(s.frames[:0], s.frames[s.m.shift:]...)
		if err != nil {
			return rows, err
		}
		destroy(s.state...)
		destroy(next[0]) // how many rows there are
		s.state = next[1:]
		rows = append(rows, r...)
	}
	return rows, nil
}

// initial is the caches a stream starts with.
func (m *model) initial() ([]ort.Value, error) {
	channel, err := ort.NewEmptyTensor[float32](ort.NewShape(1, m.channel[0], m.channel[1], m.channel[2]))
	if err != nil {
		return nil, err
	}
	time, err := ort.NewEmptyTensor[float32](ort.NewShape(1, m.time[0], m.time[1], m.time[2]))
	if err != nil {
		destroy(channel)
		return nil, err
	}
	filled, err := ort.NewEmptyTensor[int64](ort.NewShape(1))
	if err != nil {
		destroy(channel, time)
		return nil, err
	}
	return []ort.Value{channel, time, filled}, nil
}

func (s *stream) Reset() {
	destroy(s.state...)
	s.state = nil
}

func (s *stream) Close() { s.Reset() }

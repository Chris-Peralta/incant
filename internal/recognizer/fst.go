package recognizer

import (
	"bufio"
	"encoding/binary"
	"io"
	"math"
	"os"
)

// fstArc is an arc of an OpenFst StdArc (tropical float weight) FST.
type fstArc struct {
	ilabel, olabel int32
	weight         float32
	next           int32
}

type fst struct {
	start  int32
	finals map[int32]float32
	arcs   [][]fstArc
}

func newFst() *fst { return &fst{finals: map[int32]float32{}} }

func (f *fst) addState() int32 {
	f.arcs = append(f.arcs, nil)
	return int32(len(f.arcs) - 1)
}

func (f *fst) addArc(from int32, a fstArc) { f.arcs[from] = append(f.arcs[from], a) }

// writeFile saves f in OpenFst's binary "vector" format, which
// sherpa-onnx reads with fst::VectorFst<StdArc>::Read.
func (f *fst) writeFile(path string) error {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(out)
	if err := f.write(w); err != nil {
		out.Close()
		return err
	}
	if err := w.Flush(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func (f *fst) write(w io.Writer) error {
	le := binary.LittleEndian
	put := func(v any) error { return binary.Write(w, le, v) }
	str := func(s string) error {
		if err := put(int32(len(s))); err != nil {
			return err
		}
		_, err := io.WriteString(w, s)
		return err
	}
	numArcs := 0
	for _, a := range f.arcs {
		numArcs += len(a)
	}
	const (
		magic    = 2125659606
		version  = 2
		expanded = 0x1
		mutable  = 0x2
	)
	for _, step := range []func() error{
		func() error { return put(int32(magic)) },
		func() error { return str("vector") },
		func() error { return str("standard") },
		func() error { return put(int32(version)) },
		func() error { return put(int32(0)) }, // flags: no symbol tables
		func() error { return put(uint64(expanded | mutable)) },
		func() error { return put(int64(f.start)) },
		func() error { return put(int64(len(f.arcs))) },
		func() error { return put(int64(numArcs)) },
	} {
		if err := step(); err != nil {
			return err
		}
	}
	for s, arcs := range f.arcs {
		final := float32(math.Inf(1))
		if w, ok := f.finals[int32(s)]; ok {
			final = w
		}
		if err := put(final); err != nil {
			return err
		}
		if err := put(int64(len(arcs))); err != nil {
			return err
		}
		for _, a := range arcs {
			for _, v := range []any{a.ilabel, a.olabel, a.weight, a.next} {
				if err := put(v); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

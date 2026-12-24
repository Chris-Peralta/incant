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
	gates  []string // an arc of olabel i+1 passes gates[i]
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
	str := func(b []byte, s string) []byte {
		return append(le.AppendUint32(b, uint32(len(s))), s...)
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
	b := le.AppendUint32(nil, magic)
	b = str(b, "vector")
	b = str(b, "standard")
	b = le.AppendUint32(b, version)
	b = le.AppendUint32(b, 0) // flags: no symbol tables
	b = le.AppendUint64(b, expanded|mutable)
	b = le.AppendUint64(b, uint64(f.start))
	b = le.AppendUint64(b, uint64(len(f.arcs)))
	b = le.AppendUint64(b, uint64(numArcs))
	for s, arcs := range f.arcs {
		if len(b) > 1<<20 {
			if _, err := w.Write(b); err != nil {
				return err
			}
			b = b[:0]
		}
		final := float32(math.Inf(1))
		if w, ok := f.finals[int32(s)]; ok {
			final = w
		}
		b = le.AppendUint32(b, math.Float32bits(final))
		b = le.AppendUint64(b, uint64(len(arcs)))
		for _, a := range arcs {
			b = le.AppendUint32(b, uint32(a.ilabel))
			b = le.AppendUint32(b, uint32(a.olabel))
			b = le.AppendUint32(b, math.Float32bits(a.weight))
			b = le.AppendUint32(b, uint32(a.next))
		}
	}
	_, err := w.Write(b)
	return err
}

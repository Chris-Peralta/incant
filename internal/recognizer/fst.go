package recognizer

// fstArc is an arc that reads ilabel, or nothing when it is 0. One with a
// gate, a place in the fst's gates plus one, is there while that is open.
type fstArc struct {
	ilabel int32
	gate   int32
	weight float32
	next   int32
}

// fst is a weighted graph being built, its costs added along a path.
type fst struct {
	start  int32
	finals map[int32]float32
	arcs   [][]fstArc
	gates  []string
}

func newFst() *fst { return &fst{finals: map[int32]float32{}} }

func (f *fst) addState() int32 {
	f.arcs = append(f.arcs, nil)
	return int32(len(f.arcs) - 1)
}

func (f *fst) addArc(from int32, a fstArc) { f.arcs[from] = append(f.arcs[from], a) }

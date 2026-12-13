package main

import (
	"fmt"
	"hash/fnv"
	"math"
	"path/filepath"
	"sort"

	"github.com/Chris-Peralta/incant/testset"
)

// sampleClips keeps the given fraction of each directory's clips (one per
// negatives source), chosen by a hash so every run and grammar sees the
// same subset. A sampled command keeps all of its clips.
func sampleClips(clips []testset.Clip, fraction float64) []testset.Clip {
	if fraction >= 1 {
		return clips
	}
	units := map[string]map[string]uint64{} // directory -> unit -> hash
	for _, c := range clips {
		dir := filepath.Dir(c.Path)
		if units[dir] == nil {
			units[dir] = map[string]uint64{}
		}
		u := sampleUnit(c)
		units[dir][u] = hash(u)
	}
	keep := map[string]bool{}
	for dir, hashes := range units {
		var names []string
		for u := range hashes {
			names = append(names, u)
		}
		sort.Slice(names, func(i, k int) bool { return hashes[names[i]] < hashes[names[k]] })
		for _, u := range names[:int(math.Ceil(fraction*float64(len(names))))] {
			keep[dir+"\x00"+u] = true
		}
	}
	var out []testset.Clip
	for _, c := range clips {
		if keep[filepath.Dir(c.Path)+"\x00"+sampleUnit(c)] {
			out = append(out, c)
		}
	}
	return out
}

func sampleUnit(c testset.Clip) string {
	if c.CommandID != 0 {
		return fmt.Sprintf("command %d", c.CommandID)
	}
	return filepath.Base(c.Path)
}

func hash(s string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(s))
	return h.Sum64()
}

package recognizer

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// graphCache keeps built CTC graphs on disk by what they are built from,
// so a vocabulary built by an earlier process is not built again. It
// keeps the keep graphs used last.
type graphCache struct {
	dir  string
	keep int
}

// built identifies what builds a graph: this program and the files the
// tokens are read from, so an upgrade or another model builds afresh.
func built(cfg Config) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", ExecutableHash())
	for _, p := range []string{filepath.Join(cfg.ModelDir, "tokens.txt"), filepath.Join(cfg.ModelDir, "bpe.model"), cfg.BPEModel} {
		fmt.Fprintf(h, "%s\x00%s\x00", p, fileHash(p))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// ExecutableHash is the hash of this program's file, read once a run:
// it cannot change while the program runs.
var ExecutableHash = sync.OnceValue(func() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return fileHash(p)
})

// fileHash is the hash of the file at p, or "" when there is none.
func fileHash(p string) string {
	b, err := os.ReadFile(p)
	if p == "" || err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (c graphCache) key(cfg Config, v Vocabulary, garbage, entry, free, freeEntry float32) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%g\x00%g\x00%g\x00%g", built(cfg), v.key(), cfg.ModelDir, garbage, entry, free, freeEntry)))
}

func (c graphCache) path(key string) string { return filepath.Join(c.dir, key+".fst") }

// get is key's graph when it is cached, marked as used now.
func (c graphCache) get(key string) (*searchGraph, bool) {
	p := c.path(key)
	now := time.Now()
	if os.Chtimes(p, now, now) != nil {
		return nil, false
	}
	g, err := readSearchGraph(p)
	return g, err == nil
}

// put caches g as key's graph. Another process may be writing the same
// graph: each writes its own file, and the last rename wins with the same
// content.
func (c graphCache) put(key string, g *searchGraph) error {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, key+".*.tmp")
	if err != nil {
		return err
	}
	tmp.Close()
	if err := g.writeFile(tmp.Name()); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	p := c.path(key)
	if err := os.Rename(tmp.Name(), p); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	c.prune()
	return nil
}

// prune removes all but the keep graphs used last, and temporary files
// a killed process left an hour ago or more.
func (c graphCache) prune() {
	entries, _ := os.ReadDir(c.dir)
	type graph struct {
		path string
		used time.Time
	}
	var graphs []graph
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		p := filepath.Join(c.dir, e.Name())
		switch filepath.Ext(e.Name()) {
		case ".fst":
			graphs = append(graphs, graph{p, info.ModTime()})
		case ".tmp":
			if time.Since(info.ModTime()) > time.Hour {
				os.Remove(p)
			}
		}
	}
	slices.SortFunc(graphs, func(a, b graph) int { return cmp.Compare(b.used.UnixNano(), a.used.UnixNano()) })
	for _, g := range graphs[min(c.keep, len(graphs)):] {
		os.Remove(g.path)
	}
}

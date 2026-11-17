package recognizer

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestWorkDirRemovesOnlyThoseNoProcessHolds(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	hour := time.Now().Add(-time.Hour)
	lockIn := func(name string, made time.Time) *os.File {
		f, err := os.Create(filepath.Join(root, name, "lock"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		if err := os.Chtimes(f.Name(), made, made); err != nil {
			t.Fatal(err)
		}
		return f
	}
	for _, name := range []string{"voiced-held", "voiced-gone", "voiced-new", "voiced-unlocked", "other"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	held := lockIn("voiced-held", hour)
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	lockIn("voiced-gone", hour)
	lockIn("voiced-new", time.Now())
	dir, lock, err := workDir()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	entries, _ := os.ReadDir(root)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	want := []string{"voiced-held", "voiced-new", "voiced-unlocked", "other", filepath.Base(dir)}
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}
}

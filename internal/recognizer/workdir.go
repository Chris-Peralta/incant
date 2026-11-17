package recognizer

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// workDir makes the directory this process builds its graphs in, and
// locks it for as long as the returned file stays open. It first removes
// those no process holds: a killed process never removes its own, and
// /tmp is often in memory.
func workDir() (string, *os.File, error) {
	root := os.TempDir()
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if dir := filepath.Join(root, e.Name()); strings.HasPrefix(e.Name(), "voiced-") && abandoned(dir) {
			os.RemoveAll(dir)
		}
	}
	dir, err := os.MkdirTemp("", "voiced-")
	if err != nil {
		return "", nil, err
	}
	lock, err := os.Create(filepath.Join(dir, "lock"))
	if err == nil {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	if err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, lock, nil
}

// abandoned reports whether dir has a lock no process holds. A lock made
// in the last minute may not be taken yet.
func abandoned(dir string) bool {
	f, err := os.Open(filepath.Join(dir, "lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || time.Since(info.ModTime()) < time.Minute {
		return false
	}
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

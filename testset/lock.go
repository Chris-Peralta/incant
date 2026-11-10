package testset

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

// HeavyThreads is the default thread budget of a bake-off or test-audio
// run: a quarter of the logical CPUs. Half has still hung the author's
// machine (VERIFICATION.md).
func HeavyThreads() int { return max(2, runtime.NumCPU()/4) }

// LockHeavy takes the lock that bake-offs and test-audio rendering share,
// so they never run at once: sustained load on every core has hung the
// author's machine. It fails at once if another run holds the lock.
func LockHeavy(root string) (unlock func(), err error) {
	dir := filepath.Join(root, "testdata", "external")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".heavy.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another bake-off or test-audio run is going; run one at a time")
	}
	return func() { f.Close() }, nil
}

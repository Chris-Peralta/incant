package recognizer

import (
	"runtime"
	"syscall"
)

// aheadNice is how much less CPU a build ahead of use gets than
// recognition, as nice(1) counts.
const aheadNice = 10

// LowPriority runs f on a thread of its own at a lower priority, which
// ends with it, since an unprivileged thread cannot raise its priority
// back.
func LowPriority(f func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread exits with the goroutine
		tid := syscall.Gettid()
		// Getpriority returns 20 minus the thread's nice value.
		if p, err := syscall.Getpriority(syscall.PRIO_PROCESS, tid); err == nil {
			syscall.Setpriority(syscall.PRIO_PROCESS, tid, min(20-p+aheadNice, 19))
		}
		done <- f()
	}()
	return <-done
}

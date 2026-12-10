//go:build !linux

package recognizer

// LowPriority runs f: only Linux sets one thread's priority so far.
func LowPriority(f func() error) error { return f() }

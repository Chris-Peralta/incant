//go:build darwin && !cgo

package peer

// Exe needs libproc, so cgo.
func Exe(pid int) (string, error) { return "", ErrUnsupported }

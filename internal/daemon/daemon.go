// Package daemon is the platform side of Incant's daemon and relay: the
// endpoint in a directory of the user's own, the lock one daemon holds,
// starting a daemon detached and sending its output to its log. It
// builds without the recognizer, on Linux, macOS and Windows.
package daemon

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// RuntimeDir is the directory of Incant's endpoint: in the user's own
// runtime directory, never a shared one such as /tmp.
func RuntimeDir() (string, error) {
	d := os.Getenv(RuntimeVar)
	if d == "" {
		return "", fmt.Errorf("%s is not set: Incant keeps its socket only in a directory of the user's own", RuntimeVar)
	}
	return filepath.Join(d, "incant"), nil
}

// Endpoint is the daemon's socket and lock file, in Dir.
type Endpoint struct{ Dir, Socket, Lock string }

func Find() (Endpoint, error) {
	dir, err := RuntimeDir()
	if err != nil {
		return Endpoint{}, err
	}
	return Endpoint{Dir: dir, Socket: filepath.Join(dir, "incant.sock"), Lock: filepath.Join(dir, "incant.pid")}, nil
}

// Dial connects to the daemon's socket.
func (ep Endpoint) Dial() (net.Conn, error) { return net.Dial("unix", ep.Socket) }

// Listen listens on the socket, removing one a dead daemon left: the
// caller holds the lock. Only the user may connect.
func (ep Endpoint) Listen() (net.Listener, error) {
	os.Remove(ep.Socket)
	ln, err := net.Listen("unix", ep.Socket)
	if err != nil {
		return nil, err
	}
	if err := socketUserOnly(ep.Socket); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// TakeLock holds the daemon's lock file, failing when another daemon
// holds it.
func (ep Endpoint) TakeLock(wait time.Duration) (*os.File, error) {
	f, err := os.OpenFile(ep.Lock, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	// A daemon exiting holds the lock after its socket is gone: wait
	// for it, but not for one that answers.
	for end := time.Now().Add(wait); Lock(f, false) != nil; {
		if c, err := ep.Dial(); err == nil {
			c.Close()
			f.Close()
			return nil, errors.New("another daemon runs")
		}
		if time.Now().After(end) {
			f.Close()
			return nil, errors.New("another daemon holds the lock and does not answer")
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.Truncate(0)
	f.Seek(0, 0)
	fmt.Fprintf(f, "%d\n", os.Getpid())
	return f, nil
}

// LockFree says no daemon holds the lock.
func (ep Endpoint) LockFree() bool {
	f, err := os.OpenFile(ep.Lock, os.O_RDWR, 0)
	if err != nil {
		return true
	}
	defer f.Close()
	if Lock(f, false) != nil {
		return false
	}
	unlock(f)
	return true
}

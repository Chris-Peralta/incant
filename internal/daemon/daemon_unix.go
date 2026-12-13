//go:build !windows

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// RuntimeVar names the user's runtime directory: per user on macOS
// TMPDIR is.
var RuntimeVar = map[bool]string{true: "TMPDIR", false: "XDG_RUNTIME_DIR"}[runtime.GOOS == "darwin"]

// UserDir makes dir, readable by the user only, refusing one another
// user owns or a link.
func UserDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s belongs to another user", dir)
	}
	return os.Chmod(dir, 0o700)
}

func socketUserOnly(path string) error { return os.Chmod(path, 0o600) }

// Lock locks f, waiting for it when wait is set, else failing when
// another process holds it.
func Lock(f *os.File, wait bool) error {
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	return syscall.Flock(int(f.Fd()), how)
}

func unlock(f *os.File) { syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

// Detach has cmd start in a session of its own, with no terminal.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// RedirectOutput sends the process's stdout and stderr to f, so what
// libraries print reaches the daemon's log.
func RedirectOutput(f *os.File) {
	unix.Dup2(int(f.Fd()), 1)
	unix.Dup2(int(f.Fd()), 2)
}

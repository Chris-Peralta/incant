//go:build !windows

package daemon

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func detached() bool {
	sid, err := unix.Getsid(0)
	return err == nil && sid == os.Getpid()
}

// othersAdmitted says whom but the user path's mode admits.
func othersAdmitted(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is %v, open to others", path, info.Mode().Perm())
	}
	return nil
}

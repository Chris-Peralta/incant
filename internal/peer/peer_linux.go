package peer

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// PID is the process that connected c (SO_PEERCRED), refusing another
// user's.
func PID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	if int(cred.Uid) != os.Getuid() {
		return 0, fmt.Errorf("user %d is not this daemon's", cred.Uid)
	}
	return int(cred.Pid), nil
}

// Exe is the path of pid's executable, as it was when the process
// started, though it has been replaced since.
func Exe(pid int) (string, error) {
	exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	return strings.TrimSuffix(exe, " (deleted)"), err
}

// Parent is pid's parent process.
func Parent(pid int) (int, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	// The command name, in parentheses, may hold spaces.
	s := string(data)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if len(fields) < 2 {
		return 0, fmt.Errorf("no parent in /proc/%d/stat", pid)
	}
	return strconv.Atoi(fields[1])
}

//go:build !linux && !darwin

package peer

import "net"

func PID(c *net.UnixConn) (int, error) { return 0, ErrUnsupported }

func Exe(pid int) (string, error) { return "", ErrUnsupported }

func Parent(pid int) (int, error) { return 0, ErrUnsupported }

//go:build linux || darwin

package peer

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTheProcessAtTheOtherEndIsNamed(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	client, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	c, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	pid, err := PID(c)
	if err != nil || pid != os.Getpid() {
		t.Fatalf("pid %d, %v; this is %d", pid, err, os.Getpid())
	}
	exe, err := Exe(pid)
	if err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	a, err1 := os.Stat(exe)
	b, err2 := os.Stat(self)
	if err1 != nil || err2 != nil || !os.SameFile(a, b) {
		t.Errorf("executable %q, this is %q", exe, self)
	}
	if parent, err := Parent(pid); err != nil || parent != os.Getppid() {
		t.Errorf("parent %d, %v; this one's is %d", parent, err, os.Getppid())
	}
}

func TestAProcessStartedThroughALinkIsNamedByItsFile(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip(err)
	}
	file, err := filepath.EvalSymlinks(sleep)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "s")
	if err := os.Symlink(sleep, link); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(link, "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	if exe, err := Exe(cmd.Process.Pid); err != nil || exe != file {
		t.Errorf("executable %q, %v; want %q", exe, err, file)
	}
}

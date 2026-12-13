package daemon

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The test binary is also the daemon a test starts.
func TestMain(m *testing.M) {
	if os.Getenv("INCANT_DAEMON_TEST") == "serve" {
		os.Exit(serve())
	}
	os.Exit(m.Run())
}

// serve is a daemon: it takes the lock, listens, tells each client its
// pid and whether it is detached, and exits when one says "stop".
func serve() int {
	ep, err := Find()
	if err == nil {
		err = UserDir(ep.Dir)
	}
	if err != nil {
		return 1
	}
	lock, err := ep.TakeLock(5 * time.Second)
	if err != nil {
		return 1
	}
	defer lock.Close()
	ln, err := ep.Listen()
	if err != nil {
		return 1
	}
	defer os.Remove(ep.Socket)
	defer ln.Close()
	for {
		c, err := ln.Accept()
		if err != nil {
			return 1
		}
		fmt.Fprintf(c, "%d %t\n", os.Getpid(), detached())
		line, _ := bufio.NewReader(c).ReadString('\n')
		c.Close()
		if strings.TrimSpace(line) == "stop" {
			return 0
		}
	}
}

// start starts the test binary as a detached daemon in a runtime
// directory of the test's.
func start(t *testing.T) (Endpoint, int) {
	// A short directory: a socket's path has a length limit.
	dir, err := os.MkdirTemp("", "i")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv(RuntimeVar, dir)
	ep, err := Find()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "INCANT_DAEMON_TEST=serve")
	Detach(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	go cmd.Wait()
	t.Cleanup(func() { cmd.Process.Kill() })
	return ep, pid
}

// ask connects to the daemon, waiting for it to listen, and says line.
func ask(t *testing.T, ep Endpoint, line string) string {
	var c net.Conn
	var err error
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if c, err = ep.Dial(); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("no daemon answers: %v", err)
	}
	defer c.Close()
	got, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(c, line)
	return strings.TrimSpace(got)
}

func TestADetachedDaemonAnswersAClient(t *testing.T) {
	ep, pid := start(t)
	if got, want := ask(t, ep, "hello"), fmt.Sprintf("%d true", pid); got != want {
		t.Fatalf("the daemon says %q, want %q (its pid, detached)", got, want)
	}
}

func TestASecondDaemonDoesNotStart(t *testing.T) {
	ep, _ := start(t)
	ask(t, ep, "hello")
	if ep.LockFree() {
		t.Fatal("the lock is free while a daemon runs")
	}
	if _, err := ep.TakeLock(100 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "another daemon runs") {
		t.Fatalf("taking the lock while a daemon runs: %v", err)
	}
	ask(t, ep, "stop")
	for end := time.Now().Add(10 * time.Second); !ep.LockFree(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the lock is held after the daemon stopped")
		}
	}
	lock, err := ep.TakeLock(time.Second)
	if err != nil {
		t.Fatalf("taking the lock once the daemon stopped: %v", err)
	}
	lock.Close()
}

func TestTheEndpointAdmitsTheUserAlone(t *testing.T) {
	ep, _ := start(t)
	ask(t, ep, "hello")
	paths := []string{ep.Dir, ep.Lock}
	// Windows reads no socket's security through its path; it has the
	// directory's.
	if runtime.GOOS != "windows" {
		paths = append(paths, ep.Socket)
	}
	for _, p := range paths {
		if err := othersAdmitted(p); err != nil {
			t.Error(err)
		}
	}
}

func TestAUserDirTakesBackAnOpenDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "incant")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := othersAdmitted(dir); err == nil {
		t.Fatal("a new directory admits only its user already, so the test shows nothing")
	}
	if err := UserDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := othersAdmitted(dir); err != nil {
		t.Fatal(err)
	}
}

func TestAUserDirRefusesALink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "incant")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("making a link: %v", err)
	}
	if err := UserDir(link); err == nil {
		t.Fatal("UserDir took a link")
	}
}

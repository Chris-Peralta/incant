package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Chris-Peralta/incant/internal/daemon"
	"github.com/Chris-Peralta/incant/internal/protocol"
)

// daemonFlags parses a relay's args: the engine's flags, passed to a
// daemon it starts, and its own.
func daemonFlags(name string, args []string) (daemonArgs []string, detach string) {
	var o options
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	o.flags(fs)
	fs.StringVar(&detach, "detach", "auto", "how to start a daemon: systemd (a systemd-run --user unit, stopped with the session), setsid, or auto (systemd where there is a user manager)")
	parseFlags(fs, args)
	fs.Visit(func(f *flag.Flag) {
		// A flag given its default asks for the daemon one without it does.
		if f.Name != "detach" && f.Value.String() != f.DefValue {
			daemonArgs = append(daemonArgs, "-"+f.Name+"="+f.Value.String())
		}
	})
	if daemonArgs == nil {
		daemonArgs = []string{}
	}
	return daemonArgs, detach
}

func runConnect(args []string) int {
	daemonArgs, detach := daemonFlags("connect", args)
	c, br, err := ensureDaemon(daemonArgs, detach)
	if err != nil {
		fmt.Fprintf(os.Stderr, "incant connect: %v\n", err)
		return 1
	}
	go func() {
		io.Copy(c, os.Stdin)
		// The client is gone: the daemon ends its side.
		c.(*net.UnixConn).CloseWrite()
	}()
	if _, err := io.Copy(os.Stdout, br); err != nil {
		return 1
	}
	return 0
}

func runEndpoint(args []string) int {
	daemonArgs, detach := daemonFlags("endpoint", args)
	c, _, err := ensureDaemon(daemonArgs, detach)
	if err != nil {
		fmt.Fprintf(os.Stderr, "incant endpoint: %v\n", err)
		return 1
	}
	c.Close()
	ep, _ := daemon.Find()
	fmt.Println(ep.Socket)
	return 0
}

// ensureDaemon connects to the daemon, starting it if none answers. A
// daemon of another build or flags is restarted when no client is
// connected; with clients, it is used if it speaks this protocol.
func ensureDaemon(daemonArgs []string, detach string) (net.Conn, *bufio.Reader, error) {
	switch runtime.GOOS {
	case "linux":
	case "darwin":
		// The daemon must be the app, which holds the microphone permission.
		if exe, _ := selfExe(); !inAppBundle(exe) {
			return nil, nil, fmt.Errorf("on macOS Incant's daemon is Incant.app: run the incant inside it, "+
				"Incant.app/Contents/MacOS/incant, not %s", exe)
		}
	default:
		// Every client would be unapproved: identity is read on Linux and macOS only.
		return nil, nil, errors.New("the daemon runs on Linux and macOS only so far: run incant stdio")
	}
	ep, err := daemon.Find()
	if err != nil {
		return nil, nil, err
	}
	for range 3 {
		c, err := ep.Dial()
		if err != nil {
			if err := startDaemon(ep, daemonArgs, detach); err != nil {
				return nil, nil, err
			}
			if c, err = waitDial(ep, 30*time.Second); err != nil {
				return nil, nil, err
			}
		}
		br := handshakeReader(c)
		st, err := askStatus(c, br)
		if err != nil {
			c.Close()
			return nil, nil, fmt.Errorf("the daemon did not answer: %v", err)
		}
		if st.Build == build() && slices.Equal(st.Args, daemonArgs) {
			return c, br, nil
		}
		if len(st.Clients) == 0 {
			if err := shutdownIdle(c, br); err == nil {
				waitGone(ep, 10*time.Second)
				continue
			}
		}
		if st.ProtocolVersion != protocol.Version {
			c.Close()
			return nil, nil, fmt.Errorf("the daemon running is incant %s, protocol %d, and this is incant %s, protocol %d; "+
				"it is restarted once its clients (%s) leave", st.EngineVersion, st.ProtocolVersion, version, protocol.Version, clientNames(st))
		}
		fmt.Fprintf(os.Stderr, "incant connect: the daemon running is incant %s (build %s, flags %q), this is %s (build %s, flags %q); "+
			"using it, as other clients (%s) are connected\n", st.EngineVersion, st.Build, st.Args, version, build(), daemonArgs, clientNames(st))
		return c, br, nil
	}
	return nil, nil, errors.New("the daemon did not restart")
}

// handshakeReader reads a relay's connection: of the size
// protocol.Conn reads with, so a request reads through it and leaves what
// follows its reply for the client.
func handshakeReader(c net.Conn) *bufio.Reader { return bufio.NewReaderSize(c, 1<<16) }

func clientNames(st protocol.Status) string {
	var names []string
	for _, c := range st.Clients {
		names = append(names, fmt.Sprintf("%q run by %s", c.Name, c.Identity))
	}
	return strings.Join(names, ", ")
}

// request sends one request on a connection not yet initialized and
// reads its reply.
func request(c net.Conn, br *bufio.Reader, method string, params, result any) error {
	conn := protocol.NewConn(br, c)
	if _, err := conn.Request(method, params); err != nil {
		return err
	}
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	for {
		m, err := conn.Read()
		if err != nil {
			return err
		}
		if m.Method != "" {
			continue
		}
		if m.Error != nil {
			return m.Error
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(m.Result, result)
	}
}

func askStatus(c net.Conn, br *bufio.Reader) (protocol.Status, error) {
	var st protocol.Status
	err := request(c, br, "status", nil, &st)
	return st, err
}

func shutdownIdle(c net.Conn, br *bufio.Reader) error {
	defer c.Close()
	return request(c, br, "shutdown", protocol.ShutdownParams{IfIdle: true}, nil)
}

// waitGone waits for a daemon asked to exit to let go of its lock.
func waitGone(ep daemon.Endpoint, d time.Duration) {
	for end := time.Now().Add(d); time.Now().Before(end) && !ep.LockFree(); {
		time.Sleep(20 * time.Millisecond)
	}
}

func waitDial(ep daemon.Endpoint, d time.Duration) (net.Conn, error) {
	var err error
	for end := time.Now().Add(d); time.Now().Before(end); {
		var c net.Conn
		if c, err = ep.Dial(); err == nil {
			return c, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	p, _ := logPath()
	return nil, fmt.Errorf("the daemon did not start: %v (its log: %s)", err, p)
}

// startDaemon starts this binary as the daemon, detached: in its own
// session with no terminal, as a systemd user unit where there is a
// user manager, so it stops when the user logs out.
func startDaemon(ep daemon.Endpoint, daemonArgs []string, detach string) error {
	if err := daemon.UserDir(ep.Dir); err != nil {
		return err
	}
	exe, err := selfExe()
	if err != nil {
		return err
	}
	args := append([]string{"daemon"}, daemonArgs...)
	if app, ok := appBundle(exe); ok && runtime.GOOS == "darwin" {
		// Launch Services makes the app responsible for itself, so the
		// microphone permission is Incant's, and the login session's.
		out, err := exec.Command("open", openArgs(app, args)...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("open %s: %v: %s", app, err, out)
		}
		return nil
	}
	if detach == "systemd" || detach == "auto" && userManager() {
		run := []string{"--user", "--quiet", "--collect", "--unit=incant-daemon",
			"--description=Incant speech engine", "--property=KillSignal=SIGTERM"}
		for _, name := range passedEnv {
			if v, ok := os.LookupEnv(name); ok {
				run = append(run, "--setenv="+name+"="+v)
			}
		}
		cmd := exec.Command("systemd-run", append(append(run, exe), args...)...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		if detach == "systemd" {
			return fmt.Errorf("systemd-run: %v: %s", err, out)
		}
	}
	cmd := exec.Command(exe, args...)
	daemon.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// passedEnv are the variables a systemd unit gets from the relay: where
// Incant keeps its files, and what the recognizer reads.
var passedEnv = []string{"INCANT_CONFIG_DIR", "INCANT_DATA_DIR", "INCANT_CACHE_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME",
	"XDG_DATA_HOME", "XDG_RUNTIME_DIR", "TMPDIR", "LD_LIBRARY_PATH", "PULSE_SERVER", "PIPEWIRE_REMOTE"}

// appBundle is the app bundle exe is the executable of, if it is one:
// Incant.app/Contents/MacOS/incant.
func appBundle(exe string) (string, bool) {
	macOS := filepath.Dir(exe)
	contents := filepath.Dir(macOS)
	app := filepath.Dir(contents)
	ok := filepath.Base(macOS) == "MacOS" && filepath.Base(contents) == "Contents" && strings.HasSuffix(app, ".app")
	return app, ok
}

func inAppBundle(exe string) bool {
	_, ok := appBundle(exe)
	return ok
}

// openArgs has open(1) start a new instance of app in the background,
// with the variables passed to a daemon and args.
func openArgs(app string, args []string) []string {
	out := []string{"-n", "-g", "-a", app}
	for _, name := range passedEnv {
		if v, ok := os.LookupEnv(name); ok {
			out = append(out, "--env", name+"="+v)
		}
	}
	return append(append(out, "--args"), args...)
}

// userManager says a systemd user manager runs for this session.
func userManager() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return false
	}
	return exists(filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "systemd", "private"))
}

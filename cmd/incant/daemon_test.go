package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/daemon"
	"github.com/Chris-Peralta/incant/internal/protocol"
)

// The test binary is incant too, run as a client's relay and as the
// daemon it starts.
func TestMain(m *testing.M) {
	// Incant.app opens its executable with no environment of the test's.
	if os.Getenv("INCANT_TEST_MAIN") == "1" || filepath.Base(os.Args[0]) == "incant" {
		main()
		return
	}
	os.Exit(m.Run())
}

// home is a user's session for a daemon: its own runtime, config and
// cache directories.
type home struct {
	t                  *testing.T
	run, config, cache string
	exe                string
	// parent runs a client's relay as its child, so the client's
	// identity is parent[0].
	parent []string
}

func newHome(t *testing.T) *home {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("a client's identity is read on Linux and macOS only so far")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A short directory: a socket's path has a length limit.
	dir, err := os.MkdirTemp("", "incant")
	if err != nil {
		t.Fatal(err)
	}
	h := &home{t: t, run: filepath.Join(dir, "run"), config: filepath.Join(dir, "config"), cache: filepath.Join(dir, "cache"), exe: exe}
	os.Mkdir(h.run, 0o700)
	h.parent = parentProgram(t)
	if runtime.GOOS == "darwin" {
		// The daemon is an app there: this test binary, bundled.
		h.exe = bundled(t, exe, false)
	}
	t.Cleanup(func() {
		h.killDaemon()
		os.RemoveAll(dir)
	})
	return h
}

func (h *home) env() []string {
	return append(os.Environ(), "INCANT_TEST_MAIN=1", daemon.RuntimeVar+"="+h.run, "INCANT_CONFIG_DIR="+h.config,
		"XDG_CACHE_HOME="+h.cache, "INCANT_CACHE_DIR="+filepath.Join(h.cache, "incant"),
		"INCANT_DATA_DIR="+filepath.Join(h.cache, "data"))
}

// incant runs a command of the binary exe, through a parent program when
// given, so the client's identity is the parent's.
func (h *home) command(exe string, parent []string, args ...string) *exec.Cmd {
	argv := append(append(parent, exe), args...)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = h.env()
	return cmd
}

func (h *home) incant(args ...string) (string, error) {
	out, err := h.command(h.exe, nil, args...).CombinedOutput()
	return string(out), err
}

func (h *home) pid() int {
	data, _ := os.ReadFile(filepath.Join(h.run, "incant", "incant.pid"))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

func alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

func (h *home) killDaemon() {
	if pid := h.pid(); alive(pid) {
		syscall.Kill(pid, syscall.SIGKILL)
	}
}

func (h *home) log() string {
	data, _ := os.ReadFile(filepath.Join(h.cache, "incant", "daemon.log"))
	return string(data)
}

// relayed is a client connected through incant connect.
type relayed struct {
	t    *testing.T
	cmd  *exec.Cmd
	in   io.WriteCloser
	conn *protocol.Conn
	msgs chan protocol.Message
	id   int
}

// connect starts a client's relay with the parse-only engine's flags,
// as parent's child when parent is given.
func (h *home) connect(exe string, parent ...string) *relayed {
	h.t.Helper()
	return h.relay(exe, parent, "-parse-only", "-hung-after=1s")
}

// relay starts a client's relay, the daemon it starts taking flags.
func (h *home) relay(exe string, parent []string, flags ...string) *relayed {
	h.t.Helper()
	cmd := h.command(exe, parent, append([]string{"connect", "-detach=setsid"}, flags...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	r := &relayed{t: h.t, cmd: cmd, in: in, conn: protocol.NewConn(out, in), msgs: make(chan protocol.Message, 100)}
	go func() {
		defer close(r.msgs)
		for {
			m, err := r.conn.Read()
			if err != nil {
				return
			}
			r.msgs <- m
		}
	}()
	h.t.Cleanup(r.close)
	return r
}

func (r *relayed) close() {
	r.in.Close()
	r.kill()
	r.cmd.Wait()
}

// kill kills the relay with its parent: macOS's time, unlike GNU
// timeout, leaves its child running.
func (r *relayed) kill() {
	syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
}

// request sends a request and returns its reply, keeping what came
// before it.
func (r *relayed) request(method string, params any) protocol.Message {
	r.t.Helper()
	r.id++
	p, _ := json.Marshal(params)
	id := json.RawMessage(strconv.Itoa(r.id))
	r.send(protocol.Message{ID: id, Method: method, Params: p})
	for {
		m := r.next(30 * time.Second)
		if m.Method == "" && string(m.ID) == string(id) {
			return m
		}
	}
}

func (r *relayed) send(m protocol.Message) {
	m.JSONRPC = "2.0"
	body, _ := json.Marshal(m)
	io.WriteString(r.in, "Content-Length: "+strconv.Itoa(len(body))+"\r\n\r\n")
	r.in.Write(body)
}

func (r *relayed) next(d time.Duration) protocol.Message {
	r.t.Helper()
	select {
	case m, ok := <-r.msgs:
		if !ok {
			r.t.Fatal("the relay closed")
		}
		return m
	case <-time.After(d):
		r.t.Fatal("nothing came")
	}
	return protocol.Message{}
}

// state waits for a state notification naming changed.
func (r *relayed) state(changed string) protocol.State {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		m := r.next(time.Until(end))
		if m.Method == "state" {
			if s := params[protocol.State](r.t, m); slices.Contains(s.Changed, changed) {
				return s
			}
		}
	}
	r.t.Fatalf("no state %q", changed)
	return protocol.State{}
}

func (r *relayed) initialize(p protocol.InitializeParams) protocol.InitializeResult {
	r.t.Helper()
	p.ProtocolVersion, p.SchemaVersion = protocol.Version, grammar.SchemaVersion
	m := r.request("initialize", p)
	if m.Error != nil {
		r.t.Fatalf("initialize: %s", m.Error.Message)
	}
	var res protocol.InitializeResult
	json.Unmarshal(m.Result, &res)
	return res
}

var tabs = grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "open tab")}

func TestADaemonServesEveryRelayAndOutlivesThem(t *testing.T) {
	h := newHome(t)
	a := h.connect(h.exe, h.parent...)
	a.initialize(protocol.InitializeParams{ClientName: "a", Role: protocol.Observer})
	pid := h.pid()
	b := h.connect(h.exe, h.parent...)
	b.initialize(protocol.InitializeParams{ClientName: "b", Role: protocol.Observer})
	if h.pid() != pid || !alive(pid) {
		t.Fatalf("a second relay started another daemon: %d, then %d", pid, h.pid())
	}
	a.kill()
	b.close()
	time.Sleep(200 * time.Millisecond)
	if !alive(pid) {
		t.Fatal("the daemon died with its clients")
	}
	st, err := h.incant("status", "-json")
	for end := time.Now().Add(5 * time.Second); err == nil && !strings.Contains(st, `"clients": []`) && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
		st, err = h.incant("status", "-json")
	}
	if err != nil || !strings.Contains(st, `"clients": []`) {
		t.Errorf("status with no client: %v\n%s", err, st)
	}
	for _, f := range []string{filepath.Join(h.run, "incant", "incant.sock"), filepath.Join(h.cache, "incant", "daemon.log")} {
		if info, err := os.Stat(f); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", f, info.Mode(), err)
		}
	}
	if info, _ := os.Stat(filepath.Join(h.run, "incant")); info.Mode().Perm() != 0o700 {
		t.Errorf("the endpoint's directory: %v", info.Mode())
	}
}

func TestADeadDaemonsSocketIsReplaced(t *testing.T) {
	h := newHome(t)
	h.connect(h.exe, h.parent...).initialize(protocol.InitializeParams{Role: protocol.Observer})
	old := h.pid()
	syscall.Kill(old, syscall.SIGKILL)
	for alive(old) {
		time.Sleep(10 * time.Millisecond)
	}
	h.connect(h.exe, h.parent...).initialize(protocol.InitializeParams{Role: protocol.Observer})
	if pid := h.pid(); pid == old || !alive(pid) {
		t.Errorf("no new daemon: %d", pid)
	}
}

func TestWithoutARuntimeDirectoryIncantRefusesToStart(t *testing.T) {
	h := newHome(t)
	cmd := h.command(h.exe, nil, "connect", "-parse-only")
	cmd.Env = append(cmd.Env, daemon.RuntimeVar+"=")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), daemon.RuntimeVar+" is not set") {
		t.Errorf("%v: %s", err, out)
	}
}

func TestAnUnapprovedClientHearsAndDrivesNothingUntilAllowed(t *testing.T) {
	h := newHome(t)
	c := h.connect(h.exe, h.parent...)
	if res := c.initialize(protocol.InitializeParams{ClientName: "editor"}); res.State.Approved {
		t.Fatalf("approved without asking: %+v", res)
	}
	for method, p := range map[string]any{
		"set":      protocol.SetParams{Asleep: ptr(true), Focused: ptr(true)},
		"record":   protocol.RecordParams{Path: filepath.Join(t.TempDir(), "x.wav")},
		"shutdown": nil,
	} {
		if m := c.request(method, p); m.Error == nil || !strings.Contains(m.Error.Message, "approve") {
			t.Errorf("an unapproved client could %s: %+v", method, m.Error)
		}
	}
	if m := c.request("set", protocol.SetParams{Focused: ptr(true), Sensitive: ptr(true)}); m.Error != nil {
		t.Errorf("its focus was refused: %s", m.Error.Message)
	}
	if m := c.request("setBase", protocol.SetBaseParams{}); m.Error != nil {
		t.Errorf("its base was refused: %s", m.Error.Message)
	}
	if m := c.request("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}); m.Error != nil {
		t.Errorf("its grammar was refused: %s", m.Error.Message)
	}
	observer := h.connect(h.exe, h.parent...)
	observer.initialize(protocol.InitializeParams{Role: protocol.Observer})
	if m := observer.request("parse", protocol.ParseParams{Text: "open tab"}); m.Error == nil {
		t.Error("an unapproved observer could parse")
	}
	out, err := h.incant("clients")
	timeout := h.parent[0]
	if err != nil || !strings.Contains(out, "editor, run by "+timeout) {
		t.Errorf("incant clients: %v\n%s", err, out)
	}

	if out, err := h.incant("allow", timeout); err != nil {
		t.Fatalf("incant allow: %v\n%s", err, out)
	}
	if s := c.state("approved"); !s.Approved || !s.Owner {
		t.Errorf("allowed: %+v", s)
	}
	if m := c.request("set", protocol.SetParams{Asleep: ptr(true)}); m.Error != nil {
		t.Errorf("an approved client could not sleep: %s", m.Error.Message)
	}
	if out, err := h.incant("revoke", timeout); err != nil {
		t.Fatalf("incant revoke: %v\n%s", err, out)
	}
	if s := c.state("approved"); s.Approved {
		t.Errorf("revoked: %+v", s)
	}
	if m := c.request("set", protocol.SetParams{Asleep: ptr(false)}); m.Error == nil {
		t.Error("a revoked client could wake")
	}
}

func TestAClientOfAnotherExecutableCannotTakeOver(t *testing.T) {
	h := newHome(t)
	timeout := h.parent[0]
	if out, err := h.incant("allow", timeout); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	owner := h.connect(h.exe, h.parent...)
	if res := owner.initialize(protocol.InitializeParams{ClientName: "editor"}); !res.State.Approved {
		t.Fatal("not approved")
	}
	// The relay run straight from the test: its parent is the test binary.
	other := h.connect(h.exe)
	if res := other.initialize(protocol.InitializeParams{ClientName: "editor"}); res.State.Approved {
		t.Error("a client of another executable giving an approved client's name was approved")
	}
	if m := other.request("set", protocol.SetParams{Asleep: ptr(true)}); m.Error == nil {
		t.Error("an unapproved client of the same name could drive")
	}
	if m := owner.request("set", protocol.SetParams{Asleep: ptr(true)}); m.Error != nil {
		t.Errorf("the owner lost its place: %s", m.Error.Message)
	}

	again := h.connect(h.exe, h.parent...)
	again.initialize(protocol.InitializeParams{ClientName: "editor"})
	if s := owner.state("owner"); s.Owner {
		t.Errorf("taken over: %+v", s)
	}
	if m := owner.request("set", protocol.SetParams{Asleep: ptr(false)}); m.Error == nil {
		t.Error("the old owner could still drive")
	}
	if m := again.request("set", protocol.SetParams{Asleep: ptr(false)}); m.Error != nil {
		t.Errorf("the new owner could not drive: %s", m.Error.Message)
	}
}

func TestARelayOfAnotherBuildRestartsAnIdleDaemon(t *testing.T) {
	h := newHome(t)
	other := bundled(t, h.exe, true)
	first := h.connect(h.exe, h.parent...)
	first.initialize(protocol.InitializeParams{Role: protocol.Observer})
	old := h.pid()

	busy := h.connect(other, h.parent...)
	busy.initialize(protocol.InitializeParams{Role: protocol.Observer})
	if h.pid() != old {
		t.Fatal("a daemon with a client was restarted")
	}
	first.close()
	busy.close()
	time.Sleep(200 * time.Millisecond)

	upgraded := h.connect(other, h.parent...)
	upgraded.initialize(protocol.InitializeParams{Role: protocol.Observer})
	if pid := h.pid(); pid == old || alive(old) {
		t.Fatalf("the daemon was not restarted: %d, then %d", old, pid)
	}
	st, _ := h.incant("status", "-json")
	if strings.Contains(st, `"build": "`+build()+`"`) {
		t.Errorf("the daemon runs the old build: %s", st)
	}
}

func TestAFlagGivenItsDefaultIsNoOtherFlags(t *testing.T) {
	h := newHome(t)
	first := h.relay(h.exe, nil, "-parse-only", "-threads=2")
	first.initialize(protocol.InitializeParams{Role: protocol.Observer})
	pid := h.pid()
	first.close()
	time.Sleep(200 * time.Millisecond)
	second := h.relay(h.exe, nil, "-parse-only")
	second.initialize(protocol.InitializeParams{Role: protocol.Observer})
	if h.pid() != pid {
		t.Error("the daemon was restarted")
	}
}

func TestARelayPassesOptionalFlagsToTheDaemon(t *testing.T) {
	h := newHome(t)
	h.relay(h.exe, nil, "-parse-only", "-switch-margin=0.2", "-trailing-silence=0.3").initialize(protocol.InitializeParams{Role: protocol.Observer})
	st, _ := h.incant("status")
	if !strings.Contains(st, "-switch-margin=0.2 -trailing-silence=0.3") {
		t.Errorf("%s", st)
	}
}

func TestTheDaemonExitsWhenIdleOrItsSessionEnds(t *testing.T) {
	h := newHome(t)
	daemon := h.command(h.exe, nil, "daemon", "-parse-only", "-idle-exit=1s")
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- daemon.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still running with no client")
	}

	daemon = h.command(h.exe, nil, "daemon", "-parse-only")
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- daemon.Wait() }()
	socket := filepath.Join(h.run, "incant", "incant.sock")
	for !exists(socket) {
		time.Sleep(10 * time.Millisecond)
	}
	// Logout removes the runtime directory.
	os.RemoveAll(filepath.Join(h.run, "incant"))
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still running after its session ended")
	}
}

func TestTheSocketIsDocumentedForADirectClient(t *testing.T) {
	h := newHome(t)
	out, err := h.incant("endpoint", "-parse-only", "-detach=setsid")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	socket := strings.TrimSpace(out)
	if socket != filepath.Join(h.run, "incant", "incant.sock") {
		t.Errorf("the endpoint: %s", socket)
	}
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	conn := protocol.NewConn(c, c)
	p, _ := json.Marshal(protocol.InitializeParams{ProtocolVersion: protocol.Version, SchemaVersion: grammar.SchemaVersion, ClientName: "direct"})
	var buf bytes.Buffer
	protocol.NewConn(nil, &buf).Request("initialize", json.RawMessage(p))
	c.Write(buf.Bytes())
	m, err := conn.Read()
	if err != nil || m.Error != nil {
		t.Fatalf("initialize: %v, %+v", err, m.Error)
	}
	var res protocol.InitializeResult
	json.Unmarshal(m.Result, &res)
	if res.ProtocolVersion != protocol.Version || res.State.Approved {
		t.Errorf("a direct client: %+v", res)
	}
}

func TestTheUsersBaseReachesEveryClient(t *testing.T) {
	h := newHome(t)
	timeout := h.parent[0]
	h.incant("allow", timeout)
	c := h.connect(h.exe, h.parent...)
	c.initialize(protocol.InitializeParams{})
	if m := c.request("setGrammar", protocol.SetGrammarParams{Name: "keys", Grammar: &grammar.Grammar{Schema: 2,
		Templates: grammar.Templates("", "press <letter>", "undo")}}); m.Error != nil {
		t.Fatal(m.Error.Message)
	}
	parsed := func(text string) int {
		m := c.request("parse", protocol.ParseParams{Text: text})
		var r protocol.ParseResult
		json.Unmarshal(m.Result, &r)
		return len(r.Commands)
	}
	if out, err := h.incant("base", "rename", "air", "arch"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c.state("base")
	if n := parsed("press arch"); n != 1 {
		t.Errorf("press arch: %d commands", n)
	}
	if out, err := h.incant("base", "separator", "optional"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c.state("base")
	if n := parsed("press arch undo"); n != 2 {
		t.Errorf("press arch undo: %d commands", n)
	}
	// A client's own setting overrides the user's.
	if m := c.request("setBase", protocol.SetBaseParams{Change: grammar.BaseChange{OptionalSeparator: ptr(false)}}); m.Error != nil {
		t.Fatal(m.Error.Message)
	}
	if n := parsed("press arch undo"); n != 0 {
		t.Errorf("press arch undo, the client's separator required: %d commands", n)
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestAClientWhoseExecutableWasReplacedIsStillApproved(t *testing.T) {
	h := newHome(t)
	editor := filepath.Join(t.TempDir(), "editor")
	copyFile(t, h.parent[0], editor)
	if out, err := h.incant("allow", editor); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// The relay connects once the editor's executable is replaced, as
	// by an upgrade while it runs.
	c := h.connect(h.exe, append(append([]string{editor}, h.parent[1:]...), "sh", "-c", `sleep 0.5; exec "$0" "$@"`)...)
	time.Sleep(100 * time.Millisecond)
	os.Remove(editor)
	copyFile(t, h.parent[0], editor)
	if res := c.initialize(protocol.InitializeParams{ClientName: "editor"}); !res.State.Approved {
		t.Errorf("not approved once replaced; clients:\n%s", must(h.incant("clients")))
	}
}

func must(out string, _ error) string { return out }

func TestAnIncantStartedThroughALinkReachesTheDaemon(t *testing.T) {
	h := newHome(t)
	link := filepath.Join(t.TempDir(), "incant")
	if err := os.Symlink(h.exe, link); err != nil {
		t.Fatal(err)
	}
	c := h.connect(link, h.parent...)
	c.initialize(protocol.InitializeParams{Role: protocol.Observer})
}

func TestAnIncantOfAnotherPathActsForItsParent(t *testing.T) {
	h := newHome(t)
	timeout := h.parent[0]
	h.incant("allow", timeout)
	owner := h.connect(h.exe, h.parent...)
	owner.initialize(protocol.InitializeParams{ClientName: "editor"})
	other := bundled(t, h.exe, false)
	c := h.connect(other, h.parent...)
	if res := c.initialize(protocol.InitializeParams{ClientName: "menu", Role: protocol.Observer}); !res.State.Approved {
		t.Errorf("identified as itself; clients:\n%s", must(h.incant("clients")))
	}
	if out, err := h.incant("allow", other); err == nil {
		t.Errorf("approved Incant itself: %s", out)
	}
}

func TestAClientThatStopsReadingIsDropped(t *testing.T) {
	defer func(d time.Duration) { writeTimeout = d }(writeTimeout)
	writeTimeout = 50 * time.Millisecond
	server, client := net.Pipe()
	var wg sync.WaitGroup
	q := newQueueWriter(server, &wg)
	q.Write([]byte("a message never read"))
	time.Sleep(200 * time.Millisecond)
	client.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := client.Read(make([]byte, 100)); !errors.Is(err, io.EOF) {
		t.Errorf("the connection stayed open: %v", err)
	}
	q.close()
	wg.Wait()
}

func TestADaemonStartedWhileTheLastExitsWaitsForIt(t *testing.T) {
	h := newHome(t)
	os.MkdirAll(filepath.Join(h.run, "incant"), 0o700)
	lock, err := os.OpenFile(filepath.Join(h.run, "incant", "incant.pid"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// An exiting daemon: its lock held, its socket gone.
	syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
	cmd := h.command(h.exe, nil, "daemon", "-parse-only")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	time.Sleep(300 * time.Millisecond)
	lock.Close()
	sock := filepath.Join(h.run, "incant", "incant.sock")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, err := net.Dial("unix", sock); err == nil {
			c.Close()
			return
		}
		if time.Now().After(end) {
			t.Fatalf("no daemon listens:\n%s", h.log())
		}
	}
}

func TestWhatFollowsTheStatusReplyReachesTheClient(t *testing.T) {
	relay, daemon := net.Pipe()
	go func() {
		in := protocol.NewConn(daemon, io.Discard)
		in.Read()
		var b bytes.Buffer
		out := protocol.NewConn(nil, &b)
		out.Reply(json.RawMessage("1"), protocol.Status{EngineVersion: "x"}, nil)
		out.Notify("log", protocol.Log{Message: "next"})
		daemon.Write(b.Bytes())
	}()
	br := handshakeReader(relay)
	if _, err := askStatus(relay, br); err != nil {
		t.Fatal(err)
	}
	relay.SetReadDeadline(time.Now().Add(time.Second))
	if m, err := protocol.NewConn(br, io.Discard).Read(); err != nil || m.Method != "log" {
		t.Errorf("after the reply: %+v, %v", m, err)
	}
}

// parentProgram is a program that runs a command as its child and waits.
func parentProgram(t *testing.T) []string {
	name, args := "timeout", []string{"60"}
	if runtime.GOOS == "darwin" {
		name, args = "/usr/bin/time", nil
	}
	path, err := exec.LookPath(name)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		t.Skipf("no %s to run a client under: %v", name, err)
	}
	return append([]string{path}, args...)
}

// buildMarker is changed in a copy of the test binary to make another
// build of it.
const buildMarker = "incant test build 0"

// bundled is a copy of exe, of another build if another, named incant:
// on macOS inside an Incant.app of its own.
func bundled(t *testing.T, exe string, another bool) string {
	t.Helper()
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if another {
		if !bytes.Contains(data, []byte(buildMarker)) {
			t.Fatal("no build marker in the test binary")
		}
		data = bytes.Replace(data, []byte(buildMarker), []byte(strings.Replace(buildMarker, "0", "1", 1)), 1)
	}
	dir := t.TempDir()
	if runtime.GOOS == "darwin" {
		app := filepath.Join(dir, "Incant.app", "Contents")
		os.MkdirAll(filepath.Join(app, "MacOS"), 0o755)
		copyFile(t, filepath.Join("..", "..", "tools", "macos", "Info.plist"), filepath.Join(app, "Info.plist"))
		dir = filepath.Join(app, "MacOS")
	}
	path := filepath.Join(dir, "incant")
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	if another && runtime.GOOS == "darwin" {
		if out, err := exec.Command("codesign", "-f", "-s", "-", path).CombinedOutput(); err != nil {
			t.Fatalf("codesign: %v: %s", err, out)
		}
	}
	return path
}

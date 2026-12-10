package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/peer"
	"voxmacs/helper/internal/protocol"
)

// runtimeDir is the directory of Incant's endpoint: the user's own
// runtime directory, never a shared one such as /tmp.
func runtimeDir() (string, error) {
	name := "XDG_RUNTIME_DIR"
	if runtime.GOOS == "darwin" {
		name = "TMPDIR"
	}
	d := os.Getenv(name)
	if d == "" {
		return "", fmt.Errorf("%s is not set: Incant keeps its socket only in a directory of the user's own", name)
	}
	return filepath.Join(d, "incant"), nil
}

// endpoint is the daemon's socket and lock file.
type endpoint struct{ dir, socket, lock string }

func findEndpoint() (endpoint, error) {
	dir, err := runtimeDir()
	if err != nil {
		return endpoint{}, err
	}
	return endpoint{dir: dir, socket: filepath.Join(dir, "incant.sock"), lock: filepath.Join(dir, "incant.pid")}, nil
}

// userDir makes dir, readable by the user only, refusing one another
// user owns or a link.
func userDir(dir string) error {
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

// cacheDir is Incant's cache directory, for its log and graphs:
// INCANT_CACHE_DIR when set, as tests set it.
func cacheDir() (string, error) {
	if d := os.Getenv("INCANT_CACHE_DIR"); d != "" {
		return d, nil
	}
	d, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "incant"), nil
}

// logPath is the daemon's log file.
func logPath() (string, error) {
	d, err := cacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "daemon.log"), nil
}

// openLog opens the daemon's log, readable by the user only, starting a
// new one past 5 MB.
func openLog() (*os.File, error) {
	p, err := logPath()
	if err != nil {
		return nil, err
	}
	if err := userDir(filepath.Dir(p)); err != nil {
		return nil, err
	}
	if info, err := os.Stat(p); err == nil && info.Size() > 5<<20 {
		os.Rename(p, p+".old")
	}
	return os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
}

var (
	buildOnce sync.Once
	buildHash string
)

// build names this binary by its content, so a relay knows a daemon of
// another build even at the same version.
func build() string {
	buildOnce.Do(func() {
		exe, err := os.Executable()
		if err != nil {
			return
		}
		f, err := os.Open(exe)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err == nil {
			buildHash = hex.EncodeToString(h.Sum(nil))[:16]
		}
	})
	return buildHash
}

func runDaemon(args []string) int {
	var o options
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	o.flags(fs)
	idle := fs.Duration("idle-exit", 30*time.Minute, "exit after this long with no client")
	parseFlags(fs, args)

	logFile, err := openLog()
	if err != nil {
		fmt.Fprintf(os.Stderr, "incant daemon: %v\n", err)
		return 1
	}
	redirectOutput(logFile)
	logger := log.New(logFile, "", log.LstdFlags|log.Lmicroseconds)
	signal.Ignore(syscall.SIGHUP)

	ep, err := findEndpoint()
	if err == nil {
		err = userDir(ep.dir)
	}
	if err != nil {
		logger.Print(err)
		fmt.Fprintf(os.Stderr, "incant daemon: %v\n", err)
		return 1
	}
	lock, err := takeLock(ep, 15*time.Second)
	if err != nil {
		logger.Printf("not starting: %v", err)
		return 0
	}
	defer lock.Close()
	// The lock is ours, so a socket left is a dead daemon's.
	os.Remove(ep.socket)
	ln, err := net.Listen("unix", ep.socket)
	if err != nil {
		logger.Printf("listening on %s: %v", ep.socket, err)
		return 1
	}
	defer os.Remove(ep.socket)
	if err := os.Chmod(ep.socket, 0o600); err != nil {
		logger.Print(err)
		return 1
	}
	socketInfo, _ := os.Stat(ep.socket)
	logger.Printf("incant %s (build %s) daemon pid %d on %s, args %q", version, build(), os.Getpid(), ep.socket, args)

	e := newEngine(logger)
	e.daemon, e.args, e.started = true, args, time.Now()
	e.silence, e.hungAfter = o.silence, o.hungAfter
	stamp := ""
	reload := func() {
		now := configStamp()
		if now == stamp {
			return
		}
		stamp = now
		c, err := loadConfig()
		if err != nil {
			logger.Printf("reading the config: %v", err)
			return
		}
		e.configChanged(c)
	}
	reload()

	events := make(chan event)
	var sessions sync.WaitGroup
	go accept(ln, e, logger, events, &sessions)

	l := &loop{e: e, events: events, logger: logger, fetch: true}
	l.start(&o)
	idleSince := time.Now()
	l.onTick = func() string {
		reload()
		if len(e.sessions) > 0 {
			idleSince = time.Now()
		} else if time.Since(idleSince) > *idle {
			return fmt.Sprintf("no client for %v, exiting", *idle)
		}
		if info, err := os.Stat(ep.socket); err != nil || !os.SameFile(info, socketInfo) {
			return "the socket is gone (the session ended), exiting"
		}
		return ""
	}
	code := l.run(func(event) bool { return false })
	logger.Print("exiting")
	ln.Close()
	for _, s := range slices.Clone(e.sessions) {
		e.left(s)
	}
	waitTimeout(&sessions, 2*time.Second)
	l.stop()
	return code
}

func waitTimeout(wg *sync.WaitGroup, d time.Duration) {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// takeLock holds the daemon's lock file, failing when another daemon
// holds it.
func takeLock(ep endpoint, wait time.Duration) (*os.File, error) {
	f, err := os.OpenFile(ep.lock, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	// A daemon exiting holds the lock after its socket is gone: wait
	// for it, but not for one that answers.
	for end := time.Now().Add(wait); syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil; {
		if c, err := net.Dial("unix", ep.socket); err == nil {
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
	fmt.Fprintf(f, "%d\n", os.Getpid())
	return f, nil
}

// lockFree says no daemon holds the lock.
func lockFree(path string) bool {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return true
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return false
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return true
}

// accept takes each connection, refusing another user's, and reads it
// as a client.
func accept(ln net.Listener, e *engine, logger *log.Logger, events chan<- event, sessions *sync.WaitGroup) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				logger.Printf("accepting: %v", err)
			}
			return
		}
		uc := c.(*net.UnixConn)
		identity, err := peerIdentity(uc)
		if err != nil {
			logger.Printf("refusing a connection: %v", err)
			c.Close()
			continue
		}
		q := newQueueWriter(c, sessions)
		s := newSession(protocol.NewConn(c, q), identity, false)
		s.close = q.close
		events <- event{s: s, joined: true}
		go read(s, logger, events)
	}
}

// queueWriter writes a client's messages off the engine's loop, so a
// client that stops reading never stalls the others. One that falls
// too far behind is dropped.
type queueWriter struct {
	c      net.Conn
	ch     chan []byte
	closed bool
}

const queueSize = 4096

// writeTimeout is how long a client may take to read one message.
var writeTimeout = 10 * time.Second

func newQueueWriter(c net.Conn, wg *sync.WaitGroup) *queueWriter {
	q := &queueWriter{c: c, ch: make(chan []byte, queueSize)}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer c.Close()
		for b := range q.ch {
			c.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err := c.Write(b); err != nil {
				// Closed, the reader ends and the engine drops the client.
				c.Close()
				for range q.ch {
				}
				return
			}
		}
	}()
	return q
}

var errBehind = errors.New("the client fell behind reading")

// Write queues p. Only the engine's loop writes.
func (q *queueWriter) Write(p []byte) (int, error) {
	if q.closed {
		return 0, net.ErrClosed
	}
	select {
	case q.ch <- slices.Clone(p):
		return len(p), nil
	default:
		return 0, errBehind
	}
}

// close ends the connection once what is queued is written.
func (q *queueWriter) close() {
	if !q.closed {
		q.closed = true
		close(q.ch)
	}
}

// configChanged takes Incant's config as read again: approvals, debug,
// limits, the order of global grammars and the user's base.
func (e *engine) configChanged(c config) {
	old := e.config
	e.config.Approved, e.config.Debug, e.config.Limits, e.config.GlobalOrder = c.Approved, c.Debug, c.Limits, c.GlobalOrder
	e.logWords = c.Debug
	if !slices.Equal(old.Approved, c.Approved) {
		e.approvalsChanged()
	}
	if !slices.Equal(old.GlobalOrder, c.GlobalOrder) {
		e.heardChanged()
	}
	if !sameChange(old.Base, c.Base) {
		e.logger.Print("the user changed the base")
		ch := e.setBase(nil, grammar.BaseChange{}, c.Base)
		ch.reply = func(_ any, err *protocol.Error) {
			if err != nil {
				e.log("error", "bad_vocabulary", "the base in Incant's config: %s", err.Message)
			}
		}
		e.submit(ch)
	}
}

func sameChange(a, b grammar.BaseChange) bool {
	if a.Wake != b.Wake || len(a.Rename) != len(b.Rename) {
		return false
	}
	for k, v := range a.Rename {
		if b.Rename[k] != v {
			return false
		}
	}
	return true
}

// status is the daemon's, for any connection: nothing heard.
func (e *engine) status() protocol.Status {
	st := protocol.Status{EngineVersion: version, ProtocolVersion: protocol.Version, SchemaVersion: grammar.SchemaVersion,
		Build: build(), Args: e.args, PID: os.Getpid(), Uptime: time.Since(e.started).Seconds(),
		Listening: "awake", Muted: e.muted, MicrophoneOpen: e.mic != nil && e.samples != nil,
		Clients: []protocol.ClientStatus{}, Grammars: []protocol.GrammarStatus{}}
	if st.Args == nil {
		st.Args = []string{}
	}
	if e.asleep {
		st.Listening = "asleep"
	}
	for _, s := range e.sessions {
		if s.initialized && !s.replaced {
			st.Clients = append(st.Clients, protocol.ClientStatus{Name: s.name, Identity: s.identityName(), Role: s.role, Approved: s.approved, Hung: s.hung})
		}
	}
	heard := e.heardNames()
	stores := slices.Collect(maps.Values(e.stores))
	slices.SortFunc(stores, func(a, b *clientStore) int { return a.id - b.id })
	for _, c := range stores {
		for _, n := range c.sent {
			st.Grammars = append(st.Grammars, protocol.GrammarStatus{Client: c.name, Name: n,
				Global: c.global[n], Heard: slices.Contains(heard, qual(c, n))})
		}
	}
	return st
}

// peerIdentity names the client at the other end of c. Where the OS's
// answer is not read yet, every client is unapproved.
func peerIdentity(c *net.UnixConn) (string, error) {
	pid, err := peer.PID(c)
	if errors.Is(err, peer.ErrUnsupported) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return identityOf(pid)
}

// identityOf names the executable of process pid, or its parent's when
// it is Incant: a relay or a shell command, of this build or another,
// acts for its parent.
func identityOf(pid int) (string, error) {
	exe, err := peer.Exe(pid)
	if err != nil {
		return "", err
	}
	if isIncant(exe) {
		ppid, err := peer.Parent(pid)
		if err != nil {
			return "", err
		}
		return peer.Exe(ppid)
	}
	return exe, nil
}

// isIncant says exe is an Incant binary: this one, or one named incant.
func isIncant(exe string) bool {
	if filepath.Base(exe) == "incant" {
		return true
	}
	self, err := os.Executable()
	return err == nil && sameExe(exe, self)
}

// sameExe says a and b are one executable, though the daemon's own may
// have been replaced since it started.
func sameExe(a, b string) bool {
	a, b = strings.TrimSuffix(a, " (deleted)"), strings.TrimSuffix(b, " (deleted)")
	if a == b {
		return true
	}
	ia, err1 := os.Stat(a)
	ib, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ia, ib)
}

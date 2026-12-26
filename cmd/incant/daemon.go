package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"maps"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/daemon"
	"github.com/Chris-Peralta/incant/internal/peer"
	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/recognizer"
)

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
	if err := daemon.UserDir(filepath.Dir(p)); err != nil {
		return nil, err
	}
	if info, err := os.Stat(p); err == nil && info.Size() > 5<<20 {
		os.Rename(p, p+".old")
	}
	return os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
}

// build names this binary by its content, so a relay knows a daemon of
// another build even at the same version.
func build() string {
	h := recognizer.ExecutableHash()
	return h[:min(16, len(h))]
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
	daemon.RedirectOutput(logFile)
	logger := log.New(logFile, "", log.LstdFlags|log.Lmicroseconds)
	signal.Ignore(syscall.SIGHUP)

	ep, err := daemon.Find()
	if err == nil {
		err = daemon.UserDir(ep.Dir)
	}
	if err != nil {
		logger.Print(err)
		fmt.Fprintf(os.Stderr, "incant daemon: %v\n", err)
		return 1
	}
	lock, err := ep.TakeLock(15 * time.Second)
	if err != nil {
		logger.Printf("not starting: %v", err)
		return 0
	}
	defer lock.Close()
	ln, err := ep.Listen()
	if err != nil {
		logger.Printf("listening on %s: %v", ep.Socket, err)
		return 1
	}
	defer os.Remove(ep.Socket)
	socketInfo, _ := os.Stat(ep.Socket)
	logger.Printf("incant %s (build %s) daemon pid %d on %s, args %q", version, build(), os.Getpid(), ep.Socket, args)

	e := newEngine(logger)
	e.daemon, e.args, e.started = true, args, time.Now()
	e.silence, e.hungAfter = o.silence, o.hungAfter
	stamp := ""
	var l *loop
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
		if e.configChanged(c) && l != nil {
			l.swapModels()
		}
	}
	reload()

	events := make(chan event)
	var sessions sync.WaitGroup
	go accept(ln, e, logger, events, &sessions)

	l = &loop{e: e, events: events, logger: logger}
	l.start(&o)
	idleSince := time.Now()
	l.onTick = func() string {
		reload()
		if len(e.sessions) > 0 {
			idleSince = time.Now()
		} else if time.Since(idleSince) > *idle {
			return fmt.Sprintf("no client for %v, exiting", *idle)
		}
		if info, err := os.Stat(ep.Socket); err != nil || !os.SameFile(info, socketInfo) {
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
// limits, the order of global grammars, the user's base and the models
// chosen, saying whether those changed.
func (e *engine) configChanged(c config) (models bool) {
	old := e.config
	e.config.Model, e.config.Mode, e.config.Dictation, e.config.Wake = c.Model, c.Mode, c.Dictation, c.Wake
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
				e.badVocabulary(&protocol.Error{Message: "the base in Incant's config: " + err.Message, Grammars: err.Grammars})
			}
		}
		e.submit(ch)
	}
	// The config's fields, not chosen(): a default added since the daemon
	// started is on disk for both.
	return old.Model != c.Model || old.Mode != c.Mode || old.Dictation != c.Dictation || old.Wake != c.Wake
}

func sameChange(a, b grammar.BaseChange) bool {
	if a.Wake != b.Wake || !reflect.DeepEqual(a.OptionalSeparator, b.OptionalSeparator) || len(a.Rename) != len(b.Rename) {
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
		Asleep: e.asleep, Muted: e.muted, MicrophoneOpen: e.mic != nil && e.samples != nil,
		Clients: []protocol.ClientStatus{}, Grammars: []protocol.GrammarStatus{}}
	if st.Args == nil {
		st.Args = []string{}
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

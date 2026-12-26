package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/audio"
	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/recognizer"
	"github.com/Chris-Peralta/incant/internal/wav"
)

// engine answers its clients' requests and reports what it hears to
// them. rec is nil in a parse-only engine, which has no model and no
// microphone.
type engine struct {
	logger *log.Logger
	rec    recognizer.Recognizer
	caps   protocol.Capabilities
	// modelDir is the command model rec hears with; next a recognizer
	// loaded to replace rec once no build runs on it.
	modelDir string
	// unspelled are the list entries the vocabulary heard leaves out,
	// unspelledIn its grammars.
	unspelled   []recognizer.Unspelled
	unspelledIn []string
	next        *nextRecognizer

	sessions  []*session
	args      []string // the daemon's flags, which a relay compares with its own
	started   time.Time
	daemon    bool          // shared: the microphone is open only while an owner is connected
	logWords  bool          // the log may hold the words heard
	hungAfter time.Duration // how long an owner's oldest phrase may wait for its answer
	sleptHung bool          // asleep because an owner hung, until it answers
	config    config        // Incant's, as last read

	// Clients' grammars, by client: heard are the focused client's
	// context and every client's global grammars.
	stores   map[string]*clientStore
	storeSeq int
	focusSeq int64 // counts focus said, for each client's focusAt
	baseSeq  int64
	base     grammar.Base
	parsers  map[string]*parser // for parse requests, by context

	// Phrases heard, sent a run at a time to the clients they are for.
	chains   []*chainSend
	chainSeq int64
	// Phrases only the order of clients decides, by the vocabulary
	// heard, found off the loop.
	overlapsSeen  map[string]bool // the vocabularies searched, by hash
	overlapsSent  map[string]bool // the overlaps warned of
	searching     bool            // an overlap search runs
	nextSearch    *overlapSearch  // the one to run after it
	overlapsFound chan overlapsResult

	// Listening.
	asleep    bool
	setting   []string            // the fields a set running changed, sent once it is done
	seq       int64               // the vocabulary listened with
	toldTags  map[string][]string // the tags the recognizer last had on
	listened  string              // its context, to switch only on a change
	heard     heardParsers
	startFile func() error // starts a file input once there is a vocabulary
	listening bool

	// Building: the vocabulary heard awake is built off the loop. unheard
	// says the state's vocabulary waits for a build. A change to the
	// words of the grammars heard is built while the engine hears with
	// the ones before; speech after a switch of grammars or a wake is
	// meant for the new ones, so its audio waits in heldAudio.
	building  bool
	buildUpTo int64 // the last change the build running holds
	builds    chan buildResult
	unheard   bool
	holding   bool
	heldAudio [][]float32
	// heldResults are results taken together with a phrase that awaits
	// its answer, which wait for it as speech after it does.
	heldResults []recognizer.Result
	heldSamples int
	inputEnded  bool // the file ended; told once the audio held is heard
	changes     int64
	waiting     []*change
	switched    recognizer.Build // how the last switch got its recognizer
	heardListen []string         // the grammars heard, nil asleep

	// The microphone: closed while muted; with push-to-talk, heard only
	// while held.
	source     audio.Source
	mic        microphone // nil with file input
	stopSource context.CancelFunc
	samples    <-chan []float32
	// answerHold is how long audio waits for the answer to a phrase, so
	// speech after a command that switches grammars is heard with what
	// it switched to.
	answerHold time.Duration
	muted      bool
	pushToTalk bool
	held       bool
	silence    float64 // seconds of silence that end an utterance
	fed        int64   // samples the recognizer was given, which its times count
	level      *audio.Level
	requested  bool // the level report answers checkAudio
	micSilence *audio.SilenceCheck
	recording  *wav.Recorder
	recordedBy *session // the client that started the recording, nil for -record

	done bool // shut down
}

// microphone is an input device the client may choose.
type microphone interface {
	audio.Source
	Devices() ([]audio.Device, error)
	Chosen() string
	Choose(name string)
}

// change is a request's change to what is heard: apply makes it,
// refusing one that cannot be heard, and undo takes it back unless a
// later change replaced it. It is answered once the engine hears what
// its state says and no build running holds it.
type change struct {
	seq     int64
	grammar string       // the grammar it changes, if any, as the engine names it
	store   *clientStore // that grammar's client
	name    string       // and the client's name for it
	apply   func() *protocol.Error
	undo    func()
	result  func(recognizer.Build) any // the reply's result; nil for null
	done    func()                     // runs when it is answered
	reply   func(any, *protocol.Error)
	build   recognizer.Build // how the vocabulary holding it was got
}

type buildResult struct {
	key   string   // the engine's vocabularyKey of what was built
	names []string // the grammars it was built from
	upTo  int64    // the last change it holds
	build recognizer.Build
	err   error
}

func newEngine(logger *log.Logger) *engine {
	return &engine{logger: logger, base: base.Default(), logWords: true, hungAfter: 30 * time.Second, answerHold: time.Second,
		stores: map[string]*clientStore{}, parsers: map[string]*parser{}, builds: make(chan buildResult, 1),
		overlapsSeen: map[string]bool{}, overlapsSent: map[string]bool{}, overlapsFound: make(chan overlapsResult, 1)}
}

// notify tells every client that may hear the engine.
func (e *engine) notify(method string, params any) {
	for _, s := range e.sessions {
		if s.hears() {
			e.send(s, method, params)
		}
	}
}

func (e *engine) send(s *session, method string, params any) {
	if err := s.conn.Notify(method, params); err != nil {
		e.lost(s, err)
	}
}

func (e *engine) log(level, code, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	e.logger.Print(msg)
	e.notify("log", protocol.Log{Level: level, Code: code, Message: msg})
}

// badVocabulary logs that what the clients' grammars make heard cannot
// be heard, telling each client in its own names.
func (e *engine) badVocabulary(err *protocol.Error) {
	e.logger.Print(err.Message)
	for _, s := range e.sessions {
		if s.hears() {
			e.send(s, "log", protocol.Log{Level: "error", Code: "bad_vocabulary", Message: toClient(s, err).Message})
		}
	}
}

// warnUnspelled logs the list entries a build left out, which could
// never be heard, and tells their clients.
func (e *engine) warnUnspelled(left []recognizer.Unspelled, names []string) {
	for _, w := range unspelledMessages(left) {
		e.logger.Print(w)
	}
	e.unspelled, e.unspelledIn = left, names
	e.sendUnspelled()
}

// keptUnspelled bounds the entries left out a client is remembered to
// have been told of.
const keptUnspelled = 1024

// sendUnspelled tells each client, in its own names, of the entries of
// its grammars the vocabulary heard leaves out that it was not told of.
func (e *engine) sendUnspelled() {
	for _, s := range e.sessions {
		st := s.store
		if st == nil || !s.hears() {
			continue
		}
		var told []recognizer.Unspelled
		for _, u := range e.unspelled {
			key := u.Grammar + "\x00" + u.List + "\x00" + u.Entry
			if owner := qualified.FindStringSubmatch(fmt.Sprintf("grammar %q", u.Grammar)); owner != nil && owner[1] != strconv.Itoa(st.id) || st.unspelled[key] {
				continue
			}
			if len(st.unspelled) >= keptUnspelled {
				clear(st.unspelled)
			}
			st.unspelled[key] = true
			told = append(told, u)
		}
		for _, w := range unspelledMessages(told) {
			err := &protocol.Error{Message: w, Grammars: e.unspelledIn}
			e.send(s, "log", protocol.Log{Level: "warning", Code: "unspellable", Message: toClient(s, err).Message})
		}
	}
}

// unspelledMessages says which entries of each list were left out and
// why, one message a list.
func unspelledMessages(left []recognizer.Unspelled) []string {
	var out []string
	for i := 0; i < len(left); {
		u, why := left[i], []string{}
		for ; i < len(left) && left[i].Grammar == u.Grammar && left[i].List == u.List; i++ {
			why = append(why, fmt.Sprintf("%q: %s", left[i].Entry, left[i].Why))
		}
		where := "the grammar"
		if u.Grammar != "" {
			where = fmt.Sprintf("grammar %q", u.Grammar)
		}
		out = append(out, fmt.Sprintf("%s: list %q: entries left out, never heard: %s", where, u.List, strings.Join(why, "; ")))
	}
	return out
}

// vocabularyError is err from a vocabulary of the grammars names.
func vocabularyError(err error, names []string) *protocol.Error {
	return &protocol.Error{Code: protocol.Failed, Message: err.Error(), Grammars: append([]string{}, names...)}
}

// words is text heard, as the log may hold it.
func (e *engine) words(text string) string {
	if e.logWords && !e.sensitive() {
		return strconv.Quote(text)
	}
	return fmt.Sprintf("(%d words)", len(strings.Fields(text)))
}

func (e *engine) state(s *session, changed ...string) protocol.State {
	st := protocol.State{Asleep: e.asleep, Muted: e.muted, PushToTalk: e.pushToTalk, Held: e.held,
		MicrophoneOpen: e.mic != nil && e.samples != nil, Changed: changed,
		Approved: s.approved, Owner: s.isOwner(), Focused: s.isOwner() && s.store != nil && s.store == e.focused(),
		Sensitive: s.sensitive}
	if e.mic != nil {
		st.Microphone = e.mic.Chosen()
	}
	if slices.Contains(changed, "capabilities") {
		caps := e.capabilities()
		st.Capabilities = &caps
	}
	return st
}

func (e *engine) capabilities() protocol.Capabilities {
	caps := e.caps
	caps.Extensions = grammar.Registered()
	return caps
}

// changed tells every client which fields changed, and each whether it
// is approved and the owner; during a set, once the set is done.
func (e *engine) changed(fields ...string) {
	if e.setting != nil {
		for _, f := range fields {
			if !slices.Contains(e.setting, f) {
				e.setting = append(e.setting, f)
			}
		}
		return
	}
	for _, s := range e.sessions {
		if s.initialized {
			e.send(s, "state", e.state(s, fields...))
		}
	}
}

// handle answers a message from the client s.
func (e *engine) handle(s *session, m protocol.Message) {
	if s.gone {
		return
	}
	s.heard = time.Now()
	if !m.IsRequest() && !m.IsNotification() {
		if m.ID != nil {
			e.answered(s, m)
		}
		return
	}
	reply := func(result any, err *protocol.Error) {
		if m.IsRequest() {
			if shown := toClient(s, err); shown != err {
				if shown.Message != err.Message {
					e.logger.Printf("%s: %s", m.Method, err.Message)
				}
				err = shown
			}
			if werr := s.conn.Reply(m.ID, result, err); werr != nil {
				e.lost(s, werr)
			}
		} else if err != nil {
			e.logger.Printf("%s: %s", m.Method, err.Message)
		}
	}
	first := answeredFirst(m)
	if !s.initialized && !first {
		reply(nil, &protocol.Error{Code: protocol.NotInitialized, Message: "initialize first"})
		return
	}
	if !first {
		if err := s.may(m.Method); err != nil {
			reply(nil, err)
			return
		}
	}
	if s.isOwner() && s.store == nil {
		// The client of a vocabulary given at start.
		e.attach(s)
	}
	e.serve(s, m.Method, m.Params, reply)
}

func (e *engine) serve(s *session, method string, params json.RawMessage, reply func(any, *protocol.Error)) {
	result, err := e.dispatch(s, method, params)
	if c, ok := result.(*change); ok && err == nil {
		c.reply = reply
		e.submit(c)
	} else {
		reply(result, err)
	}
	e.drain()
}

// request serves a request of the engine's own, such as the vocabulary
// given at start, waiting for its builds.
func (e *engine) request(method string, params json.RawMessage) *protocol.Error {
	var perr *protocol.Error
	answered := false
	s := &session{approved: true, initialized: true, role: protocol.Owner, trusted: true}
	for _, o := range e.sessions {
		if o.preset {
			s = o
		}
	}
	if s.store == nil {
		e.attach(s)
	}
	e.serve(s, method, params, func(_ any, err *protocol.Error) { answered, perr = true, err })
	for !answered && e.building {
		e.finished(<-e.builds)
	}
	if !answered {
		return protocol.Errorf("%s was not answered", method)
	}
	return perr
}

// submit makes c, answering it once it is heard.
func (e *engine) submit(c *change) {
	e.start(c)
	e.answerWaiting()
}

func (e *engine) start(c *change) {
	e.changes++
	c.seq = e.changes
	before := e.vocabularyKey(e.vocabulary(e.heardNames()))
	if err := c.apply(); err != nil {
		e.refuse(c, err)
		return
	}
	pending := slices.ContainsFunc(e.waiting, func(w *change) bool { return c.grammar != "" && w.grammar == c.grammar })
	if e.vocabularyKey(e.vocabulary(e.heardNames())) == before && !pending {
		// Not heard, so built once it is. A grammar with a change waiting
		// waits too: that change's build failing would take it back.
		c.build = recognizer.Build{Reused: true}
		e.reply(c)
		return
	}
	if err := e.relisten(); err != nil {
		c.undo()
		e.refuse(c, err)
		return
	}
	c.build = recognizer.Build{Reused: true}
	if !e.unheard {
		c.build = e.switched
	}
	e.waiting = append(e.waiting, c)
}

// answerWaiting answers the changes no build running holds, once the
// engine hears what its state says.
func (e *engine) answerWaiting() {
	if e.unheard {
		return
	}
	var keep []*change
	for _, c := range e.waiting {
		if e.building && c.seq <= e.buildUpTo {
			keep = append(keep, c)
			continue
		}
		e.reply(c)
	}
	e.waiting = keep
}

func (e *engine) reply(c *change) {
	if c.done != nil {
		c.done()
	}
	var result any
	if c.result != nil {
		result = c.result(c.build)
	}
	c.reply(result, nil)
}

// refuse answers c with err, keeping why for a grammar it would have
// added, so a request naming that grammar says why it is missing.
func (e *engine) refuse(c *change, err *protocol.Error) {
	if st := c.store; st != nil && c.name != "" {
		if _, ok := st.grammars[c.name]; !ok {
			if _, ok := st.refused[c.name]; !ok && len(st.refused) >= e.config.Limits.withDefaults().Grammars {
				clear(st.refused)
			}
			st.refused[c.name] = toStore(st, err).Message
		}
	}
	c.reply(nil, err)
}

// noGrammar is the error for a grammar st has not, saying why when it
// was refused.
func noGrammar(st *clientStore, n string) *protocol.Error {
	if why, ok := st.refused[n]; ok {
		return protocol.Errorf("no grammar %q: it was refused: %s", n, why)
	}
	return protocol.Errorf("no grammar %q: send it with setGrammar first", n)
}

// takeBack refuses every change waiting, undoing them latest first:
// those the failed build held with its error, later ones as taken back,
// to be sent again. A grammar one of them changed must then be sent
// whole: the client made any later lists of it from the grammar refused.
func (e *engine) takeBack(upTo int64, err *protocol.Error) {
	waiting := e.waiting
	e.waiting = nil
	for i := len(waiting) - 1; i >= 0; i-- {
		waiting[i].undo()
	}
	later := &protocol.Error{Code: protocol.TakenBack, Message: "taken back with an earlier change that could not be built: " + err.Message, Grammars: err.Grammars}
	for _, c := range waiting {
		if c.store != nil {
			c.store.stale[c.name] = true
		}
		if c.seq <= upTo {
			e.refuse(c, err)
		} else {
			e.refuse(c, later)
		}
	}
}

func decode[T any](params json.RawMessage) (T, *protocol.Error) {
	var p T
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &p); err != nil {
			return p, &protocol.Error{Code: protocol.InvalidParams, Message: err.Error()}
		}
	}
	return p, nil
}

func (e *engine) dispatch(s *session, method string, params json.RawMessage) (any, *protocol.Error) {
	switch method {
	case "initialize":
		p, err := decode[protocol.InitializeParams](params)
		if err != nil {
			return nil, err
		}
		return e.initialize(s, p)
	case "status":
		return e.status(), nil
	case "shutdown":
		p, err := decode[protocol.ShutdownParams](params)
		if err != nil {
			return nil, err
		}
		// A connection not yet initialized counts: its client may be on its way.
		if p.IfIdle && slices.ContainsFunc(e.sessions, func(o *session) bool { return o != s }) {
			return nil, protocol.Errorf("clients are connected")
		}
		if p.IfIdle {
			e.logger.Print("asked to exit while idle")
		}
		e.done = true
		return nil, nil
	case "setBase":
		p, err := decode[protocol.SetBaseParams](params)
		if err != nil {
			return nil, err
		}
		return e.setBase(s.store, p.Change, e.config.Base), nil
	case "set":
		p, err := decode[protocol.SetParams](params)
		if err != nil {
			return nil, err
		}
		return e.set(s, p)
	case "setGrammar":
		p, err := decode[protocol.SetGrammarParams](params)
		if err != nil {
			return nil, err
		}
		return e.setGrammar(s.store, p)
	case "updateGrammar":
		p, err := decode[protocol.UpdateGrammarParams](params)
		if err != nil {
			return nil, err
		}
		return e.updateGrammar(s.store, p)
	case "setContext":
		p, err := decode[protocol.SetContextParams](params)
		if err != nil {
			return nil, err
		}
		return e.setContext(s.store, p.Grammars)
	case "warmContext":
		p, err := decode[protocol.WarmContextParams](params)
		if err != nil {
			return nil, err
		}
		for _, c := range p.Contexts {
			for _, n := range c {
				if _, ok := s.store.grammars[n]; !ok {
					return nil, noGrammar(s.store, n)
				}
			}
		}
		if w, ok := e.rec.(recognizer.Warmer); ok {
			for _, c := range p.Contexts {
				w.Warm(e.vocabulary(e.namesWith(s.store, c)))
			}
		}
		return nil, nil
	case "parse":
		p, err := decode[protocol.ParseParams](params)
		if err != nil {
			return nil, err
		}
		return e.parse(s, p)
	case "listMicrophones":
		if e.mic == nil {
			return nil, protocol.Errorf("no microphone: the engine reads a file")
		}
		devices, err := e.mic.Devices()
		if err != nil {
			return nil, protocol.Errorf("%v", err)
		}
		out := protocol.Microphones{Chosen: e.mic.Chosen(), Devices: []protocol.Microphone{}}
		for _, d := range devices {
			out.Devices = append(out.Devices, protocol.Microphone{ID: d.Name, Name: d.Name, Default: d.Default})
		}
		return out, nil
	case "setMicrophone":
		p, err := decode[protocol.SetMicrophoneParams](params)
		if err != nil {
			return nil, err
		}
		return nil, e.setMicrophone(p.ID)
	case "checkAudio":
		if e.rec == nil {
			return nil, protocol.Errorf("no microphone: the engine only parses")
		}
		e.level, e.requested = &audio.Level{}, true
		return nil, nil
	case "record":
		p, err := decode[protocol.RecordParams](params)
		if err != nil {
			return nil, err
		}
		if err := e.record(p.Path); err != nil {
			return nil, err
		}
		if p.Path != "" {
			e.recordedBy = s
		}
		return nil, nil
	}
	return nil, &protocol.Error{Code: protocol.MethodNotFound, Message: "no method " + method}
}

func (e *engine) initialize(s *session, p protocol.InitializeParams) (any, *protocol.Error) {
	if p.ProtocolVersion != protocol.Version || p.SchemaVersion != grammar.SchemaVersion {
		return nil, &protocol.Error{Code: protocol.Unsupported, Message: fmt.Sprintf(
			"the client speaks protocol %d and grammar schema %d; this engine speaks protocol %d and grammar schema %d",
			p.ProtocolVersion, p.SchemaVersion, protocol.Version, grammar.SchemaVersion)}
	}
	switch p.Role {
	case "":
		p.Role = protocol.Owner
	case protocol.Owner, protocol.Observer:
	default:
		return nil, &protocol.Error{Code: protocol.InvalidParams, Message: fmt.Sprintf("unknown role %q", p.Role)}
	}
	if s.initialized && !s.preset {
		return nil, protocol.Errorf("initialized already")
	}
	s.preset = false
	if !s.trusted {
		s.approved = e.config.approved(s.identity)
	}
	s.name, s.role = p.ClientName, p.Role
	if s.role == protocol.Owner {
		e.takeOver(s)
	}
	s.initialized = true
	e.logger.Printf("client %q (%s) connected as %s, approved %v", s.name, s.identityName(), s.role, s.approved)
	if s.role == protocol.Owner {
		e.attach(s)
		if err := e.relisten(); err != nil {
			e.badVocabulary(err)
		}
		e.answerWaiting()
		e.syncInput()
	}
	return protocol.InitializeResult{EngineVersion: version, ProtocolVersion: protocol.Version,
		SchemaVersion: grammar.SchemaVersion, Capabilities: e.capabilities(), State: e.state(s)}, nil
}

// takeOver replaces an owner of the same client as s: an editor
// restarted before its old connection closed. Owners of other clients
// are heard beside it.
func (e *engine) takeOver(s *session) {
	key := storeKey(s)
	for _, old := range e.sessions {
		if old == s || !old.isOwner() || old.store == nil || old.store.key != key {
			continue
		}
		e.logger.Printf("client %q takes over from its earlier connection", s.name)
		old.replaced = true
		e.dropPending(old)
		e.stopRecordingOf(old)
		e.send(old, "state", e.state(old, "owner"))
		e.recheckHung()
	}
}

// setGrammar keeps a client's grammar by its name, and listens with it
// when it is heard.
func (e *engine) setGrammar(st *clientStore, p protocol.SetGrammarParams) (any, *protocol.Error) {
	if p.Name == "" {
		return nil, protocol.Errorf("a grammar needs a name")
	}
	if p.Grammar == nil {
		return nil, protocol.Errorf("grammar %q: send the grammar", p.Name)
	}
	start := time.Now()
	hash := grammarHash(*p.Grammar)
	if st.hashes[p.Name] == hash && st.global[p.Name] == p.Global && e.listening && !e.unheard &&
		!st.stale[p.Name] && slices.Contains(e.heardNames(), qual(st, p.Name)) {
		e.logger.Printf("grammar %s: heard already, nothing compiled (%v)", p.Name, time.Since(start))
		e.sendUnspelled()
		return protocol.SetGrammarResult{}, nil
	}
	return e.replace(st, p.Name, *p.Grammar, p.Global, nil, start), nil
}

// grammarHash names g's content, so a grammar sent again unchanged is
// neither checked nor compiled.
func grammarHash(g grammar.Grammar) string {
	data, _ := json.Marshal(g)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// replace sets st's grammar name to g, refusing one that cannot be
// heard with the grammars it uses, or that the recognizer cannot build,
// and has only the tags on of it on, unless nil.
func (e *engine) replace(st *clientStore, name string, g grammar.Grammar, global bool, on []string, start time.Time) *change {
	var old grammar.Grammar
	var had, added, wasStale, wasGlobal bool
	var oldHash string
	var oldTags []string
	hash := grammarHash(g)
	return &change{
		grammar: qual(st, name),
		store:   st,
		name:    name,
		apply: func() *protocol.Error {
			if err := e.checkLimits(st, name, g); err != nil {
				return err
			}
			client := maps.Clone(st.grammars)
			client[name] = g
			if _, err := grammar.NewContext(e.base, client, name); err != nil {
				return protocol.Errorf("%v", err)
			}
			old, had = st.grammars[name]
			delete(st.refused, name)
			oldHash, wasStale, wasGlobal = st.hashes[name], st.stale[name], st.global[name]
			st.grammars, st.hashes[name] = client, hash
			delete(st.stale, name)
			if global {
				st.global[name] = true
			} else {
				delete(st.global, name)
			}
			if added = !slices.Contains(st.sent, name); added {
				st.sent = append(st.sent, name)
			}
			if on != nil {
				oldTags = st.tags[name]
				st.tags[name] = on
			}
			clear(e.parsers)
			return nil
		},
		undo: func() {
			if cur, ok := st.grammars[name]; !ok || !reflect.DeepEqual(cur, g) {
				return
			}
			c := maps.Clone(st.grammars)
			if had {
				c[name] = old
			} else {
				delete(c, name)
			}
			st.grammars = c
			if st.hashes[name] == hash {
				st.hashes[name] = oldHash
			}
			if wasStale {
				st.stale[name] = true
			}
			if wasGlobal {
				st.global[name] = true
			} else {
				delete(st.global, name)
			}
			if added {
				st.sent = slices.DeleteFunc(st.sent, func(n string) bool { return n == name })
			}
			switch {
			case !had:
				// Tags an updateGrammar answered since switched on stay for
				// the grammar corrected, for no more names than grammars.
				if len(st.tags) > e.config.Limits.withDefaults().Grammars {
					delete(st.tags, name)
				}
			case on != nil && slices.Equal(st.tags[name], on):
				// Unless an updateGrammar answered since switched others on.
				st.tags[name] = oldTags
			}
			clear(e.parsers)
		},
		result: func(b recognizer.Build) any {
			compiled := !b.Reused && !b.GraphCached
			if e.rec != nil {
				e.logger.Printf("grammar %s: compiled %v, graph cached %v, %v", name, compiled, b.GraphCached, time.Since(start))
			}
			return protocol.SetGrammarResult{Compiled: compiled}
		},
	}
}

// updateGrammar changes a grammar the client sent: its lists, which
// compiles it, and the tags that are on, which the next phrase is parsed
// with, building nothing. The tags are kept by the grammar's name, across
// changes to it, and those it has not are ignored, so they may be for a
// grammar whose setGrammar still compiles.
func (e *engine) updateGrammar(st *clientStore, p protocol.UpdateGrammarParams) (any, *protocol.Error) {
	g, ok := st.grammars[p.Name]
	switch {
	case !ok:
		return nil, noGrammar(st, p.Name)
	case p.Lists == nil && p.Tags == nil:
		return nil, &protocol.Error{Code: protocol.InvalidParams, Message: "updateGrammar: give lists, tags or both"}
	}
	if p.Tags != nil {
		p.Tags = slices.Compact(slices.Sorted(slices.Values(p.Tags)))
		if p.Tags == nil {
			p.Tags = []string{} // all off
		}
		has := g.Tags()
		unknown := 0
		for _, tag := range p.Tags {
			if _, ok := slices.BinarySearch(has, tag); !ok {
				unknown++
			}
		}
		if limit := e.config.Limits.withDefaults().Tags; unknown > limit {
			return nil, protocol.Errorf("%d tags on that grammar %q does not have: the limit is %d (limits.tags in Incant's config)", unknown, p.Name, limit)
		}
	}
	if p.Lists == nil {
		st.tags[p.Name] = p.Tags
		return protocol.SetGrammarResult{}, nil
	}
	if st.stale[p.Name] {
		return nil, protocol.Errorf("a change to grammar %q was refused: send it whole", p.Name)
	}
	g.Lists = maps.Clone(g.Lists)
	for _, name := range slices.Sorted(maps.Keys(p.Lists)) {
		if _, ok := g.Lists[name]; !ok {
			return nil, protocol.Errorf("grammar %q has no list %q", p.Name, name)
		}
		g.Lists[name] = p.Lists[name]
	}
	return e.replace(st, p.Name, g, st.global[p.Name], p.Tags, time.Now()), nil
}

func (e *engine) setContext(st *clientStore, names []string) (any, *protocol.Error) {
	if len(names) == 0 {
		return nil, protocol.Errorf("a context needs a grammar")
	}
	for _, n := range names {
		if _, ok := st.grammars[n]; !ok {
			return nil, noGrammar(st, n)
		}
	}
	var old []string
	return &change{
		apply: func() *protocol.Error {
			for _, n := range names {
				if _, ok := st.grammars[n]; !ok {
					return noGrammar(st, n)
				}
			}
			old, st.context = st.context, slices.Clone(names)
			return nil
		},
		undo: func() {
			if slices.Equal(st.context, names) {
				st.context = old
			}
		},
	}, nil
}

func (e *engine) listenedVocabulary() recognizer.Vocabulary {
	if e.asleep {
		return recognizer.Vocabulary{Asleep: true, Base: e.base}
	}
	return e.vocabulary(e.heardNames())
}

// relisten listens with what the engine's state says: at once when its
// recognizer is built, else once a build started here finishes, hearing
// with the vocabulary before meanwhile. Asleep, it hears the wake phrase
// at once and still builds the awake vocabulary, so waking needs no
// build.
func (e *engine) relisten() *protocol.Error {
	e.switched = recognizer.Build{Reused: true}
	names := e.heardNames()
	if len(names) == 0 {
		// Nothing to hear: no audio waits, and none is heard.
		e.unheard, e.holding = false, false
		e.heldAudio, e.heldSamples = nil, 0
		e.listening, e.listened, e.heardListen = false, "", nil
		e.paused()
		return nil
	}
	awake := e.vocabulary(names)
	if b, ok := e.rec.(recognizer.Builder); ok && !b.Ready(awake) {
		if _, err := newParser(awake); err != nil {
			return vocabularyError(err, names)
		}
		if e.asleep {
			if _, err := e.switchTo(); err != nil {
				return err
			}
		}
		e.holding = !e.asleep && !slices.Equal(names, e.heardListen)
		e.unheard = true
		e.startBuild(b, awake, e.vocabularyKey(awake))
		return nil
	}
	b, err := e.switchTo()
	if err != nil {
		return err
	}
	e.unheard, e.holding, e.switched = false, false, b
	return nil
}

// startBuild builds v off the loop, unless a build runs: once it
// finishes, the next one builds what the state says then, so a burst of
// changes builds only the last.
func (e *engine) startBuild(b recognizer.Builder, v recognizer.Vocabulary, key string) {
	if e.building {
		return
	}
	e.building, e.buildUpTo = true, e.changes
	upTo := e.changes
	go func() {
		built, err := b.Build(v)
		e.builds <- buildResult{key: key, names: v.Listen, upTo: upTo, build: built, err: err}
	}()
}

// finished takes a build's result: it listens with it if the state
// still wants it, else builds what the state wants now. A failed build
// takes back the changes it held.
func (e *engine) finished(r buildResult) {
	e.building = false
	if n := e.next; n != nil {
		e.next = nil
		e.swapRecognizer(n.rec, n.caps, n.dir, n.silence)
	}
	var held []*change
	for _, c := range e.waiting {
		if c.seq <= r.upTo {
			held = append(held, c)
		}
	}
	switch {
	case r.err == nil:
		e.warnUnspelled(r.build.Unspelled, r.names)
		for _, c := range held {
			c.build = r.build
		}
	case len(held) == 0:
		e.badVocabulary(vocabularyError(r.err, r.names))
	default:
		e.takeBack(r.upTo, vocabularyError(r.err, r.names))
	}
	if r.err != nil && r.key == e.vocabularyKey(e.vocabulary(e.heardNames())) {
		// Building it again would fail again: keep hearing what was heard.
		e.unheard, e.holding = false, false
	} else if err := e.relisten(); err != nil {
		e.badVocabulary(err)
		e.unheard, e.holding = false, false
	}
	e.answerWaiting()
	e.drain()
}

// nextRecognizer is a recognizer waiting to replace the engine's.
type nextRecognizer struct {
	rec     recognizer.Recognizer
	caps    protocol.Capabilities
	dir     string
	silence float64
}

// swapRecognizer hears with rec in place of the recognizer hearing,
// which it closes, once no build runs on that one. What the clients
// hear stays: rec is given the engine's vocabulary.
func (e *engine) swapRecognizer(rec recognizer.Recognizer, caps protocol.Capabilities, dir string, silence float64) {
	if e.building {
		if e.next != nil {
			e.next.rec.Close()
		}
		e.next = &nextRecognizer{rec, caps, dir, silence}
		return
	}
	old := e.rec
	e.rec, e.modelDir, e.silence = rec, dir, silence
	if e.caps.Mode != caps.Mode || e.caps.Dictation != caps.Dictation {
		e.caps.Mode, e.caps.Dictation = caps.Mode, caps.Dictation
		e.changed("capabilities")
	}
	// Nothing is heard until the new recognizer is switched to: awake,
	// audio is held meanwhile.
	e.listening, e.listened, e.heardListen = false, "", nil
	if err := e.relisten(); err != nil {
		e.badVocabulary(err)
	}
	// Closing waits for its warming builds, which the loop need not.
	go old.Close()
}

// switchTo listens with what the state says, unless it does already.
func (e *engine) switchTo() (recognizer.Build, *protocol.Error) {
	v := e.listenedVocabulary()
	key := e.vocabularyKey(v)
	if e.listening && key == e.listened {
		return recognizer.Build{Reused: true}, nil
	}
	p, err := newParser(v)
	if err != nil {
		return recognizer.Build{}, vocabularyError(err, v.Listen)
	}
	var b recognizer.Build
	if e.rec != nil {
		if br, ok := e.rec.(recognizer.Builder); ok {
			if b, err = br.Build(v); err != nil {
				return b, vocabularyError(err, v.Listen)
			}
			e.warnUnspelled(b.Unspelled, v.Listen)
		}
		v.Seq = e.seq + 1
		e.tellTags(true)
		if err := e.rec.SetVocabulary(v); err != nil {
			return b, vocabularyError(err, v.Listen)
		}
		if sp, ok := e.rec.(recognizer.Speller); ok {
			e.warnUnspelled(sp.Unspelled(), v.Listen)
		}
	}
	e.seq++
	e.heard.add(e.seq, p)
	e.listened, e.heardListen = key, nil
	if !v.Asleep {
		e.heardListen = slices.Clone(v.Listen)
		e.overlapsOf(v, key)
	}
	if start := e.startFile; start != nil {
		e.startFile = nil
		if err := start(); err != nil {
			e.log("error", "input_unavailable", "%v", err)
			e.done = true
		}
	}
	e.listening = true
	return b, nil
}

// tellTags tells the recognizer the tags on, if they changed or it may
// not know them.
func (e *engine) tellTags(anyway bool) {
	t, ok := e.rec.(recognizer.Tagger)
	if !ok {
		return
	}
	if on := e.tagsOn(); anyway || !reflect.DeepEqual(on, e.toldTags) {
		e.toldTags = on
		t.SetTags(on)
	}
}

func (e *engine) vocabularyKey(v recognizer.Vocabulary) string {
	data, _ := json.Marshal([]any{v.Asleep, v.Listen, grammarsOf(v), e.base})
	return string(data)
}

// grammarsOf are the grammars v listens with, and those they use.
func grammarsOf(v recognizer.Vocabulary) map[string]grammar.Grammar {
	out := map[string]grammar.Grammar{}
	var add func(string)
	add = func(n string) {
		if _, ok := out[n]; ok {
			return
		}
		out[n] = v.Client[n]
		for _, u := range v.Client[n].Uses {
			add(u)
		}
	}
	for _, n := range v.Listen {
		add(n)
	}
	return out
}

func (e *engine) parse(s *session, p protocol.ParseParams) (any, *protocol.Error) {
	var names []string
	if st := s.store; st != nil {
		for _, n := range p.Grammars {
			if _, ok := st.grammars[n]; !ok {
				return nil, noGrammar(st, n)
			}
		}
		if names = p.Grammars; len(names) == 0 {
			names = st.contextNames()
		}
		names = quals(st, names)
	}
	v := e.vocabulary(names)
	if p.Asleep {
		v = recognizer.Vocabulary{Asleep: true, Base: e.base}
	} else if len(names) == 0 {
		return nil, protocol.Errorf("no grammar set")
	}
	key := strings.Join(names, "\x00")
	if p.Asleep {
		key = "\x00asleep"
	}
	ps, ok := e.parsers[key]
	if !ok {
		var err error
		if ps, err = newParser(v); err != nil {
			return nil, vocabularyError(err, names)
		}
		e.parsers[key] = ps
	}
	on := e.tagsOn()
	said, sleep, ok := ps.parse(p.Text, on)
	var r protocol.ParseResult
	switch {
	case p.Asleep:
		r.Wake = ok
	case ok:
		e.named(said)
		r.Commands, r.Sleep = said, sleep
		if r.Commands == nil {
			r.Commands = []grammar.Spoken{}
		}
	default:
		if c, found := ps.matcher.Switched(on).Closest(p.Text); found {
			// Only a client's own grammar is named to it.
			if st, name := e.unqual(c.Grammar); st != nil && st == s.store {
				r.Closest = &protocol.Closest{ID: c.ID, Grammar: name, Matched: c.Matched, Unfitted: c.Unfitted}
			}
		}
	}
	return r, nil
}

func (e *engine) setAsleep(asleep bool) {
	if e.asleep == asleep {
		return
	}
	e.asleep = asleep
	e.changed("asleep")
}

// result reports what the recognizer heard. Times are milliseconds of
// audio since the engine started listening; latency is how long after
// the end of speech, in audio time, the phrase went out.
func (e *engine) result(r recognizer.Result) {
	switch {
	case !r.Final:
		sensitive := e.sensitive()
		for _, s := range e.hearing() {
			if !sensitive || s.readsSecret() {
				e.send(s, "partial", protocol.Partial{Text: r.Text})
			}
		}
		return
	case r.Rejected:
		e.rejected(r)
		return
	}
	p := e.heard.bySeq[r.Seq]
	if p == nil {
		e.logger.Printf("dropping %s, heard with a vocabulary no longer kept", e.words(r.Text))
		return
	}
	said, sleep, ok := p.parse(r.Text, e.tagsOn())
	if !ok {
		if _, _, ok := p.parse(r.Text, nil); !ok {
			// The recognizer's matcher accepted it: a bug.
			e.logger.Printf("bug: the parser rejects %s, which the recognizer accepted", e.words(r.Text))
		}
		e.rejected(r)
		return
	}
	if p.asleep {
		// Asleep, only the wake phrase is heard, and not while the
		// owner hangs: it would get no command.
		if !e.asleep {
			return
		}
		if e.sleptHung {
			if !slices.ContainsFunc(e.hearingOwners(), func(s *session) bool { return !s.hung }) {
				e.logger.Print("the wake phrase, ignored: the owner has not answered")
				return
			}
			// Another client connected since, which can take commands.
			e.sleptHung = false
		}
		e.setAsleep(false)
		if err := e.relisten(); err != nil {
			e.badVocabulary(err)
		}
		e.answerWaiting()
		return
	}
	if len(said) > 0 {
		ph := protocol.Phrase{Text: r.Text, StartMs: r.StartMs, EndMs: r.EndMs, LatencyMs: e.fed*1000/recognizer.Rate - r.EndMs, Commands: said}
		e.sendPhrase(ph)
	}
	if sleep {
		e.setAsleep(true)
		if err := e.relisten(); err != nil {
			e.badVocabulary(err)
		}
		e.answerWaiting()
	}
}

// sendPhrase sends a phrase to observers whole, without its words while
// input is sensitive, and to each owner the run of its commands.
func (e *engine) sendPhrase(ph protocol.Phrase) {
	e.chainSeq++
	runs := e.runs(ph.Commands)
	ph.Chain, ph.Runs = e.chainSeq, len(runs)
	sensitive := e.sensitive()
	for _, s := range e.hearing() {
		if s.isOwner() {
			continue
		}
		if sensitive {
			e.send(s, "phrase", protocol.Phrase{StartMs: ph.StartMs, EndMs: ph.EndMs, LatencyMs: ph.LatencyMs, Chain: ph.Chain,
				Runs: ph.Runs, Sensitive: true})
		} else {
			e.send(s, "phrase", ph)
		}
	}
	e.chains = append(e.chains, &chainSend{id: ph.Chain, phrase: ph, runs: runs})
	e.pump()
}

// answered takes a client's answer to a phrase or a ping. A hung
// owner's answer brings it back, awake if hanging put it to sleep.
func (e *engine) answered(s *session, m protocol.Message) {
	id, err := strconv.ParseInt(string(m.ID), 10, 64)
	p, ok := s.pending[id]
	switch {
	case err == nil && id == s.ping:
		s.ping = 0
	case err != nil || !ok:
		e.logger.Printf("an answer to no phrase sent: %s", m.ID)
		return
	default:
		delete(s.pending, id)
		took := time.Since(p.sent).Round(time.Millisecond)
		if m.Error != nil {
			e.logger.Printf("phrase %s refused after %v: %s", p.words, took, m.Error.Message)
		} else {
			e.logger.Printf("phrase %s handled after %v", p.words, took)
		}
		e.chainAnswered(s, id, p.chain, m.Error != nil)
	}
	if s.hung {
		s.hung = false
		e.logger.Printf("%q answers again", s.name)
		e.recheckHung()
	}
	e.drain()
}

// checkHung marks hung an owner that has sent nothing for hungAfter
// while a phrase waits for its answer: it gets no more phrases, and the
// engine sleeps unless another owner still answers, so a hung client
// gets no command it would run late.
func (e *engine) checkHung() {
	for _, s := range e.hearingOwners() {
		e.checkHungOwner(s)
	}
}

func (e *engine) checkHungOwner(s *session) {
	if s.hung || len(s.pending) == 0 || e.hungAfter <= 0 {
		return
	}
	// A phrase may wait on the user, in a prompt its command opened:
	// the client is hung only if it answers nothing, a ping included.
	quiet := min(s.unanswered(), time.Since(s.heard))
	if quiet < e.hungAfter {
		if quiet >= e.hungAfter/2 && s.ping == 0 {
			id, err := s.conn.Request("ping", nil)
			if err != nil {
				e.lost(s, err)
				return
			}
			s.ping = id
		}
		return
	}
	s.hung = true
	e.log("warning", "client_hung", "%q has not answered a phrase for %v: it gets none until it does", s.name, e.hungAfter)
	e.chainsLost(s)
	e.recheckHung()
}

func (e *engine) rejected(r recognizer.Result) {
	sensitive := e.sensitive()
	for _, s := range e.hearing() {
		rej := protocol.Rejected{Text: r.Text, StartMs: r.StartMs, EndMs: r.EndMs}
		if sensitive && !s.readsSecret() {
			rej.Text = ""
		}
		e.send(s, "rejected", rej)
	}
}

// audio takes samples from the input. Nothing writes into s, so more
// readers could share it.
func (e *engine) audio(s []float32) {
	if len(s) == 0 {
		e.inputEnded = true
		e.drain()
		return
	}
	if e.micSilence != nil && e.micSilence.Silent(s) {
		e.log("error", "mic_silent", "the microphone sent only digital silence for 3 s: "+
			"it may be muted or the wrong input, or on macOS this Emacs may lack microphone permission")
	}
	if e.level != nil {
		e.level.Add(s)
		if e.level.Seconds() >= levelSeconds {
			r := e.level.Report()
			e.logger.Printf("audio: speech %.1f dBFS, noise %.1f dBFS, peak %.1f dBFS, clipped %.3f%%, problems %v",
				r.SpeechDB, r.NoiseDB, r.PeakDB, 100*r.Clipped, r.Problems)
			e.notify("audioLevel", protocol.AudioLevel{LevelReport: r, Requested: e.requested})
			e.level, e.requested = nil, false
		}
	}
	if e.recording != nil {
		rec := s
		if e.sensitive() {
			// Silence keeps the recording's time; the client marks the gap.
			rec = make([]float32, len(s))
		}
		if err := e.recording.Write(rec); err != nil {
			e.log("error", "record_failed", "%v", err)
			e.recording.Close()
			e.recording = nil
		}
	}
	if len(s) == 0 || !e.listening && !e.holding || e.pushToTalk && !e.held {
		return
	}
	e.hear(s)
}

// reading is the input to read now: none from a file while audio is
// held, so the file waits rather than piling up.
// decoded receives when the recognizer has finished results off the
// audio path, for accept to return, when drain would give it audio.
func (e *engine) decoded() <-chan struct{} {
	if !e.listening || e.holding || e.awaitingAnswer() || len(e.heldResults) > 0 {
		return nil
	}
	if d, ok := e.rec.(recognizer.Deferrer); ok {
		return d.Done()
	}
	return nil
}

func (e *engine) reading() <-chan []float32 {
	if (e.holding || e.awaitingAnswer()) && e.mic == nil {
		return nil
	}
	return e.samples
}

// hear gives the recognizer s after any audio held, or holds it too.
func (e *engine) hear(s []float32) {
	e.heldAudio = append(e.heldAudio, s)
	e.heldSamples += len(s)
	// A file waits instead (run reads none while held).
	for e.mic != nil && e.heldSamples > maxHeld*recognizer.Rate && len(e.heldAudio) > 1 {
		e.heldSamples -= len(e.heldAudio[0])
		e.heldAudio = e.heldAudio[1:]
	}
	e.drain()
}

// maxHeld is how many seconds of audio wait for a build, the oldest
// dropped first.
const maxHeld = 30

// awaitingAnswer says audio waits for the answer to a phrase. Each has a
// wait of its own: one may be of a command whose prompt a later one answers.
func (e *engine) awaitingAnswer() bool {
	now := time.Now()
	for _, o := range e.hearingOwners() {
		if o.hung {
			continue
		}
		for _, p := range o.pending {
			if now.Before(p.holdUntil) {
				return true
			}
		}
	}
	return false
}

// drain gives the recognizer the audio held, unless it is still held,
// and then says the file ended if it did.
func (e *engine) drain() {
	e.deliver()
	for len(e.heldResults) == 0 && len(e.heldAudio) > 0 && !e.holding && !e.awaitingAnswer() && !e.done {
		next := e.heldAudio[0]
		e.heldAudio = e.heldAudio[1:]
		e.heldSamples -= len(next)
		if next == nil {
			e.paused()
		} else if e.listening {
			if len(next) == 0 {
				next = e.releaseSilence()
			}
			e.accept(next)
		}
	}
	if e.inputEnded && (len(e.heldAudio) == 0 || e.done) {
		e.inputEnded = false
		e.log("info", "input_finished", "the input file was read to its end")
	}
}

// accept gives the recognizer s. A file waits for what it heard to be
// decoded, so its results come as if decoding took no time.
func (e *engine) accept(s []float32) {
	e.fed += int64(len(s))
	e.tellTags(false)
	accept := e.rec.Accept
	if e.mic == nil {
		accept = func(s []float32) ([]recognizer.Result, error) { return recognizer.AcceptAll(e.rec, s) }
	}
	results, err := accept(s)
	if err != nil {
		e.log("error", "recognizer_failed", "%v", err)
		e.done = true
		return
	}
	e.heldResults = append(e.heldResults, results...)
	e.deliver()
}

// deliver hears the results held, up to a phrase that awaits its answer.
func (e *engine) deliver() {
	for len(e.heldResults) > 0 && !e.awaitingAnswer() && !e.done {
		r := e.heldResults[0]
		e.heldResults = e.heldResults[1:]
		e.result(r)
	}
}

// set changes the switches p gives, sending one state naming them all.
// A field s may not set, or a value it may not have, refuses the whole
// request before anything changes. Unmuting comes first, so a failed
// unmute changes nothing; a failed relisten keeps what came before it.
func (e *engine) set(s *session, p protocol.SetParams) (any, *protocol.Error) {
	if !s.approved {
		for field, v := range map[string]bool{"asleep": p.Asleep != nil, "muted": p.Muted != nil,
			"pushToTalk": p.PushToTalk != nil, "held": p.Held != nil} {
			if v {
				return nil, protocol.Errorf("this client is not approved to set %s: run `incant allow` in a shell to approve %s",
					field, s.identityName())
			}
		}
	}
	if e.rec == nil && (p.Muted != nil || p.PushToTalk != nil || p.Held != nil) {
		return nil, protocol.Errorf("no microphone: the engine only parses")
	}
	pushToTalk := e.pushToTalk
	if p.PushToTalk != nil {
		pushToTalk = *p.PushToTalk
	}
	if p.Held != nil && *p.Held && !pushToTalk {
		return nil, protocol.Errorf("held needs pushToTalk on")
	}

	e.setting = []string{}
	sensitive := false
	defer func() { e.setDone(s, sensitive) }()
	if p.Muted != nil {
		if err := e.mute(*p.Muted); err != nil {
			return nil, err
		}
	}
	if p.Asleep != nil {
		e.sleptHung = false
		e.setAsleep(*p.Asleep)
		err := e.relisten()
		e.answerWaiting()
		if err != nil {
			return nil, err
		}
	}
	if p.PushToTalk != nil && *p.PushToTalk != e.pushToTalk {
		e.pushToTalk = *p.PushToTalk
		e.changed("pushToTalk")
		if !e.pushToTalk && e.held {
			e.held = false
			e.changed("held")
		}
	}
	if p.Held != nil && *p.Held != e.held {
		e.hold(*p.Held)
	}
	if p.Sensitive != nil && *p.Sensitive != s.sensitive {
		sensitive = true
		s.sensitive = *p.Sensitive
		e.logger.Printf("%s: sensitive input %v", s.name, s.sensitive)
	}
	if p.Focused != nil {
		return e.setFocus(s, *p.Focused), nil
	}
	return nil, nil
}

// setDone sends the state a set changed, naming sensitive to s only.
func (e *engine) setDone(s *session, sensitive bool) {
	fields := e.setting
	e.setting = nil
	for _, o := range e.sessions {
		own := slices.Clone(fields)
		if o == s && sensitive {
			own = append(own, "sensitive")
		}
		if o.initialized && len(own) > 0 {
			e.send(o, "state", e.state(o, own...))
		}
	}
}

// mute closes the microphone, or opens it again.
func (e *engine) mute(muted bool) *protocol.Error {
	if muted == e.muted {
		return nil
	}
	e.muted = muted
	open := e.samples != nil
	if e.mic != nil {
		if muted {
			e.stopInput()
		} else if e.micWanted() {
			if err := e.startInput(); err != nil {
				e.muted = true
				return protocol.Errorf("%v", err)
			}
		}
	}
	e.changed("muted")
	if open != (e.samples != nil) {
		e.changed("microphoneOpen")
	}
	return nil
}

// hold hears from now with push-to-talk, or ends what was said at once.
func (e *engine) hold(held bool) {
	e.held = held
	if !held && (e.listening || e.holding) {
		e.hear(released)
	}
	e.changed("held")
}

// released, among the audio held, stands for the silence of a release: the
// recognizer that hears it, maybe not the one hearing now, says how much.
var released = []float32{}

// releaseSilence is silence past the endpoint, which ends the utterance
// now. A keyword spotter, as asleep, has no endpoint and needs its own.
func (e *engine) releaseSilence() []float32 {
	silence := e.silence
	if e.asleep || e.caps.Mode == "kws" {
		silence = max(silence, recognizer.SpotSilence)
	}
	return make([]float32, int((silence+0.2)*recognizer.Rate))
}

func (e *engine) setMicrophone(id string) *protocol.Error {
	if e.mic == nil {
		return protocol.Errorf("no microphone: the engine reads a file")
	}
	old := e.mic.Chosen()
	e.mic.Choose(id)
	if e.samples != nil {
		e.stopInput()
		if err := e.startInput(); err != nil {
			e.mic.Choose(old)
			if rerr := e.startInput(); rerr != nil {
				e.log("error", "mic_unavailable", "%v", rerr)
			}
			return protocol.Errorf("%v", err)
		}
	}
	e.config.Microphone = id
	if err := updateConfig(func(c *config) { c.Microphone = id }); err != nil {
		e.log("warning", "config", "the microphone chosen is not kept: %v", err)
	}
	e.changed("microphone")
	return nil
}

// openMicrophone takes mic as the input, choosing the device chosen
// last, and starts it unless nothing should hear yet.
func (e *engine) openMicrophone(mic microphone) error {
	e.mic, e.source = mic, mic
	if c, err := loadConfig(); err != nil {
		e.log("warning", "config", "reading the config: %v", err)
	} else {
		e.config.Microphone = c.Microphone
	}
	mic.Choose(e.config.Microphone)
	if !e.micWanted() {
		return nil
	}
	return e.startMic()
}

// startMic starts the microphone chosen, or the default when it cannot.
func (e *engine) startMic() error {
	err := e.startInput()
	if err != nil && e.mic.Chosen() != "" {
		e.log("warning", "mic_unavailable", "%v; using the default microphone", err)
		e.mic.Choose("")
		err = e.startInput()
	}
	return err
}

// micWanted says the microphone should be open: unmuted, and in a
// daemon only while an approved owner is connected.
func (e *engine) micWanted() bool {
	if e.mic == nil || e.muted {
		return false
	}
	return !e.daemon || len(e.hearingOwners()) > 0
}

// syncInput opens or releases the microphone as micWanted says.
func (e *engine) syncInput() {
	if e.mic == nil {
		return
	}
	switch open := e.samples != nil; {
	case e.micWanted() && !open:
		if err := e.startMic(); err != nil {
			e.log("error", "mic_unavailable", "%v", err)
			return
		}
		e.level, e.requested = &audio.Level{}, false
		e.logger.Print("microphone opened")
		e.changed("microphoneOpen")
	case !e.micWanted() && open:
		e.stopInput()
		e.logger.Print("microphone released")
		e.changed("microphoneOpen")
	}
}

func (e *engine) startInput() error {
	ctx, cancel := context.WithCancel(context.Background())
	s, err := e.source.Start(ctx)
	if err != nil {
		cancel()
		return err
	}
	e.samples, e.stopSource = s, cancel
	return nil
}

func (e *engine) stopInput() {
	if e.stopSource != nil {
		e.stopSource()
		e.stopSource = nil
	}
	e.samples = nil
	if len(e.heldAudio) > 0 {
		e.heldAudio = append(e.heldAudio, nil) // after what is held
	} else {
		e.paused()
	}
}

// paused tells the recognizer that no audio follows for now, so that what
// was being said does not go on, or run, once it does.
func (e *engine) paused() {
	if p, ok := e.rec.(recognizer.Pauser); ok {
		p.Paused()
	}
}

// record writes the input to a new WAV file, readable only by the
// user, or stops.
func (e *engine) record(path string) *protocol.Error {
	if e.rec == nil {
		return protocol.Errorf("no microphone: the engine only parses")
	}
	var r *wav.Recorder
	if path != "" {
		var err error
		if r, err = wav.NewRecorder(path); err != nil {
			return protocol.Errorf("%v", err)
		}
	}
	if e.recording != nil {
		e.recording.Close()
		e.recordedBy = nil
	}
	e.recording = r
	return nil
}

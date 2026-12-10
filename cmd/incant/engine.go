package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"voxmacs/helper/base"
	"voxmacs/helper/internal/audio"
	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/protocol"
	"voxmacs/helper/internal/recognizer"
	"voxmacs/helper/internal/wav"
)

// engine answers its clients' requests and reports what it hears to
// them. rec is nil in a parse-only engine, which has no model and no
// microphone.
type engine struct {
	logger *log.Logger
	rec    recognizer.Recognizer
	caps   protocol.Capabilities

	sessions  []*session
	args      []string // the daemon's flags, which a relay compares with its own
	started   time.Time
	daemon    bool          // shared: the microphone is open only while an owner is connected
	logWords  bool          // the log may hold the words heard
	hungAfter time.Duration // how long an owner's oldest phrase may wait for its answer
	sleptHung bool          // asleep because the owner hung, until it answers
	ownerOf   string        // the identity whose grammars the engine holds
	config    config        // Incant's, as last read

	clientBase grammar.BaseChange // the owner's, from setBase, over the user's in config
	base       grammar.Base
	grammars   map[string]grammar.Grammar
	hashes     map[string]string          // each grammar's hash, as its client named it
	byHash     map[string]grammar.Grammar // grammars by hash, so one is not sent twice
	context    []string                   // the grammars listened with; nil: the first one set
	sent       []string                   // the grammars' names in the order first set
	parsers    map[string]*parser         // for parse requests, by context

	// Listening.
	asleep    bool
	seq       int64  // the vocabulary listened with
	listened  string // its context, to switch only on a change
	heard     heardParsers
	startFile func() error // starts a file input once there is a vocabulary
	listening bool

	// Building: the vocabulary heard awake is built off the loop. unheard
	// says the state's vocabulary waits for a build. A change to the
	// words of the grammars heard is built while the engine hears with
	// the ones before; speech after a switch of grammars or a wake is
	// meant for the new ones, so its audio waits in heldAudio.
	building    bool
	buildUpTo   int64 // the last change the build running holds
	builds      chan buildResult
	unheard     bool
	holding     bool
	heldAudio   [][]float32
	heldSamples int
	inputEnded  bool // the file ended; told once the audio held is heard
	changes     int64
	waiting     []*change
	stale       map[string]bool  // grammars a refused change changed: sent whole before their lists
	switched    recognizer.Build // how the last switch got its recognizer
	heardListen []string         // the grammars heard, nil asleep

	// The microphone: closed while muted; with push-to-talk, heard only
	// while held.
	source     audio.Source
	mic        microphone // nil with file input
	stopSource context.CancelFunc
	samples    <-chan []float32
	// answerBy ends the wait for phrases sent as requests: until the
	// owner answers every one, or this passes, audio waits, so speech
	// after a command that switches grammars is heard with what it
	// switched to.
	answerBy   time.Time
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
	grammar string // the grammar it changes, if any
	apply   func() *protocol.Error
	undo    func()
	result  func(recognizer.Build) any // the reply's result; nil for null
	done    func()                     // runs when it is answered
	reply   func(any, *protocol.Error)
	build   recognizer.Build // how the vocabulary holding it was got
}

type buildResult struct {
	key   string // the engine's vocabularyKey of what was built
	upTo  int64  // the last change it holds
	build recognizer.Build
	err   error
}

func newEngine(logger *log.Logger) *engine {
	return &engine{logger: logger, base: base.Default(), logWords: true, hungAfter: 30 * time.Second, answerHold: 2 * time.Second,
		grammars: map[string]grammar.Grammar{}, hashes: map[string]string{}, byHash: map[string]grammar.Grammar{}, stale: map[string]bool{},
		parsers: map[string]*parser{}, builds: make(chan buildResult, 1)}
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

// words is text heard, as the log may hold it.
func (e *engine) words(text string) string {
	if e.logWords && !e.sensitive() {
		return strconv.Quote(text)
	}
	return fmt.Sprintf("(%d words)", len(strings.Fields(text)))
}

func (e *engine) state(s *session, changed string) protocol.State {
	st := protocol.State{Listening: "awake", Muted: e.muted, PushToTalk: e.pushToTalk, Held: e.held, Changed: changed,
		Approved: s.approved, Owner: s.isOwner()}
	if e.asleep {
		st.Listening = "asleep"
	}
	if e.mic != nil {
		st.Microphone = e.mic.Chosen()
	}
	return st
}

// changed tells every client what changed, and each whether it is
// approved and the owner.
func (e *engine) changed(what string) {
	for _, s := range e.sessions {
		if s.initialized {
			e.send(s, "state", e.state(s, what))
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
			if werr := s.conn.Reply(m.ID, result, err); werr != nil {
				e.lost(s, werr)
			}
		} else if err != nil {
			e.logger.Printf("%s: %s", m.Method, err.Message)
		}
	}
	if !s.initialized && !slices.Contains(beforeInitialize, m.Method) {
		reply(nil, &protocol.Error{Code: protocol.NotInitialized, Message: "initialize first"})
		return
	}
	if err := s.may(m.Method); err != nil {
		reply(nil, err)
		return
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
	e.serve(&session{approved: true, initialized: true, role: protocol.Owner}, method, params,
		func(_ any, err *protocol.Error) { answered, perr = true, err })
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
	before := e.vocabularyKey(e.vocabulary(e.contextNames()))
	if err := c.apply(); err != nil {
		c.reply(nil, err)
		return
	}
	pending := slices.ContainsFunc(e.waiting, func(w *change) bool { return c.grammar != "" && w.grammar == c.grammar })
	if e.vocabularyKey(e.vocabulary(e.contextNames())) == before && !pending {
		// Not heard, so built once it is. A grammar with a change waiting
		// waits too: that change's build failing would take it back.
		c.build = recognizer.Build{Reused: true}
		e.reply(c)
		return
	}
	if err := e.relisten(); err != nil {
		c.undo()
		c.reply(nil, err)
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
	later := &protocol.Error{Code: protocol.TakenBack, Message: "taken back with an earlier change that could not be built: " + err.Message}
	for _, c := range waiting {
		if c.grammar != "" {
			e.stale[c.grammar] = true
		}
		if c.seq <= upTo {
			c.reply(nil, err)
		} else {
			c.reply(nil, later)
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
	case "exitIdle":
		// A connection not yet initialized counts: its client may be on its way.
		if slices.ContainsFunc(e.sessions, func(o *session) bool { return o != s }) {
			return nil, protocol.Errorf("clients are connected")
		}
		e.logger.Print("asked to exit while idle")
		e.done = true
		return nil, nil
	case "shutdown":
		e.done = true
		return nil, nil
	case "setBase":
		p, err := decode[protocol.SetBaseParams](params)
		if err != nil {
			return nil, err
		}
		return e.setBase(p.Change, e.config.Base), nil
	case "setSensitive":
		p, err := decode[protocol.SetSensitiveParams](params)
		if err != nil {
			return nil, err
		}
		if s.sensitive != p.On {
			s.sensitive = p.On
			e.logger.Printf("%s: sensitive input %v", s.name, p.On)
		}
		return nil, nil
	case "setGrammar":
		p, err := decode[protocol.SetGrammarParams](params)
		if err != nil {
			return nil, err
		}
		return e.setGrammar(p)
	case "setLists":
		p, err := decode[protocol.SetListsParams](params)
		if err != nil {
			return nil, err
		}
		return e.setLists(p)
	case "setContext":
		p, err := decode[protocol.SetContextParams](params)
		if err != nil {
			return nil, err
		}
		return e.setContext(p.Grammars)
	case "warmContext":
		p, err := decode[protocol.WarmContextParams](params)
		if err != nil {
			return nil, err
		}
		if w, ok := e.rec.(recognizer.Warmer); ok {
			for _, c := range p.Contexts {
				w.Warm(e.vocabulary(c))
			}
		}
		return nil, nil
	case "parse":
		p, err := decode[protocol.ParseParams](params)
		if err != nil {
			return nil, err
		}
		return e.parse(p)
	case "sleep", "wake":
		e.sleptHung = false
		e.setAsleep(method == "sleep")
		err := e.relisten()
		e.answerWaiting()
		return nil, err
	case "mute", "unmute":
		return nil, e.mute(method == "mute")
	case "listen":
		p, err := decode[protocol.ListenParams](params)
		if err != nil {
			return nil, err
		}
		return nil, e.listen(p.Action)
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

// setBase makes the base the shipped one with the user's change in
// Incant's config and then the owner's.
func (e *engine) setBase(client, user grammar.BaseChange) *change {
	var old grammar.Base
	var oldClient, oldUser grammar.BaseChange
	next := e.setBaseNext(client, user)
	return &change{
		apply: func() *protocol.Error {
			old, oldClient, oldUser = e.base, e.clientBase, e.config.Base
			e.base, e.clientBase, e.config.Base = next, client, user
			clear(e.parsers)
			return nil
		},
		undo: func() {
			if reflect.DeepEqual(e.base, next) {
				e.base, e.clientBase, e.config.Base = old, oldClient, oldUser
				clear(e.parsers)
			}
		},
		done: func() { e.changed("base") },
	}
}

func (e *engine) setBaseNext(client, user grammar.BaseChange) grammar.Base {
	return base.Default().Changed(user).Changed(client)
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
	if p.Role == protocol.Owner {
		if err := e.takeOver(s); err != nil {
			return nil, err
		}
	}
	s.initialized, s.name, s.role, s.answer, s.debug = true, p.ClientName, p.Role, p.Answer, p.Debug
	e.logger.Printf("client %q (%s) connected as %s, approved %v", s.name, s.identityName(), s.role, s.approved)
	if s.role == protocol.Owner {
		if s.identity != e.ownerOf {
			e.forgetGrammars()
			e.ownerOf = s.identity
		}
		e.syncInput()
	}
	return protocol.InitializeResult{EngineVersion: version, ProtocolVersion: protocol.Version,
		SchemaVersion: grammar.SchemaVersion, BaseVersion: e.base.Version, Capabilities: e.caps,
		Approved: s.approved, State: e.state(s, "")}, nil
}

// takeOver makes s the owner, replacing an owner of its identity, or
// one the user did not approve when s is approved.
func (e *engine) takeOver(s *session) *protocol.Error {
	old := e.owner()
	if old == nil || old == s {
		return nil
	}
	if old.identity != s.identity && (old.approved || !s.approved) {
		return protocol.Errorf("Incant has an owner already: %q, run by %s", old.name, old.identityName())
	}
	e.logger.Printf("client %q takes over from %q", s.name, old.name)
	old.replaced = true
	old.pending = nil
	e.stopRecordingOf(old)
	e.send(old, "state", e.state(old, "ownerLost"))
	e.wakeFromHung()
	return nil
}

// forgetGrammars drops every grammar and the owner's base change, for
// an owner of another identity: a client's grammars and base are its own.
func (e *engine) forgetGrammars() {
	baseChanged := !reflect.ValueOf(e.clientBase).IsZero()
	if len(e.grammars) == 0 && !baseChanged {
		return
	}
	if baseChanged {
		e.clientBase = grammar.BaseChange{}
		e.base = e.setBaseNext(e.clientBase, e.config.Base)
		defer e.changed("base")
	}
	e.grammars, e.hashes, e.byHash = map[string]grammar.Grammar{}, map[string]string{}, map[string]grammar.Grammar{}
	e.context, e.sent = nil, nil
	clear(e.parsers)
	clear(e.stale)
	if err := e.relisten(); err != nil {
		e.log("error", "bad_vocabulary", "%s", err.Message)
	}
}

// owner is the client whose grammars are heard, if one is connected.
func (e *engine) owner() *session {
	for _, s := range e.sessions {
		if s.isOwner() {
			return s
		}
	}
	return nil
}

// setGrammar keeps a grammar by its name, and listens with it when it
// is in the context.
func (e *engine) setGrammar(p protocol.SetGrammarParams) (any, *protocol.Error) {
	if p.Name == "" {
		return nil, protocol.Errorf("a grammar needs a name")
	}
	start := time.Now()
	if p.Grammar == nil {
		g, ok := e.byHash[p.Hash]
		if !ok || p.Hash == "" {
			return nil, protocol.Errorf("no grammar with hash %q: send the grammar", p.Hash)
		}
		p.Grammar = &g
	}
	if p.Hash != "" && e.hashes[p.Name] == p.Hash && e.listening && !e.unheard && !e.stale[p.Name] &&
		slices.Contains(e.contextNames(), p.Name) {
		e.logger.Printf("grammar %s: hash %s known, nothing compiled (%v)", p.Name, p.Hash, time.Since(start))
		return protocol.SetGrammarResult{}, nil
	}
	return e.replace(p.Name, *p.Grammar, p.Hash, start), nil
}

// replace sets the grammar name to g, refusing one that cannot be
// heard with the grammars it uses, or that the recognizer cannot build.
// Its hash names it once it is taken.
func (e *engine) replace(name string, g grammar.Grammar, hash string, start time.Time) *change {
	var old grammar.Grammar
	var had, added, wasStale bool
	var oldHash string
	return &change{
		grammar: name,
		apply: func() *protocol.Error {
			client := maps.Clone(e.grammars)
			client[name] = g
			if _, err := grammar.NewContext(e.base, client, name); err != nil {
				return protocol.Errorf("%v", err)
			}
			old, had = e.grammars[name]
			oldHash, wasStale = e.hashes[name], e.stale[name]
			e.grammars, e.hashes[name] = client, hash
			delete(e.stale, name)
			if added = !slices.Contains(e.sent, name); added {
				e.sent = append(e.sent, name)
			}
			clear(e.parsers)
			return nil
		},
		undo: func() {
			if cur, ok := e.grammars[name]; !ok || !reflect.DeepEqual(cur, g) {
				return
			}
			c := maps.Clone(e.grammars)
			if had {
				c[name] = old
			} else {
				delete(c, name)
			}
			e.grammars = c
			if e.hashes[name] == hash {
				e.hashes[name] = oldHash
			}
			if wasStale {
				e.stale[name] = true
			}
			if added {
				e.sent = slices.DeleteFunc(e.sent, func(n string) bool { return n == name })
			}
			clear(e.parsers)
		},
		done: func() {
			if hash != "" {
				e.byHash[hash] = g
			}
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

func (e *engine) setLists(p protocol.SetListsParams) (any, *protocol.Error) {
	g, ok := e.grammars[p.Grammar]
	switch {
	case !ok:
		return nil, protocol.Errorf("no grammar %q", p.Grammar)
	case e.stale[p.Grammar]:
		return nil, protocol.Errorf("a change to grammar %q was refused: send it whole", p.Grammar)
	}
	g.Lists = maps.Clone(g.Lists)
	for _, name := range slices.Sorted(maps.Keys(p.Lists)) {
		if _, ok := g.Lists[name]; !ok {
			return nil, protocol.Errorf("grammar %q has no list %q", p.Grammar, name)
		}
		g.Lists[name] = p.Lists[name]
	}
	return e.replace(p.Grammar, g, p.Hash, time.Now()), nil
}

func (e *engine) setContext(names []string) (any, *protocol.Error) {
	if len(names) == 0 {
		return nil, protocol.Errorf("a context needs a grammar")
	}
	for _, n := range names {
		if _, ok := e.grammars[n]; !ok {
			return nil, protocol.Errorf("no grammar %q", n)
		}
	}
	var old []string
	return &change{
		apply: func() *protocol.Error {
			for _, n := range names {
				if _, ok := e.grammars[n]; !ok {
					return protocol.Errorf("no grammar %q", n)
				}
			}
			old, e.context = e.context, slices.Clone(names)
			return nil
		},
		undo: func() {
			if slices.Equal(e.context, names) {
				e.context = old
			}
		},
	}, nil
}

// contextNames are the grammars listened with awake.
func (e *engine) contextNames() []string {
	if e.context != nil {
		return e.context
	}
	if len(e.sent) > 0 {
		return e.sent[:1]
	}
	return nil
}

func (e *engine) vocabulary(names []string) recognizer.Vocabulary {
	return recognizer.Vocabulary{Client: e.grammars, Listen: names, Base: e.base}
}

func (e *engine) listenedVocabulary() recognizer.Vocabulary {
	if e.asleep {
		return recognizer.Vocabulary{Asleep: true, Base: e.base}
	}
	return e.vocabulary(e.contextNames())
}

// relisten listens with what the engine's state says: at once when its
// recognizer is built, else once a build started here finishes, hearing
// with the vocabulary before meanwhile. Asleep, it hears the wake phrase
// at once and still builds the awake vocabulary, so waking needs no
// build.
func (e *engine) relisten() *protocol.Error {
	e.switched = recognizer.Build{Reused: true}
	names := e.contextNames()
	if len(names) == 0 {
		// Nothing to hear: no audio waits, and none is heard.
		e.unheard, e.holding = false, false
		e.heldAudio, e.heldSamples = nil, 0
		e.listening, e.listened, e.heardListen = false, "", nil
		return nil
	}
	awake := e.vocabulary(names)
	if b, ok := e.rec.(recognizer.Builder); ok && !b.Ready(awake) {
		if _, err := newParser(awake); err != nil {
			return protocol.Errorf("%v", err)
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
		e.builds <- buildResult{key: key, upTo: upTo, build: built, err: err}
	}()
}

// finished takes a build's result: it listens with it if the state
// still wants it, else builds what the state wants now. A failed build
// takes back the changes it held.
func (e *engine) finished(r buildResult) {
	e.building = false
	var held []*change
	for _, c := range e.waiting {
		if c.seq <= r.upTo {
			held = append(held, c)
		}
	}
	switch {
	case r.err == nil:
		for _, c := range held {
			c.build = r.build
		}
	case len(held) == 0:
		e.log("error", "bad_vocabulary", "%v", r.err)
	default:
		e.takeBack(r.upTo, protocol.Errorf("%v", r.err))
	}
	if r.err != nil && r.key == e.vocabularyKey(e.vocabulary(e.contextNames())) {
		// Building it again would fail again: keep hearing what was heard.
		e.unheard, e.holding = false, false
	} else if err := e.relisten(); err != nil {
		e.log("error", "bad_vocabulary", "%s", err.Message)
		e.unheard, e.holding = false, false
	}
	e.answerWaiting()
	e.drain()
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
		return recognizer.Build{}, protocol.Errorf("%v", err)
	}
	var b recognizer.Build
	if e.rec != nil {
		if br, ok := e.rec.(recognizer.Builder); ok {
			if b, err = br.Build(v); err != nil {
				return b, protocol.Errorf("%v", err)
			}
		}
		v.Seq = e.seq + 1
		if err := e.rec.SetVocabulary(v); err != nil {
			return b, protocol.Errorf("%v", err)
		}
	}
	e.seq++
	e.heard.add(e.seq, p)
	e.listened, e.heardListen = key, nil
	if !v.Asleep {
		e.heardListen = slices.Clone(v.Listen)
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

func (e *engine) vocabularyKey(v recognizer.Vocabulary) string {
	data, _ := json.Marshal([]any{v.Asleep, v.Listen, e.grammarsOf(v.Listen), e.base})
	return string(data)
}

// grammarsOf are the grammars names listens with, and those they use.
func (e *engine) grammarsOf(names []string) map[string]grammar.Grammar {
	out := map[string]grammar.Grammar{}
	var add func(string)
	add = func(n string) {
		if _, ok := out[n]; ok {
			return
		}
		out[n] = e.grammars[n]
		for _, u := range e.grammars[n].Uses {
			add(u)
		}
	}
	for _, n := range names {
		add(n)
	}
	return out
}

func (e *engine) parse(p protocol.ParseParams) (any, *protocol.Error) {
	names := p.Grammars
	if len(names) == 0 {
		names = e.contextNames()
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
			return nil, protocol.Errorf("%v", err)
		}
		e.parsers[key] = ps
	}
	said, sleep, ok := ps.parse(p.Text)
	var r protocol.ParseResult
	if ok {
		r.Commands, r.Sleep = said, sleep
		if r.Commands == nil {
			r.Commands = []grammar.Spoken{}
		}
	}
	if p.Asleep {
		r = protocol.ParseResult{Wake: ok}
	}
	return r, nil
}

func (e *engine) setAsleep(asleep bool) {
	if e.asleep == asleep {
		return
	}
	e.asleep = asleep
	if asleep {
		e.changed("asleep")
	} else {
		e.changed("awake")
	}
}

// result reports what the recognizer heard. Times are milliseconds of
// audio since the engine started listening; latency is how long after
// the end of speech, in audio time, the phrase went out.
func (e *engine) result(r recognizer.Result) {
	switch {
	case !r.Final:
		for _, s := range e.hearing() {
			if s.isOwner() || !e.sensitive() {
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
	said, sleep, ok := p.parse(r.Text)
	if !ok {
		// The recognizer's matcher accepted it: a bug.
		e.logger.Printf("bug: the parser rejects %s, which the recognizer accepted", e.words(r.Text))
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
			e.logger.Print("the wake phrase, ignored: the owner has not answered")
			return
		}
		e.setAsleep(false)
		if err := e.relisten(); err != nil {
			e.log("error", "bad_vocabulary", "%s", err.Message)
		}
		e.answerWaiting()
		return
	}
	if len(said) > 0 {
		ph := protocol.Phrase{Text: r.Text, Alternatives: r.Alternatives, Confidence: r.Confidence,
			StartMs: r.StartMs, EndMs: r.EndMs, LatencyMs: e.fed*1000/recognizer.Rate - r.EndMs, Commands: said}
		e.sendPhrase(ph)
	}
	if sleep {
		e.setAsleep(true)
		if err := e.relisten(); err != nil {
			e.log("error", "bad_vocabulary", "%s", err.Message)
		}
		e.answerWaiting()
	}
}

// sendPhrase sends a phrase to the owner, as a request when it answers,
// and to observers, without its words while input is sensitive.
func (e *engine) sendPhrase(ph protocol.Phrase) {
	sensitive := e.sensitive()
	for _, s := range e.hearing() {
		switch {
		case !s.isOwner():
			if sensitive {
				e.send(s, "phrase", protocol.Phrase{StartMs: ph.StartMs, EndMs: ph.EndMs, LatencyMs: ph.LatencyMs, Sensitive: true})
			} else {
				e.send(s, "phrase", ph)
			}
		case s.hung:
			e.logger.Printf("%s not sent to %q, which has not answered", e.words(ph.Text), s.name)
		case !s.answer:
			e.send(s, "phrase", ph)
		default:
			id, err := s.conn.Request("phrase", ph)
			if err != nil {
				e.lost(s, err)
				continue
			}
			// As the log may hold it now: input may be no longer secret by its answer.
			s.pending[id] = pendingPhrase{words: e.words(ph.Text), sent: time.Now()}
			e.answerBy = time.Now().Add(e.answerHold)
		}
	}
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
	}
	if s.hung {
		s.hung = false
		e.logger.Printf("%q answers again", s.name)
		e.wakeFromHung()
	}
	e.drain()
}

// checkHung marks an owner hung that has sent nothing for hungAfter
// while a phrase waits for its answer: it gets no more phrases, and the
// engine sleeps, so a hung client gets no command it would run late.
func (e *engine) checkHung() {
	s := e.owner()
	if s == nil || s.hung || !s.approved || len(s.pending) == 0 || e.hungAfter <= 0 {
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
	if !e.asleep {
		e.sleptHung = true
		e.setAsleep(true)
		if err := e.relisten(); err != nil {
			e.log("error", "bad_vocabulary", "%s", err.Message)
		}
		e.answerWaiting()
	}
}

func (e *engine) rejected(r recognizer.Result) {
	sensitive := e.sensitive()
	for _, s := range e.hearing() {
		rej := protocol.Rejected{Text: r.Text, StartMs: r.StartMs, EndMs: r.EndMs}
		if !s.isOwner() && sensitive {
			rej.Text = ""
		} else if p := e.heard.bySeq[r.Seq]; s.debug && p != nil {
			if c, ok := p.matcher.Closest(r.Text); ok {
				rej.Closest = &protocol.Closest{ID: c.ID, Grammar: c.Grammar, Matched: c.Matched, Unfitted: c.Unfitted}
			}
		}
		e.send(s, "rejected", rej)
	}
}

// audio takes samples from the input.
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
	if !e.listening && !e.holding || e.pushToTalk && !e.held {
		return
	}
	e.hear(s)
}

// reading is the input to read now: none from a file while audio is
// held, so the file waits rather than piling up.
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

// awaitingAnswer says audio waits for the owner's answer to a phrase.
func (e *engine) awaitingAnswer() bool {
	o := e.owner()
	return o != nil && !o.hung && len(o.pending) > 0 && time.Now().Before(e.answerBy)
}

// drain gives the recognizer the audio held, unless it is still held,
// and then says the file ended if it did.
func (e *engine) drain() {
	for len(e.heldAudio) > 0 && !e.holding && !e.awaitingAnswer() && !e.done {
		next := e.heldAudio[0]
		e.heldAudio = e.heldAudio[1:]
		e.heldSamples -= len(next)
		if e.listening {
			e.accept(next)
		}
	}
	if e.inputEnded && (len(e.heldAudio) == 0 || e.done) {
		e.inputEnded = false
		e.notify("inputFinished", nil)
	}
}

func (e *engine) accept(s []float32) {
	e.fed += int64(len(s))
	results, err := e.rec.Accept(s)
	if err != nil {
		e.log("error", "recognizer_failed", "%v", err)
		e.done = true
		return
	}
	for _, r := range results {
		e.result(r)
	}
}

// mute closes the microphone, or opens it again.
func (e *engine) mute(muted bool) *protocol.Error {
	if e.rec == nil {
		return protocol.Errorf("no microphone: the engine only parses")
	}
	if muted == e.muted {
		return nil
	}
	e.muted = muted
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
	if muted {
		e.changed("muted")
	} else {
		e.changed("unmuted")
	}
	return nil
}

func (e *engine) listen(action string) *protocol.Error {
	if e.rec == nil {
		return protocol.Errorf("no microphone: the engine only parses")
	}
	switch action {
	case protocol.Hold:
		e.pushToTalk, e.held = true, true
		e.changed("held")
	case protocol.Release:
		wasHeld := e.held
		e.pushToTalk, e.held = true, false
		if wasHeld && (e.listening || e.holding) {
			// Silence past the endpoint ends the utterance now.
			e.hear(make([]float32, int((e.silence+0.2)*recognizer.Rate)))
		}
		e.changed("released")
	case protocol.Open:
		e.pushToTalk, e.held = false, false
		e.changed("released")
	default:
		return &protocol.Error{Code: protocol.InvalidParams, Message: fmt.Sprintf("listen: unknown action %q", action)}
	}
	return nil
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
	if !e.daemon {
		return true
	}
	o := e.owner()
	return o != nil && o.approved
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
		e.changed("microphoneOpened")
	case !e.micWanted() && open:
		e.stopInput()
		e.logger.Print("microphone released")
		e.changed("microphoneReleased")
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
}

// record writes the input to a new WAV file, readable only by the
// user, or stops.
func (e *engine) record(path string) *protocol.Error {
	if e.rec == nil {
		return protocol.Errorf("no microphone: the engine only parses")
	}
	if e.recording != nil {
		e.recording.Close()
		e.recording, e.recordedBy = nil, nil
	}
	if path == "" {
		return nil
	}
	r, err := wav.NewRecorder(path)
	if err != nil {
		return protocol.Errorf("%v", err)
	}
	e.recording = r
	return nil
}

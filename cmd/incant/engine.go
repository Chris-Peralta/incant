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

// engine answers one client's requests and reports what it hears. rec
// is nil in a parse-only engine, which has no model and no microphone.
type engine struct {
	conn   *protocol.Conn
	logger *log.Logger
	rec    recognizer.Recognizer
	caps   protocol.Capabilities

	initialized bool
	role        string
	answer      bool // phrases go as requests the client answers
	debug       bool // rejected phrases name the closest template

	base     grammar.Base
	grammars map[string]grammar.Grammar
	hashes   map[string]string          // each grammar's hash, as its client named it
	byHash   map[string]grammar.Grammar // grammars by hash, so one is not sent twice
	context  []string                   // the grammars listened with; nil: the first one set
	sent     []string                   // the grammars' names in the order first set
	parsers  map[string]*parser         // for parse requests, by context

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
	muted      bool
	pushToTalk bool
	held       bool
	silence    float64 // seconds of silence that end an utterance
	fed        int64   // samples the recognizer was given, which its times count
	level      *audio.Level
	requested  bool // the level report answers checkAudio
	micSilence *audio.SilenceCheck
	recording  *wav.Recorder

	// Phrases sent as requests, by ID, awaiting their answers.
	pending map[int64]pendingPhrase
	done    bool // shut down
}

// microphone is an input device the client may choose.
type microphone interface {
	audio.Source
	Devices() ([]audio.Device, error)
	Chosen() string
	Choose(name string)
}

type pendingPhrase struct {
	text string
	sent time.Time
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

func newEngine(conn *protocol.Conn, logger *log.Logger) *engine {
	return &engine{conn: conn, logger: logger, base: base.Default(), role: protocol.Owner,
		grammars: map[string]grammar.Grammar{}, hashes: map[string]string{}, byHash: map[string]grammar.Grammar{}, stale: map[string]bool{},
		parsers: map[string]*parser{}, pending: map[int64]pendingPhrase{}, builds: make(chan buildResult, 1)}
}

func (e *engine) notify(method string, params any) {
	if err := e.conn.Notify(method, params); err != nil {
		e.logger.Fatalf("stdout: %v", err)
	}
}

func (e *engine) log(level, code, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	e.logger.Print(msg)
	e.notify("log", protocol.Log{Level: level, Code: code, Message: msg})
}

func (e *engine) state(changed string) protocol.State {
	s := protocol.State{Listening: "awake", Muted: e.muted, PushToTalk: e.pushToTalk, Held: e.held, Changed: changed}
	if e.asleep {
		s.Listening = "asleep"
	}
	if e.mic != nil {
		s.Microphone = e.mic.Chosen()
	}
	return s
}

func (e *engine) changed(what string) { e.notify("state", e.state(what)) }

// handle answers a message from the client.
func (e *engine) handle(m protocol.Message) {
	if !m.IsRequest() && !m.IsNotification() {
		if m.ID != nil {
			e.answered(m)
		}
		return
	}
	reply := func(result any, err *protocol.Error) {
		if m.IsRequest() {
			if werr := e.conn.Reply(m.ID, result, err); werr != nil {
				e.logger.Fatalf("stdout: %v", werr)
			}
		} else if err != nil {
			e.logger.Printf("%s: %s", m.Method, err.Message)
		}
	}
	if m.Method != "initialize" && !e.initialized {
		reply(nil, &protocol.Error{Code: protocol.NotInitialized, Message: "initialize first"})
		return
	}
	e.serve(m.Method, m.Params, reply)
}

func (e *engine) serve(method string, params json.RawMessage, reply func(any, *protocol.Error)) {
	result, err := e.dispatch(method, params)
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
	e.serve(method, params, func(_ any, err *protocol.Error) { answered, perr = true, err })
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

// driving are the methods an observer may not call: they change what
// every client hears.
var driving = []string{"setBase", "setGrammar", "setLists", "setContext", "warmContext", "sleep", "wake",
	"mute", "unmute", "listen", "setMicrophone", "record", "shutdown"}

func (e *engine) dispatch(method string, params json.RawMessage) (any, *protocol.Error) {
	if e.role == protocol.Observer && slices.Contains(driving, method) {
		return nil, protocol.Errorf("an observer cannot %s", method)
	}
	switch method {
	case "initialize":
		p, err := decode[protocol.InitializeParams](params)
		if err != nil {
			return nil, err
		}
		return e.initialize(p)
	case "shutdown":
		e.done = true
		return nil, nil
	case "setBase":
		p, err := decode[protocol.SetBaseParams](params)
		if err != nil {
			return nil, err
		}
		var old grammar.Base
		next := base.Default().Changed(p.Change)
		return &change{
			apply: func() *protocol.Error {
				old, e.base = e.base, next
				clear(e.parsers)
				return nil
			},
			undo: func() {
				if reflect.DeepEqual(e.base, next) {
					e.base = old
					clear(e.parsers)
				}
			},
			done: func() { e.changed("base") },
		}, nil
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
		return nil, e.record(p.Path)
	}
	return nil, &protocol.Error{Code: protocol.MethodNotFound, Message: "no method " + method}
}

func (e *engine) initialize(p protocol.InitializeParams) (any, *protocol.Error) {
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
	e.initialized, e.role, e.answer, e.debug = true, p.Role, p.Answer, p.Debug
	return protocol.InitializeResult{EngineVersion: version, ProtocolVersion: protocol.Version,
		SchemaVersion: grammar.SchemaVersion, BaseVersion: e.base.Version, Capabilities: e.caps, State: e.state("")}, nil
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
		// Nothing to hear: no audio waits.
		e.unheard, e.holding = false, false
		e.heldAudio, e.heldSamples = nil, 0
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
	if !e.listening && e.startFile != nil {
		if err := e.startFile(); err != nil {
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
		e.notify("partial", protocol.Partial{Text: r.Text})
		return
	case r.Rejected:
		e.rejected(r)
		return
	}
	p := e.heard.bySeq[r.Seq]
	if p == nil {
		e.logger.Printf("dropping %q, heard with a vocabulary no longer kept", r.Text)
		return
	}
	said, sleep, ok := p.parse(r.Text)
	if !ok {
		// The recognizer's matcher accepted it: a bug.
		e.logger.Printf("bug: the parser rejects %q, which the recognizer accepted", r.Text)
		e.rejected(r)
		return
	}
	if p.asleep {
		// Asleep, only the wake phrase is heard.
		if !e.asleep {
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

func (e *engine) sendPhrase(ph protocol.Phrase) {
	if !e.answer {
		e.notify("phrase", ph)
		return
	}
	id, err := e.conn.Request("phrase", ph)
	if err != nil {
		e.logger.Fatalf("stdout: %v", err)
	}
	e.pending[id] = pendingPhrase{text: ph.Text, sent: time.Now()}
}

// answered takes a client's answer to a phrase.
func (e *engine) answered(m protocol.Message) {
	id, err := strconv.ParseInt(string(m.ID), 10, 64)
	p, ok := e.pending[id]
	if err != nil || !ok {
		e.logger.Printf("an answer to no phrase sent: %s", m.ID)
		return
	}
	delete(e.pending, id)
	took := time.Since(p.sent).Round(time.Millisecond)
	if m.Error != nil {
		e.logger.Printf("phrase %q refused after %v: %s", p.text, took, m.Error.Message)
		return
	}
	e.logger.Printf("phrase %q handled after %v", p.text, took)
}

// unanswered is how long the oldest phrase sent has waited for its
// answer, 0 when none waits.
func (e *engine) unanswered() time.Duration {
	var oldest time.Duration
	for _, p := range e.pending {
		oldest = max(oldest, time.Since(p.sent))
	}
	return oldest
}

func (e *engine) rejected(r recognizer.Result) {
	rej := protocol.Rejected{Text: r.Text, StartMs: r.StartMs, EndMs: r.EndMs}
	if p := e.heard.bySeq[r.Seq]; e.debug && p != nil {
		if c, ok := p.matcher.Closest(r.Text); ok {
			rej.Closest = &protocol.Closest{ID: c.ID, Grammar: c.Grammar, Matched: c.Matched, Unfitted: c.Unfitted}
		}
	}
	e.notify("rejected", rej)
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
		if err := e.recording.Write(s); err != nil {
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
	if e.holding && e.mic == nil {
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

// drain gives the recognizer the audio held, unless it is still held,
// and then says the file ended if it did.
func (e *engine) drain() {
	for len(e.heldAudio) > 0 && !e.holding && !e.done {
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
	if e.mic != nil {
		if muted {
			e.stopInput()
		} else if err := e.startInput(); err != nil {
			return protocol.Errorf("%v", err)
		}
	}
	e.muted = muted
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
	if !e.muted {
		e.stopInput()
		if err := e.startInput(); err != nil {
			e.mic.Choose(old)
			if rerr := e.startInput(); rerr != nil {
				e.log("error", "mic_unavailable", "%v", rerr)
			}
			return protocol.Errorf("%v", err)
		}
	}
	if err := saveConfig(config{Microphone: id}); err != nil {
		e.log("warning", "config", "the microphone chosen is not kept: %v", err)
	}
	e.changed("microphone")
	return nil
}

// openMicrophone starts the microphone chosen last, or the default when
// it cannot.
func (e *engine) openMicrophone(mic microphone) error {
	e.mic, e.source = mic, mic
	if c, err := loadConfig(); err != nil {
		e.log("warning", "config", "reading the config: %v", err)
	} else {
		mic.Choose(c.Microphone)
	}
	err := e.startInput()
	if err != nil && mic.Chosen() != "" {
		e.log("warning", "mic_unavailable", "%v; using the default microphone", err)
		mic.Choose("")
		err = e.startInput()
	}
	return err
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

func (e *engine) record(path string) *protocol.Error {
	if e.rec == nil {
		return protocol.Errorf("no microphone: the engine only parses")
	}
	if e.recording != nil {
		e.recording.Close()
		e.recording = nil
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

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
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
	first    string
	parsers  map[string]*parser // for parse requests, by context

	// Listening.
	asleep    bool
	seq       int64  // the vocabulary listened with
	listened  string // its context, to switch only on a change
	heard     heardParsers
	startFile func() error // starts a file input once there is a vocabulary
	listening bool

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

func newEngine(conn *protocol.Conn, logger *log.Logger) *engine {
	return &engine{conn: conn, logger: logger, base: base.Default(), role: protocol.Owner,
		grammars: map[string]grammar.Grammar{}, hashes: map[string]string{}, byHash: map[string]grammar.Grammar{},
		parsers: map[string]*parser{}, pending: map[int64]pendingPhrase{}}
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
	result, err := e.dispatch(m.Method, m.Params)
	reply(result, err)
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
var driving = []string{"setBase", "setGrammar", "setList", "setContext", "warmContext", "sleep", "wake",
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
		old := e.base
		e.base = base.Default().Changed(p.Change)
		clear(e.parsers)
		if err := e.relisten(); err != nil {
			e.base = old
			clear(e.parsers)
			return nil, err
		}
		e.changed("base")
		return nil, nil
	case "setGrammar":
		p, err := decode[protocol.SetGrammarParams](params)
		if err != nil {
			return nil, err
		}
		return e.setGrammar(p)
	case "setList":
		p, err := decode[protocol.SetListParams](params)
		if err != nil {
			return nil, err
		}
		return e.setList(p)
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
		return nil, e.relisten()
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
	} else if p.Hash != "" {
		e.byHash[p.Hash] = *p.Grammar
	}
	if p.Hash != "" && e.hashes[p.Name] == p.Hash && e.listening && slices.Contains(e.contextNames(), p.Name) {
		e.logger.Printf("grammar %s: hash %s known, nothing compiled (%v)", p.Name, p.Hash, time.Since(start))
		return protocol.SetGrammarResult{}, nil
	}
	return e.replace(p.Name, *p.Grammar, p.Hash, start)
}

// replace sets the grammar name to g, refusing one that cannot be heard
// with the grammars it uses, or that the recognizer cannot build.
func (e *engine) replace(name string, g grammar.Grammar, hash string, start time.Time) (any, *protocol.Error) {
	client := maps.Clone(e.grammars)
	client[name] = g
	if _, err := grammar.NewContext(e.base, client, name); err != nil {
		return nil, protocol.Errorf("%v", err)
	}
	old, first := e.grammars, e.first
	e.grammars = client
	if e.first == "" {
		e.first = name
	}
	clear(e.parsers)
	if _, heard := e.grammarsOf(e.contextNames())[name]; !heard {
		e.hashes[name] = hash
		return protocol.SetGrammarResult{}, nil
	}
	b, err := e.switchTo()
	if pr, ok := e.rec.(recognizer.Preparer); ok && err == nil && e.asleep {
		// Built now, so the wake phrase is heard with it at once.
		var perr error
		if b, perr = pr.Prepare(e.vocabulary(e.contextNames())); perr != nil {
			err = protocol.Errorf("%v", perr)
		}
	}
	if err != nil {
		e.grammars, e.first = old, first
		clear(e.parsers)
		return nil, err
	}
	e.hashes[name] = hash
	compiled := !b.Reused && !b.GraphCached
	if e.rec != nil {
		e.logger.Printf("grammar %s: compiled %v, graph cached %v, %v", name, compiled, b.GraphCached, time.Since(start))
	}
	return protocol.SetGrammarResult{Compiled: compiled}, nil
}

func (e *engine) setList(p protocol.SetListParams) (any, *protocol.Error) {
	start := time.Now()
	g, ok := e.grammars[p.Grammar]
	if !ok {
		return nil, protocol.Errorf("no grammar %q", p.Grammar)
	}
	if _, ok := g.Lists[p.List]; !ok {
		return nil, protocol.Errorf("grammar %q has no list %q", p.Grammar, p.List)
	}
	g.Lists = maps.Clone(g.Lists)
	g.Lists[p.List] = p.Entries
	if p.Hash != "" {
		e.byHash[p.Hash] = g
	}
	r, err := e.replace(p.Grammar, g, p.Hash, start)
	if err == nil {
		e.logger.Printf("list %s of %s: %d entries, %v", p.List, p.Grammar, len(p.Entries), time.Since(start))
	}
	return r, err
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
	old := e.context
	e.context = slices.Clone(names)
	if _, err := e.switchTo(); err != nil {
		e.context = old
		return nil, err
	}
	return nil, nil
}

// contextNames are the grammars listened with awake.
func (e *engine) contextNames() []string {
	if e.context != nil {
		return e.context
	}
	if e.first != "" {
		return []string{e.first}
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

// relisten listens again with what the engine's state says, after a
// change to it.
func (e *engine) relisten() *protocol.Error {
	if len(e.contextNames()) == 0 {
		return nil
	}
	_, err := e.switchTo()
	return err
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
		if pr, ok := e.rec.(recognizer.Preparer); ok {
			if b, err = pr.Prepare(v); err != nil {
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
	e.listened = key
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
		e.notify("inputFinished", nil)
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
	if !e.listening || e.pushToTalk && !e.held {
		return
	}
	e.accept(s)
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
		if wasHeld && e.listening {
			// Silence past the endpoint ends the utterance now.
			e.accept(make([]float32, int((e.silence+0.2)*recognizer.Rate)))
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

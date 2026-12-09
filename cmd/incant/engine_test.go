package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"voxmacs/helper/base"
	"voxmacs/helper/internal/audio"
	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/protocol"
	"voxmacs/helper/internal/recognizer"
)

// fakeRecognizer hears what a test says it heard, and counts what it
// was asked to build.
type fakeRecognizer struct {
	built     map[string]bool
	builds    int
	listening []recognizer.Vocabulary
	heard     []recognizer.Result
	fed       int  // samples accepted
	refuse    bool // fails every build
}

func (f *fakeRecognizer) key(v recognizer.Vocabulary) string {
	data, _ := json.Marshal([]any{v.Asleep, v.Listen, v.Client, v.Base})
	return string(data)
}

func (f *fakeRecognizer) Prepare(v recognizer.Vocabulary) (recognizer.Build, error) {
	if f.refuse {
		return recognizer.Build{}, io.ErrShortWrite
	}
	if f.built[f.key(v)] {
		return recognizer.Build{Reused: true}, nil
	}
	f.built[f.key(v)] = true
	f.builds++
	return recognizer.Build{}, nil
}

func (f *fakeRecognizer) SetVocabulary(v recognizer.Vocabulary) error {
	if _, err := f.Prepare(v); err != nil {
		return err
	}
	f.listening = append(f.listening, v)
	return nil
}

func (f *fakeRecognizer) Accept(s []float32) ([]recognizer.Result, error) {
	f.fed += len(s)
	out := f.heard
	f.heard = nil
	return out, nil
}

func (f *fakeRecognizer) Close() error { return nil }

func (f *fakeRecognizer) current() recognizer.Vocabulary { return f.listening[len(f.listening)-1] }

// fakeMic is a microphone a test opens and closes.
type fakeMic struct {
	devices []audio.Device
	chosen  string
	open    bool
	missing string // a device that fails to open
}

func (m *fakeMic) Start(ctx context.Context) (<-chan []float32, error) {
	if m.chosen != "" && m.chosen == m.missing {
		return nil, io.ErrUnexpectedEOF
	}
	m.open = true
	ch := make(chan []float32)
	go func() { <-ctx.Done(); m.open = false }()
	return ch, nil
}
func (m *fakeMic) Close() error                     { return nil }
func (m *fakeMic) Devices() ([]audio.Device, error) { return m.devices, nil }
func (m *fakeMic) Chosen() string                   { return m.chosen }
func (m *fakeMic) Choose(name string)               { m.chosen = name }

// client drives an engine as its client would, reading what it sends.
type client struct {
	t   *testing.T
	e   *engine
	out *bytes.Buffer
	in  *protocol.Conn
	log *bytes.Buffer
	id  int
	// backlog is what the engine sent beside the replies read.
	backlog []protocol.Message
}

func newClient(t *testing.T, rec recognizer.Recognizer) *client {
	t.Setenv("VOICED_CONFIG_DIR", t.TempDir())
	out, logs := &bytes.Buffer{}, &bytes.Buffer{}
	e := newEngine(protocol.NewConn(strings.NewReader(""), out), log.New(logs, "", 0))
	if rec != nil {
		e.rec = rec
	} else {
		e.caps.ParseOnly = true
	}
	return &client{t: t, e: e, out: out, in: protocol.NewConn(out, io.Discard), log: logs}
}

// received are the messages the engine sent since last asked.
func (c *client) received() []protocol.Message {
	out := c.backlog
	c.backlog = nil
	for {
		m, err := c.in.Read()
		if err != nil {
			return out
		}
		out = append(out, m)
	}
}

// request sends a request and returns its reply.
func (c *client) request(method string, params any) protocol.Message {
	c.t.Helper()
	c.id++
	p, _ := json.Marshal(params)
	id, _ := json.Marshal(c.id)
	c.e.handle(protocol.Message{JSONRPC: "2.0", ID: id, Method: method, Params: p})
	var reply *protocol.Message
	for _, m := range c.received() {
		if string(m.ID) == string(id) && m.Method == "" {
			reply = &m
		} else {
			c.backlog = append(c.backlog, m)
		}
	}
	if reply == nil {
		c.t.Fatalf("%s: no reply", method)
	}
	return *reply
}

// ok sends a request the engine must do, and decodes its result into
// result when given.
func (c *client) ok(method string, params any, result any) {
	c.t.Helper()
	r := c.request(method, params)
	if r.Error != nil {
		c.t.Fatalf("%s: %s", method, r.Error.Message)
	}
	if result != nil {
		if err := json.Unmarshal(r.Result, result); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *client) initialize(params protocol.InitializeParams) {
	c.t.Helper()
	params.ProtocolVersion, params.SchemaVersion = protocol.Version, grammar.SchemaVersion
	c.ok("initialize", params, nil)
}

func vocabularyFile(t *testing.T) *grammar.File {
	f, err := grammar.Load(filepath.Join("..", "..", "..", "grammar", "vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func awake(t *testing.T) grammar.Grammar {
	return vocabularyFile(t).Vocabulary("awake", base.Default())
}

// heard has the engine hear text with the vocabulary it listens with.
func (c *client) heard(rec *fakeRecognizer, text string, rejected bool) []protocol.Message {
	rec.heard = []recognizer.Result{{Text: text, Final: true, Rejected: rejected, Seq: c.e.seq}}
	c.e.audio(make([]float32, 160))
	return c.received()
}

func methods(ms []protocol.Message) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Method)
	}
	return out
}

func params[T any](t *testing.T, m protocol.Message) T {
	t.Helper()
	var p T
	if err := json.Unmarshal(m.Params, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInitializeRefusesOtherVersionsNamingBoth(t *testing.T) {
	c := newClient(t, nil)
	r := c.request("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: &grammar.Grammar{}})
	if r.Error == nil || r.Error.Code != protocol.NotInitialized {
		t.Errorf("before initialize: %+v", r)
	}
	r = c.request("initialize", protocol.InitializeParams{ProtocolVersion: 2, SchemaVersion: 7})
	if r.Error == nil || r.Error.Code != protocol.Unsupported {
		t.Fatalf("initialize: %+v", r)
	}
	for _, v := range []string{"protocol 2", "schema 7", "protocol 3", "schema 1"} {
		if !strings.Contains(r.Error.Message, v) {
			t.Errorf("%q does not name %s", r.Error.Message, v)
		}
	}
	var res protocol.InitializeResult
	c.initialize(protocol.InitializeParams{})
	c.ok("initialize", protocol.InitializeParams{ProtocolVersion: protocol.Version, SchemaVersion: grammar.SchemaVersion}, &res)
	if !res.Capabilities.ParseOnly || res.BaseVersion != base.Default().Version || res.State.Listening != "awake" {
		t.Errorf("initialize: %+v", res)
	}
}

func TestParseAnswersWithCommands(t *testing.T) {
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	var r protocol.ParseResult
	c.ok("parse", protocol.ParseParams{Text: "chuck air then scroll down three"}, &r)
	if len(r.Commands) != 2 || r.Sleep {
		t.Fatalf("chuck air then scroll down three: %+v", r)
	}
	var raw struct {
		Commands []struct {
			Command struct {
				Meanings map[string]any `json:"meanings"`
			} `json:"command"`
		} `json:"commands"`
	}
	c.ok("parse", protocol.ParseParams{Text: "chuck air then scroll down three"}, &raw)
	reading := func(i int) map[string]any { return raw.Commands[i].Command.Meanings }
	if reading(0)["action"] != "chuck" || reading(1)["command"] != "scroll down" {
		t.Errorf("meanings: %v, %v", reading(0), reading(1))
	}
	if r.Commands[1].Words != "scroll down three" || r.Commands[0].Command.Grammar != "awake" {
		t.Errorf("the commands: %+v", r.Commands)
	}
	var none protocol.ParseResult
	c.ok("parse", protocol.ParseParams{Text: "chuck"}, &none)
	if none.Commands != nil {
		t.Errorf("chuck alone: %+v", none)
	}
	if r := c.request("parse", protocol.ParseParams{Text: "hello", Grammars: []string{"dictation"}}); r.Error == nil {
		t.Error("parsed with a grammar never set")
	}
}

func ptr[T any](v T) *T { return &v }

func TestSleepWordsAndWakePhraseAreTheEngines(t *testing.T) {
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	var r protocol.ParseResult
	c.ok("parse", protocol.ParseParams{Text: "chuck air sleep now"}, &r)
	if len(r.Commands) != 1 || !r.Sleep || r.Commands[0].Words != "chuck air" {
		t.Errorf("chuck air sleep now: %+v", r)
	}
	r = protocol.ParseResult{}
	c.ok("parse", protocol.ParseParams{Text: "sleep now chuck air"}, &r)
	if r.Commands != nil {
		t.Errorf("sleep now chuck air: %+v", r)
	}
	for text, wake := range map[string]bool{"wake up": true, "Wake  Up": true, "wake up wake up": false, "sleep now": false, "chuck air": false} {
		var r protocol.ParseResult
		c.ok("parse", protocol.ParseParams{Text: text, Asleep: true}, &r)
		if r.Wake != wake || r.Commands != nil {
			t.Errorf("asleep, %q: %+v", text, r)
		}
	}
}

func TestTheWakePhraseWakesTheEngineAndTheClientHears(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	got := c.heard(rec, "chuck air sleep now", false)
	if !slices.Equal(methods(got), []string{"phrase", "state"}) {
		t.Fatalf("chuck air sleep now: %v", methods(got))
	}
	if ph := params[protocol.Phrase](t, got[0]); len(ph.Commands) != 1 || ph.Commands[0].Words != "chuck air" {
		t.Errorf("the phrase: %+v", ph)
	}
	if s := params[protocol.State](t, got[1]); s.Listening != "asleep" || s.Changed != "asleep" || !rec.current().Asleep {
		t.Errorf("asleep: %+v, listening asleep %v", s, rec.current().Asleep)
	}
	if got := c.heard(rec, "chuck air", true); !slices.Equal(methods(got), []string{"rejected"}) {
		t.Errorf("asleep, chuck air: %v", methods(got))
	}
	got = c.heard(rec, "wake up", false)
	if !slices.Equal(methods(got), []string{"state"}) || params[protocol.State](t, got[0]).Listening != "awake" {
		t.Fatalf("wake up: %v", got)
	}
	if v := rec.current(); v.Asleep || !slices.Equal(v.Listen, []string{"awake"}) {
		t.Errorf("awake, listening with %+v", v.Listen)
	}
	c.ok("sleep", nil, nil)
	if got := c.received(); !slices.Equal(methods(got), []string{"state"}) || !rec.current().Asleep {
		t.Errorf("sleep: %v", methods(got))
	}
}

func TestAKnownHashCompilesNothing(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	g := awake(t)
	var r protocol.SetGrammarResult
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Hash: "h1", Grammar: &g}, &r)
	if !r.Compiled || rec.builds != 1 {
		t.Fatalf("first: %+v, %d builds", r, rec.builds)
	}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Hash: "h1"}, &r)
	if r.Compiled || rec.builds != 1 || len(rec.listening) != 1 {
		t.Errorf("again by hash: %+v, %d builds, %d switches", r, rec.builds, len(rec.listening))
	}
	if !strings.Contains(c.log.String(), "nothing compiled") {
		t.Errorf("not logged: %s", c.log)
	}
	if r := c.request("setGrammar", protocol.SetGrammarParams{Name: "other", Hash: "h2"}); r.Error == nil {
		t.Error("took an unknown hash without its grammar")
	}
}

func TestSetListChangesOneListHeard(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	global := grammar.Grammar{Schema: 1, Lists: map[string][]grammar.Entry{"app": grammar.Words("chrome")},
		Templates: grammar.Templates("", "focus <app>")}
	editor := grammar.Grammar{Schema: 1, Uses: []string{"global"}, Templates: grammar.Templates("", "switch <app>")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "global", Grammar: &global}, nil)
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "editor", Grammar: &editor}, nil)
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"editor", "global"}}, nil)
	says := func(text string) bool {
		var r protocol.ParseResult
		c.ok("parse", protocol.ParseParams{Text: text}, &r)
		return r.Commands != nil
	}
	if !says("switch chrome") || !says("focus chrome") || says("focus firefox") {
		t.Fatal("before setList")
	}
	c.ok("setList", protocol.SetListParams{Grammar: "global", List: "app", Entries: grammar.Words("firefox")}, nil)
	if !says("switch firefox") || !says("focus firefox") || says("focus chrome") {
		t.Error("after setList")
	}
	if entries := rec.current().Client["global"].Lists["app"]; len(entries) != 1 || entries[0].Words != "firefox" {
		t.Errorf("the recognizer listens with %v", entries)
	}
	c.ok("setList", protocol.SetListParams{Grammar: "global", List: "app", Entries: []grammar.Entry{}}, nil)
	if says("focus firefox") {
		t.Error("an emptied list's word is heard")
	}
	if r := c.request("setList", protocol.SetListParams{Grammar: "global", List: "nope"}); r.Error == nil {
		t.Error("set a list the grammar does not have")
	}
}

func TestOneGrammarIsHeardWithoutAContextAndTheFirstOfTwoWinsATie(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	a := grammar.Grammar{Schema: 1, Templates: []grammar.Template{{ID: "a-close", Text: "close tab"}}}
	b := grammar.Grammar{Schema: 1, Templates: []grammar.Template{{ID: "b-close", Text: "close tab"}, {ID: "b-open", Text: "open tab"}}}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "a", Grammar: &a}, nil)
	if v := rec.current(); !slices.Equal(v.Listen, []string{"a"}) {
		t.Fatalf("one grammar: listening with %v", v.Listen)
	}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "b", Grammar: &b}, nil)
	if v := rec.current(); !slices.Equal(v.Listen, []string{"a"}) {
		t.Fatalf("a second grammar: listening with %v", v.Listen)
	}
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"a", "b"}}, nil)
	got := c.heard(rec, "close tab then open tab", false)
	ph := params[protocol.Phrase](t, got[0])
	if len(ph.Commands) != 2 || ph.Commands[0].Command.ID != "a-close" || ph.Commands[1].Command.Grammar != "b" {
		t.Errorf("close tab then open tab: %+v", ph.Commands)
	}
}

func TestARenamedBaseWordIsHeardAndEveryClientIsTold(t *testing.T) {
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.ok("setBase", protocol.SetBaseParams{Change: grammar.BaseChange{Rename: map[string]string{"air": "arch", "sleep now": "nap time"}}}, nil)
	says := func(text string) protocol.ParseResult {
		var r protocol.ParseResult
		c.ok("parse", protocol.ParseParams{Text: text}, &r)
		return r
	}
	// A key pressed by its letter, the base's.
	if r := says("arch then nap time"); len(r.Commands) != 1 || !r.Sleep {
		t.Errorf("arch then nap time: %+v", r)
	}
	if r := says("air"); r.Commands != nil {
		t.Errorf("a renamed letter is heard: %+v", r)
	}
	c.ok("setBase", protocol.SetBaseParams{}, nil)
	if r := says("arch"); r.Commands != nil {
		t.Error("the rename outlived its change")
	}
	var changed []string
	for _, m := range c.received() {
		if m.Method == "state" {
			changed = append(changed, params[protocol.State](t, m).Changed)
		}
	}
	if !slices.Equal(changed, []string{"base", "base"}) {
		t.Errorf("the client was told %v", changed)
	}
}

func TestAnsweringClientsGetPhrasesAsRequests(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{Answer: true})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	got := c.heard(rec, "chuck air", false)
	if len(got) != 1 || !got[0].IsRequest() || got[0].Method != "phrase" {
		t.Fatalf("chuck air: %+v", got)
	}
	if c.e.unanswered() == 0 {
		t.Error("an unanswered phrase is not counted")
	}
	c.e.handle(protocol.Message{JSONRPC: "2.0", ID: got[0].ID, Error: &protocol.Error{Code: 1, Message: "No hat air"}})
	if c.e.unanswered() != 0 || !strings.Contains(c.log.String(), "No hat air") {
		t.Errorf("the refusal: unanswered %v, log %s", c.e.unanswered(), c.log)
	}

	rec2 := &fakeRecognizer{built: map[string]bool{}}
	n := newClient(t, rec2)
	n.initialize(protocol.InitializeParams{})
	n.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	got = n.heard(rec2, "chuck air", false)
	if len(got) != 1 || !got[0].IsNotification() || n.e.unanswered() != 0 {
		t.Errorf("a client that does not answer: %+v, unanswered %v", got, n.e.unanswered())
	}
}

func TestDebugNamesTheClosestTemplate(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{Debug: true})
	g := grammar.Grammar{Schema: 1, Lists: map[string][]grammar.Entry{"contact": grammar.Words("bob", "alice smith")},
		Templates: []grammar.Template{{ID: "call", Text: "call <contact> now"}, {ID: "mail", Text: "mail <contact>"}}}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "phone", Grammar: &g}, nil)
	got := c.heard(rec, "call alice jones now", true)
	rej := params[protocol.Rejected](t, got[0])
	if rej.Closest == nil || rej.Closest.ID != "call" || rej.Closest.Matched != 2 || rej.Closest.Unfitted != "jones" {
		t.Errorf("call alice jones now: %+v", rej.Closest)
	}
	c.e.debug = false
	got = c.heard(rec, "call alice jones now", true)
	if params[protocol.Rejected](t, got[0]).Closest != nil {
		t.Error("explained without debug")
	}
}

func TestMutedAndReleasedTheEngineHearsNothing(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	mic := &fakeMic{}
	if err := c.e.openMicrophone(mic); err != nil {
		t.Fatal(err)
	}
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.ok("mute", nil, nil)
	if got := c.received(); len(got) != 1 || params[protocol.State](t, got[0]).Muted != true {
		t.Errorf("mute: %+v", got)
	}
	if c.e.samples != nil {
		t.Error("muted, the microphone is still read")
	}
	c.ok("unmute", nil, nil)
	if c.e.samples == nil || !mic.open {
		t.Error("unmuted, the microphone is closed")
	}
	c.received()

	c.ok("listen", protocol.ListenParams{Action: protocol.Release}, nil)
	c.e.audio(make([]float32, 1600))
	if rec.fed != 0 {
		t.Errorf("released, %d samples heard", rec.fed)
	}
	c.ok("listen", protocol.ListenParams{Action: protocol.Hold}, nil)
	c.e.audio(make([]float32, 1600))
	if rec.fed != 1600 {
		t.Errorf("held, %d samples heard", rec.fed)
	}
	rec.heard = []recognizer.Result{{Text: "chuck air", Final: true, Seq: c.e.seq}}
	c.ok("listen", protocol.ListenParams{Action: protocol.Release}, nil)
	if !slices.Contains(methods(c.received()), "phrase") || rec.fed <= 1600 {
		t.Errorf("release does not end the utterance: %d samples", rec.fed)
	}
}

func TestTheChosenMicrophoneIsUsedAfterARestart(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	mic := &fakeMic{devices: []audio.Device{{Name: "Built-in", Default: true}, {Name: "USB headset"}}}
	if err := c.e.openMicrophone(mic); err != nil {
		t.Fatal(err)
	}
	c.initialize(protocol.InitializeParams{})
	var ms protocol.Microphones
	c.ok("listMicrophones", nil, &ms)
	if len(ms.Devices) != 2 || ms.Chosen != "" || !ms.Devices[0].Default {
		t.Fatalf("listMicrophones: %+v", ms)
	}
	c.ok("setMicrophone", protocol.SetMicrophoneParams{ID: "USB headset"}, nil)

	again := &fakeMic{}
	restarted := newEngine(protocol.NewConn(strings.NewReader(""), io.Discard), log.New(io.Discard, "", 0))
	if err := restarted.openMicrophone(again); err != nil || again.chosen != "USB headset" {
		t.Errorf("after a restart: %q, %v", again.chosen, err)
	}
	gone := &fakeMic{missing: "USB headset"}
	if err := restarted.openMicrophone(gone); err != nil || gone.chosen != "" || !gone.open {
		t.Errorf("a chosen microphone unplugged: %q, %v", gone.chosen, err)
	}
}

func TestAGrammarTheRecognizerCannotBuildIsNotKept(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	old := grammar.Grammar{Schema: 1, Templates: grammar.Templates("", "open tab")}
	refused := grammar.Grammar{Schema: 1, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Hash: "old", Grammar: &old}, nil)
	rec.refuse = true
	if r := c.request("setGrammar", protocol.SetGrammarParams{Name: "tabs", Hash: "new", Grammar: &refused}); r.Error == nil {
		t.Fatal("a grammar the recognizer refused was taken")
	}
	var r protocol.ParseResult
	if c.ok("parse", protocol.ParseParams{Text: "close tab"}, &r); r.Commands != nil {
		t.Error("parsed with the refused grammar")
	}
	rec.refuse = false
	var set protocol.SetGrammarResult
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Hash: "new", Grammar: &refused}, &set)
	if !set.Compiled {
		t.Error("sent again, the refused grammar was not compiled")
	}
	if r := c.request("setBase", protocol.SetBaseParams{Change: grammar.BaseChange{Wake: "hey tabs"}}); r.Error != nil {
		t.Fatal(r.Error.Message)
	}
	c.received()
	rec.refuse = true
	if r := c.request("setBase", protocol.SetBaseParams{Change: grammar.BaseChange{Wake: "hey browser"}}); r.Error == nil {
		t.Fatal("a base the recognizer refused was taken")
	}
	if c.e.base.Wake != "hey tabs" || slices.Contains(methods(c.received()), "state") {
		t.Errorf("the refused base is kept: %q", c.e.base.Wake)
	}
}

func TestAChangeToAGrammarUsedIsHeard(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	shared := grammar.Grammar{Schema: 1, Lists: map[string][]grammar.Entry{"app": grammar.Words("chrome")}}
	editor := grammar.Grammar{Schema: 1, Uses: []string{"shared"}, Templates: grammar.Templates("", "switch <app>")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "shared", Grammar: &shared}, nil)
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "editor", Grammar: &editor}, nil)
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"editor"}}, nil)
	c.ok("setList", protocol.SetListParams{Grammar: "shared", List: "app", Entries: grammar.Words("firefox")}, nil)
	if entries := rec.current().Client["shared"].Lists["app"]; len(entries) != 1 || entries[0].Words != "firefox" {
		t.Errorf("the recognizer listens with %v", entries)
	}
}

func TestAnObserverCannotDrive(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{Role: protocol.Observer})
	g := grammar.Grammar{Schema: 1, Templates: grammar.Templates("", "open tab")}
	for method, p := range map[string]any{
		"setGrammar": protocol.SetGrammarParams{Name: "tabs", Grammar: &g},
		"setContext": protocol.SetContextParams{Grammars: []string{"tabs"}},
		"sleep":      nil,
		"shutdown":   nil,
	} {
		if r := c.request(method, p); r.Error == nil {
			t.Errorf("an observer could %s", method)
		}
	}
	if c.e.done {
		t.Error("an observer shut the engine down")
	}
}

func TestLatencyCountsOnlyWhatWasHeard(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.ok("listen", protocol.ListenParams{Action: protocol.Hold}, nil)
	c.e.audio(make([]float32, recognizer.Rate))
	c.ok("listen", protocol.ListenParams{Action: protocol.Release}, nil)
	// Half a minute not held.
	c.e.audio(make([]float32, 30*recognizer.Rate))
	c.ok("listen", protocol.ListenParams{Action: protocol.Hold}, nil)
	end := int64(rec.fed) * 1000 / recognizer.Rate
	rec.heard = []recognizer.Result{{Text: "chuck air", Final: true, Seq: c.e.seq, StartMs: end - 500, EndMs: end}}
	c.e.audio(make([]float32, 1600))
	for _, m := range c.received() {
		if m.Method == "phrase" {
			if ph := params[protocol.Phrase](t, m); ph.LatencyMs != 100 {
				t.Errorf("latency %d ms, want 100", ph.LatencyMs)
			}
			return
		}
	}
	t.Error("no phrase")
}

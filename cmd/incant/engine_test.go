package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/audio"
	"github.com/Chris-Peralta/incant/internal/fixture"
	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/recognizer"
	"github.com/Chris-Peralta/incant/vocabulary"
)

// fakeRecognizer hears what a test says it heard, and counts what it
// was asked to build.
type fakeRecognizer struct {
	pausedAt  []int      // the samples fed when it was told no audio follows
	mu        sync.Mutex // builds run off the engine's loop
	built     map[string]bool
	builds    int
	hold      chan struct{} // when set, awake builds wait for it to close
	listening []recognizer.Vocabulary
	heard     []recognizer.Result
	fed       int                               // samples accepted
	refuse    bool                              // fails every build
	poison    string                            // fails a build of any list holding this word
	quiet     bool                              // the poisoned build's error names no grammar
	unspelled []string                          // list words the model cannot spell, left out with a warning
	left      map[string][]recognizer.Unspelled // each built vocabulary's words left out
	closed    bool
	tags      map[string][]string // the tags on
}

func (f *fakeRecognizer) SetTags(on map[string][]string) { f.tags = on }

// refuses is the error a build of v fails with, naming the grammar as
// the recognizer was given it.
func (f *fakeRecognizer) refuses(v recognizer.Vocabulary) error {
	if f.refuse {
		return io.ErrShortWrite
	}
	for _, n := range v.Listen {
		for _, entries := range v.Client[n].Lists {
			for _, en := range entries {
				if f.poison != "" && en.Words == f.poison && f.quiet {
					return fmt.Errorf("%q cannot be built", en.Words)
				}
				if f.poison != "" && en.Words == f.poison {
					return fmt.Errorf("grammar %q: %q cannot be built", n, en.Words)
				}
			}
		}
	}
	return nil
}

// key is what the vocabulary is built from: the grammars heard, not
// every grammar sent.
func (f *fakeRecognizer) key(v recognizer.Vocabulary) string {
	heard := map[string]grammar.Grammar{}
	var add func(string)
	add = func(n string) {
		if _, ok := heard[n]; !ok {
			heard[n] = v.Client[n]
			for _, u := range v.Client[n].Uses {
				add(u)
			}
		}
	}
	for _, n := range v.Listen {
		add(n)
	}
	data, _ := json.Marshal([]any{v.Asleep, v.Listen, heard, v.Base})
	return string(data)
}

func (f *fakeRecognizer) Build(v recognizer.Vocabulary) (recognizer.Build, error) {
	if f.Ready(v) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return recognizer.Build{Reused: true, Unspelled: f.left[f.key(v)]}, nil
	}
	if f.hold != nil && !v.Asleep {
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.refuses(v); err != nil {
		return recognizer.Build{}, err
	}
	f.built[f.key(v)] = true
	f.builds++
	var b recognizer.Build
	for _, n := range v.Listen {
		for name, entries := range v.Client[n].Lists {
			for _, e := range entries {
				if slices.Contains(f.unspelled, e.Words) {
					b.Unspelled = append(b.Unspelled, recognizer.Unspelled{Grammar: n, List: name, Entry: e.Words, Why: "the model cannot spell it"})
				}
			}
		}
	}
	if f.left == nil {
		f.left = map[string][]recognizer.Unspelled{}
	}
	f.left[f.key(v)] = b.Unspelled
	return b, nil
}

func (f *fakeRecognizer) Ready(v recognizer.Vocabulary) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.built[f.key(v)]
}

func (f *fakeRecognizer) SetVocabulary(v recognizer.Vocabulary) error {
	if _, err := f.Build(v); err != nil {
		return err
	}
	f.listening = append(f.listening, ownNames(v))
	return nil
}

// ownNames is v with its grammars named as their clients name them.
func ownNames(v recognizer.Vocabulary) recognizer.Vocabulary {
	plain := func(names []string) []string {
		var out []string
		for _, n := range names {
			_, own, _ := strings.Cut(n, ":")
			out = append(out, own)
		}
		return out
	}
	client := map[string]grammar.Grammar{}
	for n, g := range v.Client {
		g.Uses = plain(g.Uses)
		client[plain([]string{n})[0]] = g
	}
	v.Client, v.Listen = client, plain(v.Listen)
	return v
}

func (f *fakeRecognizer) Accept(s []float32) ([]recognizer.Result, error) {
	f.fed += len(s)
	out := f.heard
	f.heard = nil
	return out, nil
}

func (f *fakeRecognizer) Paused() { f.pausedAt = append(f.pausedAt, f.fed) }

func (f *fakeRecognizer) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeRecognizer) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func (f *fakeRecognizer) current() recognizer.Vocabulary { return f.listening[len(f.listening)-1] }

// fakeMic is a microphone a test opens and closes.
type fakeMic struct {
	devices []audio.Device
	chosen  string
	started context.Context // of the last start; open until it ends
	missing string          // a device that fails to open
}

func (m *fakeMic) open() bool { return m.started != nil && m.started.Err() == nil }

func (m *fakeMic) Start(ctx context.Context) (<-chan []float32, error) {
	if m.chosen != "" && m.chosen == m.missing {
		return nil, io.ErrUnexpectedEOF
	}
	m.started = ctx
	return make(chan []float32), nil
}
func (m *fakeMic) Close() error                     { return nil }
func (m *fakeMic) Devices() ([]audio.Device, error) { return m.devices, nil }
func (m *fakeMic) Chosen() string                   { return m.chosen }
func (m *fakeMic) Choose(name string)               { m.chosen = name }

// client drives an engine as its client would, reading what it sends.
type client struct {
	t   *testing.T
	e   *engine
	s   *session
	out *bytes.Buffer
	in  *protocol.Conn
	log *bytes.Buffer
	id  int
	// backlog is what the engine sent beside the replies read.
	backlog    []protocol.Message
	unanswered []json.RawMessage // phrases read by backlogged, to answer
}

func newClient(t *testing.T, rec recognizer.Recognizer) *client {
	t.Setenv("INCANT_CONFIG_DIR", t.TempDir())
	out, logs := &bytes.Buffer{}, &bytes.Buffer{}
	e := newEngine(log.New(logs, "", 0))
	// Speech waits for no answer, unless a test says so.
	e.answerHold = 0
	s := newSession(protocol.NewConn(strings.NewReader(""), out), "", true)
	e.connect(s)
	if rec != nil {
		e.rec = rec
	} else {
		e.caps.ParseOnly = true
	}
	return &client{t: t, e: e, s: s, out: out, in: protocol.NewConn(out, io.Discard), log: logs}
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

// request sends a request and returns its reply, once the engine's
// builds are done.
func (c *client) request(method string, params any) protocol.Message {
	c.t.Helper()
	id := c.send(method, params)
	c.settle()
	reply, ok := c.reply(id)
	if !ok {
		c.t.Fatalf("%s: no reply", method)
	}
	return reply
}

// send sends a request without waiting for builds, and returns its id.
func (c *client) send(method string, params any) json.RawMessage {
	c.id++
	p, _ := json.Marshal(params)
	id, _ := json.Marshal(c.id)
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: id, Method: method, Params: p})
	return id
}

// now sends a request the engine must answer without waiting for a
// build, and returns its result.
func (c *client) now(method string, params any) json.RawMessage {
	c.t.Helper()
	r, ok := c.reply(c.send(method, params))
	if !ok || r.Error != nil {
		c.t.Fatalf("%s: %+v, answered %v", method, r.Error, ok)
	}
	return r.Result
}

// settle waits for the engine's builds as its loop does.
func (c *client) settle() {
	for c.e.building {
		c.e.finished(<-c.e.builds)
	}
}

// reply returns the reply to id, if the engine sent it.
func (c *client) reply(id json.RawMessage) (protocol.Message, bool) {
	var reply *protocol.Message
	for _, m := range c.received() {
		if string(m.ID) == string(id) && m.Method == "" {
			reply = &m
		} else {
			c.backlog = append(c.backlog, m)
		}
	}
	if reply == nil {
		return protocol.Message{}, false
	}
	return *reply, true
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

func vocabularyFile(t *testing.T) *vocabulary.File {
	f, err := vocabulary.Load(fixture.Path("vocabulary.json"))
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
	for _, v := range []string{"protocol 2", "schema 7", fmt.Sprintf("protocol %d", protocol.Version), "schema 2"} {
		if !strings.Contains(r.Error.Message, v) {
			t.Errorf("%q does not name %s", r.Error.Message, v)
		}
	}
	var res protocol.InitializeResult
	// A field this protocol has not, as an older client's token, is ignored.
	c.ok("initialize", map[string]any{"protocolVersion": protocol.Version, "schemaVersion": grammar.SchemaVersion,
		"token": "secret"}, &res)
	if !res.Capabilities.ParseOnly || res.State.Asleep || !res.State.Approved || res.State.Changed != nil {
		t.Errorf("initialize: %+v", res)
	}
	if r := c.request("initialize", protocol.InitializeParams{ProtocolVersion: protocol.Version, SchemaVersion: grammar.SchemaVersion}); r.Error == nil {
		t.Error("initialized twice")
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

// shoutExtension is an extension only a test registers: its reading
// of a command is the template's ID, shouted.
type shoutExtension struct{}

func (shoutExtension) Name() string { return "shout/1" }

func (shoutExtension) Read(grammar.Grammar, grammar.Base, json.RawMessage) (grammar.Reader, error) {
	return shouted{}, nil
}

type shouted struct{}

func (shouted) Read(s grammar.Spoken) json.RawMessage {
	data, _ := json.Marshal(strings.ToUpper(s.Command.ID))
	return data
}

func TestARegisteredExtensionReadsEachCommand(t *testing.T) {
	grammar.Register(shoutExtension{})
	t.Cleanup(func() { grammar.Unregister("shout/1") })
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	var g grammar.Grammar
	if err := json.Unmarshal([]byte(`{"schema": 2, "extensions": ["shout/1"],
		"templates": [{"id": "greet", "text": "hello there"}], "shout": {}}`), &g); err != nil {
		t.Fatal(err)
	}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "g", Grammar: &g}, nil)
	var raw struct {
		Commands []struct {
			Command struct {
				Shout string `json:"shout"`
			} `json:"command"`
		} `json:"commands"`
	}
	c.ok("parse", protocol.ParseParams{Text: "hello there"}, &raw)
	if len(raw.Commands) != 1 || raw.Commands[0].Command.Shout != "GREET" {
		t.Errorf("hello there: %+v", raw)
	}
}

func TestTwoExtensionsOfOneGrammarEachReadUnderTheirOwnKey(t *testing.T) {
	grammar.Register(shoutExtension{})
	t.Cleanup(func() { grammar.Unregister("shout/1") })
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	var g grammar.Grammar
	if err := json.Unmarshal([]byte(`{"schema": 2, "extensions": ["meanings/1", "shout/1"],
		"templates": [{"id": "greet", "text": "<greeting>"}], "lists": {"greeting": ["hello there"]},
		"meanings": {"commands": {"greeting": ""}}, "shout": {}}`), &g); err != nil {
		t.Fatal(err)
	}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "g", Grammar: &g}, nil)
	var raw struct {
		Commands []struct {
			Command struct {
				Shout    string `json:"shout"`
				Meanings struct {
					Command string `json:"command"`
				} `json:"meanings"`
			} `json:"command"`
		} `json:"commands"`
	}
	c.ok("parse", protocol.ParseParams{Text: "hello there"}, &raw)
	if len(raw.Commands) != 1 || raw.Commands[0].Command.Shout != "GREET" || raw.Commands[0].Command.Meanings.Command != "hello there" {
		t.Errorf("hello there: %+v", raw)
	}
}

func TestInitializeNamesTheExtensionsTheEngineReads(t *testing.T) {
	extensions := func() []string {
		var res protocol.InitializeResult
		newClient(t, nil).ok("initialize", protocol.InitializeParams{ProtocolVersion: protocol.Version,
			SchemaVersion: grammar.SchemaVersion}, &res)
		return res.Capabilities.Extensions
	}
	if got := extensions(); !slices.Equal(got, []string{"meanings/1"}) {
		t.Errorf("extensions: %v", got)
	}
	grammar.Register(shoutExtension{})
	t.Cleanup(func() { grammar.Unregister("shout/1") })
	if got := extensions(); !slices.Equal(got, []string{"meanings/1", "shout/1"}) {
		t.Errorf("extensions with shout/1 registered: %v", got)
	}
}

func TestADroppedUtteranceIsNoGrammarsAndNoExtensionReadsIt(t *testing.T) {
	grammar.Register(shoutExtension{})
	t.Cleanup(func() { grammar.Unregister("shout/1") })
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	for name, text := range map[string]string{
		"a": `{"schema": 2, "extensions": ["shout/1"], "templates": [{"id": "close", "text": "close tab"}], "shout": {}}`,
		"b": `{"schema": 2, "extensions": ["meanings/1"], "templates": [{"id": "open", "text": "open tab"}], "meanings": {}}`,
	} {
		var g grammar.Grammar
		if err := json.Unmarshal([]byte(text), &g); err != nil {
			t.Fatal(err)
		}
		c.ok("setGrammar", protocol.SetGrammarParams{Name: name, Grammar: &g}, nil)
	}
	for _, order := range [][]string{{"a", "b"}, {"b", "a"}} {
		var got struct{ Commands []map[string]json.RawMessage }
		c.ok("parse", protocol.ParseParams{Text: "close tab cancel cancel", Grammars: order}, &got)
		if len(got.Commands) != 1 {
			t.Fatalf("%v: %+v", order, got)
		}
		var command map[string]json.RawMessage
		if err := json.Unmarshal(got.Commands[0]["command"], &command); err != nil {
			t.Fatal(err)
		}
		if keys := slices.Sorted(maps.Keys(command)); string(command["id"]) != `"drop"` || !slices.Equal(keys, []string{"id", "parts", "values"}) {
			t.Errorf("%v: close tab cancel cancel is %s", order, got.Commands[0]["command"])
		}
	}
}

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
	if s := params[protocol.State](t, got[1]); !s.Asleep || fmt.Sprint(s.Changed) != "[asleep]" || !rec.current().Asleep {
		t.Errorf("asleep: %+v, listening asleep %v", s, rec.current().Asleep)
	}
	if got := c.heard(rec, "chuck air", true); !slices.Equal(methods(got), []string{"rejected"}) {
		t.Errorf("asleep, chuck air: %v", methods(got))
	}
	got = c.heard(rec, "wake up", false)
	if !slices.Equal(methods(got), []string{"state"}) || params[protocol.State](t, got[0]).Asleep {
		t.Fatalf("wake up: %v", got)
	}
	if v := rec.current(); v.Asleep || !slices.Equal(v.Listen, []string{"awake"}) {
		t.Errorf("awake, listening with %+v", v.Listen)
	}
	c.ok("set", protocol.SetParams{Asleep: ptr(true)}, nil)
	if got := c.received(); !slices.Equal(methods(got), []string{"state"}) || !rec.current().Asleep {
		t.Errorf("sleep: %v", methods(got))
	}
}

func TestAGrammarSentAgainUnchangedCompilesNothing(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	var r protocol.SetGrammarResult
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, &r)
	if !r.Compiled || rec.builds != 1 {
		t.Fatalf("first: %+v, %d builds", r, rec.builds)
	}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, &r)
	if r.Compiled || rec.builds != 1 || len(rec.listening) != 1 {
		t.Errorf("again: %+v, %d builds, %d switches", r, rec.builds, len(rec.listening))
	}
	if r := c.request("setGrammar", protocol.SetGrammarParams{Name: "other"}); r.Error == nil {
		t.Error("took a setGrammar without its grammar")
	}
}

func TestAGrammarSentAgainChangedIsHeardChanged(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	more := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "open tab", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &more}, nil)
	if got := c.heard(rec, "close tab", false); !slices.Equal(methods(got), []string{"phrase"}) {
		t.Errorf("close tab, sent changed: %v", methods(got))
	}
}

func TestAPhraseCarriesNoScoreTheRecognizerCannotGive(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	got := c.heard(rec, "open tab", false)
	if len(got) != 1 {
		t.Fatalf("open tab: %v", methods(got))
	}
	ph := params[map[string]json.RawMessage](t, got[0])
	for _, key := range []string{"confidence", "alternatives"} {
		if _, ok := ph[key]; ok {
			t.Errorf("phrase has %q: %s", key, got[0].Params)
		}
	}
	var said []map[string]json.RawMessage
	if err := json.Unmarshal(ph["commands"], &said); err != nil || len(said) == 0 {
		t.Fatalf("commands %s: %v", ph["commands"], err)
	}
	for _, sp := range said {
		cmd := map[string]json.RawMessage{}
		if err := json.Unmarshal(sp["command"], &cmd); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"confidence", "margin"} {
			if _, ok := cmd[key]; ok {
				t.Errorf("command has %q: %s", key, sp["command"])
			}
		}
	}
}

func TestSetListsChangesTheListsHeard(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	global := grammar.Grammar{Schema: 2, Lists: map[string][]grammar.Entry{"app": grammar.Words("chrome"), "tab": grammar.Words("mail")},
		Templates: grammar.Templates("", "focus <app>", "show <tab>")}
	editor := grammar.Grammar{Schema: 2, Uses: []string{"global"}, Templates: grammar.Templates("", "switch <app>")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "global", Grammar: &global}, nil)
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "editor", Grammar: &editor}, nil)
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"editor", "global"}}, nil)
	says := func(text string) bool {
		var r protocol.ParseResult
		c.ok("parse", protocol.ParseParams{Text: text}, &r)
		return r.Commands != nil
	}
	if !says("switch chrome") || !says("focus chrome") || says("focus firefox") {
		t.Fatal("before the update")
	}
	c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "global", Lists: map[string][]grammar.Entry{
		"app": grammar.Words("firefox"), "tab": grammar.Words("news")}}, nil)
	if !says("switch firefox") || !says("focus firefox") || says("focus chrome") || !says("show news") || says("show mail") {
		t.Error("after the update")
	}
	if entries := rec.current().Client["global"].Lists["app"]; len(entries) != 1 || entries[0].Words != "firefox" {
		t.Errorf("the recognizer listens with %v", entries)
	}
	c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "global", Lists: map[string][]grammar.Entry{"app": {}}}, nil)
	if says("focus firefox") || !says("show news") {
		t.Error("an emptied list's word is heard, or a list not sent changed")
	}
	nope := map[string][]grammar.Entry{"app": grammar.Words("vim"), "nope": nil}
	if r := c.request("updateGrammar", protocol.UpdateGrammarParams{Name: "global", Lists: nope}); r.Error == nil {
		t.Error("set a list the grammar does not have")
	}
	if says("focus vim") {
		t.Error("a refused request changed a list")
	}
}

func TestOneGrammarIsHeardWithoutAContextAndTheFirstOfTwoWinsATie(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	a := grammar.Grammar{Schema: 2, Templates: []grammar.Template{{ID: "a-close", Text: "close tab"}}}
	b := grammar.Grammar{Schema: 2, Templates: []grammar.Template{{ID: "b-close", Text: "close tab"}, {ID: "b-open", Text: "open tab"}}}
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
			changed = append(changed, params[protocol.State](t, m).Changed...)
		}
	}
	if !slices.Equal(changed, []string{"base", "base"}) {
		t.Errorf("the client was told %v", changed)
	}
}

func TestAClientsOptionalSeparatorIsHeard(t *testing.T) {
	var g grammar.Grammar
	if err := json.Unmarshal([]byte(`{"schema": 2, "templates": [{"id": "undo", "text": "undo"}, {"id": "press", "text": "press <letter>"}]}`), &g); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: &g}, nil)
	says := func(text string) []grammar.Spoken {
		var r protocol.ParseResult
		c.ok("parse", protocol.ParseParams{Text: text}, &r)
		return r.Commands
	}
	if got := says("press air undo"); got != nil {
		t.Errorf("joined without the separator by default: %+v", got)
	}
	c.ok("setBase", protocol.SetBaseParams{Change: grammar.BaseChange{OptionalSeparator: ptr(true)}}, nil)
	if got := says("press air undo"); len(got) != 2 {
		t.Errorf("press air undo: %+v", got)
	}
}

func TestOwnersGetPhrasesAsRequestsAndObserversAsNotifications(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	got := c.heard(rec, "chuck air", false)
	if len(got) != 1 || !got[0].IsRequest() || got[0].Method != "phrase" {
		t.Fatalf("chuck air: %+v", got)
	}
	if c.s.unanswered() == 0 {
		t.Error("an unanswered phrase is not counted")
	}
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: got[0].ID, Error: &protocol.Error{Code: 1, Message: "No hat air"}})
	if c.s.unanswered() != 0 || !strings.Contains(c.log.String(), "No hat air") {
		t.Errorf("the refusal: unanswered %v, log %s", c.s.unanswered(), c.log)
	}

	o := c.another("")
	o.initialize(protocol.InitializeParams{Role: protocol.Observer})
	c.heard(rec, "chuck air", false)
	if got := o.received(); !slices.Equal(methods(got), []string{"phrase"}) || !got[0].IsNotification() {
		t.Errorf("the observer: %+v", got)
	}
}

func TestSpeechAfterAPhraseIsHeardWithWhatItsAnswerSwitchedTo(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	tabs := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"apps"}}, nil)
	c.e.answerHold = time.Hour
	first := c.heard(rec, "focus chrome", false)
	// Decoded before the answer, it would be heard with apps.
	rec.heard = []recognizer.Result{{Text: "close tab", Final: true, Seq: c.e.seq + 1}}
	c.e.audio(make([]float32, 160))
	if got := methods(c.received()); len(got) != 0 {
		t.Fatalf("before the answer: %v", got)
	}
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}}, nil)
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: first[0].ID, Result: json.RawMessage(`null`)})
	got := c.received()
	if len(got) != 1 || got[0].Method != "phrase" || params[protocol.Phrase](t, got[0]).Text != "close tab" {
		t.Errorf("after the answer: %+v", got)
	}
}

func TestALateAnswerToAnEarlierPhraseKeepsSpeechWaitingForTheLast(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.e.answerHold = time.Millisecond
	first := c.heard(rec, "chuck air", false)
	time.Sleep(5 * time.Millisecond) // the client is slow: the wait for it ends
	c.e.answerHold = time.Hour
	c.heard(rec, "chuck air", false)
	rec.heard = []recognizer.Result{{Text: "chuck air", Final: true, Seq: c.e.seq}}
	c.e.audio(make([]float32, 160))
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: first[0].ID, Result: json.RawMessage(`null`)})
	if got := methods(c.received()); len(got) != 0 {
		t.Errorf("speech after the second phrase, which is unanswered: %v", got)
	}
}

func TestAnAnswerInAPromptEndsTheWaitThoughThePromptsCommandWaits(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.e.answerHold = time.Millisecond
	prompt := c.heard(rec, "chuck air", false) // its command waits on the user
	time.Sleep(5 * time.Millisecond)
	c.e.answerHold = time.Hour
	for range 2 {
		inside := c.heard(rec, "take air", false)
		if !slices.Equal(methods(inside), []string{"phrase"}) {
			t.Fatalf("said in the prompt: %v", methods(inside))
		}
		if got := c.heard(rec, "chuck air", false); len(got) != 0 {
			t.Fatalf("before the answer: %v", methods(got))
		}
		c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: inside[0].ID, Result: json.RawMessage(`null`)})
		next := c.received()
		if !slices.Equal(methods(next), []string{"phrase"}) {
			t.Fatalf("after the answer: %v", methods(next))
		}
		c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: next[0].ID, Error: &protocol.Error{Code: 1, Message: "refused"}})
	}
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: prompt[0].ID, Result: json.RawMessage(`null`)})
	if got := c.heard(rec, "chuck air", false); !slices.Equal(methods(got), []string{"phrase"}) {
		t.Errorf("once the prompt closed: %v", methods(got))
	}
}

func TestParseNamesTheTemplateARejectionCameClosestTo(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	g := grammar.Grammar{Schema: 2, Lists: map[string][]grammar.Entry{"contact": grammar.Words("bob", "alice smith")},
		Templates: []grammar.Template{{ID: "call", Text: "call <contact> now"}, {ID: "mail", Text: "mail <contact>"}}}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "phone", Grammar: &g}, nil)
	got := c.heard(rec, "call alice jones now", true)
	if len(got) != 1 || got[0].Method != "rejected" || strings.Contains(string(got[0].Params), "closest") {
		t.Errorf("rejected: %v", got)
	}
	var r protocol.ParseResult
	c.ok("parse", protocol.ParseParams{Text: "call alice jones now"}, &r)
	if r.Closest == nil || r.Closest.ID != "call" || r.Closest.Grammar != "phone" || r.Closest.Matched != 2 || r.Closest.Unfitted != "jones" {
		t.Errorf("call alice jones now: %+v", r.Closest)
	}
	r = protocol.ParseResult{}
	c.ok("parse", protocol.ParseParams{Text: "call bob now"}, &r)
	if r.Closest != nil || len(r.Commands) != 1 {
		t.Errorf("call bob now: %+v", r)
	}
}

// TestTheRecognizerIsToldWhenListeningStops lest speech cut off then runs
// once listening goes on.
func TestTheRecognizerIsToldWhenListeningStops(t *testing.T) {
	start := func() (*client, *fakeRecognizer) {
		rec := &fakeRecognizer{built: map[string]bool{}}
		c := newClient(t, rec)
		if err := c.e.openMicrophone(&fakeMic{}); err != nil {
			t.Fatal(err)
		}
		c.initialize(protocol.InitializeParams{})
		c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
		c.e.audio(make([]float32, 1600))
		rec.pausedAt = nil
		return c, rec
	}
	c, rec := start()
	c.ok("set", protocol.SetParams{Muted: ptr(true)}, nil)
	if !slices.Equal(rec.pausedAt, []int{1600}) {
		t.Errorf("muted: told at %v", rec.pausedAt)
	}
	c, rec = start()
	c.e.left(c.s)
	if !slices.Equal(rec.pausedAt, []int{1600}) {
		t.Errorf("its client gone: told at %v", rec.pausedAt)
	}
	// What waits for a build was said before the pause.
	c, rec = start()
	c.e.holding = true
	c.e.audio(make([]float32, 800))
	c.ok("set", protocol.SetParams{Muted: ptr(true)}, nil)
	if len(rec.pausedAt) > 0 {
		t.Errorf("audio held: told at %v, before it is heard", rec.pausedAt)
	}
	c.e.holding = false
	c.e.drain()
	if !slices.Equal(rec.pausedAt, []int{2400}) {
		t.Errorf("audio held: told at %v", rec.pausedAt)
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
	c.ok("set", protocol.SetParams{Muted: ptr(true)}, nil)
	if got := c.received(); len(got) != 1 || params[protocol.State](t, got[0]).Muted != true {
		t.Errorf("mute: %+v", got)
	}
	if c.e.samples != nil {
		t.Error("muted, the microphone is still read")
	}
	c.ok("set", protocol.SetParams{Muted: ptr(false)}, nil)
	if c.e.samples == nil || !mic.open() {
		t.Error("unmuted, the microphone is closed")
	}
	c.received()

	c.ok("set", protocol.SetParams{PushToTalk: ptr(true), Held: ptr(false)}, nil)
	c.e.audio(make([]float32, 1600))
	if rec.fed != 0 {
		t.Errorf("released, %d samples heard", rec.fed)
	}
	c.ok("set", protocol.SetParams{PushToTalk: ptr(true), Held: ptr(true)}, nil)
	c.e.audio(make([]float32, 1600))
	if rec.fed != 1600 {
		t.Errorf("held, %d samples heard", rec.fed)
	}
	rec.heard = []recognizer.Result{{Text: "chuck air", Final: true, Seq: c.e.seq}}
	c.ok("set", protocol.SetParams{Held: ptr(false)}, nil)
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
	restarted := newEngine(log.New(io.Discard, "", 0))
	if err := restarted.openMicrophone(again); err != nil || again.chosen != "USB headset" {
		t.Errorf("after a restart: %q, %v", again.chosen, err)
	}
	gone := &fakeMic{missing: "USB headset"}
	if err := restarted.openMicrophone(gone); err != nil || gone.chosen != "" || !gone.open() {
		t.Errorf("a chosen microphone unplugged: %q, %v", gone.chosen, err)
	}
}

func TestAGrammarTheRecognizerCannotBuildIsNotKept(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	old := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "open tab")}
	refused := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &old}, nil)
	rec.refuse = true
	if r := c.request("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &refused}); r.Error == nil {
		t.Fatal("a grammar the recognizer refused was taken")
	}
	var r protocol.ParseResult
	if c.ok("parse", protocol.ParseParams{Text: "close tab"}, &r); r.Commands != nil {
		t.Error("parsed with the refused grammar")
	}
	rec.refuse = false
	var set protocol.SetGrammarResult
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &refused}, &set)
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
	shared := grammar.Grammar{Schema: 2, Lists: map[string][]grammar.Entry{"app": grammar.Words("chrome")}}
	editor := grammar.Grammar{Schema: 2, Uses: []string{"shared"}, Templates: grammar.Templates("", "switch <app>")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "shared", Grammar: &shared}, nil)
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "editor", Grammar: &editor}, nil)
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"editor"}}, nil)
	c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "shared", Lists: map[string][]grammar.Entry{"app": grammar.Words("firefox")}}, nil)
	if entries := rec.current().Client["shared"].Lists["app"]; len(entries) != 1 || entries[0].Words != "firefox" {
		t.Errorf("the recognizer listens with %v", entries)
	}
}

func TestAnObserverMayCallOnlyWhatDrivesNothing(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	if err := c.e.openMicrophone(&fakeMic{}); err != nil {
		t.Fatal(err)
	}
	c.initialize(protocol.InitializeParams{Role: protocol.Observer})
	g := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "open tab")}
	for method, p := range map[string]any{
		"setGrammar": protocol.SetGrammarParams{Name: "tabs", Grammar: &g},
		"setContext": protocol.SetContextParams{Grammars: []string{"tabs"}},
		"set":        protocol.SetParams{Asleep: ptr(true)},
		"parse":      protocol.ParseParams{Text: "wake up", Asleep: true},
		"checkAudio": nil,
		"shutdown":   nil,
	} {
		if r := c.request(method, p); r.Error == nil || !strings.Contains(r.Error.Message, "observer") {
			t.Errorf("an observer could %s: %+v", method, r.Error)
		}
	}
	if c.e.done || c.e.asleep {
		t.Error("an observer drove the engine")
	}
	c.ok("listMicrophones", nil, nil)
}

func TestSetChangesEachSwitchAndSaysWhichInOneState(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.received()
	for _, tc := range []struct {
		p       protocol.SetParams
		changed []string
		check   func(protocol.State) bool
	}{
		{protocol.SetParams{Asleep: ptr(true)}, []string{"[asleep]"}, func(s protocol.State) bool { return s.Asleep }},
		{protocol.SetParams{Asleep: ptr(false), Muted: ptr(true)}, []string{"[muted asleep]"}, func(s protocol.State) bool { return s.Muted && !s.Asleep }},
		{protocol.SetParams{Muted: ptr(false), PushToTalk: ptr(true), Held: ptr(true)}, []string{"[muted pushToTalk held]"},
			func(s protocol.State) bool { return s.PushToTalk && s.Held }},
		// Push-to-talk off lets go of the hold.
		{protocol.SetParams{PushToTalk: ptr(false)}, []string{"[pushToTalk held]"}, func(s protocol.State) bool { return !s.PushToTalk && !s.Held }},
		{protocol.SetParams{Sensitive: ptr(true)}, []string{"[sensitive]"}, func(s protocol.State) bool { return s.Sensitive }},
	} {
		c.ok("set", tc.p, nil)
		var changed []string
		var last protocol.State
		for _, m := range c.received() {
			if m.Method == "state" {
				last = params[protocol.State](t, m)
				changed = append(changed, fmt.Sprint(last.Changed))
			}
		}
		if !slices.Equal(changed, tc.changed) || !tc.check(last) {
			t.Errorf("set %+v: changed %v, %+v", tc.p, changed, last)
		}
	}
	for _, p := range []protocol.SetParams{{Held: ptr(true)}, {Asleep: ptr(true), Sensitive: ptr(false), Held: ptr(true)}} {
		if r := c.request("set", p); r.Error == nil {
			t.Errorf("set %+v was taken", p)
		}
	}
	if c.e.held || c.e.asleep || !c.s.sensitive || len(c.received()) != 0 {
		t.Error("a refused set changed something")
	}
}

func TestAnUnapprovedOwnerMaySetOnlyItsFocusAndSecretInput(t *testing.T) {
	c := newClient(t, nil)
	stranger := c.another("/usr/bin/stranger")
	stranger.initialize(protocol.InitializeParams{})
	stranger.ok("set", protocol.SetParams{Focused: ptr(true), Sensitive: ptr(true)}, nil)
	if r := stranger.request("set", protocol.SetParams{Asleep: ptr(true), Sensitive: ptr(false)}); r.Error == nil {
		t.Error("an unapproved owner put Incant to sleep")
	}
	if c.e.asleep || !stranger.s.sensitive {
		t.Error("the refused set changed something")
	}
}

func TestASetThatCannotUnmuteChangesNothing(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	mic := &fakeMic{missing: "USB headset"}
	if err := c.e.openMicrophone(mic); err != nil {
		t.Fatal(err)
	}
	c.received()
	c.ok("set", protocol.SetParams{Asleep: ptr(true), Muted: ptr(true)}, nil)
	if s := lastState(t, c); fmt.Sprint(s.Changed) != "[muted microphoneOpen asleep]" || s.MicrophoneOpen {
		t.Errorf("muted and asleep: %+v", s)
	}
	mic.chosen = "USB headset" // unplugged while muted
	if r := c.request("set", protocol.SetParams{Asleep: ptr(false), Muted: ptr(false), Sensitive: ptr(true)}); r.Error == nil {
		t.Fatal("unmuted with no microphone")
	}
	var st protocol.Status
	if c.ok("status", nil, &st); !st.Asleep || !st.Muted || st.MicrophoneOpen {
		t.Errorf("after the refused set: %+v", st)
	}
	for _, m := range c.received() {
		if m.Method == "state" {
			t.Errorf("a state was sent: %s", m.Params)
		}
	}
}

func TestUpdateGrammarSwitchesTagsAndListsTogether(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	g := grammar.Grammar{Schema: 2, Lists: map[string][]grammar.Entry{"app": grammar.Words("chrome")},
		Templates: []grammar.Template{{ID: "focus", Text: "focus <app>", When: []string{"focus"}}, {ID: "quit", Text: "quit <app>", When: []string{"quit"}}}}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: &g}, nil)
	builds := rec.builds
	var r protocol.SetGrammarResult
	c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("firefox"), Tags: []string{"focus"}}, &r)
	if !r.Compiled || rec.builds != builds+1 {
		t.Errorf("both: %+v, %d builds", r, rec.builds-builds)
	}
	if ms := methods(c.heard(rec, "focus firefox", false)); !slices.Contains(ms, "phrase") {
		t.Errorf("focus firefox: %v", ms)
	}
	if ms := methods(c.heard(rec, "quit firefox", false)); slices.Contains(ms, "phrase") {
		t.Errorf("quit firefox, switched off: %v", ms)
	}
	if r := c.request("updateGrammar", protocol.UpdateGrammarParams{Name: "unsent", Lists: apps("mail"), Tags: []string{"quit"}}); r.Error == nil {
		t.Error("lists of a grammar never sent were taken")
	}
	if _, ok := c.s.store.tags["unsent"]; ok {
		t.Error("a refused update switched tags on")
	}
}

func TestLatencyCountsOnlyWhatWasHeard(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.ok("set", protocol.SetParams{PushToTalk: ptr(true), Held: ptr(true)}, nil)
	c.e.audio(make([]float32, recognizer.Rate))
	c.ok("set", protocol.SetParams{Held: ptr(false)}, nil)
	// Half a minute not held.
	c.e.audio(make([]float32, 30*recognizer.Rate))
	c.ok("set", protocol.SetParams{PushToTalk: ptr(true), Held: ptr(true)}, nil)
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

func appGrammar(apps ...string) *grammar.Grammar {
	return &grammar.Grammar{Schema: 2, Lists: map[string][]grammar.Entry{"app": grammar.Words(apps...)},
		Templates: grammar.Templates("", "focus <app>")}
}

func apps(apps ...string) map[string][]grammar.Entry {
	return map[string][]grammar.Entry{"app": grammar.Words(apps...)}
}

func TestACommandSaidDuringABuildIsHeardAtOnce(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	rec.hold = make(chan struct{})
	id := c.send("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("firefox")})
	if _, ok := c.reply(id); ok {
		t.Fatal("answered before the build")
	}
	got := c.heard(rec, "focus chrome", false)
	if !slices.Equal(methods(got), []string{"phrase"}) {
		t.Fatalf("focus chrome during the build: %v", methods(got))
	}
	var r protocol.ParseResult
	if json.Unmarshal(c.now("parse", protocol.ParseParams{Text: "focus firefox"}), &r); r.Commands == nil {
		t.Error("typed words are not parsed with the new list during the build")
	}
	c.now("set", protocol.SetParams{Asleep: ptr(true)})
	if !rec.current().Asleep {
		t.Error("asleep during the build, still listening awake")
	}
	c.now("set", protocol.SetParams{Asleep: ptr(false)})
	close(rec.hold)
	c.settle()
	reply, ok := c.reply(id)
	if !ok || reply.Error != nil {
		t.Fatalf("after the build: %+v", reply)
	}
	var set protocol.SetGrammarResult
	if json.Unmarshal(reply.Result, &set); !set.Compiled {
		t.Error("not reported compiled")
	}
	if entries := rec.current().Client["apps"].Lists["app"]; rec.current().Asleep || entries[0].Words != "firefox" {
		t.Errorf("after the build, listening asleep %v with %v", rec.current().Asleep, entries)
	}
	if got := c.heard(rec, "focus firefox", false); !slices.Contains(methods(got), "phrase") {
		t.Errorf("focus firefox after the build: %v", methods(got))
	}
}

func TestOnlyTheLastOfQuickChangesIsBuilt(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	rec.hold = make(chan struct{})
	var ids []json.RawMessage
	for _, app := range []string{"firefox", "mail", "terminal"} {
		ids = append(ids, c.send("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps(app)}))
	}
	close(rec.hold)
	c.settle()
	for _, id := range ids {
		if r, ok := c.reply(id); !ok || r.Error != nil {
			t.Errorf("request %s: %+v", id, r)
		}
	}
	// The first, started at once, and the last.
	if rec.builds != 3 {
		t.Errorf("%d builds, want 3 with the first grammar's", rec.builds)
	}
	if entries := rec.current().Client["apps"].Lists["app"]; entries[0].Words != "terminal" {
		t.Errorf("listening with %v", entries)
	}
}

func TestAContextChosenDuringABuildIsKept(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	tabs := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}}, nil)
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"apps"}}, nil)
	rec.hold = make(chan struct{})
	list := c.send("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("firefox")})
	context := c.send("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}})
	if r, ok := c.reply(context); !ok || r.Error != nil {
		t.Errorf("a context already built is not taken at once: %+v", r)
	}
	if _, ok := c.reply(list); ok {
		t.Error("the list was answered before its build")
	}
	if v := rec.current(); !slices.Equal(v.Listen, []string{"tabs"}) {
		t.Errorf("during the build, listening with %v", v.Listen)
	}
	close(rec.hold)
	c.settle()
	if v := rec.current(); !slices.Equal(v.Listen, []string{"tabs"}) {
		t.Errorf("the build finished, listening with %v", v.Listen)
	}
	if r, ok := c.reply(list); !ok || r.Error != nil {
		t.Errorf("the list after its build: %+v", r)
	}
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"apps"}}, nil)
	if got := c.heard(rec, "focus firefox", false); !slices.Contains(methods(got), "phrase") {
		t.Errorf("the list changed during the build is not heard: %v", methods(got))
	}
}

func TestSpeechAfterASwitchWaitsForItsBuild(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	tabs := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	rec.hold = make(chan struct{})
	id := c.send("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}})
	rec.heard = []recognizer.Result{{Text: "close tab", Final: true, Seq: c.e.seq + 1}}
	c.e.audio(make([]float32, 160))
	if rec.fed != 0 || len(c.received()) != 0 {
		t.Fatalf("speech after the switch was heard with the grammars before: %d samples", rec.fed)
	}
	if r := c.now("parse", protocol.ParseParams{Text: "close tab"}); r == nil {
		t.Error("parse waited for the build")
	}
	close(rec.hold)
	c.settle()
	if _, ok := c.reply(id); !ok {
		t.Fatal("setContext not answered after the build")
	}
	c.e.audio(make([]float32, 160))
	got := c.received()
	if rec.fed != 320 || !slices.Contains(methods(got), "phrase") || params[protocol.Phrase](t, got[0]).Commands[0].Command.Grammar != "tabs" {
		t.Errorf("after the build: %d samples, %v", rec.fed, methods(got))
	}
}

func TestAFailedBuildRefusesTheChangesItHeldUntilSentWhole(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, poison: "poison"}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	tabs := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	rec.hold = make(chan struct{})
	ids := []json.RawMessage{
		c.send("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("poison")}),
		c.send("setContext", protocol.SetContextParams{Grammars: []string{"apps", "tabs"}}),
	}
	close(rec.hold)
	c.settle()
	for _, id := range ids {
		if r, ok := c.reply(id); !ok || r.Error == nil {
			t.Errorf("request %s: answered %v, %+v", id, ok, r.Error)
		}
	}
	v := rec.current()
	if entries := v.Client["apps"].Lists["app"]; !slices.Equal(v.Listen, []string{"apps"}) || entries[0].Words != "chrome" {
		t.Errorf("listening with %v and %v", v.Listen, entries)
	}
	// Lists the client made from the refused grammar would apply to the wrong one.
	if r := c.request("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("firefox")}); r.Error == nil {
		t.Error("lists of a grammar refused were taken before it was sent whole")
	}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("firefox")}, nil)
	c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("mail")}, nil)
	if entries := rec.current().Client["apps"].Lists["app"]; entries[0].Words != "mail" {
		t.Errorf("sent whole, then its lists: listening with %v", entries)
	}
}

func TestAGrammarSentWhileTheFirstFailsIsHeard(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, poison: "poison"}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	rec.hold = make(chan struct{})
	first := c.send("setGrammar", protocol.SetGrammarParams{Name: "bad", Grammar: appGrammar("poison")})
	c.now("setGrammar", protocol.SetGrammarParams{Name: "good", Grammar: appGrammar("chrome")})
	close(rec.hold)
	c.settle()
	if r, ok := c.reply(first); !ok || r.Error == nil {
		t.Errorf("the grammar that cannot be built: %+v", r)
	}
	if v := rec.current(); !slices.Equal(v.Listen, []string{"good"}) {
		t.Errorf("listening with %v", v.Listen)
	}
}

func TestAudioHeldForASwitchIsHeardWhenItsBuildEnds(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	tabs := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	c.ok("set", protocol.SetParams{PushToTalk: ptr(true), Held: ptr(true)}, nil)
	rec.hold = make(chan struct{})
	c.send("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}})
	rec.heard = []recognizer.Result{{Text: "close tab", Final: true, Seq: c.e.seq + 1}}
	c.e.audio(make([]float32, 160))
	c.now("set", protocol.SetParams{Held: ptr(false)})
	c.e.audio(nil) // the file ends
	if got := c.received(); finished(t, got) >= 0 || slices.Contains(methods(got), "phrase") {
		t.Fatalf("before the build: %v", got)
	}
	close(rec.hold)
	c.settle()
	got := c.received()
	if i, j := slices.Index(methods(got), "phrase"), finished(t, got); i < 0 || j < i {
		t.Errorf("after the build, with no more audio: %v", methods(got))
	}
}

// finished is where in ms the log says the input file ended, or -1.
func finished(t *testing.T, ms []protocol.Message) int {
	return slices.IndexFunc(ms, func(m protocol.Message) bool {
		return m.Method == "log" && params[protocol.Log](t, m).Code == "input_finished"
	})
}

func TestSleepDuringASwitchsBuildHearsTheWakePhrase(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	tabs := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	rec.hold = make(chan struct{})
	c.send("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}})
	c.now("set", protocol.SetParams{Asleep: ptr(true)})
	c.e.audio(make([]float32, 160))
	if rec.fed != 160 || !rec.current().Asleep {
		t.Errorf("asleep during the build: %d samples heard", rec.fed)
	}
	close(rec.hold)
	c.settle()
}

func TestTheVocabularyGivenAtStartFailsWhenItCannotBeBuilt(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, refuse: true}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	data, _ := json.Marshal(protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")})
	if err := c.e.request("setGrammar", data); err == nil {
		t.Error("a vocabulary the recognizer refused was taken")
	}
	rec.refuse = false
	if err := c.e.request("setGrammar", data); err != nil || len(rec.listening) == 0 {
		t.Errorf("built: %v, listening with %d vocabularies", err, len(rec.listening))
	}
}

func TestSetListsNamesTheFirstUnknownList(t *testing.T) {
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	for range 5 {
		lists := map[string][]grammar.Entry{"zebra": nil, "nope": nil, "other": nil}
		r := c.request("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: lists})
		if r.Error == nil || !strings.Contains(r.Error.Message, `"nope"`) {
			t.Fatalf("%+v", r.Error)
		}
	}
}

func TestSpeechBeforeTheFirstBuildEndsIsHeard(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, hold: make(chan struct{})}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.send("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")})
	c.e.audio(make([]float32, 160))
	close(rec.hold)
	c.settle()
	if rec.fed != 160 {
		t.Errorf("%d samples heard of those said during the first build", rec.fed)
	}
}

func TestSpeechHeldForAFirstGrammarThatFailsIsDropped(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, poison: "poison", hold: make(chan struct{})}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.send("setGrammar", protocol.SetGrammarParams{Name: "bad", Grammar: appGrammar("poison")})
	c.e.audio(make([]float32, 160))
	close(rec.hold)
	c.settle()
	c.e.audio(make([]float32, 160))
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "good", Grammar: appGrammar("chrome")}, nil)
	c.e.audio(make([]float32, 100))
	if rec.fed != 100 {
		t.Errorf("%d samples heard: speech from before the grammar was heard with it", rec.fed)
	}
}

func TestTagsOutliveAFirstGrammarThatFails(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, poison: "poison", hold: make(chan struct{})}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	apps := func(app string) *grammar.Grammar {
		g := appGrammar(app)
		for i := range g.Templates {
			g.Templates[i].When = []string{"apps"}
		}
		return g
	}
	c.send("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: apps("poison")})
	c.now("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Tags: []string{"apps"}})
	close(rec.hold)
	c.settle()
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: apps("chrome")}, nil)
	if got := hears(t, rec, "focus chrome", c)[0]; len(got) != 1 {
		t.Errorf("ran %v", got)
	}
	// Names that never compile leave no tags without end.
	c.e.config.Limits.Grammars = 3
	for i := range 10 {
		rec.hold = make(chan struct{})
		name := fmt.Sprint("bad", i)
		c.send("setGrammar", protocol.SetGrammarParams{Name: name, Grammar: apps("poison"), Global: true})
		c.now("updateGrammar", protocol.UpdateGrammarParams{Name: name, Tags: []string{"apps"}})
		close(rec.hold)
		c.settle()
	}
	c.heard(rec, "focus chrome", false)
	if len(rec.tags) > 3 {
		t.Errorf("tags of %d grammars are kept", len(rec.tags))
	}
}

func TestReleasingFeedsAKeywordSpotterTheSilenceItNeeds(t *testing.T) {
	for _, k := range []struct {
		mode   string
		asleep bool
	}{{"ctc", true}, {"kws", false}} {
		rec := &fakeRecognizer{built: map[string]bool{}}
		c := newClient(t, rec)
		c.e.silence, c.e.caps.Mode = 0.3, k.mode
		c.initialize(protocol.InitializeParams{})
		c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
		c.ok("set", protocol.SetParams{Asleep: &k.asleep, PushToTalk: ptr(true), Held: ptr(true)}, nil)
		c.settle()
		before := rec.fed
		c.now("set", protocol.SetParams{Held: ptr(false)})
		c.settle()
		if silence := float64(rec.fed-before) / recognizer.Rate; silence <= recognizer.SpotSilence {
			t.Errorf("%s, asleep %v: %g s of silence heard", k.mode, k.asleep, silence)
		}
	}
}

func TestReleasingDuringTheFirstBuildEndsTheUtterance(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, hold: make(chan struct{})}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("set", protocol.SetParams{PushToTalk: ptr(true), Held: ptr(true)}, nil)
	c.send("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")})
	c.e.audio(make([]float32, 160))
	c.now("set", protocol.SetParams{Held: ptr(false)})
	close(rec.hold)
	c.settle()
	if rec.fed <= 160 {
		t.Errorf("%d samples heard: no silence ended the utterance", rec.fed)
	}
}

func TestReleasingDuringABuildFeedsTheSilenceTheNextModelNeeds(t *testing.T) {
	for _, swapFirst := range []bool{true, false} {
		rec := &fakeRecognizer{built: map[string]bool{}, hold: make(chan struct{})}
		next := &fakeRecognizer{built: map[string]bool{}}
		c := newClient(t, rec)
		c.e.silence = 0.3
		c.initialize(protocol.InitializeParams{})
		c.ok("set", protocol.SetParams{PushToTalk: ptr(true), Held: ptr(true)}, nil)
		c.send("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")})
		c.e.audio(make([]float32, 160))
		swap := func() { c.e.swapRecognizer(next, protocol.Capabilities{Mode: "ctc"}, "streaming", 0.9) }
		if swapFirst {
			swap()
		}
		c.now("set", protocol.SetParams{Held: ptr(false)})
		if !swapFirst {
			swap()
		}
		close(rec.hold)
		c.settle()
		if silence := float64(next.fed-160) / recognizer.Rate; silence <= 0.9 {
			t.Errorf("swapped before the release %v: %g s of silence heard", swapFirst, silence)
		}
	}
}

func TestAChangeAfterAFailedBuildIsTakenBackToBeSentAgain(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, poison: "poison"}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	tabs := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	rec.hold = make(chan struct{})
	bad := c.send("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("poison")})
	later := c.send("setContext", protocol.SetContextParams{Grammars: []string{"apps", "tabs"}})
	close(rec.hold)
	c.settle()
	if r, _ := c.reply(bad); r.Error == nil || r.Error.Code == protocol.TakenBack {
		t.Errorf("the change that failed: %+v", r.Error)
	}
	if r, _ := c.reply(later); r.Error == nil || r.Error.Code != protocol.TakenBack {
		t.Errorf("the change after it: %+v", r.Error)
	}
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"apps", "tabs"}}, nil)
}

func TestAFailedBuildKeepsTagsSwitchedSince(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, poison: "poison"}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	g := grammar.Grammar{Schema: 2, Lists: map[string][]grammar.Entry{"app": grammar.Words("chrome")},
		Templates: []grammar.Template{{ID: "focus", Text: "focus <app>", When: []string{"focus"}}, {ID: "quit", Text: "quit <app>", When: []string{"quit"}}}}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: &g}, nil)
	rec.hold = make(chan struct{})
	bad := c.send("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("poison"), Tags: []string{"focus"}})
	since := c.send("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Tags: []string{"quit"}})
	close(rec.hold)
	c.settle()
	if r, _ := c.reply(bad); r.Error == nil {
		t.Fatal("the poisoned list was taken")
	}
	if r, _ := c.reply(since); r.Error != nil {
		t.Fatalf("switching quit on: %+v", r.Error)
	}
	if ms := methods(c.heard(rec, "focus chrome", false)); slices.Contains(ms, "phrase") {
		t.Errorf("focus chrome, switched off since: %v", ms)
	}
	if ms := methods(c.heard(rec, "quit chrome", false)); !slices.Contains(ms, "phrase") {
		t.Errorf("quit chrome: %v", ms)
	}
}

func TestARefusedGrammarSentWholeByAKnownHashTakesItsListsAgain(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, poison: "poison"}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	if r := c.request("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("poison")}); r.Error == nil {
		t.Fatal("the poisoned list was taken")
	}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("firefox")}, nil)
}

func TestARepeatedChangeWaitsForTheBuildOfTheFirst(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, poison: "poison"}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	rec.hold = make(chan struct{})
	c.send("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("poison")})
	again := c.send("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("poison")})
	if _, ok := c.reply(again); ok {
		t.Error("the repeat was answered before the build")
	}
	close(rec.hold)
	c.settle()
	if r, ok := c.reply(again); !ok || r.Error == nil {
		t.Errorf("the repeat after the build failed: %+v", r)
	}
}

func TestAFileWaitsForABuildWithoutLosingAudio(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	tabs := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	rec.hold = make(chan struct{})
	c.send("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}})
	second := make([]float32, recognizer.Rate)
	for range maxHeld + 5 {
		c.e.audio(second)
	}
	close(rec.hold)
	c.settle()
	if rec.fed != (maxHeld+5)*recognizer.Rate {
		t.Errorf("%d of %d samples heard", rec.fed, (maxHeld+5)*recognizer.Rate)
	}
}

func TestSwitchingBackToTheGrammarsHeardHearsAtOnce(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	tabs := grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &tabs}, nil)
	rec.hold = make(chan struct{})
	c.send("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}})
	c.send("updateGrammar", protocol.UpdateGrammarParams{Name: "apps", Lists: apps("firefox")})
	c.send("setContext", protocol.SetContextParams{Grammars: []string{"apps"}})
	c.e.audio(make([]float32, 160))
	if rec.fed != 160 {
		t.Errorf("back to the grammars heard, %d samples heard during the build", rec.fed)
	}
	close(rec.hold)
	c.settle()
}

// another is a second client of c's engine, connected as identity.
func (c *client) another(identity string) *client {
	out := &bytes.Buffer{}
	s := newSession(protocol.NewConn(strings.NewReader(""), out), identity, identity == "")
	c.e.connect(s)
	return &client{t: c.t, e: c.e, s: s, out: out, in: protocol.NewConn(out, io.Discard), log: c.log}
}

func TestAHungOwnerGetsNoPhraseAndIncantSleepsUntilItAnswers(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.e.hungAfter = time.Millisecond
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	first := c.heard(rec, "chuck air", false)
	time.Sleep(5 * time.Millisecond)
	c.e.checkHung()
	got := c.received()
	if !slices.Equal(methods(got), []string{"log", "state"}) || !params[protocol.State](t, got[1]).Asleep {
		t.Fatalf("hung: %v", methods(got))
	}
	if got := c.heard(rec, "wake up", false); len(got) != 0 {
		t.Errorf("the wake phrase woke Incant for a hung owner: %v", methods(got))
	}
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: first[0].ID, Result: json.RawMessage(`null`)})
	got = c.received()
	if len(got) != 1 || params[protocol.State](t, got[0]).Asleep {
		t.Fatalf("answered: %v", methods(got))
	}
	if got := c.heard(rec, "chuck air", false); !slices.Equal(methods(got), []string{"phrase"}) {
		t.Errorf("back: %v", methods(got))
	}
}

func TestAnOwnerWaitingOnTheUserAnswersPingsAndIsNotHung(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.e.hungAfter, c.e.answerHold = 100*time.Millisecond, time.Millisecond
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.heard(rec, "chuck air", false) // its command waits in a prompt, unanswered
	for range 3 {
		time.Sleep(60 * time.Millisecond)
		c.e.checkHung()
		got := c.received()
		if !slices.Equal(methods(got), []string{"ping"}) {
			t.Fatalf("no ping: %v", methods(got))
		}
		c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: got[0].ID, Result: json.RawMessage(`{}`)})
	}
	if got := c.heard(rec, "chuck air", false); !slices.Equal(methods(got), []string{"phrase"}) || c.e.asleep {
		t.Errorf("an owner answering pings: %v, asleep %v", methods(got), c.e.asleep)
	}
}

func TestHungAfterZeroNeverSleeps(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.e.hungAfter, c.e.answerHold = 0, time.Millisecond
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.e.checkHung()
	c.heard(rec, "chuck air", false)
	time.Sleep(5 * time.Millisecond)
	c.e.checkHung()
	if got := c.heard(rec, "chuck air", false); !slices.Equal(methods(got), []string{"phrase"}) || c.e.asleep {
		t.Errorf("with -hung-after 0: %v, asleep %v", methods(got), c.e.asleep)
	}
}

func TestSensitiveInputReachesTheOwnerOnly(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.e.logWords = true
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	o := c.another("")
	o.initialize(protocol.InitializeParams{Role: protocol.Observer})
	wav := filepath.Join(t.TempDir(), "session.wav")
	c.ok("record", protocol.RecordParams{Path: wav}, nil)
	c.ok("set", protocol.SetParams{Sensitive: ptr(true)}, nil)
	if s := lastState(t, c); fmt.Sprint(s.Changed) != "[sensitive]" || !s.Sensitive {
		t.Errorf("sensitive: %+v", s)
	}

	rec.heard = []recognizer.Result{{Text: "say hunter two", Final: true, Seq: c.e.seq}}
	loud := make([]float32, 1600)
	for i := range loud {
		loud[i] = 0.5
	}
	c.e.audio(loud)
	ph := params[protocol.Phrase](t, c.received()[0])
	if ph.Text != "say hunter two" {
		t.Errorf("the owner got %q", ph.Text)
	}
	var seen []protocol.Phrase
	for _, m := range o.received() {
		if m.Method == "phrase" {
			seen = append(seen, params[protocol.Phrase](t, m))
		}
	}
	if len(seen) != 1 || seen[0].Text != "" || seen[0].Commands != nil || !seen[0].Sensitive {
		t.Errorf("the observer got %+v", seen)
	}
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: json.RawMessage("1"), Result: json.RawMessage(`null`)})
	c.ok("record", protocol.RecordParams{Path: ""}, nil)
	if strings.Contains(c.log.String(), "hunter") {
		t.Errorf("the log holds the words: %s", c.log)
	}
	data, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) <= 44 || slices.ContainsFunc(data[44:], func(b byte) bool { return b != 0 }) {
		t.Errorf("the recording holds the audio: %d bytes", len(data))
	}
	if info, _ := os.Stat(wav); info.Mode().Perm() != 0o600 {
		t.Errorf("the recording's mode: %v", info.Mode())
	}
	if r := c.request("record", protocol.RecordParams{Path: wav}); r.Error == nil {
		t.Error("recorded over a file that exists")
	}
}

func TestADaemonOpensTheMicrophoneOnlyForAnApprovedOwner(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.e.daemon = true
	c.e.sessions = nil
	mic := &fakeMic{}
	if err := c.e.openMicrophone(mic); err != nil || mic.open() {
		t.Fatalf("open with no owner: %v", err)
	}
	stranger := c.another("/usr/bin/stranger")
	stranger.initialize(protocol.InitializeParams{})
	if mic.open() {
		t.Error("open for an unapproved owner")
	}
	c.e.left(stranger.s)
	owner := c.another("")
	owner.initialize(protocol.InitializeParams{})
	if !mic.open() {
		t.Fatal("closed with an owner")
	}
	if s := lastState(t, owner); !slices.Contains(s.Changed, "microphoneOpen") || !s.MicrophoneOpen {
		t.Errorf("the owner was told %+v", s)
	}
	observer := c.another("")
	observer.initialize(protocol.InitializeParams{Role: protocol.Observer})
	c.e.left(owner.s)
	if mic.open() {
		t.Error("open once the owner left, with an observer still connected")
	}
	if !slices.Contains(observerStates(t, observer), "microphoneOpen") {
		t.Error("the observer was not told")
	}
}

func observerStates(t *testing.T, c *client) []string {
	var out []string
	for _, m := range c.received() {
		if m.Method == "state" {
			out = append(out, params[protocol.State](t, m).Changed...)
		}
	}
	return out
}

func TestAnIdleShutdownIsRefusedWhileClientsAreConnected(t *testing.T) {
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	relay := c.another("/usr/bin/relay")
	idle := protocol.ShutdownParams{IfIdle: true}
	if r := relay.request("shutdown", idle); r.Error == nil || c.e.done {
		t.Error("exited with a client connected")
	}
	c.e.left(c.s)
	arriving := c.another("/usr/bin/editor")
	if r := relay.request("shutdown", idle); r.Error == nil || c.e.done {
		t.Error("exited with a client connected and not yet initialized")
	}
	c.e.left(arriving.s)
	if r := relay.request("shutdown", nil); r.Error == nil || r.Error.Code != protocol.NotInitialized || c.e.done {
		t.Errorf("a shutdown not idle before initialize: %+v", r.Error)
	}
	if r := relay.request("shutdown", idle); r.Error != nil || !c.e.done {
		t.Errorf("idle, not exited: %+v", r.Error)
	}
}

// hangs makes c's owner hang, Incant asleep for it.
func hangs(t *testing.T, c *client, rec *fakeRecognizer) {
	t.Helper()
	c.e.hungAfter = time.Millisecond
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.heard(rec, "chuck air", false)
	time.Sleep(5 * time.Millisecond)
	c.e.checkHung()
	if !c.e.asleep {
		t.Fatal("not asleep for a hung owner")
	}
}

func TestAnOwnerTakingOverFromAHungOneFindsIncantAwake(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	hangs(t, c, rec)
	next := c.another("")
	next.initialize(protocol.InitializeParams{})
	if got := next.heard(rec, "chuck air", false); !slices.Equal(methods(got), []string{"phrase"}) {
		t.Errorf("the new owner heard %v", methods(got))
	}
}

func TestRevokingAHungOwnerWakesIncant(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.e.config.Approved = []string{"/usr/bin/editor"}
	editor := c.another("/usr/bin/editor")
	editor.initialize(protocol.InitializeParams{})
	c.initialize(protocol.InitializeParams{Role: protocol.Observer})
	hangs(t, editor, rec)
	c.received()
	c.e.config.Approved = nil
	c.e.approvalsChanged()
	if !slices.Contains(observerStates(t, c), "asleep") || c.e.asleep {
		t.Error("still asleep once the hung owner was revoked")
	}
}

func TestTheClientOfAVocabularyGivenAtStartHearsAfterItsInitialize(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.s.initialized, c.s.preset, c.s.role = true, true, protocol.Owner
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.initialize(protocol.InitializeParams{})
	if got := c.heard(rec, "chuck air", false); !slices.Equal(methods(got), []string{"phrase"}) {
		t.Errorf("heard %v", methods(got))
	}
}

func TestARecordingEndsWhenTheOwnerThatStartedItLeaves(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	wav := filepath.Join(t.TempDir(), "session.wav")
	c.ok("record", protocol.RecordParams{Path: wav}, nil)
	c.e.audio(make([]float32, 1600))
	c.e.left(c.s)
	before, _ := os.Stat(wav)
	next := c.another("")
	next.initialize(protocol.InitializeParams{})
	c.e.audio(make([]float32, 1600))
	if after, _ := os.Stat(wav); after.Size() != before.Size() {
		t.Errorf("the next owner's speech was recorded: %d bytes, then %d", before.Size(), after.Size())
	}
}

func TestARefusedRecordKeepsTheRecording(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	dir := t.TempDir()
	wav := filepath.Join(dir, "session.wav")
	taken := filepath.Join(dir, "taken.wav")
	if err := os.WriteFile(taken, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c.ok("record", protocol.RecordParams{Path: wav}, nil)
	if r := c.request("record", protocol.RecordParams{Path: taken}); r.Error == nil {
		t.Fatal("recorded over a file that exists")
	}
	before, _ := os.Stat(wav)
	c.e.audio(make([]float32, 1600))
	if after, _ := os.Stat(wav); after.Size() == before.Size() {
		t.Error("the refused record stopped the recording")
	}
}

func TestAnOwnerOfAnotherExecutableHearsTheBaseWithoutTheLastOnesChange(t *testing.T) {
	c := newClient(t, nil)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.ok("setBase", protocol.SetBaseParams{Change: grammar.BaseChange{Rename: map[string]string{"sleep now": "nap time"}}}, nil)
	c.e.left(c.s)
	other := c.another("/usr/bin/other")
	other.initialize(protocol.InitializeParams{})
	other.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	var r protocol.ParseResult
	other.ok("parse", protocol.ParseParams{Text: "chuck air sleep now"}, &r)
	if !r.Sleep {
		t.Errorf("the base's sleep words are not heard: %+v", r)
	}
}

func TestAPhraseSaidAtAPasswordPromptIsNotLoggedWhenAnsweredAfterIt(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.e.logWords = true
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.ok("set", protocol.SetParams{Sensitive: ptr(true)}, nil)
	ph := c.heard(rec, "say hunter two", false)
	c.ok("set", protocol.SetParams{Sensitive: ptr(false)}, nil)
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: ph[0].ID, Result: json.RawMessage(`null`)})
	if strings.Contains(c.log.String(), "hunter") {
		t.Errorf("the log holds the words: %s", c.log)
	}
}

func TestTagsSwitchWhatIsHeardNextWithNoBuild(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	user := grammar.Grammar{Schema: 2,
		Lists: map[string][]grammar.Entry{"app": grammar.Words("mail")},
		Rules: map[string][]grammar.Alternative{"extra": {{Text: "gizmo", When: []string{"extra"}}}},
		Templates: []grammar.Template{
			{ID: "grab", Text: "grab <extra>"}, {ID: "home", Text: "shell home", When: []string{"shell"}},
			{ID: "open", Text: "open <app>"}}}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "user", Grammar: &user}, nil)
	builds := rec.builds
	runs := func(want ...string) {
		t.Helper()
		for _, text := range []string{"grab gizmo", "shell home", "open mail"} {
			ms := methods(c.heard(rec, text, false))
			if slices.Contains(ms, "phrase") != slices.Contains(want, text) || slices.Contains(ms, "rejected") == slices.Contains(want, text) {
				t.Errorf("%q: %v", text, ms)
			}
			var r protocol.ParseResult
			if c.ok("parse", protocol.ParseParams{Text: text}, &r); (r.Commands != nil) != slices.Contains(want, text) {
				t.Errorf("%q parsed as %+v", text, r.Commands)
			}
		}
	}
	tags := func(tags ...string) {
		t.Helper()
		c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "user", Tags: append([]string{}, tags...)}, nil)
	}
	runs("open mail")
	tags("extra", "shell")
	runs("open mail", "grab gizmo", "shell home")
	tags("shell")
	runs("open mail", "shell home")
	tags()
	runs("open mail")
	tags("extra")
	if rec.builds != builds {
		t.Errorf("switching built %d vocabularies", rec.builds-builds)
	}
	// They are kept across changes to the grammar.
	c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "user",
		Lists: map[string][]grammar.Entry{"app": grammar.Words("mail", "maps")}}, nil)
	runs("open mail", "grab gizmo")
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "user", Grammar: &user}, nil)
	runs("open mail", "grab gizmo")
}

func TestEveryTagOfAnAcceptedGrammarMayBeOn(t *testing.T) {
	c := newClient(t, &fakeRecognizer{built: map[string]bool{}})
	c.e.config.Limits.Tags = 6
	c.initialize(protocol.InitializeParams{})
	g := grammar.Grammar{Schema: 2, Templates: []grammar.Template{
		{ID: "open", Text: "open tab", When: []string{"a", "x", "y", "z"}}, {ID: "close", Text: "close tab", When: []string{"b"}}},
		Rules: map[string][]grammar.Alternative{"more": {{Text: "more", When: []string{"c"}}}}}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &g}, nil)
	c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "tabs", Tags: []string{"a", "x", "y", "z", "b", "c", "other"}}, nil)
	if r := c.request("updateGrammar", protocol.UpdateGrammarParams{Name: "tabs", Tags: strings.Fields("1 2 3 4 5 6 7")}); r.Error == nil {
		t.Error("more unknown tags than the limit were taken")
	}
	g.Templates = append(g.Templates, grammar.Template{ID: "new", Text: "new tab", When: []string{"a"}})
	if r := c.request("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &g}); r.Error == nil || !strings.Contains(r.Error.Message, "limits.tags") {
		t.Errorf("a grammar with more tags than the limit: %+v", r.Error)
	}
}

func TestSpeechIsRecognizedWithTheTagsOnNow(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	g := grammar.Grammar{Schema: 2, Templates: []grammar.Template{{ID: "open", Text: "open tab", When: []string{"a", "b"}}}}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &g}, nil)
	c.ok("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}}, nil)
	builds := rec.builds
	for _, on := range [][]string{{"a"}, {"b"}, {}} {
		c.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "tabs", Tags: on}, nil)
		c.heard(rec, "open tab", false)
		for name, got := range rec.tags {
			if !strings.HasSuffix(name, ":tabs") || !slices.Equal(got, on) {
				t.Errorf("%s has %q on, want %q", name, got, on)
			}
		}
		if len(rec.tags) != 1 {
			t.Errorf("tags on: %v", rec.tags)
		}
	}
	if rec.builds != builds {
		t.Error("tags built a vocabulary")
	}
}

func TestAGrammarGivenAtStartHasEveryTagOn(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, nil)
	c.e.caps.ParseOnly = false
	path := writeTemp(t, "grammar.json", `{"name": "git", "grammar": {"schema": 2,
		"templates": [{"id": "commit", "text": "commit <what>", "when": ["git"]}],
		"rules": {"what": [{"text": "this", "when": ["buffer"]}]}}}`)
	l := &loop{e: c.e, logger: discard, o: &options{vocab: path, input: "-"}}
	if !l.ready(loaded{rec: rec}) {
		t.Fatal(c.log.String())
	}
	defer l.stop()
	c.received()
	if got := hears(t, rec, "commit this", c)[0]; !slices.Equal(got, []string{"git:commit"}) {
		t.Errorf("ran %v", got)
	}
}

// deferring is a recognizer whose results finish off the audio path:
// finish makes one ready, as a decode ending.
type deferring struct {
	*fakeRecognizer
	done chan struct{}
}

func (d *deferring) Done() <-chan struct{} { return d.done }
func (d *deferring) Flush() []recognizer.Result {
	out := d.heard
	d.heard = nil
	return out
}

func (d *deferring) finish(r recognizer.Result) {
	d.heard = append(d.heard, r)
	d.done <- struct{}{}
}

// turn runs the engine's loop for a moment, taking what was decoded.
func (c *client) turn() []protocol.Message {
	select {
	case <-c.e.decoded():
		c.e.accept(nil)
	default:
	}
	return c.received()
}

func TestAPhraseDecodedWhileAnotherAwaitsItsAnswerWaitsForIt(t *testing.T) {
	rec := &deferring{&fakeRecognizer{built: map[string]bool{}}, make(chan struct{}, 1)}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.e.answerHold = time.Hour
	rec.finish(recognizer.Result{Text: "chuck air", Final: true, Seq: c.e.seq})
	first := c.turn()
	if len(first) != 1 || first[0].Method != "phrase" {
		t.Fatalf("the first: %+v", first)
	}
	rec.finish(recognizer.Result{Text: "take air", Final: true, Seq: c.e.seq})
	if got := c.turn(); len(got) != 0 {
		t.Fatalf("before the answer: %+v", got)
	}
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: first[0].ID, Result: json.RawMessage(`null`)})
	got := c.turn()
	if len(got) != 1 || params[protocol.Phrase](t, got[0]).Text != "take air" {
		t.Errorf("after the answer: %+v", got)
	}
}

func TestPhrasesDecodedTogetherWaitForTheFirstsAnswer(t *testing.T) {
	rec := &deferring{&fakeRecognizer{built: map[string]bool{}}, make(chan struct{}, 1)}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	c.e.answerHold = time.Hour
	rec.heard = []recognizer.Result{{Text: "chuck air", Final: true, Seq: c.e.seq}}
	rec.finish(recognizer.Result{Text: "take air", Final: true, Seq: c.e.seq})
	first := c.turn()
	if len(first) != 1 || params[protocol.Phrase](t, first[0]).Text != "chuck air" {
		t.Fatalf("before the answer: %+v", first)
	}
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: first[0].ID, Result: json.RawMessage(`null`)})
	got := c.received()
	if len(got) != 1 || params[protocol.Phrase](t, got[0]).Text != "take air" {
		t.Errorf("after the answer: %+v", got)
	}
}

func TestNamingARefusedGrammarSaysWhyItWasRefused(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}, poison: "poison"}
	c := newClient(t, rec)
	c.initialize(protocol.InitializeParams{})
	if r := c.request("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("poison")}); r.Error == nil {
		t.Fatal("a grammar the recognizer refused was taken")
	}
	want := `no grammar "apps": it was refused: grammar "apps": "poison" cannot be built`
	if r := c.request("setContext", protocol.SetContextParams{Grammars: []string{"apps"}}); r.Error == nil || r.Error.Message != want {
		t.Errorf("%+v, want %q", r.Error, want)
	}
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	if r := c.request("setContext", protocol.SetContextParams{Grammars: []string{"tabs"}}); r.Error == nil || strings.Contains(r.Error.Message, "refused") {
		t.Errorf("a grammar never sent: %+v", r.Error)
	}
}

func TestRefusalsAClientIsToldOfAreBoundedAsItsGrammarsAre(t *testing.T) {
	c := newClient(t, &fakeRecognizer{built: map[string]bool{}})
	c.e.config.Limits.Grammars = 2
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	for i := range 50 {
		c.request("setGrammar", protocol.SetGrammarParams{Name: fmt.Sprintf("apps%d", i), Grammar: appGrammar("mail")})
	}
	r := c.request("setContext", protocol.SetContextParams{Grammars: []string{"apps49"}})
	if r.Error == nil || !strings.Contains(r.Error.Message, "it was refused: over the limit of 2 grammars") {
		t.Errorf("the last refusal: %+v", r.Error)
	}
	if n := len(c.s.store.refused); n > 2 {
		t.Errorf("%d refusals kept for a client of 2 grammars", n)
	}
}

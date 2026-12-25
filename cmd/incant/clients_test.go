// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/recognizer"
)

// The reference client in Go: a made-up computer client, sending only
// the core schema, heard beside an Emacs-shaped client. Incant needs no
// edit for it.

// computerGrammar is the computer client's focused grammar: lists with
// JSON values, and a rule referring to the base's <number>.
const computerGrammar = `{
  "schema": 2,
  "templates": [
    {"id": "volume", "text": "volume <level>"},
    {"id": "minimize", "text": "minimize window"}
  ],
  "lists": {
    "app": [{"words": "browser", "value": "org.mozilla.firefox"},
            {"words": "terminal", "value": "org.gnome.Terminal"}]
  },
  "rules": {"level": ["<number>", {"text": "max", "id": "max"}]}
}`

// everywhereGrammar is heard whatever has focus. "macro stop" is
// Tome's too, and "find weather" Tome's lookup with free words.
const everywhereGrammar = `{
  "schema": 2,
  "uses": ["computer"],
  "templates": [
    {"id": "focus", "text": "focus <app>"},
    {"id": "stop-recording", "text": "macro stop"},
    {"id": "weather", "text": "find weather"}
  ]
}`

func coreGrammar(t *testing.T, text string) *grammar.Grammar {
	var g grammar.Grammar
	if err := json.Unmarshal([]byte(text), &g); err != nil {
		t.Fatal(err)
	}
	return &g
}

// referenceClients are an Emacs-shaped client, focused, and a computer
// client beside it, both answering phrases.
func referenceClients(t *testing.T) (emacs, computer *client, rec *fakeRecognizer) {
	rec = &fakeRecognizer{built: map[string]bool{}}
	emacs = newClient(t, rec)
	emacs.e.config.Approved = []string{"/usr/bin/computer"}
	emacs.initialize(protocol.InitializeParams{ClientName: "emacs"})
	emacs.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	computer = emacs.another("/usr/bin/computer")
	computer.initialize(protocol.InitializeParams{ClientName: "computer"})
	computer.ok("setGrammar", protocol.SetGrammarParams{Name: "computer", Grammar: coreGrammar(t, computerGrammar)}, nil)
	computer.ok("setGrammar", protocol.SetGrammarParams{Name: "everywhere", Grammar: coreGrammar(t, everywhereGrammar), Global: true}, nil)
	emacs.received()
	computer.received()
	return emacs, computer, rec
}

// phrases are the phrases among ms.
func phrases(t *testing.T, ms []protocol.Message) []protocol.Phrase {
	var out []protocol.Phrase
	for _, m := range ms {
		if m.Method == "phrase" {
			out = append(out, params[protocol.Phrase](t, m))
		}
	}
	return out
}

// hears says who gets text when heard: each client's phrases' words.
func hears(t *testing.T, rec *fakeRecognizer, text string, clients ...*client) [][]string {
	t.Helper()
	clients[0].say(rec, text)
	out := make([][]string, len(clients))
	for i, c := range clients {
		for _, m := range c.received() {
			if m.Method != "phrase" {
				continue
			}
			ph := params[protocol.Phrase](t, m)
			for _, sp := range ph.Commands {
				out[i] = append(out[i], sp.Command.Grammar+":"+sp.Command.ID)
			}
			if m.ID != nil {
				c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: m.ID, Result: json.RawMessage(`{}`)})
			}
		}
	}
	return out
}

func TestEachCommandGoesToTheClientWhoseGrammarItMatched(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	for _, tc := range []struct {
		said            string
		emacs, computer []string
	}{
		{"chuck air", []string{"awake:"}, nil},
		{"focus browser", nil, []string{"everywhere:focus"}},
		// Focused, Emacs's grammars are heard and the computer's are not.
		{"volume five", nil, nil},
		// Free words lose to none, whoever has focus.
		{"find weather", nil, []string{"everywhere:weather"}},
		// Tied, the focused client's wins.
		{"macro stop", []string{"awake:"}, nil},
	} {
		got := hears(t, rec, tc.said, emacs, computer)
		if !slices.Equal(ids(got[0]), tc.emacs) || !slices.Equal(got[1], tc.computer) {
			t.Errorf("%q: emacs got %v, the computer %v", tc.said, got[0], got[1])
		}
	}

	computer.ok("set", protocol.SetParams{Focused: ptr(true)}, nil)
	if s := lastState(t, emacs); fmt.Sprint(s.Changed) != "[focused]" || s.Focused {
		t.Errorf("emacs, the computer focused: %+v", s)
	}
	for _, tc := range []struct {
		said            string
		emacs, computer []string
	}{
		{"volume five", nil, []string{"computer:volume"}},
		{"volume max", nil, []string{"computer:volume"}},
		{"chuck air", nil, nil},
		{"macro stop", nil, []string{"everywhere:stop-recording"}},
	} {
		got := hears(t, rec, tc.said, emacs, computer)
		if !slices.Equal(ids(got[0]), tc.emacs) || !slices.Equal(got[1], tc.computer) {
			t.Errorf("the computer focused, %q: emacs got %v, the computer %v", tc.said, got[0], got[1])
		}
	}
	emacs.ok("set", protocol.SetParams{Focused: ptr(true)}, nil)
	if got := hears(t, rec, "chuck air", emacs, computer); len(got[0]) != 1 {
		t.Errorf("emacs focused again: %v", got)
	}
}

// ids keeps the grammar of Tome's commands, whose ids are its own.
func ids(got []string) []string {
	var out []string
	for _, g := range got {
		if strings.HasPrefix(g, "awake:") {
			g = "awake:"
		}
		out = append(out, g)
	}
	return out
}

func lastState(t *testing.T, c *client) protocol.State {
	var s protocol.State
	for _, m := range c.received() {
		if m.Method == "state" {
			s = params[protocol.State](t, m)
		}
	}
	return s
}

func TestACommandsValuesAreItsClients(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	computer.ok("set", protocol.SetParams{Focused: ptr(true)}, nil)
	emacs.say(rec, "focus terminal")
	got := phrases(t, computer.backlogged())
	if len(got) != 1 {
		t.Fatalf("phrases %+v", got)
	}
	computer.answer(0)
	c := got[0].Commands[0].Command
	if c.Grammar != "everywhere" || c.ID != "focus" || c.Values["app"] != "org.gnome.Terminal" {
		t.Errorf("focus terminal: %+v", c)
	}
	computer.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "computer",
		Lists: map[string][]grammar.Entry{"app": {{Words: "mail", Value: json.RawMessage(`"org.gnome.Evolution"`)}}}}, nil)
	if got := hears(t, rec, "focus mail", emacs, computer); !slices.Equal(got[1], []string{"everywhere:focus"}) {
		t.Errorf("focus mail, a list entry added: %v", got)
	}
}

func TestAChainAcrossClientsGoesARunAtATimeInOrder(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.say(rec, "chuck air then focus browser then take bomb")
	// The fixture Emacs keeps the hats it resolved its first run with,
	// by chain id.
	snapshots := map[int64]string{}
	first := phrases(t, emacs.backlogged())
	if len(first) != 1 || first[0].Place != 0 || len(first[0].Commands) != 1 {
		t.Fatalf("emacs's first run: %+v", first)
	}
	snapshots[first[0].Chain] = "hats at chuck air"
	if got := computer.received(); len(phrases(t, got)) != 0 {
		t.Fatalf("the computer's run came before emacs answered: %v", methods(got))
	}
	emacs.answer(0)
	second := phrases(t, computer.backlogged())
	if len(second) != 1 || second[0].Chain != first[0].Chain || second[0].Place != 1 || second[0].Runs != 3 || second[0].Text != "focus browser" {
		t.Fatalf("the computer's run: %+v", second)
	}
	if len(phrases(t, emacs.backlogged())) != 0 {
		t.Fatal("emacs's second run came before the computer answered")
	}
	computer.answer(0)
	third := phrases(t, emacs.backlogged())
	if len(third) != 1 || third[0].Place != 2 || third[0].Commands[0].Words != "take bomb" {
		t.Fatalf("emacs's second run: %+v", third)
	}
	if snapshots[third[0].Chain] == "" {
		t.Error("emacs's second run is of another chain than its first")
	}
	emacs.answer(0)
}

func TestARefusedRunStopsTheRestOfItsChain(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.say(rec, "chuck air then focus browser")
	if len(phrases(t, emacs.backlogged())) != 1 {
		t.Fatal("emacs got no run")
	}
	emacs.refuse(0)
	if got := phrases(t, computer.received()); len(got) != 0 {
		t.Errorf("the computer got its run after emacs refused: %+v", got)
	}
}

func TestSleepIsEveryClients(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	computer.ok("set", protocol.SetParams{Asleep: ptr(true)}, nil)
	if s := lastState(t, emacs); !s.Asleep {
		t.Errorf("emacs was not told: %+v", s)
	}
	if got := hears(t, rec, "focus browser", emacs, computer); len(got[0])+len(got[1]) != 0 {
		t.Errorf("asleep, heard %v", got)
	}
	hears(t, rec, "wake up", emacs, computer)
	if got := hears(t, rec, "focus browser", emacs, computer); len(got[1]) != 1 {
		t.Errorf("awake, heard %v", got)
	}
}

func TestBothClientsAreWarnedOfAPhraseOnlyTheirOrderDecides(t *testing.T) {
	emacs, computer, _ := referenceClients(t)
	select {
	case r := <-emacs.e.overlapsFound:
		emacs.e.warnOverlaps(r)
	case <-time.After(time.Minute):
		t.Fatal("no overlaps found")
	}
	// Each is named only its own template, and the other client.
	for _, tc := range []struct {
		c            *client
		own, other   string
		otherGrammar string
	}{{emacs, "awake", "computer", "everywhere"}, {computer, "stop-recording", "emacs", "awake"}} {
		warned := overlapWarnings(t, tc.c)
		if len(warned) != 1 || !strings.Contains(warned[0], `"macro stop"`) || !strings.Contains(warned[0], tc.own) ||
			!strings.Contains(warned[0], `"`+tc.other+`"`) || strings.Contains(warned[0], `"`+tc.otherGrammar+`"`) {
			t.Errorf("%s was warned %q, want only of macro stop and its own template", tc.c.s.name, warned)
		}
	}
	// Heard again, as after a list change and back, it warns no one.
	emacs.e.overlapsSeen = map[string]bool{}
	emacs.e.heardChanged()
	emacs.e.listened = ""
	emacs.e.heardChanged()
	select {
	case r := <-emacs.e.overlapsFound:
		emacs.e.warnOverlaps(r)
	case <-time.After(time.Minute):
		t.Fatal("not searched again")
	}
	if got := append(overlapWarnings(t, emacs), overlapWarnings(t, computer)...); len(got) != 0 {
		t.Errorf("warned again: %q", got)
	}
}

func overlapWarnings(t *testing.T, c *client) []string {
	var warned []string
	for _, m := range c.received() {
		if l := params[protocol.Log](t, m); m.Method == "log" && l.Code == "overlap" {
			warned = append(warned, l.Message)
		}
	}
	return warned
}

func TestAGrammarOverALimitIsRefusedNamingIt(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.e.config.Limits.Templates = 2
	r := computer.request("setGrammar", protocol.SetGrammarParams{Name: "big", Grammar: coreGrammar(t, everywhereGrammar)})
	if r.Error == nil || !strings.Contains(r.Error.Message, "limits.templates") {
		t.Errorf("over the limit: %+v", r.Error)
	}
	if got := hears(t, rec, "chuck air", emacs, computer); len(got[0]) != 1 {
		t.Errorf("emacs's phrases stopped: %v", got)
	}
}

func TestAClientCannotNameAnothersGrammar(t *testing.T) {
	_, computer, _ := referenceClients(t)
	if r := computer.request("setContext", protocol.SetContextParams{Grammars: []string{"awake"}}); r.Error == nil {
		t.Error("the computer listened with emacs's grammar")
	}
	if r := computer.request("updateGrammar", protocol.UpdateGrammarParams{Name: "awake", Tags: []string{}}); r.Error == nil {
		t.Error("the computer switched tags of emacs's grammar")
	}
}

// say has the engine hear text, the clients reading what it sent later.
func (c *client) say(rec *fakeRecognizer, text string) {
	rec.heard = []recognizer.Result{{Text: text, Final: true, Seq: c.e.seq}}
	c.e.audio(make([]float32, 160))
}

// backlogged are the messages c got, read once.
func (c *client) backlogged() []protocol.Message {
	got := c.received()
	c.unanswered = nil
	for _, m := range got {
		if m.Method == "phrase" && m.ID != nil {
			c.unanswered = append(c.unanswered, m.ID)
		}
	}
	return got
}

func (c *client) answer(i int) {
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: c.unanswered[i], Result: json.RawMessage(`{}`)})
}

func (c *client) refuse(i int) {
	c.e.handle(c.s, protocol.Message{JSONRPC: "2.0", ID: c.unanswered[i], Error: &protocol.Error{Code: 1, Message: "no"}})
}

// The reference client in Python, beside the schema, parses through
// `incant stdio -parse-only` as it would through the daemon.
func TestThePythonReferenceClientSpeaksTheProtocol(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "schema", "core-conformance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var conformance struct{ Grammar json.RawMessage }
	if err := json.Unmarshal(data, &conformance); err != nil {
		t.Fatal(err)
	}
	g := filepath.Join(t.TempDir(), "grammar.json")
	if err := os.WriteFile(g, conformance.Grammar, 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, filepath.Join("..", "..", "schema", "clients", "incant_client.py"), g,
		"--parse", "focus browser", "--", exe, "stdio", "-parse-only")
	cmd.Env = append(os.Environ(), "INCANT_TEST_MAIN=1", "INCANT_CONFIG_DIR="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var r protocol.ParseResult
	if err := json.Unmarshal(out, &r); err != nil || len(r.Commands) != 1 || r.Commands[0].Command.ID != "focus" {
		t.Errorf("focus browser: %s (%v)", out, err)
	}
}

func TestOnlyTheClientReadingASecretHearsItRejected(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.ok("set", protocol.SetParams{Sensitive: ptr(true)}, nil)
	emacs.received()
	computer.received()
	emacs.say(rec, "hunter two zebra")
	for _, tc := range []struct {
		c    *client
		text string
	}{{emacs, "hunter two zebra"}, {computer, ""}} {
		var got []string
		for _, m := range tc.c.received() {
			if m.Method == "rejected" {
				got = append(got, params[protocol.Rejected](t, m).Text)
			}
		}
		if !slices.Equal(got, []string{tc.text}) {
			t.Errorf("%s got rejected %q, want %q", tc.c.s.name, got, tc.text)
		}
	}
}

func TestAnUnapprovedClientCannotTakeFocus(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	stranger := emacs.another("/usr/bin/stranger")
	stranger.initialize(protocol.InitializeParams{ClientName: "stranger"})
	stranger.ok("setGrammar", protocol.SetGrammarParams{Name: "mine", Grammar: coreGrammar(t, computerGrammar)}, nil)
	computer.ok("set", protocol.SetParams{Focused: ptr(true)}, nil)
	stranger.ok("set", protocol.SetParams{Focused: ptr(true)}, nil)
	if got := hears(t, rec, "volume five", emacs, computer); len(got[1]) != 1 {
		t.Errorf("the computer lost focus to an unapproved client: %v", got)
	}
}

func TestAClientsBaseChangeEndsWhenItLeaves(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.ok("setBase", protocol.SetBaseParams{Change: grammar.BaseChange{Rename: map[string]string{"five": "fiver"}}}, nil)
	emacs.e.left(emacs.s)
	computer.settle()
	if got := hears(t, rec, "volume five", computer); !slices.Equal(got[0], []string{"computer:volume"}) {
		t.Errorf("emacs's renamed base outlived it: %v", got)
	}
}

func TestAChainsRunWaitsForAnEarlierUtterancesRunToItsClient(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.e.answerHold = time.Millisecond
	emacs.say(rec, "chuck air then focus browser")
	emacs.backlogged()
	time.Sleep(5 * time.Millisecond)
	emacs.say(rec, "focus terminal")
	if got := phrases(t, computer.backlogged()); len(got) != 0 {
		t.Fatalf("the later utterance's run came first: %+v", got)
	}
	emacs.answer(0)
	var got []string
	for _, ph := range phrases(t, computer.received()) {
		got = append(got, ph.Text)
	}
	if !slices.Equal(got, []string{"focus browser", "focus terminal"}) {
		t.Errorf("the computer got %q", got)
	}
}

func TestOneClientsPromptHoldsNoSpeechOnceAnotherAnswers(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.e.answerHold = time.Millisecond
	emacs.say(rec, "chuck air") // its command waits on the user
	if got := phrases(t, emacs.backlogged()); len(got) != 1 {
		t.Fatalf("emacs got %+v", got)
	}
	time.Sleep(5 * time.Millisecond)
	emacs.e.answerHold = time.Hour
	emacs.say(rec, "focus browser")
	if got := phrases(t, computer.backlogged()); len(got) != 1 {
		t.Fatalf("the computer got %+v", got)
	}
	emacs.say(rec, "focus terminal")
	if got := phrases(t, computer.received()); len(got) != 0 {
		t.Fatalf("before the answer: %+v", got)
	}
	computer.answer(0)
	if got := phrases(t, computer.received()); len(got) != 1 || got[0].Text != "focus terminal" {
		t.Errorf("after the answer: %+v", got)
	}
}

func TestSpeechWaitsForEachRunOfAChain(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.e.answerHold = time.Hour
	emacs.say(rec, "chuck air then focus browser")
	emacs.backlogged()
	emacs.say(rec, "focus terminal")
	emacs.answer(0)
	if got := phrases(t, computer.backlogged()); len(got) != 1 || got[0].Text != "focus browser" {
		t.Fatalf("the chain's second run: %+v", got)
	}
	computer.answer(0)
	if got := phrases(t, computer.received()); len(got) != 1 || got[0].Text != "focus terminal" {
		t.Errorf("after the chain: %+v", got)
	}
}

func TestALateRunOfAnEarlierChainEndsNoWaitForALaterPhrase(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.e.answerHold = time.Millisecond
	emacs.say(rec, "chuck air then focus browser")
	time.Sleep(5 * time.Millisecond)
	emacs.e.answerHold = time.Hour
	emacs.say(rec, "take air")
	if got := phrases(t, emacs.backlogged()); len(got) != 2 {
		t.Fatalf("emacs got %+v", got)
	}
	emacs.answer(0)
	if got := phrases(t, computer.backlogged()); len(got) != 1 || got[0].Text != "focus browser" {
		t.Fatalf("the chain's second run: %+v", got)
	}
	computer.answer(0)
	emacs.say(rec, "chuck air")
	if got := phrases(t, emacs.received()); len(got) != 0 {
		t.Fatalf("before the answer to the later phrase: %+v", got)
	}
	emacs.answer(1)
	if got := phrases(t, emacs.received()); len(got) != 1 || got[0].Text != "chuck air" {
		t.Errorf("after it: %+v", got)
	}
}

func TestSpeechWaitsNoLongerForAClientThatLeft(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.e.answerHold = time.Hour
	emacs.say(rec, "chuck air")
	emacs.e.left(emacs.s)
	computer.settle()
	computer.received()
	computer.say(rec, "focus terminal")
	if got := phrases(t, computer.received()); len(got) != 1 {
		t.Errorf("after emacs left, the computer got %+v", got)
	}
}

func TestLimitsAndGlobalOrderAreReadAgainWithoutARestart(t *testing.T) {
	emacs, computer, _ := referenceClients(t)
	c := emacs.e.config
	c.Limits.Templates = 2
	emacs.e.configChanged(c)
	r := computer.request("setGrammar", protocol.SetGrammarParams{Name: "big", Grammar: coreGrammar(t, everywhereGrammar)})
	if r.Error == nil || !strings.Contains(r.Error.Message, "limits.templates") {
		t.Errorf("the limit read again: %+v", r.Error)
	}
}

func TestAClientConnectingAfterAnotherHungCanWakeIncant(t *testing.T) {
	rec := &fakeRecognizer{built: map[string]bool{}}
	emacs := newClient(t, rec)
	emacs.e.hungAfter = time.Millisecond
	emacs.e.config.Approved = []string{"/usr/bin/computer"}
	emacs.initialize(protocol.InitializeParams{ClientName: "emacs"})
	emacs.ok("setGrammar", protocol.SetGrammarParams{Name: "awake", Grammar: ptr(awake(t))}, nil)
	emacs.heard(rec, "chuck air", false)
	time.Sleep(5 * time.Millisecond)
	emacs.e.checkHung()
	if !emacs.e.asleep {
		t.Fatal("a hung owner left Incant awake")
	}
	computer := emacs.another("/usr/bin/computer")
	computer.initialize(protocol.InitializeParams{ClientName: "computer"})
	computer.ok("setGrammar", protocol.SetGrammarParams{Name: "computer", Grammar: coreGrammar(t, computerGrammar)}, nil)
	computer.ok("setGrammar", protocol.SetGrammarParams{Name: "everywhere", Grammar: coreGrammar(t, everywhereGrammar), Global: true}, nil)
	hears(t, rec, "wake up", computer)
	if got := hears(t, rec, "focus browser", computer); len(got[0]) != 1 {
		t.Errorf("the computer client could not wake Incant: %v", got)
	}
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestARunThatCannotBeSentDropsTheRestOfItsChain(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	computer.s.conn = protocol.NewConn(strings.NewReader(""), brokenPipe{})
	emacs.say(rec, "focus browser then chuck air")
	if got := phrases(t, emacs.received()); len(got) != 0 {
		t.Errorf("emacs ran the rest of a chain whose first run was never sent: %+v", got)
	}
}

func TestGlobalOrderIsReadAgainWithAnApproval(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.e.config.Approved = append(emacs.e.config.Approved, "/usr/bin/other")
	other := emacs.another("/usr/bin/other")
	other.initialize(protocol.InitializeParams{ClientName: "other"})
	other.ok("setGrammar", protocol.SetGrammarParams{Name: "weather", Global: true,
		Grammar: coreGrammar(t, `{"schema": 2, "templates": [{"id": "forecast", "text": "find weather"}]}`)}, nil)
	if got := hears(t, rec, "find weather", computer, other); len(got[0]) != 1 {
		t.Fatalf("by name, the computer's should win: %v", got)
	}
	c := emacs.e.config
	c.Approved = append(slices.Clone(c.Approved), "/usr/bin/absent")
	c.GlobalOrder = []string{"other"}
	emacs.e.configChanged(c)
	emacs.settle()
	if got := hears(t, rec, "find weather", computer, other); len(got[1]) != 1 {
		t.Errorf("the order read again: %v", got)
	}
}

func TestOneOverlapSearchRunsAtATime(t *testing.T) {
	emacs, computer, _ := referenceClients(t)
	start := time.Now()
	computer.ok("updateGrammar", protocol.UpdateGrammarParams{Name: "computer",
		Lists: map[string][]grammar.Entry{"app": grammar.Words("browser", "terminal", "mail")}}, nil)
	first := <-emacs.e.overlapsFound
	took := time.Since(start)
	select {
	case <-emacs.e.overlapsFound:
		t.Fatal("a second search ran beside the first")
	case <-time.After(took):
	}
	emacs.e.warnOverlaps(first)
	select {
	case <-emacs.e.overlapsFound:
	case <-time.After(time.Minute):
		t.Fatal("the vocabulary heard meanwhile was never searched")
	}
}

func TestAClientIsToldWhenFocusComesToItByAnotherLeaving(t *testing.T) {
	emacs, computer, _ := referenceClients(t)
	emacs.e.left(emacs.s)
	computer.settle()
	if s := lastState(t, computer); fmt.Sprint(s.Changed) != "[focused]" || !s.Focused {
		t.Errorf("the computer, emacs gone: %+v", s)
	}
}

func TestAClientIsToldWhenFocusComesToItByAnothersRevoking(t *testing.T) {
	emacs, computer, _ := referenceClients(t)
	computer.ok("set", protocol.SetParams{Focused: ptr(true)}, nil)
	emacs.received()
	c := emacs.e.config
	c.Approved = nil
	emacs.e.configChanged(c)
	emacs.settle()
	if s := lastState(t, emacs); fmt.Sprint(s.Changed) != "[focused]" || !s.Focused {
		t.Errorf("emacs, the computer revoked: %+v", s)
	}
}

func TestACommandOfAForgottenClientGoesToNoOther(t *testing.T) {
	emacs, _, _ := referenceClients(t)
	// Heard as a client's "awake", the client forgotten before it is sent.
	emacs.e.sendPhrase(protocol.Phrase{Text: "chuck air", Commands: []grammar.Spoken{
		{Words: "chuck air", Command: grammar.Command{ID: "chuck", Grammar: "99:awake"}}}})
	if got := phrases(t, emacs.received()); len(got) != 0 {
		t.Errorf("emacs got another client's command: %+v", got)
	}
}

func TestOnlyTheClientReadingASecretHearsItsPartials(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.ok("set", protocol.SetParams{Sensitive: ptr(true)}, nil)
	emacs.received()
	computer.received()
	rec.heard = []recognizer.Result{{Text: "hunter two", Seq: emacs.e.seq}}
	emacs.e.audio(make([]float32, 160))
	for _, tc := range []struct {
		c    *client
		want int
	}{{emacs, 1}, {computer, 0}} {
		n := 0
		for _, m := range tc.c.received() {
			if m.Method == "partial" {
				n++
			}
		}
		if n != tc.want {
			t.Errorf("%s got %d partials, want %d", tc.c.s.name, n, tc.want)
		}
	}
}

func TestAnEmptyBaseChangeKeepsAnotherClients(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	computer.ok("setBase", protocol.SetBaseParams{Change: grammar.BaseChange{Rename: map[string]string{"five": "fiver"}}}, nil)
	computer.ok("set", protocol.SetParams{Focused: ptr(true)}, nil)
	emacs.ok("setBase", protocol.SetBaseParams{}, nil)
	computer.settle()
	if got := hears(t, rec, "volume fiver", emacs, computer); !slices.Equal(got[1], []string{"computer:volume"}) {
		t.Errorf("emacs's empty change undid the computer's: %v", got)
	}
}

// hangEmacs leaves emacs with a phrase it never answers, past hungAfter.
func hangEmacs(t *testing.T, emacs *client, rec *fakeRecognizer) {
	emacs.e.hungAfter = time.Millisecond
	emacs.say(rec, "chuck air")
	emacs.received()
	time.Sleep(5 * time.Millisecond)
	emacs.e.checkHung()
}

func TestAnotherClientLeavingKeepsIncantAsleepForAHungOne(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.e.left(computer.s)
	emacs.settle()
	hangEmacs(t, emacs, rec)
	other := emacs.another("/usr/bin/computer")
	other.initialize(protocol.InitializeParams{ClientName: "computer"})
	emacs.e.left(other.s)
	if !emacs.e.asleep {
		t.Error("a client leaving woke Incant while emacs is still hung")
	}
}

func TestTheLastAnsweringClientLeavingPutsIncantToSleepForAHungOne(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	hangEmacs(t, emacs, rec)
	if emacs.e.asleep {
		t.Fatal("asleep while the computer client answers")
	}
	emacs.e.left(computer.s)
	if !emacs.e.asleep {
		t.Error("awake with only a hung client")
	}
}

func TestWhileOneClientReadsASecretNoOtherGetsACommand(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	emacs.ok("set", protocol.SetParams{Sensitive: ptr(true)}, nil)
	if got := hears(t, rec, "focus browser", emacs, computer); len(got[1]) != 0 {
		t.Errorf("the computer got a command said during emacs's password: %v", got)
	}
	emacs.ok("set", protocol.SetParams{Sensitive: ptr(false)}, nil)
	if got := hears(t, rec, "focus browser", emacs, computer); len(got[1]) != 1 {
		t.Errorf("the password over, the computer got %v", got)
	}
}

// failedBuild makes the computer's grammar "bad", with the word
// "poison", fail to build once the editor leaves, and returns the logs
// the computer and an observer got.
func failedBuild(t *testing.T, quiet bool) (computerLogs, observerLogs []string) {
	emacs, computer, rec := referenceClients(t)
	rec.poison, rec.quiet = "poison", quiet
	observer := emacs.another("")
	observer.initialize(protocol.InitializeParams{ClientName: "watch", Role: protocol.Observer})
	computer.ok("setGrammar", protocol.SetGrammarParams{Name: "bad", Grammar: appGrammar("poison")}, nil)
	computer.ok("setContext", protocol.SetContextParams{Grammars: []string{"bad"}}, nil)
	emacs.e.left(emacs.s)
	computer.settle()
	logs := func(c *client) []string {
		var out []string
		for _, m := range c.received() {
			if m.Method == "log" {
				out = append(out, params[protocol.Log](t, m).Message)
			}
		}
		return out
	}
	return logs(computer), logs(observer)
}

func TestAGrammarThatCannotBeBuiltIsNamedOnlyToItsClient(t *testing.T) {
	computer, observer := failedBuild(t, false)
	if len(computer) != 1 || !strings.HasPrefix(computer[0], `grammar "bad": `) {
		t.Errorf("its client was told %q", computer)
	}
	if len(observer) != 1 || strings.Contains(observer[0], "bad") || strings.Contains(observer[0], "poison") {
		t.Errorf("the observer was told %q", observer)
	}
}

func TestABuildErrorNamingNoGrammarReachesAClientHeardAlone(t *testing.T) {
	computer, observer := failedBuild(t, true)
	if len(computer) != 1 || !strings.Contains(computer[0], "poison") {
		t.Errorf("its client was told %q", computer)
	}
	if len(observer) != 1 || strings.Contains(observer[0], "poison") {
		t.Errorf("the observer was told %q", observer)
	}
}

func TestABuildErrorNamingNoGrammarQuotesNoOtherClientsWords(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	rec.poison, rec.quiet = "poison", true
	r := computer.request("setGrammar", protocol.SetGrammarParams{Name: "bad", Grammar: appGrammar("poison"), Global: true})
	computer.settle()
	for _, m := range append(emacs.received(), computer.received()...) {
		if strings.Contains(string(m.Params)+fmt.Sprint(m.Error), "poison") {
			t.Errorf("told %s %s %v", m.Method, m.Params, m.Error)
		}
	}
	if r.Error != nil && strings.Contains(r.Error.Message, "poison") {
		t.Errorf("its reply: %v", r.Error)
	}
	if !strings.Contains(computer.log.String(), `"poison" cannot be built`) {
		t.Errorf("Incant's log does not say why: %s", computer.log)
	}
}

func TestAnErrorNamesAGrammarAsTheClientSentIt(t *testing.T) {
	emacs, computer, _ := referenceClients(t)
	for _, c := range []*client{emacs, computer} {
		for _, name := range []string{"missing", "1:awake", "2:computer"} {
			for _, r := range []protocol.Message{
				c.request("setContext", protocol.SetContextParams{Grammars: []string{name}}),
				c.request("parse", protocol.ParseParams{Text: "chuck air", Grammars: []string{name}}),
			} {
				if r.Error == nil || !strings.Contains(r.Error.Message, strconv.Quote(name)) {
					t.Errorf("%q: %+v", name, r.Error)
				}
			}
		}
	}
}

func TestAListEntryTheModelCannotSpellIsWarnedOfOnceToItsClientAlone(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	rec.unspelled = []string{"café", "x11"}
	computer.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("café", "mail"), Global: true}, nil)
	want := []string{`grammar "apps": list "app": entries left out, never heard: "café": the model cannot spell it`}
	if got := logsOf(t, computer, "unspellable"); !slices.Equal(got, want) {
		t.Errorf("the grammar's client was told %q, want %q", got, want)
	}
	if got := logsOf(t, emacs, "unspellable"); got != nil {
		t.Errorf("another client was told %q", got)
	}
	computer.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("café", "chat"), Global: true}, nil)
	if got := logsOf(t, computer, "unspellable"); got != nil {
		t.Errorf("told again: %q", got)
	}
	computer.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("café", "x11", "chat"), Global: true}, nil)
	want = []string{`grammar "apps": list "app": entries left out, never heard: "x11": the model cannot spell it`}
	if got := logsOf(t, computer, "unspellable"); !slices.Equal(got, want) {
		t.Errorf("told of another entry %q, want only it, %q", got, want)
	}
}

func TestAClientConnectingAgainIsWarnedAgainOfAnEntryTheModelCannotSpell(t *testing.T) {
	emacs, computer, rec := referenceClients(t)
	rec.unspelled = []string{"café", "x11"}
	computer.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("café", "mail"), Global: true}, nil)
	computer.received()
	emacs.e.left(computer.s)
	emacs.settle()
	again := emacs.another("/usr/bin/computer")
	again.initialize(protocol.InitializeParams{ClientName: "computer"})
	again.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("café", "mail"), Global: true}, nil)
	want := []string{`grammar "apps": list "app": entries left out, never heard: "café": the model cannot spell it`}
	if got := logsOf(t, again, "unspellable"); !slices.Equal(got, want) {
		t.Errorf("told %q, want %q", got, want)
	}
}

func logsOf(t *testing.T, c *client, code string) []string {
	var out []string
	for _, m := range c.received() {
		if l := params[protocol.Log](t, m); m.Method == "log" && l.Code == code {
			out = append(out, l.Message)
		}
	}
	return out
}

package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"voxmacs/helper/internal/grammar"
)

func frame(body string) string {
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
}

// A setGrammar request as Emacs writes it, then a malformed message,
// then a notification with another header before its length.
func TestReadsFramedMessages(t *testing.T) {
	setGrammar := `{"jsonrpc":"2.0","id":3,"method":"setGrammar","params":{"name":"awake","hash":"h",` +
		`"grammar":{"schema":1,"lists":{"hat":["air",{"words":"bomb","value":"b"}]},` +
		`"templates":[{"id":"chuck <hat>","text":"chuck <hat>","chain":"end"}]}}}`
	in := frame(setGrammar) + frame("{not json") +
		"Content-Type: application/vscode-jsonrpc; charset=utf-8\r\ncontent-length: 35\r\n\r\n" +
		`{"jsonrpc":"2.0","method":"unmute"}`
	c := NewConn(strings.NewReader(in), nil)
	m, err := c.Read()
	if err != nil || !m.IsRequest() || m.Method != "setGrammar" || string(m.ID) != "3" {
		t.Fatalf("setGrammar: %+v, %v", m, err)
	}
	var p SetGrammarParams
	if err := json.Unmarshal(m.Params, &p); err != nil {
		t.Fatal(err)
	}
	if p.Name != "awake" || p.Hash != "h" || p.Grammar.Lists["hat"][1].Words != "bomb" || p.Grammar.Templates[0].Chain != grammar.ChainEnd {
		t.Errorf("params: %+v", p)
	}
	var perr *Error
	if _, err := c.Read(); !errors.As(err, &perr) || perr.Code != ParseError {
		t.Errorf("malformed: %v", err)
	}
	if m, err := c.Read(); err != nil || !m.IsNotification() || m.Method != "unmute" {
		t.Errorf("after it: %+v, %v", m, err)
	}
	if _, err := c.Read(); err == nil {
		t.Error("read past the end")
	}
}

func TestWritesWhatItReads(t *testing.T) {
	var buf bytes.Buffer
	c := NewConn(&buf, &buf)
	id, err := c.Request("phrase", Phrase{Text: "chuck air", Commands: []grammar.Spoken{}})
	if err != nil {
		t.Fatal(err)
	}
	c.Notify("state", State{Listening: "asleep", Changed: "asleep"})
	c.Reply(json.RawMessage(`"x"`), nil, nil)
	c.Reply(json.RawMessage(`7`), nil, Errorf("no hat %s", "air"))
	var got []Message
	for {
		m, err := c.Read()
		if err != nil {
			break
		}
		got = append(got, m)
	}
	if len(got) != 4 {
		t.Fatalf("read %d messages", len(got))
	}
	if string(got[0].ID) != fmt.Sprint(id) || got[0].Method != "phrase" || got[0].JSONRPC != "2.0" {
		t.Errorf("request: %+v", got[0])
	}
	if !got[1].IsNotification() {
		t.Errorf("notification: %+v", got[1])
	}
	if string(got[2].Result) != "null" || got[2].Error != nil {
		t.Errorf("a reply with no result must say null: %+v", got[2])
	}
	if got[3].Error == nil || got[3].Error.Code != Failed || got[3].Error.Message != "no hat air" {
		t.Errorf("error reply: %+v", got[3])
	}
}

// writes keeps each Write apart.
type writes [][]byte

func (w *writes) Write(p []byte) (int, error) {
	*w = append(*w, bytes.Clone(p))
	return len(p), nil
}

func TestEachWriteIsAWholeMessage(t *testing.T) {
	var w writes
	c := NewConn(nil, &w)
	c.Notify("state", State{Listening: "awake"})
	c.Request("phrase", Phrase{Text: "chuck air"})
	if len(w) != 2 {
		t.Fatalf("%d writes for 2 messages", len(w))
	}
	for _, p := range w {
		if m, err := NewConn(bytes.NewReader(p), nil).Read(); err != nil || m.Method == "" {
			t.Errorf("write %q: %+v, %v", p, m, err)
		}
	}
}

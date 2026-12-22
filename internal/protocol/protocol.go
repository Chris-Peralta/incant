// Package protocol is the engine's protocol with its clients: JSON-RPC
// 2.0 messages framed by Content-Length headers, as LSP's. Each
// method's params and result are the types below; schema/'s
// protocol.md describes them.
package protocol

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
	"sync"

	"github.com/Chris-Peralta/incant/grammar"
)

// Version is the protocol's, versioned apart from the grammar schema.
const Version = 6

// Message is any JSON-RPC message: a request (ID and Method), a
// notification (Method alone) or a reply (ID, and Result or Error).
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

func (m Message) IsRequest() bool      { return m.Method != "" && m.ID != nil }
func (m Message) IsNotification() bool { return m.Method != "" && m.ID == nil }

// Error is a JSON-RPC error.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
	// Grammars, when set, are the grammars Message came from, named as
	// the engine names every client's at once: each client must read it
	// in its own names.
	Grammars []string `json:"-"`
}

func (e *Error) Error() string { return e.Message }

// JSON-RPC's error codes, and the engine's own.
const (
	ParseError     = -32700
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
	// NotInitialized answers a request before initialize: LSP's
	// ServerNotInitialized.
	NotInitialized = -32002
	// TakenBack refuses a change taken back with an earlier one whose
	// build failed: it was not built itself, and may be sent again.
	TakenBack = -32003
	// Unsupported refuses an initialize whose versions the engine does
	// not speak.
	Unsupported = -32004
	// Failed is a request the engine understood and could not do: a
	// grammar it refuses, a microphone it cannot open.
	Failed = -32000
)

// Errorf is a Failed error.
func Errorf(format string, args ...any) *Error {
	return &Error{Code: Failed, Message: fmt.Sprintf(format, args...)}
}

// Conn reads and writes framed messages. Writes may come from any
// goroutine.
type Conn struct {
	r  *bufio.Reader
	mu sync.Mutex
	w  io.Writer
	id int64
}

func NewConn(r io.Reader, w io.Writer) *Conn {
	return &Conn{r: bufio.NewReaderSize(r, 1<<16), w: w}
}

// Read is the next message. A message that is not JSON comes back as a
// *Error with ParseError, and the connection can still be read; any
// other error ends it.
func (c *Conn) Read() (Message, error) {
	headers, err := textproto.NewReader(c.r).ReadMIMEHeader()
	if err != nil {
		return Message{}, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(headers.Get("Content-Length")))
	if err != nil || n < 0 {
		return Message{}, fmt.Errorf("bad Content-Length %q", headers.Get("Content-Length"))
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(c.r, body); err != nil {
		return Message{}, err
	}
	var m Message
	if err := json.Unmarshal(body, &m); err != nil {
		return Message{}, &Error{Code: ParseError, Message: err.Error()}
	}
	return m, nil
}

func (c *Conn) write(m Message) error {
	m.JSONRPC = "2.0"
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	// One Write, so a writer that queues or drops whole writes never
	// sends a header without its body.
	frame := append(fmt.Appendf(nil, "Content-Length: %d\r\n\r\n", len(body)), body...)
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = c.w.Write(frame)
	return err
}

func raw(v any) (json.RawMessage, error) {
	if v == nil {
		return json.RawMessage("null"), nil
	}
	return json.Marshal(v)
}

// Notify sends a notification.
func (c *Conn) Notify(method string, params any) error {
	p, err := raw(params)
	if err != nil {
		return err
	}
	return c.write(Message{Method: method, Params: p})
}

// Request sends a request and returns its ID, which the reply carries.
func (c *Conn) Request(method string, params any) (int64, error) {
	p, err := raw(params)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	c.id++
	id := c.id
	c.mu.Unlock()
	return id, c.write(Message{ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: p})
}

// Reply answers the request id with result, or with err when it is not
// nil.
func (c *Conn) Reply(id json.RawMessage, result any, err *Error) error {
	if err != nil {
		return c.write(Message{ID: id, Error: err})
	}
	r, merr := raw(result)
	if merr != nil {
		return merr
	}
	return c.write(Message{ID: id, Result: r})
}

// Roles a client takes at initialize.
const (
	Owner    = "owner"
	Observer = "observer"
)

// InitializeParams: the versions the client speaks, its name and role.
type InitializeParams struct {
	ProtocolVersion int    `json:"protocolVersion"`
	SchemaVersion   int    `json:"schemaVersion"`
	ClientName      string `json:"clientName"`
	Role            string `json:"role,omitempty"`
}

type InitializeResult struct {
	EngineVersion   string       `json:"engineVersion"`
	ProtocolVersion int          `json:"protocolVersion"`
	SchemaVersion   int          `json:"schemaVersion"`
	Capabilities    Capabilities `json:"capabilities"`
	State           State        `json:"state"`
}

// Capabilities: what the engine runs with. ParseOnly is an engine that
// loads no model and opens no microphone, and only parses. Extensions
// are the grammar extensions it reads, each name/version.
type Capabilities struct {
	Recognizer string   `json:"recognizer,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	FrontEnd   string   `json:"frontEnd,omitempty"`
	Dictation  bool     `json:"dictation"`
	ParseOnly  bool     `json:"parseOnly"`
	Extensions []string `json:"extensions"`
}

type SetBaseParams struct {
	Change grammar.BaseChange `json:"change"`
}

// SetGrammarParams: a grammar by Name.
type SetGrammarParams struct {
	Name    string           `json:"name"`
	Grammar *grammar.Grammar `json:"grammar"`
	// Global: heard whatever client has focus, not only while this one
	// has.
	Global bool `json:"global,omitempty"`
}

// SetGrammarResult: whether the grammar's graph was built (Compiled),
// or reused from the cache; false too for a grammar not listened with,
// which is built once it is.
type SetGrammarResult struct {
	Compiled bool `json:"compiled"`
}

// UpdateGrammarParams changes a grammar already sent, Name: Lists, the
// new entries of some of its lists, by list name, compiled; Tags, when
// given (non-nil), those of its templates' and rules' tags that are on,
// every other one off, which compile nothing.
type UpdateGrammarParams struct {
	Name  string                     `json:"name"`
	Lists map[string][]grammar.Entry `json:"lists,omitempty"`
	Tags  []string                   `json:"tags"`
}

// SetContextParams: the grammars to listen with, in priority order.
type SetContextParams struct {
	Grammars []string `json:"grammars"`
}

// SetParams changes the switches state reports, each when given:
// Asleep, Muted, PushToTalk, Held (push-to-talk hears only while held),
// Sensitive (secret input, such as a password prompt, has focus in the
// client) and Focused (the client has focus).
type SetParams struct {
	Asleep     *bool `json:"asleep,omitempty"`
	Muted      *bool `json:"muted,omitempty"`
	PushToTalk *bool `json:"pushToTalk,omitempty"`
	Held       *bool `json:"held,omitempty"`
	Sensitive  *bool `json:"sensitive,omitempty"`
	Focused    *bool `json:"focused,omitempty"`
}

// WarmContextParams: contexts, each a list of grammars already sent,
// the client expects to listen with, built while the engine is idle.
type WarmContextParams struct {
	Contexts [][]string `json:"contexts"`
}

// ParseParams: words to parse as if heard, with Grammars, or the
// context listened with when empty, or asleep with only the wake
// phrase.
type ParseParams struct {
	Text     string   `json:"text"`
	Grammars []string `json:"grammars,omitempty"`
	Asleep   bool     `json:"asleep,omitempty"`
}

// ParseResult: the commands, none when the words say none; Sleep when
// they end with the sleep words, Wake when they are the wake phrase.
// Closest is the template that took the most of words that are no
// command. Parsing changes no state.
type ParseResult struct {
	Commands []grammar.Spoken `json:"commands"`
	Sleep    bool             `json:"sleep,omitempty"`
	Wake     bool             `json:"wake,omitempty"`
	Closest  *Closest         `json:"closest,omitempty"`
}

type Microphone struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"default,omitempty"`
}

// Microphones: the capture devices, and the ID of the one chosen, empty
// for the system's default.
type Microphones struct {
	Devices []Microphone `json:"devices"`
	Chosen  string       `json:"chosen"`
}

// SetMicrophoneParams: a device's ID, or empty for the default.
type SetMicrophoneParams struct {
	ID string `json:"id"`
}

// RecordParams: a WAV file to record the input to from now, or empty to
// stop recording.
type RecordParams struct {
	Path string `json:"path"`
}

// ShutdownParams: IfIdle exits only when no other connection is open,
// and may be asked before initialize.
type ShutdownParams struct {
	IfIdle bool `json:"ifIdle,omitempty"`
}

// Phrase is a recognized utterance and the commands it parses into.
// Times are milliseconds of audio since the engine started listening;
// LatencyMs is how long after the end of speech it went out.
type Phrase struct {
	Text      string           `json:"text"`
	StartMs   int64            `json:"startMs"`
	EndMs     int64            `json:"endMs"`
	LatencyMs int64            `json:"latencyMs"`
	Commands  []grammar.Spoken `json:"commands"`
	// Chain is the utterance's, Place this phrase's place in it and Runs
	// how many phrases it makes: an utterance whose commands are several
	// clients' comes to each as a phrase of its commands, in order, from
	// place 0.
	Chain int64 `json:"chain"`
	Place int   `json:"place"`
	Runs  int   `json:"runs"`
	// Sensitive: heard while the owner's input was secret; an observer
	// gets no words.
	Sensitive bool `json:"sensitive,omitempty"`
}

// Rejected is speech that is no phrase.
type Rejected struct {
	Text    string `json:"text"`
	StartMs int64  `json:"startMs"`
	EndMs   int64  `json:"endMs"`
}

// Closest is the template (ID, Grammar) that took the first Matched of
// words that are no command, and the first word it did not take, empty
// when it took them all and wanted more.
type Closest struct {
	ID       string `json:"id"`
	Grammar  string `json:"grammar,omitempty"`
	Matched  int    `json:"matched"`
	Unfitted string `json:"unfitted,omitempty"`
}

type Partial struct {
	Text string `json:"text"`
}

// State is the engine's: Asleep, only the wake phrase is heard; Muted,
// the microphone is closed; PushToTalk, it hears only while Held;
// MicrophoneOpen, the device is open. Approved, Owner, Sensitive and
// Focused are the client's own: whether the user approved it, whether
// it is an owner, whether it said secret input has focus in it, and
// whether its context is heard. Changed names the fields that changed,
// and base for the base; none at initialize.
type State struct {
	Asleep         bool     `json:"asleep"`
	Muted          bool     `json:"muted"`
	PushToTalk     bool     `json:"pushToTalk"`
	Held           bool     `json:"held"`
	Microphone     string   `json:"microphone"`
	MicrophoneOpen bool     `json:"microphoneOpen"`
	Approved       bool     `json:"approved"`
	Owner          bool     `json:"owner"`
	Sensitive      bool     `json:"sensitive"`
	Focused        bool     `json:"focused"`
	Changed        []string `json:"changed,omitempty"`
	// Capabilities are the engine's new ones, only when Changed names
	// them: a daemon swapped its model.
	Capabilities *Capabilities `json:"capabilities,omitempty"`
}

// Status is what status answers any connection, before initialize: the
// daemon's version and build, its state and clients, and the grammars
// it holds. It holds nothing heard.
type Status struct {
	EngineVersion   string          `json:"engineVersion"`
	ProtocolVersion int             `json:"protocolVersion"`
	SchemaVersion   int             `json:"schemaVersion"`
	Build           string          `json:"build"`
	Args            []string        `json:"args"`
	PID             int             `json:"pid"`
	Uptime          float64         `json:"uptime"`
	Asleep          bool            `json:"asleep"`
	Muted           bool            `json:"muted"`
	MicrophoneOpen  bool            `json:"microphoneOpen"`
	Clients         []ClientStatus  `json:"clients"`
	Grammars        []GrammarStatus `json:"grammars"`
}

// ClientStatus is a connected client: Identity is the executable the OS
// names, which approval is by.
type ClientStatus struct {
	Name     string `json:"name"`
	Identity string `json:"identity"`
	Role     string `json:"role"`
	Approved bool   `json:"approved"`
	Hung     bool   `json:"hung,omitempty"`
}

type GrammarStatus struct {
	Client string `json:"client"`
	Name   string `json:"name"`
	Global bool   `json:"global,omitempty"`
	Heard  bool   `json:"heard"`
}

// AudioLevel is how loud the input was, in dB relative to full scale;
// Requested when it answers checkAudio.
type AudioLevel struct {
	LevelReport
	Requested bool `json:"requested"`
}

// LevelReport: Problems name what would hurt recognition: "quiet",
// "clipping", "noisy", or "no_speech" when the stretch held no speech
// to judge the level by.
type LevelReport struct {
	PeakDB   float64  `json:"peakDb"`
	SpeechDB float64  `json:"speechDb"`
	NoiseDB  float64  `json:"noiseDb"`
	Clipped  float64  `json:"clipped"` // fraction of samples at full scale
	Problems []string `json:"problems,omitempty"`
}

// Log is a warning or error not tied to a request; Code names it for a
// client that acts on it (mic_silent, model_unavailable...).
type Log struct {
	Level   string `json:"level"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

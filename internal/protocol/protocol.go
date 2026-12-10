// Package protocol is the engine's protocol with its clients: JSON-RPC
// 2.0 messages framed by Content-Length headers, as LSP's. Each
// method's params and result are the types below; helper/schema's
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

	"voxmacs/helper/internal/grammar"
)

// Version is the protocol's, versioned apart from the grammar schema.
const Version = 5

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
}

func (e *Error) Error() string { return e.Message }

// JSON-RPC's error codes, and the engine's own.
const (
	ParseError     = -32700
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
	// NotInitialized answers a request before initialize, as LSP's.
	NotInitialized = -32002
	// Unsupported refuses an initialize whose versions the engine does
	// not speak.
	Unsupported = -32001
	// TakenBack refuses a change taken back with an earlier one whose
	// build failed: it was not built itself, and may be sent again.
	TakenBack = -32003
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

// InitializeParams: the versions the client speaks, its name and role,
// and whether it answers phrases (Answer) and wants rejected phrases
// explained (Debug). Token is for an endpoint that needs one; unused
// over stdio.
type InitializeParams struct {
	ProtocolVersion int    `json:"protocolVersion"`
	SchemaVersion   int    `json:"schemaVersion"`
	ClientName      string `json:"clientName"`
	Role            string `json:"role,omitempty"`
	Answer          bool   `json:"answer,omitempty"`
	Debug           bool   `json:"debug,omitempty"`
	Token           string `json:"token,omitempty"`
}

type InitializeResult struct {
	EngineVersion   string       `json:"engineVersion"`
	ProtocolVersion int          `json:"protocolVersion"`
	SchemaVersion   int          `json:"schemaVersion"`
	BaseVersion     int          `json:"baseVersion"`
	Capabilities    Capabilities `json:"capabilities"`
	// Approved: the user lets this client hear and drive Incant. An
	// unapproved client gets state and replies, and nothing else.
	Approved bool  `json:"approved"`
	State    State `json:"state"`
}

// Capabilities: what the engine runs with. ParseOnly is an engine that
// loads no model and opens no microphone, and only parses.
type Capabilities struct {
	Recognizer string `json:"recognizer,omitempty"`
	Mode       string `json:"mode,omitempty"`
	FrontEnd   string `json:"frontEnd,omitempty"`
	Dictation  bool   `json:"dictation"`
	ParseOnly  bool   `json:"parseOnly"`
}

type SetBaseParams struct {
	Change grammar.BaseChange `json:"change"`
}

// SetGrammarParams: a grammar by Name. Hash is the client's name for
// its content; Grammar may be left out when the engine has a grammar
// with that hash.
type SetGrammarParams struct {
	Name    string           `json:"name"`
	Hash    string           `json:"hash,omitempty"`
	Grammar *grammar.Grammar `json:"grammar,omitempty"`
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

// SetListsParams: the new entries of lists of a grammar already sent,
// by list name, and Hash, the client's name for the grammar they make.
type SetListsParams struct {
	Grammar string                     `json:"grammar"`
	Lists   map[string][]grammar.Entry `json:"lists"`
	Hash    string                     `json:"hash,omitempty"`
}

// SetTemplatesParams: the templates of a grammar switched off, by id,
// every other one being on.
type SetTemplatesParams struct {
	Grammar string   `json:"grammar"`
	Off     []string `json:"off"`
}

// SetContextParams: the grammars to listen with, in priority order.
type SetContextParams struct {
	Grammars []string `json:"grammars"`
}

// SetFocusParams: Focused when the client has focus, and false when it
// lost it.
type SetFocusParams struct {
	Focused bool `json:"focused"`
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
// Parsing changes no state.
type ParseResult struct {
	Commands []grammar.Spoken `json:"commands"`
	Sleep    bool             `json:"sleep,omitempty"`
	Wake     bool             `json:"wake,omitempty"`
}

// ListenParams: Hold to hear only from now until Release, which ends
// the utterance at once; Open to hear always again, without holding.
type ListenParams struct {
	Action string `json:"action"`
}

const (
	Hold    = "hold"
	Release = "release"
	Open    = "open"
)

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

// SetSensitiveParams: On while secret input, such as a password prompt,
// has focus in the client.
type SetSensitiveParams struct {
	On bool `json:"on"`
}

// Phrase is a recognized utterance and the commands it parses into.
// Times are milliseconds of audio since the engine started listening;
// LatencyMs is how long after the end of speech it went out.
type Phrase struct {
	Text         string           `json:"text"`
	Alternatives []string         `json:"alternatives,omitempty"`
	Confidence   float32          `json:"confidence"`
	StartMs      int64            `json:"startMs"`
	EndMs        int64            `json:"endMs"`
	LatencyMs    int64            `json:"latencyMs"`
	Commands     []grammar.Spoken `json:"commands"`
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

// PhraseAnswer is an answering client's reply to a phrase: whether it
// ran the commands. A command refused is the reply's error instead.
type PhraseAnswer struct {
	Handled bool `json:"handled"`
}

// Rejected is speech that is no phrase. With debug, Closest is the
// template that took the most of its words.
type Rejected struct {
	Text    string   `json:"text"`
	StartMs int64    `json:"startMs"`
	EndMs   int64    `json:"endMs"`
	Closest *Closest `json:"closest,omitempty"`
}

// Closest is the template (ID, Grammar) that took the first Matched of
// a rejected phrase's words, and the first word it did not take, empty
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

// State is the engine's: Listening is "asleep" or "awake"; Muted, the
// microphone is closed; PushToTalk, it hears only while Held. Approved
// and Owner are the client's own: whether the user approved it, and
// whether it is an owner, and Focused, whether its context is heard.
// Changed names what the notification reports: asleep, awake, muted,
// unmuted, held, released, microphone, microphoneOpened,
// microphoneReleased, base, approval, ownerLost, focus, or "" at
// initialize.
type State struct {
	Listening  string `json:"listening"`
	Muted      bool   `json:"muted"`
	PushToTalk bool   `json:"pushToTalk"`
	Held       bool   `json:"held"`
	Microphone string `json:"microphone"`
	Approved   bool   `json:"approved"`
	Owner      bool   `json:"owner"`
	Focused    bool   `json:"focused"`
	Changed    string `json:"changed,omitempty"`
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
	Listening       string          `json:"listening"`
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

package main

import (
	"slices"
	"time"

	"voxmacs/helper/internal/protocol"
)

// session is one client's connection to the engine.
type session struct {
	conn *protocol.Conn
	// identity is the executable the OS says connected, which approval
	// names; trusted is a client on the engine's own stdin and stdout,
	// the process that started it.
	identity string
	trusted  bool
	approved bool

	initialized bool
	preset      bool // initialized by -vocabulary; its own initialize still counts
	name        string
	role        string
	answer      bool // phrases go as requests the client answers
	debug       bool // rejected phrases name the closest template
	sensitive   bool // secret input has focus in the client
	replaced    bool // a newer owner of its identity took over
	hung        bool // its oldest phrase waited too long for an answer
	gone        bool
	store       *clientStore // an owner's grammars

	// Phrases sent as requests, by ID, awaiting their answers.
	pending map[int64]pendingPhrase
	heard   time.Time // its last message
	ping    int64     // the ping awaiting its reply, or 0
	close   func()    // ends the connection
}

type pendingPhrase struct {
	words string // the phrase as the log may hold it
	sent  time.Time
	chain *chainSend
}

func newSession(conn *protocol.Conn, identity string, trusted bool) *session {
	return &session{conn: conn, identity: identity, trusted: trusted, approved: trusted,
		pending: map[int64]pendingPhrase{}, close: func() {}}
}

func (s *session) isOwner() bool {
	return s.initialized && s.role == protocol.Owner && !s.replaced && !s.gone
}

// hears says the client is told what the engine hears and logs.
func (s *session) hears() bool { return s.initialized && s.approved && !s.replaced && !s.gone }

func (s *session) identityName() string {
	if s.trusted {
		return "the process that started Incant"
	}
	if s.identity == "" {
		return "an unknown program"
	}
	return s.identity
}

// unanswered is how long the oldest phrase sent has waited for its
// answer, 0 when none waits.
func (s *session) unanswered() time.Duration {
	var oldest time.Duration
	for _, p := range s.pending {
		oldest = max(oldest, time.Since(p.sent))
	}
	return oldest
}

// beforeInitialize are the methods any connection may call first: what
// a relay or the shell asks, which needs no approval.
var beforeInitialize = []string{"initialize", "status", "exitIdle"}

// driving are the methods an observer may not call: they change what
// every client hears.
var driving = []string{"setBase", "setGrammar", "setLists", "setTemplates", "setContext", "setFocus", "warmContext", "sleep", "wake",
	"mute", "unmute", "listen", "setMicrophone", "record", "shutdown", "setSensitive"}

// unapproved are what a client the user has not approved may still do:
// send its base and grammars, compiled but not heard, and parse with
// them, so it hears at once when approved.
var unapproved = []string{"setBase", "setGrammar", "setLists", "setTemplates", "setContext", "setFocus", "warmContext", "parse", "setSensitive"}

// may refuses a method the client may not call.
func (s *session) may(method string) *protocol.Error {
	switch {
	case slices.Contains(beforeInitialize, method):
		return nil
	case s.replaced:
		return protocol.Errorf("another connection of this client took over")
	case !s.approved && (s.role != protocol.Owner || !slices.Contains(unapproved, method)):
		return protocol.Errorf("this client is not approved: run `incant allow` in a shell to approve %s", s.identityName())
	case s.role == protocol.Observer && slices.Contains(driving, method):
		return protocol.Errorf("an observer cannot %s", method)
	}
	return nil
}

// hearing are the clients told what is heard.
func (e *engine) hearing() []*session {
	var out []*session
	for _, s := range e.sessions {
		if s.hears() {
			out = append(out, s)
		}
	}
	return out
}

// readsSecret says s is the owner reading secret input, the only client
// that may hear it.
func (s *session) readsSecret() bool { return s.isOwner() && s.approved && s.sensitive }

// sensitive says secret input has focus in an owner.
func (e *engine) sensitive() bool {
	return slices.ContainsFunc(e.sessions, (*session).readsSecret)
}

// dropPending forgets the phrases s was sent, which it will not answer.
func (e *engine) dropPending(s *session) {
	s.pending = map[int64]pendingPhrase{}
	s.hung = false
	e.chainsLost(s)
}

// connect adds a client.
func (e *engine) connect(s *session) { e.sessions = append(e.sessions, s) }

// lost ends a client whose connection failed.
func (e *engine) lost(s *session, err error) {
	if s.gone {
		return
	}
	e.logger.Printf("client %q: %v", s.name, err)
	e.left(s)
}

// left forgets a client that is gone. The microphone closes with the
// last owner; the grammars stay, for its client's next connection.
func (e *engine) left(s *session) {
	if s.gone {
		return
	}
	wasOwner := s.isOwner()
	focused := e.focused()
	s.gone = true
	s.close()
	e.stopRecordingOf(s)
	e.sessions = slices.DeleteFunc(e.sessions, func(o *session) bool { return o == s })
	if s.initialized {
		e.logger.Printf("client %q left", s.name)
	}
	if wasOwner {
		if s.store != nil && !e.connectedStore(s.store) {
			// It gets focus back by saying so, not by connecting again.
			s.store.left, s.store.focusAt = time.Now(), 0
			e.forgetLeft()
		}
		e.chainsLost(s)
		e.recheckHung()
		e.heardChanged()
		e.syncInput()
		e.focusMoved(focused)
	}
}

// heardChanged hears what the owners connected make heard now.
func (e *engine) heardChanged() {
	if err := e.relisten(); err != nil {
		e.log("error", "bad_vocabulary", "%s", err.Message)
	}
	e.answerWaiting()
}

// approvalsChanged applies the approvals read again from Incant's
// config: a client approved since hears, one revoked stops.
func (e *engine) approvalsChanged() {
	focused := e.focused()
	defer e.focusMoved(focused)
	for _, s := range slices.Clone(e.sessions) {
		if s.trusted || !s.initialized || s.replaced {
			continue
		}
		approved := e.config.approved(s.identity)
		if approved == s.approved {
			continue
		}
		s.approved = approved
		e.logger.Printf("client %q (%s): approved %v", s.name, s.identityName(), approved)
		if !approved {
			e.dropPending(s)
			if s.isOwner() {
				e.recheckHung()
			}
		}
		e.send(s, "state", e.state(s, "approval"))
		if s.isOwner() {
			e.heardChanged()
			e.syncInput()
		}
	}
	e.rebase()
}

// focusMoved tells every client when focus left the client that had
// it, focused, other than by setFocus.
func (e *engine) focusMoved(focused *clientStore) {
	if e.focused() != focused {
		e.changed("focus")
	}
}

// recheckHung sleeps while owners are hung and none answers, and wakes
// once no owner is hung: as the user left it, when hanging put it to
// sleep. While another answers, the wake phrase wakes it.
func (e *engine) recheckHung() {
	owners := e.hearingOwners()
	hung := slices.ContainsFunc(owners, func(o *session) bool { return o.hung })
	answering := slices.ContainsFunc(owners, func(o *session) bool { return !o.hung })
	switch {
	case e.sleptHung && !hung:
		e.sleptHung = false
		e.setAsleep(false)
	case hung && !answering && !e.asleep:
		e.sleptHung = true
		e.setAsleep(true)
	default:
		return
	}
	if err := e.relisten(); err != nil {
		e.log("error", "bad_vocabulary", "%s", err.Message)
	}
	e.answerWaiting()
}

// stopRecordingOf stops a recording s started: the next client's speech
// is not its own.
func (e *engine) stopRecordingOf(s *session) {
	if e.recording != nil && e.recordedBy == s {
		e.record("")
	}
}

package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/recognizer"
)

// clientStore is one client's grammars, named within it and kept across
// its connections. A client is an executable and the name it gives, so
// a restarted editor finds its grammars, and no other program can name
// them.
type clientStore struct {
	id       int
	key      string
	name     string
	identity string
	trusted  bool

	grammars map[string]grammar.Grammar
	hashes   map[string]string   // each grammar's hash
	context  []string            // the grammars listened with while focused; nil: the first one set
	sent     []string            // the names in the order first set
	stale    map[string]bool     // grammars a refused change changed: sent whole before their lists
	global   map[string]bool     // global grammars, which are heard even when not focused
	tags     map[string][]string // each grammar's tags that are on
	refused  map[string]string   // why each grammar it was last refused
	// unspelled are the warnings of list entries the model cannot spell
	// it was sent.
	unspelled map[string]bool

	focusAt int64 // when it last said it has focus; 0 when it has not, or took it back

	base   grammar.BaseChange // its change to the base
	baseAt int64              // when it sent it; 0 for none
	left   time.Time          // when its last connection left, zero while connected
}

func storeKey(s *session) string {
	if s.trusted {
		return "\x00stdio"
	}
	return s.identity + "\x00" + s.name
}

// attach gives an owner its client's grammars.
func (e *engine) attach(s *session) {
	key := storeKey(s)
	st := e.stores[key]
	if st == nil {
		e.storeSeq++
		st = &clientStore{id: e.storeSeq, key: key, identity: s.identity, trusted: s.trusted,
			grammars: map[string]grammar.Grammar{}, hashes: map[string]string{},
			stale: map[string]bool{}, global: map[string]bool{}, tags: map[string][]string{}, refused: map[string]string{},
			unspelled: map[string]bool{}}
		e.stores[key] = st
	}
	st.name, st.left = s.name, time.Time{}
	s.store = st
	clear(st.unspelled)
	clear(e.overlapsSeen)
	clear(e.overlapsSent)
	e.forgetLeft()
}

// keptStores is how many clients no longer connected keep their grammars.
const keptStores = 8

// forgetLeft drops the grammars of the clients that left longest ago,
// past keptStores, and the base change of any client not connected.
func (e *engine) forgetLeft() {
	var left []*clientStore
	for _, st := range e.stores {
		if !e.connectedStore(st) {
			left = append(left, st)
		}
	}
	slices.SortFunc(left, func(a, b *clientStore) int { return b.left.Compare(a.left) })
	for _, st := range left {
		if st.baseAt > 0 {
			st.base, st.baseAt = grammar.BaseChange{}, 0
		}
	}
	for _, st := range left[min(len(left), keptStores):] {
		delete(e.stores, st.key)
	}
	e.rebase()
}

// connectedStore says an owner of st is connected.
func (e *engine) connectedStore(st *clientStore) bool {
	return slices.ContainsFunc(e.sessions, func(s *session) bool { return s.isOwner() && s.store == st })
}

// hearingOwners are the owners whose grammars may be heard: approved,
// in the order they connected.
func (e *engine) hearingOwners() []*session {
	var out []*session
	for _, s := range e.sessions {
		if s.isOwner() && s.approved && s.store != nil {
			out = append(out, s)
		}
	}
	return out
}

// ownerOf is the connected owner of st, if any.
func (e *engine) ownerOf(st *clientStore) *session {
	for _, s := range e.sessions {
		if s.isOwner() && s.store == st {
			return s
		}
	}
	return nil
}

// focused is the client whose context is heard: the approved client
// that last said it has focus, else the first owner connected.
func (e *engine) focused() *clientStore {
	owners := e.hearingOwners()
	if len(owners) == 0 {
		return nil
	}
	return slices.MaxFunc(owners, func(a, b *session) int {
		return cmp.Or(cmp.Compare(a.store.focusAt, b.store.focusAt), cmp.Compare(slices.Index(owners, b), slices.Index(owners, a)))
	}).store
}

// globalOrder are the clients whose global grammars are heard, in the
// order the user set in Incant's config, then by name.
func (e *engine) globalOrder() []*clientStore {
	var out []*clientStore
	for _, s := range e.hearingOwners() {
		out = append(out, s.store)
	}
	rank := func(st *clientStore) int {
		if i := slices.Index(e.config.GlobalOrder, st.name); i >= 0 {
			return i
		}
		return len(e.config.GlobalOrder)
	}
	slices.SortStableFunc(out, func(a, b *clientStore) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.name, b.name), cmp.Compare(a.key, b.key))
	})
	return out
}

func (st *clientStore) contextNames() []string {
	if st.context != nil {
		return st.context
	}
	if len(st.sent) > 0 {
		return st.sent[:1]
	}
	return nil
}

// qual is the engine's name for st's grammar n: clients' names never
// meet.
func qual(st *clientStore, n string) string { return strconv.Itoa(st.id) + ":" + n }

func quals(st *clientStore, names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = qual(st, n)
	}
	return out
}

// qualified matches a grammar named in a message as qual names it.
var qualified = regexp.MustCompile(`grammar "(\d+):((?:[^"\\]|\\.)*)"`)

// toClient is err as s may read it: an error from grammars as the
// engine names them names s's own as s does, and nothing of another
// client's. One naming no grammar may quote any of them, so only a
// client whose grammars alone were heard reads it.
func toClient(s *session, err *protocol.Error) *protocol.Error {
	return toStore(s.store, err)
}

// toStore is err as the client of st, nil for none, may read it.
func toStore(st *clientStore, err *protocol.Error) *protocol.Error {
	if err == nil || err.Grammars == nil {
		return err
	}
	own, other := false, false
	msg := qualified.ReplaceAllStringFunc(err.Message, func(m string) string {
		g := qualified.FindStringSubmatch(m)
		if st == nil || g[1] != strconv.Itoa(st.id) {
			other = true
		} else {
			own = true
		}
		return `grammar "` + g[2] + `"`
	})
	switch {
	case other:
		msg = "another client's grammar cannot be heard"
	case !own && slices.ContainsFunc(err.Grammars, func(q string) bool {
		return st == nil || !strings.HasPrefix(q, qual(st, ""))
	}):
		msg = "the grammars heard cannot be built: Incant's log says why"
	}
	return &protocol.Error{Code: err.Code, Message: msg, Data: err.Data}
}

// unqual is the client and its own name of a grammar the engine names.
func (e *engine) unqual(q string) (*clientStore, string) {
	id, name, ok := strings.Cut(q, ":")
	if !ok {
		return nil, q
	}
	for _, st := range e.stores {
		if strconv.Itoa(st.id) == id {
			return st, name
		}
	}
	return nil, name
}

// heardNames are the grammars heard awake: the focused client's context,
// then every client's global grammars.
func (e *engine) heardNames() []string {
	return e.namesWith(e.focused(), nil)
}

// namesWith are the grammars heard with st focused, listening with
// context, or its own when nil.
func (e *engine) namesWith(st *clientStore, context []string) []string {
	var out []string
	if st != nil {
		if context == nil {
			context = st.contextNames()
		}
		out = quals(st, context)
	}
	for _, g := range e.globalOrder() {
		for _, n := range g.sent {
			if q := qual(g, n); g.global[n] && !slices.Contains(out, q) {
				out = append(out, q)
			}
		}
	}
	return out
}

// vocabulary listens with names, as the engine names them.
func (e *engine) vocabulary(names []string) recognizer.Vocabulary {
	client := map[string]grammar.Grammar{}
	for _, q := range names {
		st, _ := e.unqual(q)
		if st == nil {
			continue
		}
		for n, g := range st.grammars {
			if _, ok := client[qual(st, n)]; ok {
				continue
			}
			if len(g.Uses) > 0 {
				g.Uses = quals(st, g.Uses)
			}
			client[qual(st, n)] = g
		}
	}
	return recognizer.Vocabulary{Client: client, Listen: names, Base: e.base}
}

// named gives each command the name its client gave its grammar, and
// says which client's it is.
func (e *engine) named(said []grammar.Spoken) []*clientStore {
	out := make([]*clientStore, len(said))
	for i := range said {
		if g := said[i].Command.Grammar; g != "" {
			out[i], said[i].Command.Grammar = e.unqual(g)
		}
	}
	return out
}

// clientBase is the change to the base of the approved client that sent
// one last.
func (e *engine) clientBase() grammar.BaseChange {
	var last *clientStore
	for _, st := range e.stores {
		if st.baseAt > 0 && e.storeApproved(st) && (last == nil || st.baseAt > last.baseAt) {
			last = st
		}
	}
	if last == nil {
		return grammar.BaseChange{}
	}
	return last.base
}

func (e *engine) storeApproved(st *clientStore) bool {
	return st.trusted || e.config.approved(st.identity)
}

// rebase hears the base the clients' changes make now, when it changed.
func (e *engine) rebase() {
	next := e.setBaseNext(e.clientBase(), e.config.Base)
	if baseEqual(next, e.base) {
		return
	}
	e.base = next
	clear(e.parsers)
	if err := e.relisten(); err != nil {
		e.badVocabulary(err)
	}
	e.changed("base")
}

func baseEqual(a, b grammar.Base) bool {
	return fmt.Sprintf("%#v", a) == fmt.Sprintf("%#v", b)
}

// setBase makes the base the shipped one with the user's change and
// then the last client's; st is the client sending ch, nil when the
// user changed Incant's config.
func (e *engine) setBase(st *clientStore, ch, user grammar.BaseChange) *change {
	var old grammar.Base
	var oldChange, oldUser grammar.BaseChange
	var oldAt int64
	var next grammar.Base
	return &change{
		apply: func() *protocol.Error {
			old, oldUser = e.base, e.config.Base
			if st != nil {
				oldChange, oldAt = st.base, st.baseAt
				// An empty change takes back the client's own, not another's.
				st.base, st.baseAt = ch, 0
				if ch.Wake != "" || len(ch.Rename) > 0 || ch.OptionalSeparator != nil {
					e.baseSeq++
					st.baseAt = e.baseSeq
				}
			}
			e.config.Base = user
			next = e.setBaseNext(e.clientBase(), user)
			e.base = next
			clear(e.parsers)
			return nil
		},
		undo: func() {
			if baseEqual(e.base, next) {
				e.base, e.config.Base = old, oldUser
				if st != nil {
					st.base, st.baseAt = oldChange, oldAt
				}
				clear(e.parsers)
			}
		},
		done: func() {
			if !baseEqual(old, next) {
				e.changed("base")
			}
		},
	}
}

func (e *engine) setBaseNext(client, user grammar.BaseChange) grammar.Base {
	return base.Default().Changed(user).Changed(client)
}

// setFocus gives s's client focus, or takes it back. An unapproved
// client's focus counts once it is approved.
func (e *engine) setFocus(s *session, focused bool) *change {
	var old int64
	var before *clientStore
	return &change{
		apply: func() *protocol.Error {
			old, before = s.store.focusAt, e.focused()
			s.store.focusAt = 0
			if focused {
				e.focusSeq++
				s.store.focusAt = e.focusSeq
			}
			return nil
		},
		undo: func() { s.store.focusAt = old },
		done: func() {
			if before != e.focused() {
				e.logger.Printf("focus: %q", s.name)
				e.changed("focused")
			}
		},
	}
}

// A chain whose commands are several clients' goes to each as a run of
// consecutive commands, one phrase each, in order: an answering
// client's answer comes before the next run is sent, and a refusal
// drops the rest.
type chainSend struct {
	id      int64
	phrase  protocol.Phrase
	runs    []chainRun
	next    int
	waiting *session
	waitID  int64
}

type chainRun struct {
	store    *clientStore
	commands []grammar.Spoken
}

// runs splits said by client. The drop phrase, which is no grammar's,
// goes to the focused client; a command of a client forgotten since it
// was heard is a run of no client's, which drops the rest of the chain.
func (e *engine) runs(said []grammar.Spoken) []chainRun {
	stores := e.named(said)
	var out []chainRun
	for i, sp := range said {
		st := stores[i]
		if st == nil && sp.Command.Grammar == "" {
			st = e.focused()
		}
		if n := len(out); n > 0 && out[n-1].store == st {
			out[n-1].commands = append(out[n-1].commands, sp)
			continue
		}
		out = append(out, chainRun{store: st, commands: []grammar.Spoken{sp}})
	}
	return out
}

// pump sends the runs of the chains heard, each in order, until it
// waits for an answer. A run waits for an earlier chain's runs to its
// client, unless that chain waits on the same client: a command
// waiting on the user, in a prompt, may be answered by voice.
func (e *engine) pump() {
	chains := slices.Clone(e.chains)
	for i, c := range chains {
		for c.waiting == nil && c.next < len(c.runs) && !behind(chains[:i], c.runs[c.next].store) {
			e.sendRun(c)
		}
	}
	e.chains = slices.DeleteFunc(e.chains, func(c *chainSend) bool { return c.waiting == nil && c.next == len(c.runs) })
}

func (e *engine) sendRun(c *chainSend) {
	r := c.runs[c.next]
	ph := c.phrase
	ph.Commands, ph.Place, ph.Runs = r.commands, c.next, len(c.runs)
	if len(c.runs) > 1 {
		var words []string
		for _, sp := range r.commands {
			words = append(words, sp.Words)
		}
		ph.Text = strings.Join(words, " ")
	}
	c.next++
	s := e.ownerOf(r.store)
	switch {
	case s == nil || !s.approved:
		e.dropChain(c, "its client is gone")
	case s.hung:
		e.logger.Printf("%s not sent to %q, which has not answered", e.words(ph.Text), s.name)
		e.dropChain(c, "its client has not answered")
	case e.sensitive() && !s.readsSecret():
		// What is said while secret input has focus is for it alone.
		e.dropChain(c, fmt.Sprintf("secret input has focus outside %q", s.name))
	case s.preset:
		// A vocabulary given at start: its client may send nothing, its
		// standard input carrying audio.
		e.send(s, "phrase", ph)
	default:
		id, err := s.conn.Request("phrase", ph)
		if err != nil {
			e.dropChain(c, fmt.Sprintf("%q could not be sent it", s.name))
			e.lost(s, err)
			return
		}
		// As the log may hold it now: input may be no longer secret by its answer.
		now := time.Now()
		s.pending[id] = pendingPhrase{words: e.words(ph.Text), sent: now, holdUntil: now.Add(e.answerHold), chain: c}
		c.waiting, c.waitID = s, id
	}
}

// behind says a run to st must wait for one of earlier's.
func behind(earlier []*chainSend, st *clientStore) bool {
	return slices.ContainsFunc(earlier, func(d *chainSend) bool {
		if d.waiting != nil && d.waiting.store == st {
			return false
		}
		return slices.ContainsFunc(d.runs[d.next:], func(r chainRun) bool { return r.store == st })
	})
}

// dropChain sends no more of c.
func (e *engine) dropChain(c *chainSend, why string) {
	if c.next < len(c.runs) {
		e.logger.Printf("the rest of a chain is dropped: %s", why)
	}
	c.next, c.waiting = len(c.runs), nil
}

// chainAnswered takes s's answer to a run of c.
func (e *engine) chainAnswered(s *session, id int64, c *chainSend, refused bool) {
	if c == nil || c.waiting != s || c.waitID != id {
		return
	}
	c.waiting = nil
	if refused {
		e.dropChain(c, "a command was refused")
	}
	e.pump()
}

// chainsLost drops what waits on s, which will never answer.
func (e *engine) chainsLost(s *session) {
	for _, c := range e.chains {
		if c.waiting == s {
			e.dropChain(c, fmt.Sprintf("%q left or stopped answering", s.name))
		}
	}
	e.pump()
}

// limits refuses a grammar past the limits set in Incant's config, so
// no client can stall the daemon for the others.
func (e *engine) checkLimits(st *clientStore, name string, g grammar.Grammar) *protocol.Error {
	l := e.config.Limits.withDefaults()
	if _, ok := st.grammars[name]; !ok && len(st.grammars) >= l.Grammars {
		return protocol.Errorf("over the limit of %d grammars a client (limits.grammars in Incant's config)", l.Grammars)
	}
	if n := len(g.Templates); n > l.Templates {
		return protocol.Errorf("grammar %q has %d templates, over the limit of %d (limits.templates in Incant's config)", name, n, l.Templates)
	}
	entries, alts, tags := 0, 0, 0
	for _, t := range g.Templates {
		tags += len(t.When)
	}
	for list, es := range g.Lists {
		if len(es) > l.ListEntries {
			return protocol.Errorf("list %q of grammar %q has %d entries, over the limit of %d (limits.listEntries in Incant's config)",
				list, name, len(es), l.ListEntries)
		}
		entries += len(es)
	}
	for _, as := range g.Rules {
		alts += len(as)
		for _, a := range as {
			tags += len(a.When)
		}
	}
	if entries > l.Entries {
		return protocol.Errorf("grammar %q has %d list entries, over the limit of %d (limits.entries in Incant's config)", name, entries, l.Entries)
	}
	if alts > l.Alternatives {
		return protocol.Errorf("grammar %q has %d rule alternatives, over the limit of %d (limits.alternatives in Incant's config)", name, alts, l.Alternatives)
	}
	if tags > l.Tags {
		return protocol.Errorf("grammar %q has %d tags in its templates and rules, over the limit of %d (limits.tags in Incant's config)", name, tags, l.Tags)
	}
	return nil
}

// keptOverlaps bounds what the engine remembers of overlaps: the
// vocabularies searched and the overlaps warned of.
const keptOverlaps = 256

// overlapsOf finds, off the loop and below recognition's priority, the
// phrases of v that only the order of its clients decides, unless it
// searched v lately. One search runs at a time; while it does, only the
// last vocabulary heard waits for the next.
func (e *engine) overlapsOf(v recognizer.Vocabulary, key string) {
	sum := sha256.Sum256([]byte(key))
	hash := hex.EncodeToString(sum[:])
	if e.overlapsSeen[hash] {
		return
	}
	var groups [][]string
	var owners []*clientStore
	for _, q := range v.Listen {
		st, _ := e.unqual(q)
		if n := len(owners); n == 0 || owners[n-1] != st {
			owners = append(owners, st)
			groups = append(groups, nil)
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], q)
	}
	if len(slices.Compact(slices.Clone(owners))) < 2 {
		return
	}
	search := &overlapSearch{v: v, hash: hash, groups: groups, owners: owners}
	if e.searching {
		e.nextSearch = search
		return
	}
	e.search(search)
}

type overlapSearch struct {
	v      recognizer.Vocabulary
	hash   string
	groups [][]string
	owners []*clientStore
}

func (e *engine) search(s *overlapSearch) {
	if len(e.overlapsSeen) >= keptOverlaps {
		clear(e.overlapsSeen)
	}
	e.overlapsSeen[s.hash] = true
	e.searching = true
	v, groups, owners := s.v, s.groups, s.owners
	limit := e.config.Limits.withDefaults().Overlaps
	go func() {
		var found []grammar.Overlap
		err := recognizer.LowPriority(func() (err error) {
			found, err = grammar.Overlaps(v.Base, v.Client, groups, limit)
			return err
		})
		e.overlapsFound <- overlapsResult{found: found, owners: owners, err: err}
	}()
}

type overlapsResult struct {
	found  []grammar.Overlap
	owners []*clientStore // each group's client
	err    error
}

// warnOverlaps tells both clients of each overlap between two clients,
// once, each naming only its own template and the other client.
func (e *engine) warnOverlaps(r overlapsResult) {
	e.searching = false
	if next := e.nextSearch; next != nil {
		e.nextSearch = nil
		if !e.overlapsSeen[next.hash] {
			e.search(next)
		}
	}
	if r.err != nil {
		e.logger.Printf("finding overlaps: %v", r.err)
		return
	}
	for _, o := range r.found {
		w, l := r.owners[o.Winner], r.owners[o.Loser]
		if w == l {
			continue
		}
		_, wg := e.unqual(o.WinnerGrammar)
		_, lg := e.unqual(o.LoserGrammar)
		sent := strings.Join([]string{o.Phrase, w.key, wg, o.WinnerID, l.key, lg, o.LoserID}, "\x00")
		if e.overlapsSent[sent] {
			continue
		}
		if len(e.overlapsSent) >= keptOverlaps {
			clear(e.overlapsSent)
		}
		e.overlapsSent[sent] = true
		e.logger.Printf("%q is %q's %s (grammar %q) and %q's %s (grammar %q): %q's is heard, by client order alone",
			o.Phrase, w.name, o.WinnerID, wg, l.name, o.LoserID, lg, w.name)
		heard := "yours is heard"
		for _, side := range []struct {
			own, other *clientStore
			id, g      string
		}{{w, l, o.WinnerID, wg}, {l, w, o.LoserID, lg}} {
			if side.own == l {
				heard = fmt.Sprintf("%q's is heard", w.name)
			}
			msg := fmt.Sprintf("%q is your %s (grammar %q) and also %q's: %s, by client order alone; rename it in either client or reorder global grammars in Incant's config",
				o.Phrase, side.id, side.g, side.other.name, heard)
			if s := e.ownerOf(side.own); s != nil && s.hears() {
				e.send(s, "log", protocol.Log{Level: "warning", Code: "overlap", Message: msg})
			}
		}
	}
}

// tagsOn is every client's tags that are on, by the qualified name of
// their grammar.
func (e *engine) tagsOn() map[string][]string {
	on := map[string][]string{}
	for _, st := range e.stores {
		for name, tags := range st.tags {
			on[qual(st, name)] = tags
		}
	}
	return on
}

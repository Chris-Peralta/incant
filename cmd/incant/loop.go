package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/audio"
	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/recognizer"
)

// loop runs an engine: its clients' messages, its builds, its input and
// its timers, one at a time.
type loop struct {
	e      *engine
	o      *options
	events chan event
	logger *log.Logger
	load   chan loaded
	queued []event // what waits for the models
	// open loads a recognizer: recognizer.New, unless a test's.
	open func(recognizer.Config) (recognizer.Recognizer, error)
	// swaps receives the models the config chose since start, loaded;
	// swapping counts the loads asked for, and reswap says the config
	// changed while the first load ran.
	swaps    chan swapped
	swapping int
	reswap   bool
	// failed is why the daemon could not load its models at start: it
	// tells each client and loads them again once the config changes.
	failed error
	// silence warns each client of a trailing silence too short for the
	// model hearing, or is "".
	silence string
	// onTick runs every second, for the daemon's own checks; it returns
	// a reason to exit, or "".
	onTick func() string
}

type loaded struct {
	rec recognizer.Recognizer
	err error
}

// swapped is a recognizer loaded to replace the one hearing.
type swapped struct {
	rec     recognizer.Recognizer
	caps    protocol.Capabilities
	dir     string
	silence float64
	short   string // the warning of it, or ""
	n       int    // which load it is
	err     error
}

// start loads the models off the loop, unless the engine only parses.
func (l *loop) start(o *options) error {
	l.o = o
	if l.open == nil {
		l.open = recognizer.New
	}
	l.swaps = make(chan swapped, 1)
	if o.parseOnly {
		l.e.caps = protocol.Capabilities{ParseOnly: true}
		return nil
	}
	l.load = make(chan loaded, 1)
	cfg, caps, err := o.recognizerConfig(l.e.config, l.logger)
	if err != nil {
		l.load <- loaded{err: err}
		return nil
	}
	l.e.caps, l.e.modelDir, l.e.silence = caps, cfg.ModelDir, o.trailingSilence(cfg.Mode, cfg.ModelDir)
	l.warnOfSilence(o.shortSilence(cfg.Mode, cfg.ModelDir))
	go func() {
		rec, err := l.open(cfg)
		l.load <- loaded{rec, err}
	}()
	return nil
}

// warnOfSilence tells the clients, and those that come later, of a
// trailing silence too short for the model.
func (l *loop) warnOfSilence(short string) {
	l.silence = short
	if short != "" {
		l.e.log("warning", "trailing_silence", "%s", short)
	}
}

// swapModels loads the models the config chooses now, off the loop,
// and builds what the engine hears on them; the models loaded hear
// until then. Flags choosing a model win over the config.
func (l *loop) swapModels() {
	e, o := l.e, l.o
	switch {
	case o == nil || o.parseOnly:
		return
	case o.flagsChooseModels():
		e.log("info", "model_flags", "the config chooses other models, but this daemon's flags %q keep its own until it restarts", e.args)
		return
	case l.failed != nil:
		l.failed = nil
		l.start(o)
		return
	case l.load != nil:
		l.reswap = true
		return
	}
	cfg, caps, err := o.recognizerConfig(e.config, l.logger)
	if err != nil {
		e.log("error", "model_unavailable", "%v; still hearing with %s", err, e.modelDir)
		return
	}
	l.swapping++
	n := l.swapping
	e.log("info", "model", "loading %s (%s mode)", cfg.ModelDir, cfg.Mode)
	vocabularies := []recognizer.Vocabulary{{Asleep: true, Base: e.base}}
	if names := e.heardNames(); len(names) > 0 {
		vocabularies = append(vocabularies, e.vocabulary(names))
	}
	go func() {
		rec, err := l.open(cfg)
		if b, ok := rec.(recognizer.Builder); ok && err == nil {
			for _, v := range vocabularies {
				if _, err = b.Build(v); err != nil {
					err = fmt.Errorf("it cannot hear the grammars: %v", err)
					rec.Close()
					rec = nil
					break
				}
			}
		}
		l.swaps <- swapped{rec: rec, caps: caps, dir: cfg.ModelDir, n: n, err: err,
			silence: o.trailingSilence(cfg.Mode, cfg.ModelDir), short: o.shortSilence(cfg.Mode, cfg.ModelDir)}
	}()
}

// greet tells a client that came what is wrong with the models.
func (l *loop) greet(s *session) {
	switch {
	case l.failed != nil:
		l.e.send(s, "log", protocol.Log{Level: "error", Code: "model_unavailable", Message: l.failed.Error()})
	case l.silence != "":
		l.e.send(s, "log", protocol.Log{Level: "warning", Code: "trailing_silence", Message: l.silence})
	}
}

// swapped takes a recognizer loaded by swapModels, unless a later load
// was asked for.
func (l *loop) swapped(sw swapped) {
	e := l.e
	switch {
	case sw.n != l.swapping:
		if sw.rec != nil {
			sw.rec.Close()
		}
	case sw.err != nil:
		e.log("error", "model_unavailable", "loading %s: %v; still hearing with %s", sw.dir, sw.err, e.modelDir)
	default:
		e.log("info", "model", "hearing with %s (%s mode)", sw.dir, sw.caps.Mode)
		e.swapRecognizer(sw.rec, sw.caps, sw.dir, sw.silence)
		l.warnOfSilence(sw.short)
	}
}

// ready takes the models loaded, opens the input and answers what
// waited for them.
func (l *loop) ready(ld loaded) bool {
	e, o := l.e, l.o
	l.load = nil
	if ld.err != nil {
		e.log("error", "model_unavailable", "%v", ld.err)
		return false
	}
	e.rec = ld.rec
	if o.input != "" {
		src, err := audio.NewFileSource(o.input, os.Stdin, o.realtime)
		if err != nil {
			e.log("error", "input_unavailable", "%v", err)
			return false
		}
		e.source = src
		// A file plays from the moment there is a vocabulary, so its
		// timeline lines up with listening.
		e.startFile = e.startInput
	} else {
		e.micSilence = &audio.SilenceCheck{Samples: 3 * audio.Rate}
		e.level = &audio.Level{}
		if err := e.openMicrophone(&audio.Mic{Logger: l.logger}); err != nil {
			e.log("error", "mic_unavailable", "%v", err)
			return false
		}
	}
	if o.record != "" {
		if err := e.record(o.record); err != nil {
			e.log("error", "record_failed", "%s", err.Message)
			return false
		}
	}
	if o.vocab != "" {
		// The client of a vocabulary given at start, which may send no
		// initialize (stdin may carry audio), hears as an owner.
		for _, s := range e.sessions {
			if s.trusted && !s.initialized {
				s.initialized, s.preset, s.role = true, true, protocol.Owner
			}
		}
		data, err := os.ReadFile(o.vocab)
		if err != nil {
			e.log("error", "bad_vocabulary", "%v", err)
			return false
		}
		if err := e.request("setGrammar", data); err != nil {
			e.badVocabulary(err)
			return false
		}
		if err := e.everyTagOn(data); err != nil {
			e.badVocabulary(err)
			return false
		}
	}
	for _, ev := range l.queued {
		e.handle(ev.s, ev.m)
	}
	l.queued = nil
	return true
}

// everyTagOn turns on the tags of the grammar given at start, in data as
// setGrammar's params: its client may have no way to.
func (e *engine) everyTagOn(data []byte) *protocol.Error {
	var p protocol.SetGrammarParams
	if err := json.Unmarshal(data, &p); err != nil || p.Grammar == nil {
		return nil
	}
	tags := p.Grammar.Tags()
	if len(tags) == 0 {
		return nil
	}
	params, err := json.Marshal(protocol.UpdateGrammarParams{Name: p.Name, Tags: tags})
	if err != nil {
		return protocol.Errorf("%v", err)
	}
	return e.request("updateGrammar", params)
}

// waitsForModels says a message waits until the models are loaded:
// all but what is answered without them.
func (l *loop) waitsForModels(m protocol.Message) bool {
	return (l.load != nil || l.failed != nil) && (m.IsRequest() || m.IsNotification()) && !answeredFirst(m)
}

func (l *loop) stop() {
	e := l.e
	e.record("")
	e.stopInput()
	if e.source != nil {
		e.source.Close()
	}
	if e.rec != nil {
		e.rec.Close()
	}
}

// run runs until the engine is shut down, a signal, or closed says a
// client's leaving ends it. It returns the exit code.
func (l *loop) run(closed func(event) bool) int {
	e := l.e
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for !e.done {
		select {
		case <-sig:
			return 0
		case ev := <-l.events:
			switch {
			case ev.joined:
				e.connect(ev.s)
			case ev.closed:
				e.left(ev.s)
				if closed(ev) {
					return 0
				}
			case l.waitsForModels(ev.m):
				l.queued = append(l.queued, ev)
			default:
				e.handle(ev.s, ev.m)
				if ev.m.Method == "initialize" {
					l.greet(ev.s)
				}
			}
		case ld := <-l.load:
			if ld.err != nil && e.daemon {
				l.load, l.failed = nil, ld.err
				e.log("error", "model_unavailable", "%v", ld.err)
				continue
			}
			if !l.ready(ld) {
				return 1
			}
			if l.reswap {
				l.reswap = false
				l.swapModels()
			}
		case sw := <-l.swaps:
			l.swapped(sw)
		case r := <-e.builds:
			e.finished(r)
		case r := <-e.overlapsFound:
			e.warnOverlaps(r)
		case <-e.decoded():
			e.accept(nil)
		case s, ok := <-e.reading():
			if !ok {
				e.samples = nil
				continue
			}
			e.audio(s)
		case <-tick.C:
			e.checkHung()
			e.drain() // after a wait for an answer that never came
			if l.onTick != nil {
				if why := l.onTick(); why != "" {
					l.logger.Print(why)
					return 0
				}
			}
		}
	}
	return 0
}

// baseOf is the shipped base with the user's change, then the owner's.
func (e *engine) baseOf(user grammar.BaseChange) grammar.Base {
	return e.setBaseNext(e.clientBase(), user)
}

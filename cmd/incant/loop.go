package main

import (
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
	// fetch has a daemon download the models missing before loading,
	// reporting progress on progress.
	fetch    bool
	progress chan string
	// onTick runs every second, for the daemon's own checks; it returns
	// a reason to exit, or "".
	onTick func() string
}

type loaded struct {
	rec recognizer.Recognizer
	err error
}

// start loads the models off the loop, unless the engine only parses.
func (l *loop) start(o *options) error {
	l.o = o
	if o.parseOnly {
		l.e.caps = protocol.Capabilities{ParseOnly: true}
		return nil
	}
	cfg, caps := o.recognizerConfig(l.logger)
	l.e.caps = caps
	l.load = make(chan loaded, 1)
	l.progress = make(chan string, 16)
	// incant setup fetches the ctc mode's models only.
	fetch := l.fetch && o.mode == "ctc" && o.modelDir == "" && o.vadModel == "" && len(missing(false)) > 0
	go func() {
		if fetch {
			if err := setup(false, "", func(msg string) { l.progress <- msg }); err != nil {
				l.load <- loaded{err: fmt.Errorf("downloading the models (incant setup): %v", err)}
				return
			}
			cfg, _ = o.recognizerConfig(l.logger)
		}
		rec, err := recognizer.New(cfg)
		l.load <- loaded{rec, err}
	}()
	return nil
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
	}
	for _, ev := range l.queued {
		e.handle(ev.s, ev.m)
	}
	l.queued = nil
	return true
}

// waitsForModels says a message waits until the models are loaded:
// all but what is answered without them.
func (l *loop) waitsForModels(m protocol.Message) bool {
	return l.load != nil && (m.IsRequest() || m.IsNotification()) && !answeredFirst(m)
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
			}
		case msg := <-l.progress:
			e.log("info", "setup", "%s", msg)
		case ld := <-l.load:
			if !l.ready(ld) {
				return 1
			}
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

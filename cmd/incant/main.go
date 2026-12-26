// Command incant listens to the microphone and reports recognized
// commands to its clients in JSON-RPC (internal/protocol): over its own
// stdin and stdout (incant stdio), or as a daemon shared by every
// client of the user's session (incant daemon), which a client reaches
// through incant connect.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/recognizer"
)

var version = "0.4.0"

// levelSeconds is how much audio an input level report covers.
const levelSeconds = 5

// options are the engine's flags, which stdio and the daemon take, and
// connect passes to a daemon it starts.
type options struct {
	input, mode, modelDir, bpe, vadModel, frontEnd, record, dict, wake, vocab, graphCache string

	realtime, fast, parseOnly bool
	threads                   int
	thresh, score             float64
	silence                   *float64 // nil: what the model needs
	margin                    *float64 // nil: the mode's default
	hungAfter                 time.Duration
}

// optionalFloat is a flag that says whether it was given.
type optionalFloat struct {
	to       **float64
	positive bool // refuses others
}

func (f optionalFloat) String() string {
	if f.to == nil || *f.to == nil {
		return ""
	}
	return strconv.FormatFloat(**f.to, 'g', -1, 64)
}

func (f optionalFloat) Set(s string) error {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	if f.positive && !(v > 0 && v <= math.MaxFloat32) {
		return errors.New("must be above 0")
	}
	*f.to = &v
	return nil
}

func (o *options) flags(fs *flag.FlagSet) {
	fs.StringVar(&o.mode, "mode", "", "recognizer mode for this run: ctc, kws, hotwords or offline (default: the one incant model set chose)")
	fs.StringVar(&o.modelDir, "model", "", "model directory for this run (default: the one incant model set chose, else "+defaultModel+")")
	fs.StringVar(&o.bpe, "bpe-model", "", "sentencepiece model, if the model directory lacks bpe.model")
	fs.StringVar(&o.vadModel, "vad-model", "", "Silero VAD model for the hotwords, ctc and offline modes (default: silero_vad.onnx in the models directory)")
	fs.IntVar(&o.threads, "threads", 2, "recognizer threads")
	fs.StringVar(&o.frontEnd, "front-end", "normalize", "process input before recognition: highpass, normalize, both joined by +, or none")
	fs.Var(optionalFloat{to: &o.silence, positive: true}, "trailing-silence", "`seconds` of silence that end an utterance (hotwords, ctc, offline; default: what the model needs, 0.3 for one that is not streaming)")
	fs.Float64Var(&o.thresh, "threshold", 0, "keyword trigger threshold (kws)")
	fs.Float64Var(&o.score, "keywords-score", 0, "keyword boost (kws)")
	fs.Var(optionalFloat{to: &o.margin}, "switch-margin", "`seconds` after a phrase's last token where replay starts on a vocabulary switch, at the earliest; negative starts before it, for a model that stamps tokens after their sound (default: -0.5 for a streaming CTC model, else 0.05)")
	fs.StringVar(&o.dict, "dictation-model", "", "Parakeet or Moonshine model directory for dictated words, for this run (default: the one incant model set chose, else "+defaultDictation+" if installed; none: use the command graph)")
	fs.StringVar(&o.wake, "wake-model", "", "keyword spotting model directory that hears the wake phrase while asleep, for this run (default: the one incant model set chose, else "+defaultWake+" if installed; none: use the command model)")
	fs.StringVar(&o.graphCache, "graph-cache", "", "directory keeping built graphs across runs (default: incant/graphs in the user's cache directory; none: keep none)")
	fs.BoolVar(&o.parseOnly, "parse-only", false, "load no model and open no microphone: only take grammars and answer parse requests")
	fs.DurationVar(&o.hungAfter, "hung-after", 30*time.Second, "how long an owner may answer nothing, a ping included, while a phrase waits, before it gets no more and Incant sleeps; 0 never")
}

// stdioFlags are the flags only incant stdio takes: a file or a
// vocabulary are one client's, never a shared daemon's.
func (o *options) stdioFlags(fs *flag.FlagSet) {
	fs.StringVar(&o.input, "input", "", "read audio from a WAV file, or raw 16 kHz 16-bit PCM from stdin with -, instead of the microphone")
	fs.BoolVar(&o.realtime, "realtime", true, "with -input, play the file in real time")
	fs.BoolVar(&o.fast, "fast", false, "with -input, decode as fast as possible")
	fs.StringVar(&o.record, "record", "", "also write all captured audio to this new WAV file")
	fs.StringVar(&o.vocab, "vocabulary", "", "JSON file holding setGrammar's params to apply at start, with every tag on; needed with -input -, where stdin carries audio")
}

const usage = `usage: incant <command> [flags]

Commands:
  connect     relay this process's stdin and stdout to the daemon, starting it if none answers
  status      print the daemon's state, version, clients and grammars
  clients     list the clients approved and those waiting
  allow       approve a client: incant allow [executable]
  revoke      take an approval back: incant revoke <executable>
  base        show the base vocabulary, or change it: incant base [wake <words> | rename <word> <to> | separator optional|required | reset]
  conformance check a grammar's parses against cases: incant conformance [VOCABULARY] CASES
  lint        warn of a grammar's words and templates before measuring: incant lint GRAMMAR
  model       find, add, list, set and remove models: incant model -h
  endpoint    print the daemon's socket, starting the daemon if none answers
  stdio       run the engine on this process's stdin and stdout, without a daemon
  daemon      run the daemon (connect starts it)
  version     print the version

Run incant <command> -h for a command's flags.
`

func main() {
	if exe, _ := selfExe(); len(os.Args) == 1 {
		// Incant.app opened with no arguments, as Launch Services may.
		if _, ok := appBundle(exe); ok {
			os.Exit(runDaemon(nil))
		}
	}
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var code int
	switch cmd {
	case "stdio":
		code = runStdio(args)
	case "daemon":
		code = runDaemon(args)
	case "connect":
		code = runConnect(args)
	case "endpoint":
		code = runEndpoint(args)
	case "status":
		code = runStatus(args)
	case "clients":
		code = runClients(args)
	case "allow":
		code = runAllow(args)
	case "revoke":
		code = runRevoke(args)
	case "base":
		code = runBase(args)
	case "conformance":
		code = runConformance(args)
	case "lint":
		code = runLint(args)
	case "model":
		code = runModel(args)
	case "version", "-version", "--version":
		fmt.Printf("incant %s, protocol %d\n", version, protocol.Version)
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "incant: no command %q\n\n%s", cmd, usage)
		code = 2
	}
	os.Exit(code)
}

// parseFlags parses args with fs, exiting on a bad flag.
func parseFlags(fs *flag.FlagSet, args []string) {
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if fs.NArg() > 0 && fs.Name() != "allow" && fs.Name() != "revoke" && fs.Name() != "base" {
		fmt.Fprintf(os.Stderr, "incant %s: unexpected %q\n", fs.Name(), fs.Arg(0))
		os.Exit(2)
	}
}

func runStdio(args []string) int {
	var o options
	fs := flag.NewFlagSet("stdio", flag.ContinueOnError)
	o.flags(fs)
	o.stdioFlags(fs)
	parseFlags(fs, args)
	if o.fast {
		o.realtime = false
	}
	logger := log.New(os.Stderr, "incant: ", log.Lmicroseconds)
	e := newEngine(logger)
	e.hungAfter = o.hungAfter
	if c, err := loadConfig(); err == nil {
		e.config = c
		e.base = e.baseOf(c.Base)
	} else {
		logger.Printf("reading the config: %v", err)
	}
	s := newSession(protocol.NewConn(os.Stdin, os.Stdout), "", true)
	e.connect(s)
	events := make(chan event)
	if o.input != "-" {
		go read(s, logger, events)
	}
	l := &loop{e: e, events: events, logger: logger}
	if err := l.start(&o); err != nil {
		return 1
	}
	defer l.stop()
	return l.run(func(ev event) bool {
		logger.Print("stdin closed, exiting")
		return true
	})
}

// event is a message from a client, or the end of its connection.
type event struct {
	s              *session
	m              protocol.Message
	joined, closed bool
}

// read sends the client's messages as events, then that it is gone.
func read(s *session, logger *log.Logger, events chan<- event) {
	for {
		m, err := s.conn.Read()
		var perr *protocol.Error
		if errors.As(err, &perr) {
			logger.Printf("ignoring a malformed message: %v", err)
			continue
		}
		if err != nil {
			if err != io.EOF {
				logger.Printf("reading a client: %v", err)
			}
			events <- event{s: s, closed: true}
			return
		}
		events <- event{s: s, m: m}
	}
}

// selfExe is this binary's file, though it was started through a link.
func selfExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// modelsDirs are where models are looked for: next to the binary, or
// to its app bundle on macOS, as a development build keeps them, then
// Incant's data directory, where incant model add puts them.
func modelsDirs() []string {
	exe, _ := selfExe()
	beside := filepath.Dir(exe)
	if app, ok := appBundle(exe); ok {
		beside = filepath.Dir(app)
	}
	dirs := []string{filepath.Join(beside, "models")}
	if d, err := dataDir(); err == nil {
		dirs = append(dirs, filepath.Join(d, "models"))
	}
	return dirs
}

// modelPath is name in the first models directory holding it, else in
// the first.
func modelPath(name string) string {
	dirs := modelsDirs()
	for _, d := range dirs {
		if p := filepath.Join(d, name); exists(p) {
			return p
		}
	}
	return filepath.Join(dirs[len(dirs)-1], name)
}

// recognizerConfig is what the engine loads: the flags, else what c
// chooses.
func (o *options) recognizerConfig(c config, logger *log.Logger) (recognizer.Config, protocol.Capabilities, error) {
	ch := c.chosen()
	mode, dir := o.mode, o.modelDir
	switch {
	case dir != "" && mode == "":
		if mode, _ = readModel(dir).commandMode(""); mode == "" {
			mode = defaultMode
		}
	case dir == "":
		dir = modelPath(ch.model)
		if !exists(dir) {
			return recognizer.Config{}, protocol.Capabilities{}, noModel(ch.model)
		}
		if mode == "" {
			mode = ch.mode
		} else if _, err := readModel(dir).commandMode(mode); err != nil {
			return recognizer.Config{}, protocol.Capabilities{}, fmt.Errorf("-mode %s needs -model: %v", mode, err)
		}
	}
	vad := o.vadModel
	if vad == "" {
		vad = modelPath(vadName)
	}
	dict := o.dict
	switch {
	case dict == "none":
		dict = ""
	case dict == "" && ch.dictation != "":
		if dict = modelPath(ch.dictation); !exists(dict) {
			logger.Printf("the dictation model %s is not installed: hearing without dictation", ch.dictation)
			dict = ""
		}
	}
	if dict != "" {
		logger.Printf("dictation model %s", dict)
	}
	wake := o.wake
	switch {
	case wake == "none":
		wake = ""
	case wake == "" && ch.wake != "":
		if wake = modelPath(ch.wake); !exists(wake) {
			logger.Printf("the wake model %s is not installed: hearing the wake phrase with the command model", ch.wake)
			wake = ""
		}
	}
	if wake != "" {
		logger.Printf("wake model %s", wake)
	}
	graphs := ""
	if o.graphCache != "none" {
		graphs = o.graphCache
		if graphs == "" {
			if d, err := cacheDir(); err == nil {
				graphs = filepath.Join(d, "graphs")
			}
		}
	}
	// -0.5 is measured on NeMo's streaming CTC, which stamps tokens late.
	margin := 0.05
	if o.margin != nil {
		margin = *o.margin
	} else if _, streaming := streams(mode, dir); streaming && mode == "ctc" {
		margin = -0.5
	}
	return recognizer.Config{
		Mode: mode, ModelDir: dir, BPEModel: o.bpe, VADModel: vad, Int8: true, Threads: o.threads,
		TrailingSilence: float32(o.trailingSilence(mode, dir)), Threshold: float32(o.thresh), KeywordsScore: float32(o.score),
		SwitchMargin: float32(margin), DictationModel: dict, WakeModel: wake, FrontEnd: o.frontEnd, GraphCache: graphs, Log: logger.Printf,
	}, protocol.Capabilities{Recognizer: "sherpa", Mode: mode, FrontEnd: o.frontEnd, Dictation: dict != ""}, nil
}

// flagsChooseModels says the flags choose a model or mode, which win
// over the config.
func (o *options) flagsChooseModels() bool {
	return o.mode != "" || o.modelDir != "" || o.dict != "" || o.wake != ""
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

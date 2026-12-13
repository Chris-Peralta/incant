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
	"os"
	"path/filepath"
	"time"

	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/recognizer"
)

var version = "0.0.4"

const defaultDictation = "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8"

// levelSeconds is how much audio an input level report covers.
const levelSeconds = 5

var defaultModels = map[string]string{
	"kws":      "sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01",
	"hotwords": "sherpa-onnx-streaming-zipformer-en-20M-2023-02-17",
	"ctc":      "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms",
	"offline":  "sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8",
}

// options are the engine's flags, which stdio and the daemon take, and
// connect passes to a daemon it starts.
type options struct {
	input, mode, modelDir, bpe, vadModel, frontEnd, record, dict, vocab, graphCache string

	realtime, fast, parseOnly      bool
	threads                        int
	silence, thresh, score, margin float64
	hungAfter                      time.Duration
}

func (o *options) flags(fs *flag.FlagSet) {
	fs.StringVar(&o.mode, "mode", "ctc", "recognizer mode: ctc, kws, hotwords or offline")
	fs.StringVar(&o.modelDir, "model", "", "model directory (default: <default model for mode> in the models directory)")
	fs.StringVar(&o.bpe, "bpe-model", "", "sentencepiece model, if the model directory lacks bpe.model")
	fs.StringVar(&o.vadModel, "vad-model", "", "Silero VAD model for the hotwords, ctc and offline modes (default: silero_vad.onnx in the models directory)")
	fs.IntVar(&o.threads, "threads", 2, "recognizer threads")
	fs.StringVar(&o.frontEnd, "front-end", "normalize", "process input before recognition: highpass, normalize, both joined by +, or none")
	fs.Float64Var(&o.silence, "trailing-silence", 0.9, "seconds of silence that end an utterance (hotwords, ctc, offline); must exceed the model lookahead")
	fs.Float64Var(&o.thresh, "threshold", 0, "keyword trigger threshold (kws)")
	fs.Float64Var(&o.score, "keywords-score", 0, "keyword boost (kws)")
	fs.Float64Var(&o.margin, "switch-margin", 0.05, "seconds after a phrase's last token where replay starts on a vocabulary switch, at the earliest")
	fs.StringVar(&o.dict, "dictation-model", "", "Parakeet or Moonshine model directory for dictated words (default: "+defaultDictation+" in the models directory, if present; none: use the command graph)")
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
	fs.StringVar(&o.vocab, "vocabulary", "", "JSON file holding setGrammar's params to apply at start; needed with -input -, where stdin carries audio")
}

const usage = `usage: incant <command> [flags]

Commands:
  connect     relay this process's stdin and stdout to the daemon, starting it if none answers
  status      print the daemon's state, version, clients and grammars
  clients     list the clients approved and those waiting
  allow       approve a client: incant allow [executable]
  revoke      take an approval back: incant revoke <executable>
  base        show the base vocabulary, or change it: incant base [wake <words> | rename <word> <to> | reset]
  conformance check a grammar's parses against cases: incant conformance [VOCABULARY] CASES
  lint        warn of a grammar's words and templates before measuring: incant lint GRAMMAR
  setup       download the models into Incant's data directory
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
	case "setup":
		code = runSetup(args)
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
	e.silence, e.hungAfter = o.silence, o.hungAfter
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
// Incant's data directory, where incant setup puts them.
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

// recognizerConfig is what the engine loads, from the flags.
func (o *options) recognizerConfig(logger *log.Logger) (recognizer.Config, protocol.Capabilities) {
	dir := o.modelDir
	if dir == "" {
		dir = modelPath(defaultModels[o.mode])
	}
	vad := o.vadModel
	if vad == "" {
		vad = modelPath("silero_vad.onnx")
	}
	dict := o.dict
	switch {
	case dict == "none":
		dict = ""
	case dict == "":
		if p := modelPath(defaultDictation); exists(p) {
			dict = p
		}
	}
	if dict != "" {
		logger.Printf("dictation model %s", dict)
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
	return recognizer.Config{
		Mode: o.mode, ModelDir: dir, BPEModel: o.bpe, VADModel: vad, Int8: true, Threads: o.threads,
		TrailingSilence: float32(o.silence), Threshold: float32(o.thresh), KeywordsScore: float32(o.score),
		SwitchMargin: float32(o.margin), DictationModel: dict, FrontEnd: o.frontEnd, GraphCache: graphs, Log: logger.Printf,
	}, protocol.Capabilities{Recognizer: "sherpa", Mode: o.mode, FrontEnd: o.frontEnd, Dictation: dict != ""}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

package main

import (
	"archive/tar"
	"bufio"
	"compress/bzip2"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/internal/daemon"
	"github.com/Chris-Peralta/incant/internal/recognizer"
)

// discard is a logger for what no one reads.
var discard = log.New(io.Discard, "", 0)

const releases = "https://github.com/k2-fsa/sherpa-onnx/releases/download/"

// releaseOf is the release a file is in.
func releaseOf(file string) string {
	if strings.Contains(file, "-kws-") {
		return "kws-models"
	}
	return "asr-models"
}

const modelUsage = `usage: incant model <command> [flags]

Models come from Sherpa-ONNX's asr-models and kws-models releases, from a
mirror (incant model add -mirror URL), or are unpacked by hand into a models
directory.

Commands:
  search   list the releases' models: incant model search [-all] [-refresh] [query]
  add      download a model: incant model add [-yes] <name>
  list     list the models installed and those chosen
  set      choose the command model, with -dictation the dictation model, or with -wake the one that hears the wake phrase: incant model set [-dictation | -wake] [-mode m] <name>; none turns those two off
  remove   delete a model Incant downloaded: incant model remove <name>

Run incant model <command> -h for a command's flags.
`

// modelIO is where a model command reads its answers and writes.
type modelIO struct {
	in       *bufio.Reader
	out, err io.Writer
	terminal bool // out is a terminal, where progress redraws one line
}

func runModel(args []string) int {
	if len(args) == 0 || slices.Contains([]string{"-h", "-help", "--help", "help"}, args[0]) {
		fmt.Print(modelUsage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	m := modelIO{in: bufio.NewReader(os.Stdin), out: os.Stdout, err: os.Stderr, terminal: isTerminal(os.Stdout)}
	return m.run(args[0], args[1:])
}

func (m modelIO) run(cmd string, args []string) int {
	commands := map[string]func([]string) error{
		"search": m.search, "add": m.add, "list": m.list, "set": m.set, "remove": m.remove,
	}
	f, ok := commands[cmd]
	if !ok {
		fmt.Fprintf(m.err, "incant model: no command %q\n\n%s", cmd, modelUsage)
		return 2
	}
	if err := f(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(m.err, "incant model %s: %v\n", cmd, err)
		return 1
	}
	return 0
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// flags parses args, which hold a name at most; -h prints usage, the
// flags, then about.
func (m modelIO) flags(fs *flag.FlagSet, args []string, usage string, about ...string) (string, error) {
	fs.SetOutput(m.err)
	fs.Usage = func() {
		fmt.Fprintf(m.err, "usage: %s\n", usage)
		fs.PrintDefaults()
		for _, a := range about {
			fmt.Fprintf(m.err, "\n%s\n", a)
		}
	}
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() > 1 {
		return "", fmt.Errorf("unexpected %q; usage: %s", fs.Arg(1), usage)
	}
	return fs.Arg(0), nil
}

// dataDir is Incant's data directory, where incant model add puts
// models: INCANT_DATA_DIR when set, as tests set it.
func dataDir() (string, error) {
	if d := os.Getenv("INCANT_DATA_DIR"); d != "" {
		return d, nil
	}
	if runtime.GOOS == "darwin" {
		return configDir()
	}
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "incant"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "incant"), nil
}

// ownModels is the models directory in Incant's data directory.
func ownModels() (string, error) {
	d, err := dataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "models"), nil
}

func (m modelIO) list(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	if name, err := m.flags(fs, args, "incant model list"); err != nil || name != "" {
		return firstErr(err, fmt.Errorf("unexpected %q", name))
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	ch := c.chosen()
	all := installedModels()
	found := false
	for _, dir := range modelsDirs() {
		models := all[dir]
		if len(models) == 0 {
			continue
		}
		found = true
		fmt.Fprintf(m.out, "%s:\n", dir)
		for _, md := range models {
			mark, role := " ", ""
			switch {
			case md.path == modelPath(ch.model):
				mark, role = "*", fmt.Sprintf("command model, %s mode", ch.mode)
			case ch.dictation != "" && md.path == modelPath(ch.dictation):
				mark, role = "*", "dictation model"
			case ch.wake != "" && md.path == modelPath(ch.wake):
				mark, role = "*", "wake model"
			}
			fmt.Fprintf(m.out, "%s %-62s %-34s %8s  %s\n", mark, md.name, modesOf(md), mb(md.size), role)
		}
	}
	if !found {
		fmt.Fprintln(m.out, "No models are installed.\nTo see the models you can download: incant model search\nTo download one: incant model add NAME")
	} else if ch.model == "" && slices.ContainsFunc(slices.Concat(slices.Collect(maps.Values(all))...), model.hearsCommands) {
		fmt.Fprintln(m.out, "You have not chosen a command model. To choose one: incant model set NAME")
	} else if ch.model == "" {
		fmt.Fprintln(m.out, "You need a command model, and none is installed.\nTo see the models you can download: incant model search\nTo download one: incant model add NAME")
	} else if !exists(modelPath(ch.model)) {
		fmt.Fprintf(m.out, "Your command model, %s, is not installed. To download it: incant model add %s\n", ch.model, ch.model)
	}
	if ch.model == "" || !exists(modelPath(ch.model)) {
		return nil // set checks the others with it
	}
	for _, r := range []struct{ set, mode, role string }{
		{c.Dictation, "dictation", "dictation"}, {c.Wake, "kws", "wake"},
	} {
		for _, models := range all {
			if r.set == "" && slices.ContainsFunc(models, func(md model) bool { return md.mode == r.mode }) {
				fmt.Fprintf(m.out, "You have a %s model installed but are not using it. To use it: incant model set -%s NAME\n", r.role, r.role)
				break
			}
		}
	}
	return nil
}

// modesOf is what list says a model runs.
func modesOf(md model) string {
	switch {
	case md.layout == "vad":
		return "vad"
	case md.layout == "unknown":
		return "unknown (no mode in incant " + version + ")"
	case md.mode != "":
		return md.mode
	}
	return strings.Join(md.modes, "/")
}

func firstErr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

// checkModel loads a model with cfg, failing with Sherpa-ONNX's reason,
// and builds the asleep vocabulary, so tokens that cannot spell the
// wake phrase fail too. With a wake model, it checks that alone. Tests
// replace it.
var checkModel = func(cfg recognizer.Config) error {
	c, _ := loadConfig()
	b := base.Default().Changed(c.Base)
	if cfg.WakeModel != "" {
		return recognizer.CheckWake(cfg.WakeModel, b.Wake)
	}
	rec, err := recognizer.New(cfg)
	if err != nil {
		return err
	}
	defer rec.Close()
	if br, ok := rec.(recognizer.Builder); ok {
		_, err = br.Build(recognizer.Vocabulary{Asleep: true, Base: b})
	}
	return err
}

// swapHelp is how set swaps a running daemon's model.
const swapHelp = `incant model set swaps a running daemon's model with its clients connected,
nothing to stop: the model before keeps hearing until the new one is loaded,
and stays if the new one fails to load (the daemon's log says why).
The exception: a daemon started with -mode, -model, -dictation-model or
-wake-model keeps its models, and changing those flags takes effect only once every client has
disconnected and one connects again.

incant model set -dictation none and incant model set -wake none turn that
model off: the command model then hears dictation, or the wake phrase.`

func (m modelIO) set(args []string) error {
	fs := flag.NewFlagSet("set", flag.ContinueOnError)
	dictation := fs.Bool("dictation", false, "set the dictation model, not the command model")
	wake := fs.Bool("wake", false, "set the model that hears the wake phrase while asleep, not the command model")
	mode := fs.String("mode", "", "the mode the command model runs, when it may run more than one: ctc, hotwords or offline")
	usage := "incant model set [-dictation | -wake] [-mode m] <name>"
	name, err := m.flags(fs, args, usage, swapHelp)
	if err != nil {
		return err
	}
	if name == "" {
		return fmt.Errorf("name a model; usage: %s", usage)
	}
	if *dictation && *wake {
		return fmt.Errorf("choose one of -dictation and -wake; usage: %s", usage)
	}
	if name == none && (*dictation || *wake) {
		return m.choose(*dictation, *wake, none, "")
	}
	md, ok := installed(name)
	if !ok {
		return fmt.Errorf("%s is not installed: incant model add %s", name, name)
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	o := options{threads: 1, frontEnd: "none", graphCache: "none", dict: "none", wake: "none"}
	switch {
	case *dictation:
		if err := md.fitsDictation(); err != nil {
			return err
		}
		o.dict = md.path
	case *wake:
		if err := md.fitsWake(); err != nil {
			return err
		}
		o.wake = md.path
	default:
		if o.mode, err = md.commandMode(*mode); err != nil {
			return err
		}
		o.modelDir = md.path
	}
	cfg, _, err := o.recognizerConfig(c, discard)
	if err != nil {
		return err
	}
	if !exists(cfg.VADModel) {
		return fmt.Errorf("no VAD, which every command mode needs: incant model add %s", vadName)
	}
	fmt.Fprintf(m.out, "loading %s to check it\n", md.path)
	if err := checkModel(cfg); err != nil {
		return fmt.Errorf("%s cannot run: %v", name, err)
	}
	return m.choose(*dictation, *wake, name, o.mode)
}

// choose saves name as the dictation, wake or else command model.
func (m modelIO) choose(dictation, wake bool, name, mode string) error {
	err := updateConfig(func(c *config) {
		switch {
		case dictation:
			c.Dictation = name
		case wake:
			c.Wake = name
		default:
			c.Model, c.Mode = name, mode
		}
	})
	if err != nil {
		return err
	}
	switch {
	case dictation:
		fmt.Fprintf(m.out, "dictation model: %s\n", name)
	case wake:
		fmt.Fprintf(m.out, "wake model: %s\n", name)
	default:
		fmt.Fprintf(m.out, "command model: %s, %s mode\n", name, mode)
		m.tellSilence(mode, modelPath(name))
	}
	m.tellDaemon()
	return nil
}

// tellSilence says what trailing silence a streaming model gets, and
// warns when the running daemon's flag is too short for it.
func (m modelIO) tellSilence(mode, dir string) {
	if _, streaming := streams(mode, dir); !streaming {
		return
	}
	var o options
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	o.flags(fs)
	if st, err := daemonStatus(); err == nil {
		fs.Parse(st.Args)
	}
	if short := o.shortSilence(mode, dir); short != "" {
		fmt.Fprintf(m.out, "warning: %s\n", short)
		return
	}
	fmt.Fprintf(m.out, "trailing silence: %g s\n", o.trailingSilence(mode, dir))
}

// tellDaemon says when a running daemon hears with the models chosen.
func (m modelIO) tellDaemon() {
	st, err := daemonStatus()
	if err != nil {
		return
	}
	var o options
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	o.flags(fs)
	if fs.Parse(st.Args) == nil && o.flagsChooseModels() {
		fmt.Fprintf(m.out, "The running daemon's flags (%s) choose its models: it keeps them until every client has disconnected and one connects again.\n",
			strings.Join(st.Args, " "))
		return
	}
	fmt.Fprintln(m.out, "The running daemon changes over within 2 s, hearing as before until then.")
}

func (m modelIO) remove(args []string) error {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	usage := "incant model remove <name>"
	name, err := m.flags(fs, args, usage)
	if err != nil {
		return err
	}
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("name a model; usage: %s", usage)
	}
	own, err := ownModels()
	if err != nil {
		return err
	}
	p := filepath.Join(own, name)
	if !exists(p) {
		if where := modelPath(name); exists(where) {
			return fmt.Errorf("%s is not Incant's to delete", where)
		}
		return fmt.Errorf("%s is not installed", name)
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	ch := c.chosen()
	switch {
	case name == ch.model:
		return fmt.Errorf("%s is the command model: set another first", name)
	case name == ch.dictation:
		return fmt.Errorf("%s is the dictation model: set another first, or none (incant model set -dictation none)", name)
	case name == ch.wake:
		return fmt.Errorf("%s is the wake model: set another first, or none (incant model set -wake none)", name)
	case name == vadName && ch.model != "" && exists(modelPath(ch.model)):
		return fmt.Errorf("the command model %s needs the VAD", ch.model)
	}
	unlock, err := lockModels(own, func(string) {})
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.RemoveAll(p); err != nil {
		return err
	}
	fmt.Fprintf(m.out, "removed %s\n", p)
	return nil
}

// lockModels holds the models directory's lock, one add at a time,
// and removes what an add stopped midway left.
func lockModels(dir string, report func(string)) (func(), error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".add.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if daemon.Lock(lock, false) != nil {
		report("waiting for another incant model add to finish")
		if err := daemon.Lock(lock, true); err != nil {
			lock.Close()
			return nil, err
		}
	}
	for _, pattern := range []string{".download-*", ".unpack-*"} {
		left, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, p := range left {
			os.RemoveAll(p)
		}
	}
	return func() { lock.Close() }, nil
}

// source is where archives come from: their releases, or a mirror's URL
// or directory.
type source string

// open opens a file of release.
func (s source) open(release, file string) (io.ReadCloser, int64, error) {
	url := releases + release + "/" + file
	switch {
	case s == "":
	case strings.HasPrefix(string(s), "http://") || strings.HasPrefix(string(s), "https://"):
		url = strings.TrimSuffix(string(s), "/") + "/" + file
	default:
		f, err := os.Open(filepath.Join(string(s), file))
		if err != nil {
			return nil, 0, err
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, 0, err
		}
		return f, info.Size(), nil
	}
	resp, err := httpGet(url)
	if err != nil {
		return nil, 0, err
	}
	return resp.Body, resp.ContentLength, nil
}

// check refuses a mirror over plain HTTP, but on this machine.
func (s source) check() error {
	u, err := url.Parse(string(s))
	if err != nil || u.Scheme != "http" {
		return nil
	}
	if ip := net.ParseIP(u.Hostname()); u.Hostname() == "localhost" || ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("the mirror %s is plain HTTP: use https", s)
}

func (s source) url(file string) string {
	switch {
	case s == "":
		return releases + releaseOf(file) + "/" + file
	case strings.HasPrefix(string(s), "http://") || strings.HasPrefix(string(s), "https://"):
		return strings.TrimSuffix(string(s), "/") + "/" + file
	}
	return filepath.Join(string(s), file)
}

func httpGet(url string) (*http.Response, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "incant/"+version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp, nil
}

// sums are a release's checksum.txt: each file's SHA-256.
func (s source) sums(release string) (map[string]string, error) {
	r, _, err := s.open(release, "checksum.txt")
	if err != nil {
		return nil, fmt.Errorf("the release's checksum.txt: %v", err)
	}
	defer r.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 {
			continue
		}
		if isSum(f[0]) {
			f[0], f[1] = f[1], f[0]
		}
		if isSum(f[1]) {
			out[strings.TrimPrefix(f[0], "*")] = strings.ToLower(f[1])
		}
	}
	return out, sc.Err()
}

func isSum(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 64 && err == nil
}

// assetOf is the release's file for a model's name.
func assetOf(name string) string {
	if strings.HasSuffix(name, ".onnx") {
		return name
	}
	return name + ".tar.bz2"
}

func (m modelIO) add(args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "download without asking, for a client that runs incant model add without a terminal")
	mirror := fs.String("mirror", "", "fetch the archives and checksum.txt from this URL or directory instead of the release")
	usage := "incant model add [-yes] <name>"
	name, err := m.flags(fs, args, usage)
	if err != nil {
		return err
	}
	name = strings.TrimSuffix(name, ".tar.bz2")
	if name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("name a model of Sherpa-ONNX's asr-models or kws-models release (incant model search lists them); usage: %s", usage)
	}
	// Every command model needs the VAD, and a model's role is known only
	// once unpacked; a dictation model is no use without a command model.
	var names []string
	for _, n := range []string{name, vadName} {
		if !exists(modelPath(n)) && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) > 0 {
		if done, err := m.download(source(*mirror), names, *yes); err != nil || !done {
			return err
		}
	}
	md := readModel(modelPath(name))
	fmt.Fprintf(m.out, "have %s\n", md.path)
	if md.layout == "unknown" {
		fmt.Fprintf(m.out, "incant %s has no mode for its files, so incant model set will refuse it; a newer Incant may run it.\n", version)
		return nil
	}
	return m.setIfNone(md)
}

// download fetches names from src into Incant's models directory, once
// agreed to; it says whether it was.
func (m modelIO) download(src source, names []string, yes bool) (bool, error) {
	if err := src.check(); err != nil {
		return false, err
	}
	listed := map[string]map[string]string{}
	sums := map[string]string{}
	for _, n := range names {
		file := assetOf(n)
		r := releaseOf(file)
		if listed[r] == nil {
			var err error
			if listed[r], err = src.sums(r); err != nil {
				return false, err
			}
		}
		sum, ok := listed[r][file]
		if !ok && src != "" {
			return false, fmt.Errorf("%s is not in the checksum.txt at %s", file, src)
		}
		if !ok {
			return false, fmt.Errorf("%s is not in Sherpa-ONNX's %s release (incant model search lists them)", file, r)
		}
		sums[n] = sum
	}
	fmt.Fprintln(m.out, "incant model add will download:")
	for _, n := range names {
		fmt.Fprintf(m.out, "  %s\n", src.url(assetOf(n)))
	}
	if !yes {
		fmt.Fprint(m.out, "Download? (y/n) ")
		answer, _ := m.in.ReadString('\n')
		if a := strings.TrimSpace(strings.ToLower(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(m.out, "nothing downloaded")
			return false, nil
		}
	}
	own, err := ownModels()
	if err != nil {
		return false, err
	}
	unlock, err := lockModels(own, func(s string) { fmt.Fprintln(m.out, s) })
	if err != nil {
		return false, err
	}
	defer unlock()
	for _, n := range names {
		if exists(modelPath(n)) {
			continue // another add, which this one waited for, did it
		}
		if err := m.fetch(src, assetOf(n), sums[n], own); err != nil {
			return false, fmt.Errorf("%s: %v", assetOf(n), err)
		}
	}
	return true, nil
}

// setIfNone sets md for its role when no model is set for it.
func (m modelIO) setIfNone(md model) error {
	c, err := loadConfig()
	if err != nil {
		return err
	}
	if mode, err := md.commandMode(""); err == nil {
		if c.Model == md.name {
			return nil
		}
		if c.Model != "" {
			fmt.Fprintf(m.out, "To hear with it: incant model set %s\n", md.name)
			return nil
		}
		fmt.Fprintf(m.out, "command model: %s, %s mode\n", md.name, mode)
		m.tellSilence(mode, md.path)
		return updateConfig(func(c *config) { c.Model, c.Mode = md.name, mode })
	}
	if md.fitsDictation() == nil {
		if c.Dictation != "" && c.Dictation != md.name {
			fmt.Fprintf(m.out, "To dictate with it: incant model set -dictation %s\n", md.name)
			return nil
		}
		fmt.Fprintf(m.out, "dictation model: %s\n", md.name)
		return updateConfig(func(c *config) { c.Dictation = md.name })
	}
	if md.fitsWake() == nil {
		if c.Wake != "" && c.Wake != md.name {
			fmt.Fprintf(m.out, "To hear the wake phrase with it: incant model set -wake %s\n", md.name)
			return nil
		}
		if err := checkModel(recognizer.Config{WakeModel: md.path}); err != nil {
			fmt.Fprintf(m.out, "Not set as the wake model: %v\n", err)
			return nil
		}
		fmt.Fprintf(m.out, "wake model: %s\n", md.name)
		return updateConfig(func(c *config) { c.Wake = md.name })
	}
	return nil
}

// fetch downloads file, checks its SHA-256 and installs it into dir.
// Nothing is installed from a file that does not match.
func (m modelIO) fetch(src source, file, sum, dir string) error {
	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	r, size, err := src.open(releaseOf(file), file)
	if err != nil {
		return err
	}
	defer r.Close()
	h := sha256.New()
	p := &progress{name: file, size: size, out: m.out, terminal: m.terminal, start: time.Now(), last: time.Now()}
	_, err = io.Copy(io.MultiWriter(tmp, h, p), r)
	p.done()
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("SHA-256 %s, not the release's %s: the download is damaged or cut off", got, sum)
	}
	if !strings.HasSuffix(file, ".tar.bz2") {
		return os.Rename(tmp.Name(), filepath.Join(dir, file))
	}
	fmt.Fprintf(m.out, "unpacking %s\n", file)
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return unpack(tmp, strings.TrimSuffix(file, ".tar.bz2"), dir)
}

// unpack takes every file under name/ in the archive into dir/name, in
// place only once all are out.
func unpack(r io.Reader, name, dir string) error {
	stage, err := os.MkdirTemp(dir, ".unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	tr := tar.NewReader(bzip2.NewReader(r))
	found := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		rel, ok := strings.CutPrefix(path.Clean(hdr.Name), name+"/")
		if !ok || !filepath.IsLocal(rel) {
			continue
		}
		target := filepath.Join(stage, filepath.FromSlash(rel))
		switch hdr.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0o755)
		case tar.TypeReg:
			err = writeFile(target, tr)
			found = true
		}
		if err != nil {
			return err
		}
	}
	if !found {
		return fmt.Errorf("the archive holds no files under %s/", name)
	}
	target := filepath.Join(dir, name)
	os.RemoveAll(target)
	return os.Rename(stage, target)
}

func writeFile(p string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return firstErr(err, f.Close())
}

// progress shows a download's progress: on a terminal one line redrawn,
// else a line every few seconds.
type progress struct {
	name     string
	size, n  int64
	out      io.Writer
	terminal bool
	start    time.Time
	last     time.Time
}

func (p *progress) Write(b []byte) (int, error) {
	if p.n == 0 && !p.terminal {
		fmt.Fprintf(p.out, "downloading %s, %s\n", p.name, mb(p.size))
	}
	p.n += int64(len(b))
	every := 3 * time.Second
	if p.terminal {
		every = 200 * time.Millisecond
	}
	if time.Since(p.last) > every {
		p.last = time.Now()
		p.show()
	}
	return len(b), nil
}

func (p *progress) done() {
	p.show()
	if p.terminal {
		fmt.Fprintln(p.out)
	}
}

func (p *progress) show() {
	if !p.terminal {
		fmt.Fprintf(p.out, "downloading %s: %s of %s\n", p.name, mb(p.n), mb(p.size))
		return
	}
	if p.size <= 0 {
		fmt.Fprintf(p.out, "\r%s %s", p.name, mb(p.n))
		return
	}
	const width = 30
	frac := float64(p.n) / float64(p.size)
	bar := strings.Repeat("=", int(frac*width)) + strings.Repeat(" ", width-int(frac*width))
	secs := time.Since(p.start).Seconds()
	rate := float64(p.n) / max(secs, 0.001)
	left := time.Duration(float64(p.size-p.n)/max(rate, 1)) * time.Second
	fmt.Fprintf(p.out, "\r%s [%s] %3.0f%% %s of %s, %.1f MB/s, %v left ", p.name, bar, frac*100,
		mb(p.n), mb(p.size), rate/1e6, left.Round(time.Second))
}

func mb(n int64) string {
	if n <= 0 {
		return "size unknown"
	}
	return fmt.Sprintf("%.0f MB", float64(n)/1e6)
}

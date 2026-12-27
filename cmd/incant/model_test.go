package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/daemon"
	"github.com/Chris-Peralta/incant/internal/fixture"
	"github.com/Chris-Peralta/incant/internal/protocol"
	"github.com/Chris-Peralta/incant/internal/recognizer"
)

// store is a user's models, config and cache, and a mirror of the
// release to add from.
type store struct {
	t                    *testing.T
	models, mirror, conf string
}

func newStore(t *testing.T) *store {
	data := t.TempDir()
	s := &store{t: t, models: filepath.Join(data, "models"), mirror: t.TempDir(), conf: t.TempDir()}
	os.Mkdir(s.models, 0o755)
	t.Setenv("INCANT_DATA_DIR", data)
	t.Setenv("INCANT_CONFIG_DIR", s.conf)
	t.Setenv("INCANT_CACHE_DIR", t.TempDir())
	t.Setenv(daemon.RuntimeVar, t.TempDir()) // no daemon of the user's answers
	checked := checkModel
	checkModel = func(recognizer.Config) error { return nil }
	t.Cleanup(func() { checkModel = checked })
	return s
}

// model makes a model's directory, of files with these names, in dir.
// Its model.onnx is a CTC model's, streaming if the name says so.
func (s *store) model(dir, name string, files ...string) string {
	p := filepath.Join(dir, name)
	for _, f := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(p, f)), 0o755)
		content := []byte(f)
		if f == "model.onnx" {
			content = fixture.ONNX(fixture.CTCMetadata(strings.Contains(name, "streaming")))
		}
		os.WriteFile(filepath.Join(p, f), content, 0o644)
	}
	return p
}

var (
	ctcFiles        = []string{"model.onnx", "tokens.txt"}
	transducerFiles = []string{"encoder.int8.onnx", "decoder.int8.onnx", "joiner.int8.onnx", "tokens.txt"}
	moonshineFiles  = []string{"encoder_model.ort", "decoder_model_merged.ort", "tokens.txt"}
)

// publish puts a model's archive in the mirror, its files under its
// name, and lists every file of the mirror in checksum.txt.
func (s *store) publish(name string, files ...string) {
	s.t.Helper()
	if _, err := exec.LookPath("bzip2"); err != nil {
		s.t.Skip("no bzip2 to make an archive with")
	}
	src := s.t.TempDir()
	s.model(src, name, files...)
	archive := filepath.Join(s.mirror, name+".tar.bz2")
	if out, err := exec.Command("tar", "cjf", archive, "-C", src, name).CombinedOutput(); err != nil {
		s.t.Fatalf("%v: %s", err, out)
	}
	s.sums()
}

func (s *store) publishVAD() {
	os.WriteFile(filepath.Join(s.mirror, vadName), []byte("vad"), 0o644)
	s.sums()
}

func (s *store) sums() {
	var b strings.Builder
	entries, _ := os.ReadDir(s.mirror)
	for _, e := range entries {
		if e.Name() != "checksum.txt" {
			data, _ := os.ReadFile(filepath.Join(s.mirror, e.Name()))
			h := sha256.Sum256(data)
			fmt.Fprintf(&b, "%s\t%s\n", e.Name(), hex.EncodeToString(h[:]))
		}
	}
	os.WriteFile(filepath.Join(s.mirror, "checksum.txt"), []byte(b.String()), 0o644)
}

// incant runs incant model with args, answering its questions from in.
func (s *store) incant(in string, args ...string) (string, error) {
	var out, errs bytes.Buffer
	m := modelIO{in: bufio.NewReader(strings.NewReader(in)), out: &out, err: &errs}
	code := m.run(args[0], args[1:])
	var err error
	if code != 0 {
		err = fmt.Errorf("exit %d: %s", code, errs.String())
	}
	return out.String() + errs.String(), err
}

func (s *store) config() config {
	c, err := loadConfig()
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

// files are the names in the user's models directory, but the lock.
func (s *store) files() []string {
	entries, _ := os.ReadDir(s.models)
	var out []string
	for _, e := range entries {
		if e.Name() != ".add.lock" {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestListShowsEachModelWithItsModeAndTheChosenOnes(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-streaming-ctc", ctcFiles...)
	s.model(s.models, "a-streaming-zipformer", transducerFiles...)
	s.model(s.models, "some-transducer", transducerFiles...)
	s.model(s.models, "a-ctc", ctcFiles...)
	s.model(s.models, "a-small-zipformer", "ctc-epoch-30.onnx", "tokens.txt")
	s.model(s.models, "parakeet-big", transducerFiles...)
	s.model(s.models, "notes", "README.md")
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	updateConfig(func(c *config) { c.Model, c.Mode, c.Dictation = "a-streaming-ctc", "ctc", "parakeet-big" })
	out, err := s.incant("", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range [][]string{
		{"*", "a-streaming-ctc", "ctc", "command model, ctc mode"},
		{"a-streaming-zipformer", "hotwords"},
		{"some-transducer", "hotwords/offline/dictation"},
		{"a-ctc", "ctc"},
		{"a-small-zipformer", "unknown (no mode in incant " + version + ")"},
		{"*", "parakeet-big", "dictation", "dictation model"},
		{"notes", "unknown (no mode in incant " + version + ")"},
		{vadName, "vad"},
	} {
		if !slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool {
			return !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(l, w) })
		}) {
			t.Errorf("no line with %q in:\n%s", want, out)
		}
	}
	if strings.Count(out, "*") != 2 {
		t.Errorf("marked other than the two chosen:\n%s", out)
	}
}

func TestListWithNothingInstalledSaysHowToAdd(t *testing.T) {
	s := newStore(t)
	out, err := s.incant("", "list")
	if err != nil || !strings.Contains(out, "incant model add") || !strings.Contains(out, "incant model search") {
		t.Errorf("%v:\n%s", err, out)
	}
}

func TestTheOfflineModesCheckedModelsAreSetWithIt(t *testing.T) {
	s := newStore(t)
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	s.model(s.models, offlineChecked[0], transducerFiles...)
	s.model(s.models, offlineChecked[1], moonshineFiles...)
	for _, name := range offlineChecked {
		if out, err := s.incant("", "set", name); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if c := s.config(); c.Model != name || c.Mode != "offline" {
			t.Errorf("set %s: %+v", name, c)
		}
	}
}

func TestSetRefusesWhatCannotHear(t *testing.T) {
	s := newStore(t)
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	s.model(s.models, "a-ctc", ctcFiles...)
	s.model(s.models, "a-transducer", transducerFiles...)
	s.model(s.models, "notes", "README.md")
	s.model(s.models, "a-small-zipformer", "ctc-epoch-30.onnx", "tokens.txt")
	giga := s.model(s.models, "giga-am", ctcFiles...)
	meta := fixture.CTCMetadata(false)
	meta["is_giga_am"] = "1"
	os.WriteFile(filepath.Join(giga, "model.onnx"), fixture.ONNX(meta), 0o644)
	updateConfig(func(c *config) { c.Model, c.Mode = "a-transducer", "hotwords" })
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"set", "absent"}, "incant model add absent"},
		{[]string{"set", "notes"}, "a newer Incant may run"},
		{[]string{"set", "a-small-zipformer"}, "NeMo CTC"},
		{[]string{"set", "giga-am"}, "GigaAM"},
		{[]string{"set", "a-transducer"}, "-mode"},
		{[]string{"set", "-mode", "offline", "a-ctc"}, "only ctc"},
		{[]string{"set", "-mode", "ctc", "a-transducer"}, "only hotwords or offline"},
		{[]string{"set", "-dictation", "a-ctc"}, "encoder*.onnx"},
	} {
		if out, err := s.incant("", c.args...); err == nil || !strings.Contains(out, c.says) {
			t.Errorf("%v: %v, %s", c.args, err, out)
		}
	}
	checkModel = func(recognizer.Config) error { return fmt.Errorf("the tokens cannot spell %q", "wake") }
	if out, err := s.incant("", "set", "a-ctc"); err == nil || !strings.Contains(out, "cannot spell") {
		t.Errorf("a model that fails to load: %v, %s", err, out)
	}
	if c := s.config(); c.Model != "a-transducer" || c.Mode != "hotwords" {
		t.Errorf("saved %+v", c)
	}
}

func TestACTCModelStreamingOrNotIsSetInTheCTCMode(t *testing.T) {
	s := newStore(t)
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	for _, name := range []string{"a-streaming-ctc", "a-ctc"} {
		s.model(s.models, name, ctcFiles...)
		if out, err := s.incant("", "set", name); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if c := s.config(); c.Model != name || c.Mode != "ctc" {
			t.Errorf("set %s: %+v, want the ctc mode", name, c)
		}
	}
}

func TestAConfigSavedWithACTCModelInTheOfflineModeStillHears(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-ctc", ctcFiles...)
	s.model(s.models, "a-transducer", transducerFiles...)
	for name, mode := range map[string]string{"a-ctc": "ctc", "a-transducer": "offline"} {
		cfg, caps, err := (&options{}).recognizerConfig(config{Model: name, Mode: "offline"}, discard)
		if err != nil || cfg.Mode != mode || caps.Mode != mode {
			t.Errorf("%s: %v, runs %q and tells clients %q, want %q", name, err, cfg.Mode, caps.Mode, mode)
		}
	}
}

func TestAnsweringNoInstallsNothing(t *testing.T) {
	s := newStore(t)
	s.publishVAD()
	s.publish("a-streaming-ctc", ctcFiles...)
	out, err := s.incant("n\n", "add", "-mirror", s.mirror, "a-streaming-ctc")
	if err != nil || !strings.Contains(out, filepath.Join(s.mirror, "a-streaming-ctc.tar.bz2")) {
		t.Errorf("%v: %s", err, out)
	}
	if got := s.files(); len(got) != 0 {
		t.Errorf("installed %v", got)
	}
}

func TestTheFirstCommandModelBringsTheVADAndIsSet(t *testing.T) {
	s := newStore(t)
	s.publish("a-streaming-ctc", append(ctcFiles, "test_wavs/0.wav")...)
	s.publishVAD()
	out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, "a-streaming-ctc")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.Contains(out, filepath.Join(s.mirror, vadName)) {
		t.Errorf("did not say it fetches the VAD:\n%s", out)
	}
	if got := s.files(); !slices.Equal(got, []string{"a-streaming-ctc", vadName}) {
		t.Errorf("installed %v", got)
	}
	if !exists(filepath.Join(s.models, "a-streaming-ctc", "test_wavs", "0.wav")) {
		t.Error("an archive's file was left out")
	}
	if c := s.config(); c.Model != "a-streaming-ctc" || c.Mode != "ctc" {
		t.Errorf("not set: %+v", c)
	}
	if strings.Contains(out, "\r") {
		t.Errorf("redrew a line without a terminal:\n%q", out)
	}
	s.publish("another-streaming-ctc", ctcFiles...)
	if out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, "another-streaming-ctc"); err != nil ||
		strings.Contains(out, vadName) || s.config().Model != "a-streaming-ctc" {
		t.Errorf("a second model: %v, %+v\n%s", err, s.config(), out)
	}
}

func TestAddChoosesAModelAlreadyInstalledWhenNoneIsSet(t *testing.T) {
	s := newStore(t)
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	s.model(s.models, "a-ctc", ctcFiles...)
	s.model(s.models, "another-ctc", ctcFiles...)
	for _, name := range []string{"a-ctc", "another-ctc"} {
		if out, err := s.incant("", "add", name); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if c := s.config(); c.Model != "a-ctc" || c.Mode != "ctc" {
		t.Errorf("chose %+v", c)
	}
}

func TestAddFetchesAMissingVADForAModelAlreadyInstalled(t *testing.T) {
	s := newStore(t)
	s.publishVAD()
	s.model(s.models, "a-ctc", ctcFiles...)
	out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, "a-ctc")
	if err != nil || !exists(filepath.Join(s.models, vadName)) || s.config().Model != "a-ctc" {
		t.Errorf("%v, %v, %+v: %s", err, s.files(), s.config(), out)
	}
}

func TestAMirrorWithoutTheVADIsRefusedBeforeDownloading(t *testing.T) {
	s := newStore(t)
	s.publish("a-ctc", ctcFiles...)
	srv, asked := s.server()
	if out, err := s.incant("", "add", "-yes", "-mirror", srv.URL, "a-ctc"); err == nil || !strings.Contains(out, vadName+" is not in") {
		t.Errorf("%v: %s", err, out)
	}
	if n := asked("a-ctc.tar.bz2"); n != 0 {
		t.Errorf("fetched the archive %d times", n)
	}
}

func TestListWithNoCommandModelSaysWhatWorks(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-kws-model", transducerFiles...)
	if out, err := s.incant("", "list"); err != nil || !strings.Contains(out, "incant model add") || strings.Contains(out, "incant model set") {
		t.Errorf("with none installed: %v: %s", err, out)
	}
	s.model(s.models, "a-ctc", ctcFiles...)
	if out, err := s.incant("", "list"); err != nil || !strings.Contains(out, "incant model set NAME") {
		t.Errorf("with one not chosen: %v: %s", err, out)
	}
}

func TestListSaysAnInstalledDictationOrWakeModelIsNotChosen(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-parakeet", transducerFiles...)
	s.model(s.models, "a-kws-model", transducerFiles...)
	s.model(s.models, "a-ctc", ctcFiles...)
	updateConfig(func(c *config) { c.Model, c.Mode = "a-ctc", "ctc" })
	says := func(role string) bool {
		out, err := s.incant("", "list")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(out, "incant model set -"+role)
	}
	if !says("dictation") || !says("wake") {
		t.Error("said nothing with none chosen")
	}
	updateConfig(func(c *config) { c.Dictation, c.Wake = none, "a-kws-model" })
	if says("dictation") || says("wake") {
		t.Error("said so of one turned off or chosen")
	}
}

func TestADictationModelIsSetForDictation(t *testing.T) {
	s := newStore(t)
	s.publish("a-parakeet", transducerFiles...)
	s.publishVAD()
	out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, "a-parakeet")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if c := s.config(); c.Dictation != "a-parakeet" || c.Model != "" {
		t.Errorf("%+v", c)
	}
}

func TestADownloadThatDoesNotMatchItsSumIsNotInstalled(t *testing.T) {
	s := newStore(t)
	s.publish("a-streaming-ctc", ctcFiles...)
	s.publishVAD()
	os.WriteFile(filepath.Join(s.mirror, "a-streaming-ctc.tar.bz2"), []byte("cut off"), 0o644)
	if out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, "a-streaming-ctc"); err == nil || !strings.Contains(out, "SHA-256") {
		t.Errorf("%v: %s", err, out)
	}
	if got := s.files(); len(got) != 0 {
		t.Errorf("left %v", got)
	}
}

func TestAModelOfflineModeRunsBringsTheVAD(t *testing.T) {
	s := newStore(t)
	name := offlineChecked[0]
	s.publish(name, transducerFiles...)
	s.publishVAD()
	out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, name)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if c := s.config(); c.Model != name || c.Mode != "offline" || !exists(filepath.Join(s.models, vadName)) {
		t.Errorf("%+v, %v: %s", c, s.files(), out)
	}
}

func TestAMirrorOverPlainHTTPIsRefused(t *testing.T) {
	s := newStore(t)
	if out, err := s.incant("", "add", "-yes", "-mirror", "http://mirror.invalid/", vadName); err == nil || !strings.Contains(out, "https") {
		t.Errorf("%v: %s", err, out)
	}
}

// server serves the mirror, counting the requests for each file.
func (s *store) server() (*httptest.Server, func(string) int) {
	var mu sync.Mutex
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked[strings.TrimPrefix(r.URL.Path, "/")]++
		mu.Unlock()
		http.FileServer(http.Dir(s.mirror)).ServeHTTP(w, r)
	}))
	s.t.Cleanup(srv.Close)
	return srv, func(f string) int { mu.Lock(); defer mu.Unlock(); return asked[f] }
}

func TestANameMissingFromTheChecksumsIsRefusedBeforeDownloading(t *testing.T) {
	s := newStore(t)
	s.publish("a-streaming-ctc", ctcFiles...)
	os.WriteFile(filepath.Join(s.mirror, "checksum.txt"), nil, 0o644)
	srv, asked := s.server()
	if out, err := s.incant("", "add", "-yes", "-mirror", srv.URL, "a-streaming-ctc"); err == nil || !strings.Contains(out, "not in") {
		t.Errorf("%v: %s", err, out)
	}
	if n := asked("a-streaming-ctc.tar.bz2"); n != 0 {
		t.Errorf("fetched the archive %d times", n)
	}
}

func TestASecondAddWaitsForTheFirstAndDownloadsNothing(t *testing.T) {
	s := newStore(t)
	s.publishVAD()
	var requests atomic.Int32
	started, release := make(chan bool, 2), make(chan bool)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+vadName {
			requests.Add(1)
			started <- true
			<-release
		}
		http.FileServer(http.Dir(s.mirror)).ServeHTTP(w, r)
	}))
	defer srv.Close()
	var wg sync.WaitGroup
	run := func() {
		defer wg.Done()
		if out, err := s.incant("", "add", "-yes", "-mirror", srv.URL, vadName); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	}
	wg.Add(2)
	go run()
	<-started
	go run()
	time.Sleep(200 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := requests.Load(); n != 1 {
		t.Errorf("downloaded %d times", n)
	}
}

func TestAddRemovesWhatAStoppedAddLeft(t *testing.T) {
	s := newStore(t)
	s.publishVAD()
	os.MkdirAll(filepath.Join(s.models, ".unpack-1", "model"), 0o755)
	os.WriteFile(filepath.Join(s.models, ".download-2"), []byte("half"), 0o644)
	if out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, vadName); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := s.files(); !slices.Equal(got, []string{vadName}) {
		t.Errorf("left %v", got)
	}
}

func TestRemoveRefusesTheChosenModelsAndTheVADTheyNeed(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-ctc", ctcFiles...)
	s.model(s.models, "spare", ctcFiles...)
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	updateConfig(func(c *config) { c.Model, c.Mode = "a-ctc", "ctc" })
	for _, name := range []string{"a-ctc", vadName} {
		if out, err := s.incant("", "remove", name); err == nil {
			t.Errorf("removed %s: %s", name, out)
		}
	}
	if out, err := s.incant("", "remove", "spare"); err != nil || exists(filepath.Join(s.models, "spare")) {
		t.Errorf("%v: %s", err, out)
	}
}

func TestTheWakeModelAddedIsSetAndAnotherChangesWhichHears(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-streaming-ctc", ctcFiles...)
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	updateConfig(func(c *config) { c.Model, c.Mode = "a-streaming-ctc", "ctc" })
	hears := func() string {
		t.Helper()
		cfg, _, err := (&options{}).recognizerConfig(s.config(), discard)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Base(cfg.WakeModel)
	}
	if got := hears(); got != "." {
		t.Errorf("with none installed %s hears the wake phrase", got)
	}
	const other = "an-kws-other"
	for _, name := range []string{"a-kws-model", other} {
		s.publish(name, transducerFiles...)
		if out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, name); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if got := hears(); got != "a-kws-model" {
		t.Errorf("%s hears the wake phrase, not the first added", got)
	}
	if out, err := s.incant("", "set", "-wake", other); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := hears(); got != other {
		t.Errorf("%s hears the wake phrase, not the one set", got)
	}
	if out, _ := s.incant("", "list"); !strings.Contains(out, "wake model") {
		t.Errorf("list marks no wake model:\n%s", out)
	}
	if out, err := s.incant("", "remove", other); err == nil {
		t.Errorf("removed the wake model: %s", out)
	}
	if c := s.config(); c.Model != "a-streaming-ctc" || c.Dictation != "" {
		t.Errorf("another model changed: %+v", c)
	}
}

func TestAddLeavesAWakeModelThatCannotHearTheWakePhraseUnset(t *testing.T) {
	s := newStore(t)
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	const other = "a-kws-other"
	s.publish(other, transducerFiles...)
	s.publish("a-kws-model", transducerFiles...)
	checkModel = func(c recognizer.Config) error { return recognizer.CheckWake(c.WakeModel, "wake up") }
	out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, other)
	if err != nil || !strings.Contains(out, "spell") || s.config().Wake != "" {
		t.Errorf("%v, set %q: %s", err, s.config().Wake, out)
	}
	checkModel = func(recognizer.Config) error { return nil }
	if out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, "a-kws-model"); err != nil || s.config().Wake != "a-kws-model" {
		t.Errorf("%v, set %q after the default: %s", err, s.config().Wake, out)
	}
}

func TestNoneTurnsAnOptionalModelOffForGood(t *testing.T) {
	for flag, name := range map[string]string{"-dictation": "a-parakeet", "-wake": "a-kws-model"} {
		t.Run(flag, func(t *testing.T) {
			s := newStore(t)
			s.model(s.models, "a-streaming-ctc", ctcFiles...)
			os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
			updateConfig(func(c *config) { c.Model, c.Mode = "a-streaming-ctc", "ctc" })
			hears := func() string {
				t.Helper()
				cfg, _, err := (&options{}).recognizerConfig(s.config(), discard)
				if err != nil {
					t.Fatal(err)
				}
				return cfg.DictationModel + cfg.WakeModel
			}
			s.publish(name, transducerFiles...)
			add := func() {
				t.Helper()
				if out, err := s.incant("", "add", "-yes", "-mirror", s.mirror, name); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
			add()
			if filepath.Base(hears()) != name {
				t.Fatalf("hears with %q once added", hears())
			}
			if out, err := s.incant("", "remove", name); err == nil || !strings.Contains(out, "set "+flag+" none") {
				t.Errorf("%v: %s", err, out)
			}
			if out, err := s.incant("", "set", flag, "none"); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if hears() != "" {
				t.Errorf("hears with %q after none", hears())
			}
			if out, err := s.incant("", "remove", name); err != nil {
				t.Errorf("%v: %s", err, out)
			}
			if add(); hears() != "" {
				t.Errorf("adding it again turned it on: %q", hears())
			}
			if out, err := s.incant("", "set", flag, name); err != nil || filepath.Base(hears()) != name {
				t.Errorf("%v, hears with %q: %s", err, hears(), out)
			}
		})
	}
}

func TestTheCommandModelCannotBeNone(t *testing.T) {
	s := newStore(t)
	if out, err := s.incant("", "set", "none"); err == nil {
		t.Errorf("set none: %s", out)
	}
}

func TestSetWakeRefusesWhatCannotHearTheWakePhrase(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-streaming-ctc", ctcFiles...)
	s.model(s.models, "a-kws-model", transducerFiles...)
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	updateConfig(func(c *config) { c.Model, c.Mode = "a-streaming-ctc", "ctc" })
	if out, err := s.incant("", "set", "-wake", "a-streaming-ctc"); err == nil || !strings.Contains(out, "keyword spotting") {
		t.Errorf("%v: %s", err, out)
	}
	checkModel = func(c recognizer.Config) error { return recognizer.CheckWake(c.WakeModel, "wake up") }
	if out, err := s.incant("", "set", "-wake", "a-kws-model"); err == nil || !strings.Contains(out, "spell") {
		t.Errorf("%v: %s", err, out)
	}
	if c := s.config(); c.Wake != "" {
		t.Errorf("saved %+v", c)
	}
}

func TestAWakeModelNoLongerInstalledLeavesTheCommandModelHearing(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-ctc", ctcFiles...)
	cfg, _, err := (&options{}).recognizerConfig(config{Model: "a-ctc", Mode: "ctc", Wake: "gone-kws-1"}, discard)
	if err != nil || cfg.WakeModel != "" {
		t.Errorf("%v, %+v", err, cfg)
	}
}

func TestAModeTheChosenModelCannotRunIsRefused(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-ctc", ctcFiles...)
	e := newEngine(discard)
	e.configChanged(config{Model: "a-ctc", Mode: "ctc"})
	l := &loop{e: e, logger: discard}
	l.start(&options{mode: "hotwords"})
	if ld := <-l.load; ld.err == nil || !strings.Contains(ld.err.Error(), "-model") {
		t.Errorf("%v", ld.err)
	}
}

func TestADictationModelNoLongerInstalledLeavesCommandsHeard(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-ctc", ctcFiles...)
	e := newEngine(discard)
	e.configChanged(config{Model: "a-ctc", Mode: "ctc", Dictation: "gone"})
	var opened recognizer.Config
	l := &loop{e: e, logger: discard, open: func(c recognizer.Config) (recognizer.Recognizer, error) {
		opened = c
		return &fakeRecognizer{built: map[string]bool{}}, nil
	}}
	l.start(&options{})
	if ld := <-l.load; ld.err != nil || opened.DictationModel != "" || e.caps.Dictation {
		t.Errorf("%v, %+v", ld.err, opened)
	}
}

func TestADaemonWithNoModelSaysHowToAddIt(t *testing.T) {
	newStore(t)
	o := &options{}
	l := &loop{e: newEngine(discard), logger: discard}
	l.start(o)
	if ld := <-l.load; ld.err == nil || !strings.Contains(ld.err.Error(), "incant model add") {
		t.Errorf("%v", ld.err)
	}
}

func TestSearchFiltersAndGuessesFromTheName(t *testing.T) {
	s := newStore(t)
	assets := []asset{
		{"sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms.tar.bz2", 432e6},
		{"sherpa-onnx-streaming-zipformer-en-20M-2023-02-17.tar.bz2", 128e6},
		{"sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8.tar.bz2", 482e6},
		{"sherpa-onnx-zipformer-en-2023-04-01.tar.bz2", 300e6},
		{"sherpa-onnx-nemo-ctc-en-conformer-small.tar.bz2", 80e6},
		{"sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8.tar.bz2", 98e6},
		{"sherpa-onnx-nemo-ctc-giga-am-v2-russian-2025-04-19.tar.bz2", 200e6},
		{"sherpa-onnx-streaming-zipformer-ctc-small-2024-03-18.tar.bz2", 90e6},
		{"sherpa-onnx-non-streaming-ctc-en.tar.bz2", 80e6},
		{"sherpa-onnx-kws-zipformer-zh-en-3M-2025-12-20.tar.bz2", 33e6},
		{"sherpa-onnx-rk3588-streaming-zipformer-en.tar.bz2", 90e6},
		{"sherpa-onnx-streaming-ctc-en-qnn.tar.bz2", 90e6},
		{vadName, 643854},
		{"checksum.txt", 9000},
		{"model.onnx", 9000},
	}
	data, _ := json.Marshal(assets)
	os.WriteFile(filepath.Join(s.mirror, "assets.json"), data, 0o644)
	srv, asked := s.server()
	s.model(s.models, "sherpa-onnx-streaming-zipformer-en-20M-2023-02-17", transducerFiles...)
	out, err := s.incant("", "search", "-mirror", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	row := func(name, g string) bool {
		return slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool {
			f := strings.Fields(strings.TrimPrefix(l, "*"))
			return len(f) > 1 && f[0] == name && f[1] == g
		})
	}
	for name, g := range map[string]string{
		"sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms": "ctc",
		"sherpa-onnx-streaming-zipformer-en-20M-2023-02-17":      "hotwords",
		"sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8":             "dictation",
		"sherpa-onnx-zipformer-en-2023-04-01":                    "dictation",
		"sherpa-onnx-nemo-ctc-en-conformer-small":                "ctc",
		"sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8":   "ctc",
		"sherpa-onnx-kws-zipformer-zh-en-3M-2025-12-20":          "kws",
		vadName: "vad",
	} {
		if !row(name, g) {
			t.Errorf("no %s guessed %s:\n%s", name, g, out)
		}
	}
	for _, hidden := range []string{"giga-am", "zipformer-ctc", "non-streaming", "rk3588", "qnn", "checksum", "model.onnx"} {
		if strings.Contains(out, hidden) {
			t.Errorf("shows %s:\n%s", hidden, out)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		measured := slices.ContainsFunc([]string{"480ms", "0.6b-v2", "110m"}, func(s string) bool { return strings.Contains(l, s) })
		if strings.HasSuffix(l, " checked") != measured {
			t.Errorf("checked, or not, wrongly: %s", l)
		}
	}
	if !strings.Contains(out, "3 more") || !strings.Contains(out, "* sherpa-onnx-streaming-zipformer-en-20M") {
		t.Errorf("the hidden count or the installed mark:\n%s", out)
	}
	out, _ = s.incant("", "search", "-mirror", srv.URL, "-all", "CTC")
	if !strings.Contains(out, "giga-am") || strings.Contains(out, "zipformer-en") || strings.Contains(out, "qnn") {
		t.Errorf("-all and a query:\n%s", out)
	}
	if n := asked("assets.json"); n != 1 {
		t.Errorf("asked for the index %d times within a day", n)
	}
}

// swapping is a loop whose engine hears with first, and which loads
// the models the config chooses next as given.
func swapping(t *testing.T, o *options, next recognizer.Recognizer, err error) (*client, *loop) {
	return swappingTo(t, config{Model: "second", Mode: "ctc"}, o, next, err)
}

// swappingTo is swapping, the config choosing to.
func swappingTo(t *testing.T, to config, o *options, next recognizer.Recognizer, err error) (*client, *loop) {
	s := newStore(t)
	for _, name := range []string{"first", "second", "streaming"} {
		s.model(s.models, name, ctcFiles...)
	}
	s.model(s.models, "dictation", transducerFiles...)
	first := &fakeRecognizer{built: map[string]bool{}}
	c := newClient(t, first)
	c.e.caps = protocol.Capabilities{Recognizer: "sherpa", Mode: "ctc"}
	c.e.configChanged(config{Model: "first", Mode: "ctc"})
	c.initialize(protocol.InitializeParams{})
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "tabs", Grammar: &grammar.Grammar{Schema: 2, Templates: grammar.Templates("", "close tab")}}, nil)
	l := &loop{e: c.e, logger: discard, o: o, swaps: make(chan swapped, 1),
		open: func(recognizer.Config) (recognizer.Recognizer, error) { return next, err }}
	if c.e.configChanged(to) {
		l.swapModels()
	}
	return c, l
}

// capabilitiesTold are the capabilities each state c received carried.
func capabilitiesTold(t *testing.T, c *client) []protocol.Capabilities {
	var out []protocol.Capabilities
	for _, m := range c.received() {
		if m.Method != "state" {
			continue
		}
		st := params[protocol.State](t, m)
		if slices.Contains(st.Changed, "capabilities") && st.Capabilities != nil {
			out = append(out, *st.Capabilities)
		}
	}
	return out
}

func TestASwapThatChangesTheCapabilitiesTellsTheClients(t *testing.T) {
	c, l := swappingTo(t, config{Model: "second", Mode: "ctc", Dictation: "dictation"}, &options{},
		&fakeRecognizer{built: map[string]bool{}}, nil)
	c.received()
	l.swapped(<-l.swaps)
	c.settle()
	if told := capabilitiesTold(t, c); len(told) != 1 || !told[0].Dictation || told[0].Mode != "ctc" || len(told[0].Extensions) == 0 {
		t.Errorf("told %+v", told)
	}
}

func TestASwapThatChangesNoCapabilitySaysNothingOfThem(t *testing.T) {
	c, l := swapping(t, &options{}, &fakeRecognizer{built: map[string]bool{}}, nil)
	c.received()
	l.swapped(<-l.swaps)
	c.settle()
	if told := capabilitiesTold(t, c); len(told) != 0 {
		t.Errorf("told %+v", told)
	}
}

func TestADaemonHearsWithTheModelChosenWithoutItsClientsLeaving(t *testing.T) {
	second := &fakeRecognizer{built: map[string]bool{}}
	c, l := swapping(t, &options{}, second, nil)
	first := c.e.rec.(*fakeRecognizer)
	if ms := methods(c.heard(first, "close tab", false)); !slices.Contains(ms, "phrase") {
		t.Errorf("the model before did not hear while the next loaded: %v", ms)
	}
	l.swapped(<-l.swaps)
	c.settle()
	if ms := methods(c.heard(second, "close tab", false)); !slices.Contains(ms, "phrase") {
		t.Errorf("the model chosen did not hear the client's grammar: %v", ms)
	}
	for start := time.Now(); !first.isClosed(); time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatal("the model before was not closed")
		}
	}
}

func TestAModelThatFailsToLoadLeavesTheOneHearing(t *testing.T) {
	c, l := swapping(t, &options{}, nil, fmt.Errorf("out of memory"))
	l.swapped(<-l.swaps)
	if !strings.Contains(c.log.String(), "out of memory") && !slices.ContainsFunc(c.received(), func(m protocol.Message) bool {
		return m.Method == "log" && strings.Contains(params[protocol.Log](t, m).Message, "out of memory")
	}) {
		t.Error("did not say why")
	}
	if ms := methods(c.heard(c.e.rec.(*fakeRecognizer), "close tab", false)); !slices.Contains(ms, "phrase") {
		t.Errorf("the model before stopped hearing: %v", ms)
	}
}

func TestADaemonWhoseFlagsChooseItsModelKeepsIt(t *testing.T) {
	c, l := swapping(t, &options{modelDir: "/a/model"}, &fakeRecognizer{built: map[string]bool{}}, nil)
	select {
	case <-l.swaps:
		t.Error("loaded the config's model")
	default:
	}
	if ms := methods(c.heard(c.e.rec.(*fakeRecognizer), "close tab", false)); !slices.Contains(ms, "phrase") {
		t.Errorf("%v", ms)
	}
}

// runDaemonWith keeps a parse-only daemon with these flags running for the test.
func runDaemonWith(t *testing.T, flags ...string) {
	t.Helper()
	h := newHome(t)
	for _, kv := range h.env() {
		if k, v, _ := strings.Cut(kv, "="); k == daemon.RuntimeVar || strings.HasPrefix(k, "INCANT_") {
			t.Setenv(k, v)
		}
	}
	cmd := h.command(h.exe, nil, append([]string{"connect", "-parse-only", "-detach=setsid"}, flags...)...)
	in, _ := cmd.StdinPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); cmd.Wait() })
	for start := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		if _, err := daemonStatus(); err == nil {
			break
		}
		if time.Since(start) > 30*time.Second {
			t.Fatal("no daemon")
		}
	}
}

func TestSettingAStreamingModelSaysTheTrailingSilence(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "a-streaming-ctc", ctcFiles...)
	s.model(s.models, "a-ctc", ctcFiles...)
	os.WriteFile(filepath.Join(s.models, vadName), []byte("vad"), 0o644)
	if out, err := s.incant("", "set", "a-ctc"); err != nil || strings.Contains(out, "trailing silence") {
		t.Errorf("offline: %v:\n%s", err, out)
	}
	if out, err := s.incant("", "set", "a-streaming-ctc"); err != nil || strings.Contains(out, "warning") || !strings.Contains(out, "trailing silence: 0.9 s") {
		t.Errorf("streaming: %v:\n%s", err, out)
	}
}

func TestSettingAStreamingModelWarnsOfADaemonsShortTrailingSilence(t *testing.T) {
	for silence, warns := range map[string]bool{"0.3": true, "0.9": false, "1.2": false} {
		t.Run(silence, func(t *testing.T) {
			runDaemonWith(t, "-trailing-silence="+silence)
			var out bytes.Buffer
			if err := (modelIO{out: &out}).choose(false, false, "a-streaming-ctc", "ctc"); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); strings.Contains(got, "warning") != warns || !strings.Contains(got, silence+" s") {
				t.Errorf("%s", got)
			}
		})
	}
}

func TestATrailingSilenceNotAboveZeroIsRefused(t *testing.T) {
	for _, v := range []string{"0", "-1", "NaN", "Inf"} {
		var o options
		fs := flag.NewFlagSet("stdio", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		o.flags(fs)
		if err := fs.Parse([]string{"-trailing-silence", v}); err == nil {
			t.Errorf("took %s", v)
		}
	}
}

func TestTheTrailingSilenceDefaultsToWhatTheModelNeeds(t *testing.T) {
	s := newStore(t)
	streaming := func(name, window string) string {
		m := fixture.CTCMetadata(true)
		m["window_size"] = window
		p := s.model(s.models, name, "tokens.txt")
		os.WriteFile(filepath.Join(p, "model.onnx"), fixture.ONNX(m), 0o644)
		return p
	}
	for _, c := range []struct {
		mode, dir string
		args      []string
		want      float32
	}{
		{"ctc", s.model(s.models, "a-ctc", ctcFiles...), nil, 0.3},
		{"offline", s.model(s.models, "a-transducer", transducerFiles...), nil, 0.3},
		{"ctc", streaming("streaming-80", "25"), nil, 0.5},
		{"ctc", streaming("streaming-480", "65"), nil, 0.9},
		{"ctc", streaming("streaming-1040", "121"), nil, 1.46},
		{"hotwords", s.model(s.models, "a-streaming-transducer", transducerFiles...), nil, 0.9},
		{"ctc", streaming("streaming-given", "65"), []string{"-trailing-silence", "0.3"}, 0.3},
	} {
		var o options
		fs := flag.NewFlagSet("stdio", flag.ContinueOnError)
		o.flags(fs)
		if err := fs.Parse(append(c.args, "-mode", c.mode, "-model", c.dir, "-dictation-model", "none")); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := o.recognizerConfig(config{}, discard)
		if err != nil || cfg.TrailingSilence != c.want {
			t.Errorf("%s %v: %v s, %v; want %v", filepath.Base(c.dir), c.args, cfg.TrailingSilence, err, c.want)
		}
	}
}

// silenceWarnings are the warnings of the trailing silence a client got.
func silenceWarnings(t *testing.T, ms []protocol.Message) (out []string) {
	for _, m := range ms {
		if m.Method == "log" {
			if l := params[protocol.Log](t, m); l.Code == "trailing_silence" && l.Level == "warning" {
				out = append(out, l.Message)
			}
		}
	}
	return out
}

func TestSwappingToAStreamingModelWarnsOfAShortTrailingSilence(t *testing.T) {
	shorter, short, enough := 0.2, 0.3, 0.9
	for _, c := range []struct {
		model   string
		silence *float64
		warns   int
	}{{"streaming", &short, 1}, {"streaming", &enough, 0}, {"streaming", nil, 0}, {"second", &shorter, 0}} {
		cl, l := swappingTo(t, config{Model: c.model, Mode: "ctc"}, &options{silence: c.silence}, &fakeRecognizer{built: map[string]bool{}}, nil)
		cl.received()
		l.swapped(<-l.swaps)
		cl.settle()
		if got := silenceWarnings(t, cl.received()); len(got) != c.warns {
			t.Errorf("%s, %d warnings wanted: %q", c.model, c.warns, got)
		}
	}
}

func TestAClientIsWarnedOfAShortTrailingSilenceWhenItConnects(t *testing.T) {
	s := newStore(t)
	dir := s.model(s.models, "a-streaming-ctc", ctcFiles...)
	short := 0.3
	for silence, want := range map[*float64]int{&short: 1, nil: 0} {
		c := newClient(t, &fakeRecognizer{built: map[string]bool{}})
		l := &loop{e: c.e, logger: discard, open: func(recognizer.Config) (recognizer.Recognizer, error) {
			return &fakeRecognizer{built: map[string]bool{}}, nil
		}}
		l.start(&options{modelDir: dir, silence: silence})
		c.received()
		l.greet(c.s)
		if got := silenceWarnings(t, c.received()); len(got) != want || want > 0 && !strings.Contains(got[0], "is 0.3 s") {
			t.Errorf("%q", got)
		}
	}
}

func TestSetSaysWhenTheDaemonsFlagsKeepItsModel(t *testing.T) {
	runDaemonWith(t, "-model=/a/model")
	var out bytes.Buffer
	modelIO{out: &out}.tellDaemon()
	if !strings.Contains(out.String(), "-model=/a/model") || !strings.Contains(out.String(), "keeps them") {
		t.Errorf("%s", out.String())
	}
}

func TestADaemonWithNoModelTellsItsClientsAndStaysUp(t *testing.T) {
	h := newHome(t)
	r := h.relay(h.exe, nil)
	r.send(protocol.Message{ID: json.RawMessage("1"), Method: "initialize", Params: json.RawMessage(`{}`)})
	for m := r.next(30 * time.Second); ; m = r.next(30 * time.Second) {
		if m.Method == "log" && strings.Contains(params[protocol.Log](t, m).Message, "incant model add") {
			break
		}
	}
	time.Sleep(2 * time.Second)
	if _, err := h.incant("status"); err != nil {
		t.Errorf("the daemon exited: %v\n%s", err, h.log())
	}
}

func TestADictationModelAddedWhileTheDaemonRunsIsLoaded(t *testing.T) {
	s := newStore(t)
	s.model(s.models, "first", ctcFiles...)
	c := newClient(t, &fakeRecognizer{built: map[string]bool{}})
	c.e.caps = protocol.Capabilities{Recognizer: "sherpa", Mode: "ctc"}
	c.e.configChanged(config{Model: "first", Mode: "ctc"})
	c.initialize(protocol.InitializeParams{})
	l := &loop{e: c.e, logger: discard, o: &options{}, swaps: make(chan swapped, 1),
		open: func(recognizer.Config) (recognizer.Recognizer, error) {
			return &fakeRecognizer{built: map[string]bool{}}, nil
		}}
	s.model(s.models, "a-parakeet", transducerFiles...)
	if c.e.configChanged(config{Model: "first", Mode: "ctc", Dictation: "a-parakeet"}) {
		l.swapModels()
	}
	select {
	case sw := <-l.swaps:
		l.swapped(sw)
	case <-time.After(5 * time.Second):
		t.Fatal("no model was loaded")
	}
	c.settle()
	if told := capabilitiesTold(t, c); len(told) != 1 || !told[0].Dictation {
		t.Errorf("told %+v", told)
	}
}

func TestACommandSaidWhileASwappedModelBuildsIsHeardOnceItIsBuilt(t *testing.T) {
	second := &fakeRecognizer{built: map[string]bool{}}
	c, l := swapping(t, &options{}, second, nil)
	sw := <-l.swaps
	c.ok("setGrammar", protocol.SetGrammarParams{Name: "apps", Grammar: appGrammar("chrome")}, nil)
	c.send("setContext", protocol.SetContextParams{Grammars: []string{"tabs", "apps"}})
	c.settle()
	second.hold = make(chan struct{})
	l.swapped(sw)
	second.heard = []recognizer.Result{{Text: "close tab", Final: true, Seq: c.e.seq + 1}}
	c.received()
	c.e.audio(make([]float32, 160))
	if slices.Contains(methods(c.received()), "phrase") {
		t.Fatal("heard before the build")
	}
	close(second.hold)
	c.settle()
	if ms := methods(c.received()); !slices.Contains(ms, "phrase") {
		t.Errorf("the command said during the build was lost: %v", ms)
	}
}

func TestTheSwitchMarginDefaultsToWhatTheModelNeeds(t *testing.T) {
	s := newStore(t)
	streaming, whole := s.model(s.models, "a-streaming-ctc", ctcFiles...), s.model(s.models, "a-ctc", ctcFiles...)
	transducer := s.model(s.models, "a-transducer", transducerFiles...)
	for _, c := range []struct {
		dir  string
		args []string
		want float32
	}{
		{streaming, []string{"-mode", "ctc"}, -0.5},
		{whole, []string{"-mode", "ctc"}, 0.05},
		{transducer, []string{"-mode", "hotwords"}, 0.05},
		{streaming, []string{"-mode", "ctc", "-switch-margin", "0.2"}, 0.2},
	} {
		var o options
		fs := flag.NewFlagSet("stdio", flag.ContinueOnError)
		o.flags(fs)
		if err := fs.Parse(append(c.args, "-model", c.dir, "-dictation-model", "none")); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := o.recognizerConfig(config{}, discard)
		if err != nil || cfg.SwitchMargin != c.want {
			t.Errorf("%s %v: margin %v, %v; want %v", filepath.Base(c.dir), c.args, cfg.SwitchMargin, err, c.want)
		}
	}
}

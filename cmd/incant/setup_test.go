package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func TestAFileThatDoesNotMatchItsPinIsNotInstalled(t *testing.T) {
	mirror, dir := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(mirror, "vad.onnx"), []byte("tampered"), 0o644)
	d := download{file: "vad.onnx", sha256: sum([]byte("published"))}
	if err := fetch(d, dir, mirror, func(string) {}); err == nil || !strings.Contains(err.Error(), "not the") {
		t.Errorf("fetched: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("left %v", entries)
	}
	os.WriteFile(filepath.Join(mirror, "vad.onnx"), []byte("published"), 0o644)
	if err := fetch(d, dir, mirror, func(string) {}); err != nil || !exists(filepath.Join(dir, "vad.onnx")) {
		t.Errorf("a matching file: %v", err)
	}
}

func TestAnArchiveGivesOnlyTheModelsFiles(t *testing.T) {
	if _, err := exec.LookPath("bzip2"); err != nil {
		t.Skip("no bzip2 to make an archive with")
	}
	mirror, dir := t.TempDir(), t.TempDir()
	src := filepath.Join(t.TempDir(), "model")
	os.MkdirAll(filepath.Join(src, "test_wavs"), 0o755)
	for _, f := range []string{"model.onnx", "tokens.txt", "test_wavs/0.wav"} {
		os.WriteFile(filepath.Join(src, f), []byte(f), 0o644)
	}
	archive := filepath.Join(mirror, "model.tar.bz2")
	if out, err := exec.Command("tar", "cjf", archive, "-C", filepath.Dir(src), "model").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	data, _ := os.ReadFile(archive)
	d := download{file: "model.tar.bz2", sha256: sum(data), dir: "model", keep: []string{"model.onnx", "tokens.txt"}}
	var said []string
	if err := fetch(d, dir, mirror, func(s string) { said = append(said, s) }); err != nil {
		t.Fatal(err)
	}
	got, _ := filepath.Glob(filepath.Join(dir, "model", "*"))
	if len(got) != 2 || !exists(filepath.Join(dir, "model", "tokens.txt")) {
		t.Errorf("unpacked %v", got)
	}
	if len(said) == 0 || !strings.Contains(said[0], "downloading model.tar.bz2") {
		t.Errorf("progress: %v", said)
	}
	d.keep = append(d.keep, "missing.onnx")
	if err := fetch(d, t.TempDir(), mirror, func(string) {}); err == nil {
		t.Error("an archive without a file the model needs was taken")
	}
}

func TestIncantBaseChangesTheUsersBase(t *testing.T) {
	h := newHome(t)
	out, err := h.incant("base", "rename", "air", "arch")
	if err != nil || !strings.Contains(out, "renamed: air to arch") {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := h.incant("base", "wake", "hey", "computer"); err != nil || !strings.Contains(out, "wake: hey computer") {
		t.Errorf("%v: %s", err, out)
	}
	if out, err := h.incant("base", "rename", "nope", "x"); err == nil {
		t.Errorf("renamed a word the base lacks: %s", out)
	}
	out, err = h.incant("base", "reset")
	if err != nil || strings.Contains(out, "renamed") || !strings.Contains(out, "wake: wake up") {
		t.Errorf("%v: %s", err, out)
	}
}

func TestSetupRemovesWhatAStoppedSetupLeft(t *testing.T) {
	data := t.TempDir()
	t.Setenv("INCANT_DATA_DIR", data)
	defer func(d []download) { downloads = d }(downloads)
	downloads = nil
	models := filepath.Join(data, "models")
	os.MkdirAll(filepath.Join(models, ".unpack-1", "model"), 0o755)
	os.WriteFile(filepath.Join(models, ".download-2"), []byte("half"), 0o644)
	os.WriteFile(filepath.Join(models, "kept.onnx"), []byte("model"), 0o644)
	if err := setup(false, "", func(string) {}); err != nil {
		t.Fatal(err)
	}
	var names []string
	entries, _ := os.ReadDir(models)
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, " ") != ".setup.lock kept.onnx" {
		t.Errorf("left %v", names)
	}
}

func TestADaemonOfAnotherModeDownloadsNothing(t *testing.T) {
	t.Setenv("INCANT_DATA_DIR", t.TempDir())
	defer func(d []download) { downloads = d }(downloads)
	downloads = []download{{file: "absent.onnx", sha256: sum([]byte("published"))}}
	o := &options{}
	o.flags(flag.NewFlagSet("", flag.ContinueOnError))
	o.mode = "kws"
	l := &loop{e: newEngine(log.New(io.Discard, "", 0)), logger: log.New(io.Discard, "", 0), fetch: true}
	l.start(o)
	if ld := <-l.load; ld.err == nil || strings.Contains(ld.err.Error(), "incant setup") {
		t.Errorf("a kws daemon: %v", ld.err)
	}
}

func TestASecondSetupWaitsForTheFirstAndDownloadsNothing(t *testing.T) {
	t.Setenv("INCANT_DATA_DIR", t.TempDir())
	defer func(d []download) { downloads = d }(downloads)
	downloads = []download{{file: "vad.onnx", sha256: sum([]byte("published"))}}
	var requests atomic.Int32
	started, release := make(chan bool, 2), make(chan bool)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		started <- true
		<-release
		w.Write([]byte("published"))
	}))
	defer server.Close()
	var wg sync.WaitGroup
	run := func() {
		defer wg.Done()
		if err := setup(false, server.URL, func(string) {}); err != nil {
			t.Error(err)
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

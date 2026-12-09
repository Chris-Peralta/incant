package main

import (
	"archive/tar"
	"compress/bzip2"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

// download is a file Incant fetches, pinned by its SHA-256. An archive
// gives the files named in Keep, into its directory.
type download struct {
	file, sha256, url string
	dir               string   // the model's directory, for an archive
	keep              []string // the files an archive gives
	dictation         bool
}

const releases = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/"

var downloads = []download{
	{file: defaultModels["ctc"] + ".tar.bz2", sha256: "065bd64116b3dc82574a60b08d57e4f14a8c16300098215f284f72046c3f5dff",
		dir: defaultModels["ctc"], keep: []string{"model.onnx", "tokens.txt"}},
	{file: "silero_vad.onnx", sha256: "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"},
	{file: defaultDictation + ".tar.bz2", sha256: "6fc4426b54aa549a0019b8a75b8dea59164e71790a37ac56a045ad57f915f714",
		dir: defaultDictation, keep: []string{"encoder.int8.onnx", "decoder.int8.onnx", "joiner.int8.onnx", "tokens.txt"}, dictation: true},
}

// dataDir is Incant's data directory, where incant setup puts models:
// INCANT_DATA_DIR when set, as tests set it.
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

// installed says d's files are in a models directory.
func (d download) installed() bool {
	if d.dir == "" {
		p := modelPath(d.file)
		return exists(p)
	}
	dir := modelPath(d.dir)
	return !slices.ContainsFunc(d.keep, func(f string) bool { return !exists(filepath.Join(dir, f)) })
}

// missing are the models the default engine needs and no models
// directory holds.
func missing(dictation bool) []download {
	var out []download
	for _, d := range downloads {
		if (!d.dictation || dictation) && !d.installed() {
			out = append(out, d)
		}
	}
	return out
}

func runSetup(args []string) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	dictation := fs.Bool("dictation", false, "also the dictation model: 470 MB to download, 1 GB of memory while listening")
	mirror := fs.String("mirror", "", "fetch from this URL or directory instead of the models' releases")
	allowExe := fs.String("allow", "", "also approve this executable, the client setup is run for")
	parseFlags(fs, args)
	if *allowExe != "" {
		exe, err := resolveExe(*allowExe)
		if err == nil {
			err = allow(exe)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "incant setup: approving %s: %v\n", *allowExe, err)
			return 1
		}
		fmt.Printf("approved %s\n", exe)
	}
	err := setup(*dictation, *mirror, func(msg string) { fmt.Println(msg) })
	if err != nil {
		fmt.Fprintf(os.Stderr, "incant setup: %v\n", err)
		return 1
	}
	return 0
}

// setup downloads the models missing into Incant's data directory,
// reporting progress.
func setup(dictation bool, mirror string, report func(string)) error {
	data, err := dataDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(data, "models")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// One setup at a time: a daemon's at its first start and the user's.
	lock, err := os.OpenFile(filepath.Join(dir, ".setup.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		report("waiting for another setup to finish")
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			return err
		}
	}
	// What a setup stopped midway left: no other runs while this holds the lock.
	for _, pattern := range []string{".download-*", ".unpack-*"} {
		left, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, p := range left {
			os.RemoveAll(p)
		}
	}
	for _, d := range missing(dictation) {
		if err := fetch(d, dir, mirror, report); err != nil {
			return fmt.Errorf("%s: %v", d.file, err)
		}
	}
	for _, d := range downloads {
		if !d.dictation || dictation {
			where := modelPath(d.file)
			if d.dir != "" {
				where = modelPath(d.dir)
			}
			report(fmt.Sprintf("have %s", where))
		}
	}
	return nil
}

// fetch downloads d, checks its SHA-256 and unpacks it into dir. Nothing
// is installed from a file that does not match.
func fetch(d download, dir, mirror string, report func(string)) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	src, size, err := open(d, mirror)
	if err != nil {
		return err
	}
	defer src.Close()
	h := sha256.New()
	p := &progress{name: d.file, size: size, report: report, last: time.Now()}
	if _, err := io.Copy(io.MultiWriter(tmp, h, p), src); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != d.sha256 {
		return fmt.Errorf("SHA-256 %s, not the %s pinned", got, d.sha256)
	}
	if d.dir == "" {
		return os.Rename(tmp.Name(), filepath.Join(dir, d.file))
	}
	report(fmt.Sprintf("unpacking %s", d.file))
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return unpack(tmp, d, dir)
}

// open is d's download, from the mirror when given.
func open(d download, mirror string) (io.ReadCloser, int64, error) {
	url := releases + d.file
	switch {
	case mirror == "":
	case strings.HasPrefix(mirror, "http://") || strings.HasPrefix(mirror, "https://"):
		url = strings.TrimSuffix(mirror, "/") + "/" + d.file
	default:
		f, err := os.Open(filepath.Join(mirror, d.file))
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
	resp, err := http.Get(url)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, 0, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp.Body, resp.ContentLength, nil
}

// unpack takes the files d keeps from its archive into a directory of
// their own, in place only once all are out.
func unpack(r io.Reader, d download, dir string) error {
	stage, err := os.MkdirTemp(dir, ".unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	tr := tar.NewReader(bzip2.NewReader(r))
	got := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := path.Base(hdr.Name)
		if hdr.Typeflag != tar.TypeReg || path.Dir(hdr.Name) != d.dir || !slices.Contains(d.keep, name) {
			continue
		}
		f, err := os.OpenFile(filepath.Join(stage, name), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, tr)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		got[name] = true
	}
	for _, f := range d.keep {
		if !got[f] {
			return fmt.Errorf("the archive holds no %s/%s", d.dir, f)
		}
	}
	target := filepath.Join(dir, d.dir)
	os.RemoveAll(target)
	return os.Rename(stage, target)
}

// progress reports a download's progress every few seconds.
type progress struct {
	name   string
	size   int64
	n      int64
	report func(string)
	last   time.Time
}

func (p *progress) Write(b []byte) (int, error) {
	if p.n == 0 {
		p.report(fmt.Sprintf("downloading %s, %s", p.name, mb(p.size)))
	}
	p.n += int64(len(b))
	if time.Since(p.last) > 3*time.Second || p.n == p.size {
		p.last = time.Now()
		p.report(fmt.Sprintf("downloading %s: %s of %s", p.name, mb(p.n), mb(p.size)))
	}
	return len(b), nil
}

func mb(n int64) string {
	if n <= 0 {
		return "size unknown"
	}
	return fmt.Sprintf("%.0f MB", float64(n)/1e6)
}

// Command testaudio generates the seeded, deterministic test sets.
//
//	testaudio script     write testdata/commands-script.json
//	testaudio tts        render commands-tts
//	testaudio spliced    assemble commands-spliced from LibriSpeech words
//	testaudio negatives  build the non-command audio
//	testaudio sessions   build end-to-end session clips
//	testaudio subset     copy the small CI subset into testdata/ci
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"voxmacs/helper/internal/testset"
)

var (
	root       = flag.String("root", "..", "repository root")
	seed       = flag.Int64("seed", 20261107, "random seed")
	workers    = flag.Int("workers", max(1, runtime.NumCPU()/4), "parallel workers, each using two threads: half the cores by default")
	scriptFile = flag.String("script", "", "script for render")
	setName    = flag.String("set", "", "set name for render, under testdata/external/sets")
)

func ext(parts ...string) string {
	return filepath.Join(append([]string{*root, "testdata", "external"}, parts...)...)
}

func main() {
	log.SetFlags(0)
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: testaudio [flags] script|tts|run-script|run-tts|marks-script|marks-tts|dictate-script|dictate-tts|render|spliced|negatives|sessions|subset")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	unlock, err := testset.LockHeavy(*root)
	if err != nil {
		log.Fatal(err)
	}
	defer unlock()
	switch flag.Arg(0) {
	case "script":
		err = writeScript()
	case "tts":
		var script *testset.Script
		if script, err = readScript(); err == nil {
			err = renderTTS(script, "commands-tts")
		}
	case "run-script":
		err = writeRunScript()
	case "render":
		// Any script, for one-off measurements: -script FILE -set NAME.
		var script *testset.Script
		if script, err = testset.ReadScript(*scriptFile); err == nil {
			err = renderTTS(script, *setName)
		}
	case "run-tts":
		var script *testset.Script
		if script, err = testset.ReadScript(filepath.Join(*root, "testdata", "run-script.json")); err == nil {
			err = renderTTS(script, "run-tts")
		}
	case "marks-script":
		err = writeMarksScript()
	case "marks-tts":
		var script *testset.Script
		if script, err = testset.ReadScript(filepath.Join(*root, "testdata", "marks-script.json")); err == nil {
			err = renderTTS(script, "marks-tts")
		}
	case "dictate-script":
		err = writeDictationScript()
	case "dictate-tts":
		var script *testset.Script
		if script, err = testset.ReadScript(filepath.Join(*root, "testdata", "dictate-script.json")); err == nil {
			err = renderTTS(script, "dictate-tts")
		}
	case "spliced":
		err = buildSpliced()
	case "negatives":
		err = buildNegatives()
	case "sessions":
		err = buildSessions()
	case "subset":
		err = buildSubset()
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

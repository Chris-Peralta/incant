// Command testaudio generates the seeded, deterministic test sets.
//
//	testaudio script     write testdata/commands-script.json
//	testaudio tts        render commands-tts
//	testaudio spliced    assemble commands-spliced from LibriSpeech words
//	testaudio negatives  build the non-command audio
//	testaudio sessions   build end-to-end session clips
//	testaudio subset     copy the small CI subset into testdata/ci
//
// The *-script and *-tts pairs write and render the focused sets: run,
// marks, dictate, transfer, lists, scopes, counts, keys, modes, windows, edits, edits2 and edits3.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"voxmacs/helper/internal/testset"
)

var (
	root       = flag.String("root", "..", "repository root")
	seed       = flag.Int64("seed", 20261107, "random seed")
	workers    = flag.Int("workers", testset.HeavyThreads()/2, "parallel workers, each using two threads")
	scriptFile = flag.String("script", "", "script for render")
	setName    = flag.String("set", "", "set name for render, under testdata/external/sets")
)

func ext(parts ...string) string {
	return filepath.Join(append([]string{*root, "testdata", "external"}, parts...)...)
}

func main() {
	log.SetFlags(0)
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: testaudio [flags] script|tts|run-script|run-tts|marks-script|marks-tts|dictate-script|dictate-tts|transfer-script|transfer-tts|lists-script|lists-tts|scopes-script|scopes-tts|scopes2-script|scopes2-tts|scopes3-script|scopes3-tts|counts-script|counts-tts|keys-script|keys-tts|modes-script|modes-tts|windows-script|windows-tts|edits-script|edits-tts|edits2-script|edits2-tts|edits3-script|edits3-tts|render|spliced|negatives|sessions|subset")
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
	case "transfer-script":
		err = writeTransferScript()
	case "transfer-tts":
		var script *testset.Script
		if script, err = testset.ReadScript(filepath.Join(*root, "testdata", "transfer-script.json")); err == nil {
			err = renderTTS(script, "transfer-tts")
		}
	case "lists-script":
		err = writeListsScript()
	case "lists-tts":
		var script *testset.Script
		if script, err = testset.ReadScript(filepath.Join(*root, "testdata", "lists-script.json")); err == nil {
			err = renderTTS(script, "lists-tts")
		}
	case "scopes-script":
		err = writeScopesScript("scopes-script", scopesWords, scopesPerWord)
	case "scopes2-script":
		err = writeScopesScript("scopes2-script", scopes2Words, scopes2PerWord)
	case "scopes3-script":
		err = writeScopesScript("scopes3-script", scopes3Words, scopes3PerWord)
	case "counts-script":
		err = writeCountsScript()
	case "keys-script":
		err = writeKeysScript()
	case "modes-script":
		err = writeModesScript()
	case "windows-script":
		err = writeWindowsScript()
	case "edits-script", "edits2-script", "edits3-script":
		err = writeEditsScript(flag.Arg(0))
	case "scopes-tts", "scopes2-tts", "scopes3-tts", "counts-tts", "keys-tts", "modes-tts", "windows-tts", "edits-tts", "edits2-tts", "edits3-tts":
		name := strings.TrimSuffix(flag.Arg(0), "-tts")
		var script *testset.Script
		if script, err = testset.ReadScript(filepath.Join(*root, "testdata", name+"-script.json")); err == nil {
			err = renderTTS(script, flag.Arg(0))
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

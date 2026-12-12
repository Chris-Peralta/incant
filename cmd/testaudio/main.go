// Command testaudio generates the seeded, deterministic test sets.
//
//	testaudio NAME-script  write testdata/NAME-script.json, for a set in testdata/sets.json,
//	                       with its writer or from its "sample"
//	testaudio NAME-tts     render it to testdata/external/sets/NAME-tts
//	testaudio render       render any script: -script FILE -set NAME
//	testaudio spliced      assemble commands-spliced from LibriSpeech words
//	testaudio negatives    build the non-command audio
//	testaudio sessions     build end-to-end session clips
//	testaudio subset       copy the small CI subset into testdata/ci
//
// "script" and "tts" are commands-script and commands-tts.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"voxmacs/helper/internal/testset"
)

var (
	root       = flag.String("root", ".", "Incant's directory")
	commands   = flag.String("commands", "", "the command set's measurement directory (default Tome's, beside ROOT)")
	seed       = flag.Int64("seed", 20261107, "random seed")
	workers    = flag.Int("workers", testset.HeavyThreads()/2, "parallel workers, each using two threads")
	scriptFile = flag.String("script", "", "script for render")
	setName    = flag.String("set", "", "set name for render, under testdata/external/sets")
)

func ext(parts ...string) string {
	return filepath.Join(append([]string{*root, "testdata", "external"}, parts...)...)
}

// scriptWriters write each set of testdata/sets.json.
var scriptWriters = map[string]func() error{
	"commands":  writeScript,
	"run":       writeRunScript,
	"marks":     writeMarksScript,
	"marks2":    writeMarks2Script,
	"transfer":  writeTransferScript,
	"lists":     writeListsScript,
	"scopes":    func() error { return writeScopesScript("scopes-script", scopesWords, scopesPerWord) },
	"scopes2":   func() error { return writeScopesScript("scopes2-script", scopes2Words, scopes2PerWord) },
	"scopes3":   func() error { return writeScopesScript("scopes3-script", scopes3Words, scopes3PerWord) },
	"counts":    writeCountsScript,
	"keys":      writeKeysScript,
	"dictate":   writeDictationScript,
	"modes":     writeModesScript,
	"windows":   writeWindowsScript,
	"families":  writeFamiliesScript,
	"edits":     func() error { return writeEditsScript("edits-script") },
	"edits2":    func() error { return writeEditsScript("edits2-script") },
	"edits3":    func() error { return writeEditsScript("edits3-script") },
	"edits4":    writeEdits4Script,
	"edits5":    writeEdits5Script,
	"chains":    writeChainsScript,
	"ranges":    writeRangesScript,
	"edits8":    writeEdits8Script,
	"enders":    writeEndersScript,
	"freewords": writeFreeWordsScript,
}

func main() {
	log.SetFlags(0)
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: testaudio [flags] NAME-script|NAME-tts|render|spliced|negatives|sessions|subset")
		if sets, err := testset.ReadSets(*commands); err == nil {
			fmt.Fprintln(os.Stderr, "sets (testdata/sets.json):")
			for _, s := range sets {
				fmt.Fprintf(os.Stderr, "  %-9s %s\n", s.Name, s.Covers)
			}
		}
		flag.PrintDefaults()
	}
	flag.Parse()
	if *commands == "" {
		*commands = testset.TomeDir(*root)
	}
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	cmd := flag.Arg(0)
	switch cmd {
	case "script", "tts":
		cmd = "commands-" + cmd
	}
	unlock, err := testset.LockHeavy(*root)
	if err != nil {
		log.Fatal(err)
	}
	defer unlock()
	switch cmd {
	case "render":
		var script *testset.Script
		if script, err = testset.ReadScript(*scriptFile); err == nil {
			err = renderTTS(script, *setName)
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
		err = runSet(cmd)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// runSet writes or renders a set of testdata/sets.json, cmd being
// NAME-script or NAME-tts.
func runSet(cmd string) error {
	name, render := strings.CutSuffix(cmd, "-tts")
	if !render {
		name = strings.TrimSuffix(cmd, "-script")
	}
	sets, err := testset.ReadSets(*commands)
	if err != nil {
		return err
	}
	if name == cmd || !slices.ContainsFunc(sets, func(s testset.Set) bool { return s.Name == name }) {
		flag.Usage()
		os.Exit(2)
	}
	if !render {
		if w := scriptWriters[name]; w != nil {
			return w()
		}
		i := slices.IndexFunc(sets, func(s testset.Set) bool { return s.Name == name })
		return writeSampledScript(name, sets[i].Sample)
	}
	script, err := testset.ReadScript(filepath.Join(*commands, "testdata", name+"-script.json"))
	if err != nil {
		return err
	}
	return renderTTS(script, cmd)
}

// Command testaudio generates the seeded, deterministic test sets.
//
//	testaudio NAME-script  write testdata/NAME-script.json from the "sample" of a set
//	                       in testdata/sets.json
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

	"github.com/Chris-Peralta/incant/testset"
	"github.com/Chris-Peralta/incant/vocabulary"
)

var (
	root       = flag.String("root", ".", "Incant's directory")
	commands   = flag.String("commands", "", "the command set's measurement directory (required)")
	seed       = flag.Int64("seed", 20261107, "random seed")
	workers    = flag.Int("workers", testset.HeavyThreads()/2, "parallel workers, each using two threads")
	scriptFile = flag.String("script", "", "script for render")
	setName    = flag.String("set", "", "set name for render, under testdata/external/sets")
	only       = flag.String("conditions", "", "render only these comma-separated conditions (default all); clean alone needs no noise datasets")
)

func ext(parts ...string) string {
	return filepath.Join(append([]string{*root, "testdata", "external"}, parts...)...)
}

func loadGrammar() (*vocabulary.File, error) {
	return vocabulary.Load(filepath.Join(*commands, "grammar", "vocabulary.json"))
}

// readScript is the script of the main set, "commands".
func readScript() (*testset.Script, error) {
	return testset.ReadScript(filepath.Join(*commands, "testdata", "commands-script.json"))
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
		log.Fatal("-commands DIR is required: the command set's measurement directory")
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
		i := slices.IndexFunc(sets, func(s testset.Set) bool { return s.Name == name })
		if sets[i].Sample == nil {
			return fmt.Errorf("set %s has no sample: the command set writes its script", name)
		}
		return writeSampledScript(name, sets[i].Sample)
	}
	script, err := testset.ReadScript(filepath.Join(*commands, "testdata", name+"-script.json"))
	if err != nil {
		return err
	}
	return renderTTS(script, cmd)
}

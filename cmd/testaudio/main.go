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
)

var (
	root    = flag.String("root", "..", "repository root")
	seed    = flag.Int64("seed", 20261107, "random seed")
	workers = flag.Int("workers", 8, "parallel workers")
)

func ext(parts ...string) string {
	return filepath.Join(append([]string{*root, "testdata", "external"}, parts...)...)
}

func main() {
	log.SetFlags(0)
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: testaudio [flags] script|tts|spliced|negatives|sessions|subset")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	var err error
	switch flag.Arg(0) {
	case "script":
		err = writeScript()
	case "tts":
		err = renderTTS()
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

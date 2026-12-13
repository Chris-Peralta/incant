package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"voxmacs/helper/base"
	"voxmacs/helper/grammar"
	"voxmacs/helper/internal/tokens"
	"voxmacs/helper/vocabulary"
)

const lintUsage = `usage: incant lint [-model DIR] [-vocabulary NAME] GRAMMAR

Checks a grammar, as a client would send it, before anything is
measured: templates that can never be heard (a list left empty), a
phrase two templates take alike, words of the grammar and the base that
differ by a letter or that the model's tokens cannot tell apart, and
short words of one token. With -vocabulary, GRAMMAR is a vocabulary
file and NAME the vocabulary of it to check; its empty slots, which the
client fills at runtime, count as filled. Prints each warning; it
fails only on a grammar Incant refuses, since only measurement decides.
`

func runLint(args []string) int {
	return lint(args, os.Stdout, os.Stderr)
}

func lint(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, lintUsage); fs.PrintDefaults() }
	model := fs.String("model", "", "model directory whose tokens to compare (default the ctc mode's, when downloaded; none for spellings only)")
	vocab := fs.String("vocabulary", "", "check this vocabulary of a vocabulary file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	b := base.Default()
	g, runtime, err := lintGrammar(fs.Arg(0), *vocab, b)
	if err != nil {
		fmt.Fprintln(stderr, "incant lint:", err)
		return 1
	}
	enc, err := lintEncoder(*model)
	if err != nil {
		fmt.Fprintln(stderr, "incant lint:", err)
		return 1
	}
	if enc == nil {
		fmt.Fprintln(stderr, "incant lint: no model: comparing spellings only")
	}
	if len(runtime) > 0 {
		fmt.Fprintln(stderr, "incant lint: slots filled at runtime, not checked:", strings.Join(runtime, ", "))
	}
	warnings, err := grammar.Lint(b, g, enc, runtime...)
	if err != nil {
		fmt.Fprintln(stderr, "incant lint:", err)
		return 1
	}
	for _, w := range warnings {
		fmt.Fprintf(stdout, "%s: %s\n", w.Kind, w.Message)
	}
	return 0
}

// lintGrammar reads the grammar at path, or its vocabulary vocab when
// set, with the slots that vocabulary leaves for the client to fill.
func lintGrammar(path, vocab string, b grammar.Base) (grammar.Grammar, []string, error) {
	if vocab != "" {
		f, err := vocabulary.Load(path)
		if err != nil {
			return grammar.Grammar{}, nil, err
		}
		g := f.Vocabulary(vocab, b)
		var runtime []string
		for name, entries := range g.Lists {
			if len(entries) == 0 {
				runtime = append(runtime, name)
			}
		}
		slices.Sort(runtime)
		return g, runtime, nil
	}
	var g grammar.Grammar
	data, err := os.ReadFile(path)
	if err != nil {
		return g, nil, err
	}
	if err := json.Unmarshal(data, &g); err != nil {
		return g, nil, fmt.Errorf("%s: %w", path, err)
	}
	return g, nil, nil
}

// lintEncoder is the tokenizer of the model in dir, of the ctc mode's
// downloaded model when dir is empty, or nil.
func lintEncoder(dir string) (grammar.Encoder, error) {
	switch dir {
	case "none":
		return nil, nil
	case "":
		dir = modelPath(defaultModels["ctc"])
		if !exists(dir) {
			return nil, nil
		}
	}
	spm := filepath.Join(dir, "bpe.model")
	if !exists(spm) {
		spm = ""
	}
	v, err := tokens.Load(filepath.Join(dir, "tokens.txt"), spm)
	if err != nil {
		return nil, err
	}
	return v.Encode, nil
}

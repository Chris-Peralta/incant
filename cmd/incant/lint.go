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

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
	"github.com/Chris-Peralta/incant/vocabulary"
)

const lintUsage = `usage: incant lint [-model DIR] [-vocabulary NAME] [-templates IDS] [-base CHANGE] [-json] GRAMMAR

Checks a grammar, as a client would send it, before anything is
measured: templates that can never be heard (a list left empty), a
phrase two templates take alike, words of the grammar and the base that
differ by a letter or that the model's tokens cannot tell apart,
entries of one list heard as the same words (the first takes them), and
short words of one token. With -vocabulary, GRAMMAR is a vocabulary
file and NAME the vocabulary of it to check; its empty slots, which the
client fills at runtime, count as filled. With -templates, a comma
separated list of ids, only those templates are checked: whether each
can be heard and the phrases it shares with any other template. The
base is the shipped one with the change in Incant's config (incant
base), then CHANGE, a client's change as setBase carries it, in JSON.
GRAMMAR "-" is read from standard input. Prints each warning, or with -json a
JSON array of them; it fails only on a grammar Incant refuses, since
only measurement decides.
`

func runLint(args []string) int {
	return lint(args, os.Stdin, os.Stdout, os.Stderr)
}

func lint(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, lintUsage); fs.PrintDefaults() }
	model := fs.String("model", "", "model directory whose tokens to compare (default the command model chosen, when installed; none for spellings only)")
	vocab := fs.String("vocabulary", "", "check this vocabulary of a vocabulary file")
	templates := fs.String("templates", "", "check only these templates, by id, separated by commas")
	change := fs.String("base", "", "a client's change to the base, as setBase carries it, in JSON")
	asJSON := fs.Bool("json", false, "print the warnings as a JSON array")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	b, err := lintBase(*change)
	if err != nil {
		fmt.Fprintln(stderr, "incant lint:", err)
		return 1
	}
	g, runtime, err := lintGrammar(fs.Arg(0), *vocab, b, stdin)
	if err != nil {
		fmt.Fprintln(stderr, "incant lint:", err)
		return 1
	}
	o := grammar.LintOptions{Runtime: runtime}
	if *templates != "" {
		o.Templates = strings.Split(*templates, ",")
	} else {
		if o.Encoder, err = lintEncoder(*model); err != nil {
			fmt.Fprintln(stderr, "incant lint:", err)
			return 1
		}
		if o.Encoder == nil {
			fmt.Fprintln(stderr, "incant lint: no model: comparing spellings only")
		}
	}
	if len(runtime) > 0 {
		fmt.Fprintln(stderr, "incant lint: slots filled at runtime, not checked:", strings.Join(runtime, ", "))
	}
	warnings, err := grammar.Lint(b, g, o)
	if err != nil {
		fmt.Fprintln(stderr, "incant lint:", err)
		return 1
	}
	if *asJSON {
		if warnings == nil {
			warnings = []grammar.Warning{}
		}
		json.NewEncoder(stdout).Encode(warnings)
		return 0
	}
	for _, w := range warnings {
		fmt.Fprintf(stdout, "%s: %s\n", w.Kind, w.Message)
	}
	return 0
}

// lintBase is the base a daemon would hear with a client's change, in
// JSON: the shipped one with the user's change, then the client's.
func lintBase(change string) (grammar.Base, error) {
	c, err := loadConfig()
	if err != nil {
		return grammar.Base{}, err
	}
	var client grammar.BaseChange
	if change != "" {
		if err := json.Unmarshal([]byte(change), &client); err != nil {
			return grammar.Base{}, fmt.Errorf("-base: %w", err)
		}
	}
	return base.Default().Changed(c.Base).Changed(client), nil
}

// lintGrammar reads the grammar at path, or its vocabulary vocab when
// set, with the slots that vocabulary leaves for the client to fill.
func lintGrammar(path, vocab string, b grammar.Base, stdin io.Reader) (grammar.Grammar, []string, error) {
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
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return g, nil, err
	}
	if err := json.Unmarshal(data, &g); err != nil {
		return g, nil, fmt.Errorf("%s: %w", path, err)
	}
	return g, nil, nil
}

// lintEncoder is the tokenizer of the model in dir, of the command
// model chosen when dir is empty, or nil.
func lintEncoder(dir string) (grammar.Encoder, error) {
	switch dir {
	case "none":
		return nil, nil
	case "":
		c, _ := loadConfig()
		dir = modelPath(c.Model)
		if c.Model == "" || !exists(dir) {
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

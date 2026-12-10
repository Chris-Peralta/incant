package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"voxmacs/helper/base"
	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/recognizer"
	"voxmacs/helper/internal/testset"
)

// buildCase is a vocabulary to build, as the engine would hear it.
type buildCase struct {
	name string
	v    recognizer.Vocabulary
}

// builds measures what building each case's recognizer costs: its word
// graph, a cold build with an empty graph cache, the graph's size on
// disk, and a build in a new recognizer that loads the cached graph, as
// a restarted daemon does.
func builds(cfg namedConfig) error {
	g, err := grammar.Load(filepath.Join(*root, "grammar", "vocabulary.json"))
	if err != nil {
		return err
	}
	commands, err := testset.ReadLines(filepath.Join(*root, "testdata", "emacs-commands.txt"))
	if err != nil {
		return err
	}
	cases, err := buildCases(g, commands)
	if err != nil {
		return err
	}
	if *match != "" {
		cases = slices.DeleteFunc(cases, func(c buildCase) bool { return !strings.Contains(c.name, *match) })
	}
	fmt.Printf("%-34s %9s %9s %9s %9s %s\n", "vocabulary", "words s", "cold s", "MB", "cached s", "graph states")
	for _, c := range cases {
		m, err := grammar.NewContext(c.v.Base, c.v.Client, c.v.Listen...)
		if err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
		start := time.Now()
		states := len(m.Graph().Next)
		words := time.Since(start)
		cache, err := os.MkdirTemp("", "builds-")
		if err != nil {
			return err
		}
		cold, err := timeBuild(cfg, cache, c.v)
		if err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
		size := dirSize(cache)
		cached, err := timeBuild(cfg, cache, c.v)
		os.RemoveAll(cache)
		if err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
		fmt.Printf("%-34s %9.2f %9.2f %9.0f %9.2f %d\n", c.name, words.Seconds(), cold.Seconds(),
			float64(size)/1e6, cached.Seconds(), states)
	}
	return nil
}

// timeBuild builds v in a new recognizer keeping its graphs in cache.
func timeBuild(cfg namedConfig, cache string, v recognizer.Vocabulary) (time.Duration, error) {
	c := cfg.Config
	c.GraphCache = cache
	rec, err := recognizer.New(c)
	if err != nil {
		return 0, err
	}
	defer rec.Close()
	b, ok := rec.(recognizer.Builder)
	if !ok {
		return 0, fmt.Errorf("mode %s builds nothing ahead", c.Mode)
	}
	start := time.Now()
	_, err = b.Build(v)
	return time.Since(start), err
}

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// buildCases are Tome's awake and mixed vocabularies with the emacs slot
// empty and filled, and Tome's awake beside other clients' grammars.
func buildCases(g *grammar.File, commands []string) ([]buildCase, error) {
	b := base.Default()
	tome := func(name string, emacs []string) grammar.Grammar {
		f := *g
		f.Slots = maps.Clone(g.Slots)
		f.Slots["emacs"] = emacs
		return f.Vocabulary(name, b)
	}
	one := func(name string, gr grammar.Grammar) buildCase {
		return buildCase{name: name, v: recognizer.Vocabulary{Client: map[string]grammar.Grammar{"g": gr}, Listen: []string{"g"}, Base: b}}
	}
	out := []buildCase{
		one("awake, emacs empty", tome("awake", nil)),
		one("awake, emacs filled", tome("awake", commands)),
		one("mixed, emacs empty", tome("mixed", nil)),
		one("mixed, emacs filled", tome("mixed", commands)),
	}
	data, err := os.ReadFile(filepath.Join(*root, "helper", "schema", "core-conformance.json"))
	if err != nil {
		return nil, err
	}
	var conformance struct{ Grammar grammar.Grammar }
	if err := json.Unmarshal(data, &conformance); err != nil {
		return nil, err
	}
	awake := tome("awake", commands)
	out = append(out, buildCase{name: "awake, filled, and the OS grammar", v: recognizer.Vocabulary{
		Client: map[string]grammar.Grammar{"awake": awake, "os": conformance.Grammar}, Listen: []string{"awake", "os"}, Base: b}})
	apps := withRunningApps(conformance.Grammar, 30)
	out = append(out, buildCase{name: "the same, 30 running apps changed", v: recognizer.Vocabulary{
		Client: map[string]grammar.Grammar{"awake": awake, "os": apps}, Listen: []string{"awake", "os"}, Base: b}})
	global := appGrammar("global", 10)
	for i := range 5 {
		name := fmt.Sprintf("app%d", i)
		out = append(out, buildCase{name: fmt.Sprintf("app grammar %d and a global one", i+1), v: recognizer.Vocabulary{
			Client: map[string]grammar.Grammar{name: appGrammar(name, 40), "global": global},
			Listen: []string{name, "global"}, Base: b}})
	}
	return out, nil
}

// withRunningApps is g with its app list holding n running apps.
func withRunningApps(g grammar.Grammar, n int) grammar.Grammar {
	g.Lists = maps.Clone(g.Lists)
	var apps []string
	for i := range n {
		apps = append(apps, fmt.Sprintf("app %s", numberWords[i%len(numberWords)])+strings.Repeat(" more", i/len(numberWords)))
	}
	g.Lists["app"] = grammar.Words(apps...)
	return g
}

var numberWords = []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"}

// appGrammar is a made-up application's grammar: templates of fixed
// words and a list, as a computer client would send for one app.
func appGrammar(name string, templates int) grammar.Grammar {
	g := grammar.Grammar{Schema: grammar.SchemaVersion, Lists: map[string][]grammar.Entry{
		"item": grammar.Words("file", "edit", "view", "window", "help", "tab", "page", "link", "folder", "message")}}
	verbs := []string{"open", "close", "show", "hide", "next", "previous", "new", "save", "print", "find"}
	for i := range templates {
		g.Templates = append(g.Templates, grammar.Template{ID: fmt.Sprintf("%s-%d", name, i),
			Text: fmt.Sprintf("%s %s <item>", verbs[i%len(verbs)], numberWords[i/len(verbs)%len(numberWords)])})
	}
	return g
}

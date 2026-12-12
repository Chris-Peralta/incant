package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/recognizer"
	"voxmacs/helper/internal/testset"
)

// switches measures what a second client's grammars cost Tome's listener:
// how long audio waits after a setContext to Tome's awake grammar with a
// computer client's, as the engine holds it until Build returns, and how
// long each change of the computer client's running apps takes to be
// heard, built while the engine hears with the list before.
func switches(cfg namedConfig) error {
	g, err := grammar.Load(filepath.Join(*commands, "grammar", "vocabulary.json"))
	if err != nil {
		return err
	}
	commands, err := testset.ReadLines(filepath.Join(*commands, "testdata", "emacs-commands.txt"))
	if err != nil {
		return err
	}
	cases, err := buildCases(g, commands)
	if err != nil {
		return err
	}
	named := func(name string) recognizer.Vocabulary {
		i := slices.IndexFunc(cases, func(c buildCase) bool { return c.name == name })
		return cases[i].v
	}
	tome, union := named("awake, emacs filled"), named("awake, filled, and the OS grammar")
	cache, err := os.MkdirTemp("", "switches-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(cache)
	c := cfg.Config
	c.GraphCache = cache

	// listening is a recognizer hearing Tome alone, as before the switch.
	listening := func() (recognizer.Builder, func(), error) {
		rec, err := recognizer.New(c)
		if err != nil {
			return nil, nil, err
		}
		b, ok := rec.(recognizer.Builder)
		if !ok {
			rec.Close()
			return nil, nil, fmt.Errorf("mode %s builds nothing ahead", c.Mode)
		}
		if _, err := b.Build(tome); err != nil {
			rec.Close()
			return nil, nil, err
		}
		return b, func() { rec.Close() }, nil
	}
	wait := func(name string, before func(recognizer.Builder) error) error {
		b, done, err := listening()
		if err != nil {
			return err
		}
		defer done()
		if before != nil {
			if err := before(b); err != nil {
				return err
			}
		}
		start := time.Now()
		got, err := b.Build(union)
		if err != nil {
			return err
		}
		fmt.Printf("%-44s %6.2f s (reused %v, graph cached %v)\n", name, time.Since(start).Seconds(), got.Reused, got.GraphCached)
		return nil
	}
	fmt.Println("audio held after setContext to Tome's awake and the OS grammar:")
	if err := wait("never built", nil); err != nil {
		return err
	}
	if err := wait("graph on disk, a new daemon", nil); err != nil {
		return err
	}
	if err := wait("built ahead by warmContext", func(b recognizer.Builder) error {
		b.(recognizer.Warmer).Warm(union)
		for !b.Ready(union) {
			time.Sleep(50 * time.Millisecond)
		}
		return nil
	}); err != nil {
		return err
	}

	fmt.Println("running apps changed, one app at a time, until heard:")
	b, done, err := listening()
	if err != nil {
		return err
	}
	defer done()
	if _, err := b.Build(named("the same, 30 running apps changed")); err != nil {
		return err
	}
	osGrammar := union.Client["os"]
	for i := 31; i <= 36; i++ {
		v := union
		v.Client = map[string]grammar.Grammar{"awake": union.Client["awake"], "os": withRunningApps(osGrammar, i)}
		start := time.Now()
		got, err := b.Build(v)
		if err != nil {
			return err
		}
		fmt.Printf("%2d apps %6.2f s (graph cached %v), graph cache %4.0f MB\n", i, time.Since(start).Seconds(), got.GraphCached, float64(dirSize(cache))/1e6)
	}
	return nil
}

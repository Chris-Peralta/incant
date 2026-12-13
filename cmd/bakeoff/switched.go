package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/vocabulary"
)

// switched compares two runs of the same clips: A with a graph of the
// command set's awake vocabulary and the user's templates switched on (ON),
// B with the switched-off ones (OFF) in the graph too, the parser
// refusing them. It reports how often a switched-off template took a
// phrase meant for one switched on.
//
//	bakeoff switched ON.json OFF.json A.jsonl B.jsonl
func switched(args []string) error {
	if len(args) != 4 {
		return fmt.Errorf("usage: bakeoff switched ON.json OFF.json A.jsonl B.jsonl")
	}
	var on, off []string
	for i, p := range []*[]string{&on, &off} {
		data, err := os.ReadFile(args[i])
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, p); err != nil {
			return fmt.Errorf("%s: %w", args[i], err)
		}
	}
	g, err := vocabulary.Load(filepath.Join(*commands, "grammar", "vocabulary.json"))
	if err != nil {
		return err
	}
	g.Templates["awake"] = append(slices.Clone(g.Templates["awake"]), append(slices.Clone(on), off...)...)
	m, err := grammar.NewMatcher(base.Default(), g.Vocabulary("awake", base.Default()))
	if err != nil {
		return err
	}
	// switchedOff says text is a command of a template switched off.
	switchedOff := func(text string) bool {
		match, ok := m.Match(text)
		return ok && slices.ContainsFunc(match.IDs, func(id string) bool { return slices.Contains(off, id) })
	}
	a, err := readRecords(args[2])
	if err != nil {
		return err
	}
	b, err := readRecords(args[3])
	if err != nil {
		return err
	}
	byPath := map[string]Record{}
	for _, r := range a {
		byPath[r.Clip.Path] = r
	}
	var clips, rightA, rightB, taken, lost int
	for _, rb := range b {
		ra, ok := byPath[rb.Clip.Path]
		if !ok || rb.Clip.Kind != "command" || rb.Vocabulary != "awake" || switchedOff(rb.Clip.Text) {
			continue
		}
		clips++
		okA := correct(ra)
		okB := correct(rb)
		heard := accepted(rb)
		off := slices.ContainsFunc(heard, func(e Emission) bool { return switchedOff(e.Text) })
		if off {
			// The parser refuses it: no command, so not right.
			taken++
			okB = false
		}
		if okA {
			rightA++
		}
		if okB {
			rightB++
		}
		if okA && !okB {
			lost++
		}
	}
	pct := func(n int) float64 { return 100 * float64(n) / float64(max(clips, 1)) }
	fmt.Printf("clips %d: right with only the switched-on in the graph %.2f%%, with all of them, filtered, %.2f%%\n",
		clips, pct(rightA), pct(rightB))
	fmt.Printf("taken by a switched-off template %d (%.2f%%), right only with the smaller graph %d (%.2f%%)\n",
		taken, pct(taken), lost, pct(lost))
	return nil
}

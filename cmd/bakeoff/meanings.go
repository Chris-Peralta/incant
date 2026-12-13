package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
)

// meaningScore scores runs by the commands their emissions parse into,
// for runs whose emissions are not the words of the phrase they mean: a
// command clip is right when it emits one phrase that means what its
// text means, and a negative's false commands are its emissions that
// parse.
//
//	bakeoff -fill SLOT=FILE meanings RUN.jsonl...
func meaningScore(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: bakeoff meanings RUN.jsonl...")
	}
	f, err := loadGrammar()
	if err != nil {
		return err
	}
	matchers := map[string]*grammar.Matcher{}
	matcher := func(vocab string) (*grammar.Matcher, error) {
		if m, ok := matchers[vocab]; ok {
			return m, nil
		}
		m, err := grammar.NewMatcher(base.Default(), f.Vocabulary(vocab, base.Default()))
		matchers[vocab] = m
		return m, err
	}
	meaning := func(m *grammar.Matcher, text string) (string, bool) {
		said, ok := m.Parse(text)
		if !ok {
			return "", false
		}
		// What the command means, not the words heard.
		type meant struct {
			ID     string
			Values map[string]any
		}
		var ms []meant
		for _, s := range said {
			ms = append(ms, meant{s.Command.ID, s.Command.Values})
		}
		data, _ := json.Marshal(ms)
		return string(data), true
	}
	for _, path := range args {
		records, err := readRecords(path)
		if err != nil {
			return err
		}
		var clips, right, negatives, falseCommands int
		for _, r := range records {
			if strings.HasPrefix(r.Vocabulary, "asleep:") {
				continue
			}
			m, err := matcher(r.Vocabulary)
			if err != nil {
				return err
			}
			heard := accepted(r)
			if r.Clip.Kind != "command" {
				negatives++
				for _, e := range heard {
					if _, ok := meaning(m, e.Text); ok {
						falseCommands++
					}
				}
				continue
			}
			clips++
			want, ok := meaning(m, r.Clip.Text)
			if !ok || len(heard) != 1 {
				continue
			}
			if got, ok := meaning(m, heard[0].Text); ok && got == want {
				right++
			}
		}
		fmt.Printf("%s: ", path)
		if clips > 0 {
			fmt.Printf("commands %d, right %.2f%%", clips, 100*float64(right)/float64(clips))
		}
		if negatives > 0 {
			fmt.Printf("negatives %d, false commands %d", negatives, falseCommands)
		}
		fmt.Println()
	}
	return nil
}

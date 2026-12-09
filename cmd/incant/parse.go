package main

import (
	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/meanings"
	"voxmacs/helper/internal/recognizer"
)

// parser parses phrases with one vocabulary into its commands, each
// with the reading of the extensions its grammar declares.
type parser struct {
	matcher    *grammar.Matcher
	meanings   *meanings.Meanings
	wake, drop string
}

func newParser(v recognizer.Vocabulary) (*parser, error) {
	m, err := grammar.NewMatcher(v.Base, v.Grammar)
	if err != nil {
		return nil, err
	}
	ms, err := meanings.For(v.Grammar)
	if err != nil {
		return nil, err
	}
	return &parser{matcher: m, meanings: ms, wake: grammar.Normalize(v.Base.Wake), drop: v.Base.Drop}, nil
}

func (p *parser) parse(text string) ([]grammar.Spoken, bool) {
	said, ok := p.matcher.Parse(text)
	if ok && p.meanings != nil {
		p.meanings.Apply(said, p.wake, p.drop)
	}
	return said, ok
}

// parsers keep the parser of each vocabulary set: by its seq, for the
// phrases heard with it, and by its name, for parse requests.
type parsers struct {
	bySeq  map[int64]*parser
	byName map[string]*parser
	seqs   []int64
	last   *parser
}

// keptSeqs is how many vocabularies back a phrase may have been heard.
const keptSeqs = 8

func newParsers() *parsers {
	return &parsers{bySeq: map[int64]*parser{}, byName: map[string]*parser{}}
}

// set parses with v from now on, once listen, when given, has taken it.
// A vocabulary either refuses is not kept, and its name then parses
// with none.
func (ps *parsers) set(v recognizer.Vocabulary, listen func(recognizer.Vocabulary) error) error {
	p, err := newParser(v)
	if err == nil && listen != nil {
		err = listen(v)
	}
	if err != nil {
		delete(ps.byName, v.Name)
		return err
	}
	ps.bySeq[v.Seq] = p
	ps.byName[v.Name] = p
	ps.last = p
	ps.seqs = append(ps.seqs, v.Seq)
	if len(ps.seqs) > keptSeqs {
		delete(ps.bySeq, ps.seqs[0])
		ps.seqs = ps.seqs[1:]
	}
	return nil
}

// named is the parser of the vocabulary last set as name, or the one
// last set when name is empty.
func (ps *parsers) named(name string) *parser {
	if name == "" {
		return ps.last
	}
	return ps.byName[name]
}

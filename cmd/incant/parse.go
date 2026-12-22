package main

import (
	"encoding/json"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/recognizer"
	_ "github.com/Chris-Peralta/incant/meanings"
)

// parser parses phrases with one vocabulary into its commands, each
// with the reading of the extensions its grammar declares.
type parser struct {
	matcher *grammar.Matcher
	readers map[string]map[string]grammar.Reader // by grammar, then key
	asleep  bool                                 // it hears only the wake phrase
}

func newParser(v recognizer.Vocabulary) (*parser, error) {
	var m *grammar.Matcher
	var err error
	if v.Asleep {
		m, err = grammar.NewAsleep(v.Base)
		if err != nil {
			return nil, err
		}
		return &parser{matcher: m, asleep: true}, nil
	} else {
		m, err = grammar.NewContext(v.Base, v.Client, v.Listen...)
	}
	if err != nil {
		return nil, err
	}
	p := &parser{matcher: m, readers: map[string]map[string]grammar.Reader{}}
	for _, n := range v.Listen {
		rs, err := v.Client[n].Readers(v.Base)
		if err != nil {
			return nil, err
		}
		p.readers[n] = rs
	}
	return p, nil
}

// parse is the commands text says, without the base's sleep words,
// which end it when sleep is true, only the tags on being on, or every
// one when on is nil.
func (p *parser) parse(text string, on map[string][]string) (said []grammar.Spoken, sleep, ok bool) {
	m := p.matcher
	if on != nil {
		m = m.Switched(on)
	}
	said, ok = m.Parse(text)
	if !ok {
		return nil, false, false
	}
	said, sleep = grammar.Sleeps(said)
	for i := range said {
		c := &said[i].Command
		for k, r := range p.readers[c.Grammar] {
			if data := r.Read(said[i]); data != nil {
				if c.Extensions == nil {
					c.Extensions = map[string]json.RawMessage{}
				}
				c.Extensions[k] = data
			}
		}
	}
	return said, sleep, true
}

// heardParsers keep the parser of each vocabulary listened with by its
// seq, for the phrases heard with it.
type heardParsers struct {
	bySeq map[int64]*parser
	seqs  []int64
}

// keptSeqs is how many vocabularies back a phrase may have been heard.
const keptSeqs = 8

func (h *heardParsers) add(seq int64, p *parser) {
	if h.bySeq == nil {
		h.bySeq = map[int64]*parser{}
	}
	h.bySeq[seq] = p
	h.seqs = append(h.seqs, seq)
	if len(h.seqs) > keptSeqs {
		delete(h.bySeq, h.seqs[0])
		h.seqs = h.seqs[1:]
	}
}

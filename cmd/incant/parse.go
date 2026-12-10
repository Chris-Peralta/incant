package main

import (
	"voxmacs/helper/internal/grammar"
	"voxmacs/helper/internal/meanings"
	"voxmacs/helper/internal/recognizer"
)

// parser parses phrases with one vocabulary into its commands, each
// with the reading of the extensions its grammar declares.
type parser struct {
	matcher  *grammar.Matcher
	meanings map[string]*meanings.Meanings // by grammar
	drop     string
	asleep   bool // it hears only the wake phrase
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
	p := &parser{matcher: m, meanings: map[string]*meanings.Meanings{}, drop: v.Base.Drop}
	for _, n := range v.Listen {
		ms, err := meanings.For(v.Client[n])
		if err != nil {
			return nil, err
		}
		p.meanings[n] = ms
		// The drop phrase is no grammar's: the first that reads
		// meanings reads it.
		if _, ok := p.meanings[""]; !ok && ms != nil {
			p.meanings[""] = ms
		}
	}
	return p, nil
}

// parse is the commands text says, without the base's sleep words,
// which end it when sleep is true, and none of the templates off holds.
func (p *parser) parse(text string, off map[string][]string) (said []grammar.Spoken, sleep, ok bool) {
	said, ok = p.matcher.Switched(off).Parse(text)
	if !ok {
		return nil, false, false
	}
	said, sleep = grammar.Sleeps(said)
	for i := range said {
		if ms := p.meanings[said[i].Command.Grammar]; ms != nil {
			ms.Apply(said[i:i+1], p.drop)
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

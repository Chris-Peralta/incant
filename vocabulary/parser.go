package meanings

import (
	"voxmacs/helper/internal/grammar"
)

// Parser names the command of a phrase in one vocabulary of a
// vocabulary file, for the offline tools.
type Parser struct {
	matcher  *grammar.Matcher
	meanings *Meanings
	drop     string
}

func NewParser(f *grammar.File, b grammar.Base, vocabulary string) (*Parser, error) {
	g := f.Vocabulary(vocabulary, b)
	m, err := grammar.NewMatcher(b, g)
	if err != nil {
		return nil, err
	}
	ms, err := Read(g.Meanings)
	if err != nil {
		return nil, err
	}
	return &Parser{matcher: m, meanings: ms, drop: b.Drop}, nil
}

func (p *Parser) Matcher() *grammar.Matcher { return p.matcher }

// Parse is the meaning of the first command text says, or false when
// the vocabulary does not match it or a command of it means nothing.
// The sleep words alone are the command grammar.SleepID.
func (p *Parser) Parse(text string) (Meaning, bool) {
	said, ok := p.matcher.Parse(text)
	if !ok {
		return Meaning{}, false
	}
	// The base's sleep words are the engine's, and mean what they say.
	said, sleep := grammar.Sleeps(said)
	if len(said) == 0 && sleep {
		return Meaning{Command: grammar.SleepID}, true
	}
	var first Meaning
	for i, s := range said {
		m, ok := p.meanings.Of(s, p.drop)
		if !ok {
			return Meaning{}, false
		}
		if i == 0 {
			first = m
		}
	}
	return first, true
}

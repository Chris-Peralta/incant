package vocabulary

import (
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/meanings"
)

// Parser names the command of a phrase in one vocabulary of a
// vocabulary file, read by meanings/1, for the offline tools.
type Parser struct {
	matcher  *grammar.Matcher
	meanings *meanings.Meanings
}

func NewParser(f *File, b grammar.Base, vocabulary string) (*Parser, error) {
	g := f.Vocabulary(vocabulary, b)
	m, err := grammar.NewMatcher(b, g)
	if err != nil {
		return nil, err
	}
	ms, err := meanings.Read(g.Data[grammar.DataKey(meanings.Name)])
	if err != nil {
		return nil, err
	}
	return &Parser{matcher: m, meanings: ms}, nil
}

func (p *Parser) Matcher() *grammar.Matcher { return p.matcher }

// Parse is the meaning of the first command text says, or false when
// the vocabulary does not match it or a command of it means nothing.
// The sleep words alone are the command grammar.SleepID, and a dropped
// utterance grammar.DropID.
func (p *Parser) Parse(text string) (meanings.Meaning, bool) {
	said, ok := p.matcher.Parse(text)
	if !ok {
		return meanings.Meaning{}, false
	}
	// The base's sleep words are the engine's, and mean what they say.
	said, sleep := grammar.Sleeps(said)
	if len(said) == 0 && sleep {
		return meanings.Meaning{Command: grammar.SleepID}, true
	}
	if said[0].Command.ID == grammar.DropID && said[0].Command.Grammar == "" {
		return meanings.Meaning{Command: grammar.DropID}, true
	}
	var first meanings.Meaning
	for i, s := range said {
		m, ok := p.meanings.Of(s)
		if !ok {
			return meanings.Meaning{}, false
		}
		if i == 0 {
			first = m
		}
	}
	return first, true
}

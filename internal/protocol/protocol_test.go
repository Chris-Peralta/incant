package protocol

import (
	"strings"
	"testing"

	"voxmacs/helper/internal/grammar"
)

// A set_vocabulary line as Emacs writes it. Each phrase below depends on
// one of its fields being read.
const setVocabulary = `{"type":"set_vocabulary","seq":3,"name":"awake","grammar":{` +
	`"slots":{"letter":["air","bomb"]},"rules":{"target":["<letter>"]},` +
	`"templates":["chuck <target>","drop <letter>","<letter>","say <text>","cancel cancel"],` +
	`"numbers":["one"],` +
	`"chain":{"separator":"then","ender":"over","ends":["chuck <target>"],"drop":"cancel cancel"}}}`

func TestSetVocabularyFromEmacs(t *testing.T) {
	in := make(chan In, 1)
	go Read(strings.NewReader(setVocabulary+"\n"), in)
	m := <-in
	if m.Type != "set_vocabulary" || m.Seq != 3 || m.Name != "awake" {
		t.Fatalf("got %+v", m)
	}
	matcher, err := grammar.NewMatcher(m.Grammar)
	if err != nil {
		t.Fatal(err)
	}
	for phrase, want := range map[string]bool{
		"chuck air":                       true,
		"drop air then chuck bomb":        true,
		"drop air chuck bomb":             true,
		"chuck bomb then drop air":        false,
		"air then drop bomb":              true,
		"air drop bomb":                   false,
		"drop air then air cancel cancel": true,
		"cancel cancel":                   true,
	} {
		if _, ok := matcher.Match(phrase); ok != want {
			t.Errorf("Match(%q) = %v, want %v", phrase, ok, want)
		}
	}
	if got, _ := matcher.Match("say hello over drop air"); len(got.Commands) != 2 {
		t.Errorf("the ender should end the dictation: got %d commands", len(got.Commands))
	}
}

package protocol

import (
	"strings"
	"testing"

	"voxmacs/helper/internal/grammar"
)

// A set_vocabulary line as Emacs writes it. Each phrase below depends on
// one of its fields being read.
const setVocabulary = `{"type":"set_vocabulary","seq":3,"name":"awake","grammar":{"schema":1,` +
	`"lists":{"hat":["air",{"words":"bomb","value":"b"}]},"rules":{"target":["<hat>",{"text":"<letter> <letter>","id":"pair"}]},` +
	`"templates":[{"id":"chuck <target>","text":"chuck <target>","chain":"end"},{"id":"drop <hat>","text":"drop <hat>"},` +
	`{"id":"<hat>","text":"<hat>"},{"id":"say <text>","text":"say <text>"},{"id":"cancel cancel","text":"cancel cancel","chain":"alone"}]}}`

func TestSetVocabularyFromEmacs(t *testing.T) {
	in := make(chan In, 1)
	go Read(strings.NewReader(setVocabulary+"\n"), in)
	m := <-in
	if m.Type != "set_vocabulary" || m.Seq != 3 || m.Name != "awake" {
		t.Fatalf("got %+v", m)
	}
	matcher, err := grammar.NewMatcher(grammar.Base{Separator: "then", Ender: "over", Drop: "cancel cancel",
		Lists: map[string][]grammar.Entry{"letter": grammar.Words("cap")}}, m.Grammar)
	if err != nil {
		t.Fatal(err)
	}
	for phrase, want := range map[string]bool{
		"chuck air":                       true,
		"chuck cap cap":                   true,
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

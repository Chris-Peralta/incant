package grammar

import (
	"slices"
	"testing"
)

func TestOverlapsAreThePhrasesOnlyOrderDecides(t *testing.T) {
	client := map[string]Grammar{
		"computer": {Schema: SchemaVersion,
			Templates: []Template{{ID: "close", Text: "close window"}, {ID: "focus", Text: "focus <app>"},
				{ID: "volume", Text: "volume <number>"}},
			Lists: map[string][]Entry{"app": Words("browser", "terminal")}},
		"editor": {Schema: SchemaVersion,
			Templates: []Template{{ID: "close-window", Text: "close window"}, {ID: "focus-text", Text: "focus <text>"},
				{ID: "say", Text: "say <text>"}, {ID: "volume-word", Text: "volume <word>"}}},
	}
	got, err := Overlaps(shipped(t), client, [][]string{{"editor"}, {"computer"}}, 50)
	if err != nil {
		t.Fatal(err)
	}
	var phrases []string
	for _, o := range got {
		phrases = append(phrases, o.Phrase)
		if o.Phrase == "close window" && (o.WinnerID != "close-window" || o.WinnerGrammar != "editor" ||
			o.LoserID != "close" || o.LoserGrammar != "computer" || o.Winner != 0 || o.Loser != 1) {
			t.Errorf("close window: %+v", o)
		}
	}
	// "focus browser" and "volume five" take free words or <word> in the
	// editor and none in the computer: the core decides them.
	if !slices.Equal(phrases, []string{"close window"}) {
		t.Errorf("overlaps %q, want only close window", phrases)
	}
}

func TestFreeWordsInBothOverlap(t *testing.T) {
	client := map[string]Grammar{
		"a": {Schema: SchemaVersion, Templates: []Template{{ID: "say", Text: "say <text>"}}},
		"b": {Schema: SchemaVersion, Templates: []Template{{ID: "speak", Text: "say <text>"}}},
	}
	got, err := Overlaps(shipped(t), client, [][]string{{"a"}, {"b"}}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || got[0].WinnerID != "say" || got[0].LoserID != "speak" {
		t.Errorf("overlaps %+v, want say over speak", got)
	}
}

package grammar_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
)

func lint(t *testing.T, g grammar.Grammar, enc grammar.Encoder) []string {
	t.Helper()
	ws, err := grammar.Lint(base.Default(), g, grammar.LintOptions{Encoder: enc})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, w := range ws {
		out = append(out, w.Kind+": "+w.Message)
	}
	return out
}

func has(got []string, want string) bool {
	for _, g := range got {
		if strings.Contains(g, want) {
			return true
		}
	}
	return false
}

func TestLintFindsTemplatesNeverHeard(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion,
		Templates: grammar.Templates(grammar.ChainAlone, "open <app>", "close window"),
		Lists:     map[string][]grammar.Entry{"app": nil}}
	got := lint(t, g, nil)
	if !has(got, `unheard: template "open <app>"`) || has(got, `"close window" can never`) {
		t.Errorf("got %q", got)
	}
}

func TestLintFindsAPhraseTwoTemplatesTake(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion,
		Templates: grammar.Templates(grammar.ChainAlone, "open <app>", "open browser", "close <app>"),
		Lists:     map[string][]grammar.Entry{"app": grammar.Words("browser", "mail")}}
	got := lint(t, g, nil)
	if !has(got, `shared: "open browser" is a phrase of templates "open <app>" and "open browser"`) || has(got, `"close <app>"`) {
		t.Errorf("got %q", got)
	}
}

func TestLintFindsWordsAlike(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion,
		Templates: grammar.Templates(grammar.ChainAlone, "{show} <app>", "hide <app>"),
		Lists:     map[string][]grammar.Entry{"app": grammar.Words("mail", "male box", "fair", "terminal")}}
	got := lint(t, g, nil)
	if !has(got, `alike: "fair" and the base's "air"`) {
		t.Errorf("got %q", got)
	}
	if has(got, `"mail" and "male box"`) || has(got, `"terminal"`) {
		t.Errorf("unlike words: %q", got)
	}
}

func TestLintComparesTokensWhenItHasAModel(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion,
		Templates: grammar.Templates(grammar.ChainAlone, "go <app>"),
		Lists:     map[string][]grammar.Entry{"app": grammar.Words("mail", "male", "browser")}}
	// A model with tokens for "go" and for "mail", which "male" is too,
	// and one a letter otherwise.
	enc := func(words string) ([]string, error) {
		switch words {
		case "mail", "male":
			return []string{"▁mail"}, nil
		case "go":
			return []string{"▁go"}, nil
		}
		return strings.Split(words, ""), nil
	}
	got := lint(t, g, enc)
	if !has(got, `alike: "mail" and "male"`) || !has(got, `short: "go"`) {
		t.Errorf("got %q", got)
	}
	if has(got, `short: "browser"`) || has(got, `short: "mail"`) {
		t.Errorf("long words called short: %q", got)
	}
	if got := lint(t, g, nil); has(got, "short:") {
		t.Errorf("short words without a model: %q", got)
	}
}

func TestLintOfSomeTemplatesFindsOnlyTheirs(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion,
		Templates: grammar.Templates(grammar.ChainAlone, "take <hat>", "<action> <hat>", "chuck <hat>", "chuck air", "fetch <empty>"),
		Lists: map[string][]grammar.Entry{"hat": grammar.Words("bomb", "air"), "action": grammar.Words("take", "chuck"),
			"empty": nil}}
	ws, err := grammar.Lint(base.Default(), g, grammar.LintOptions{Templates: []string{"take <hat>", "fetch <empty>"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range ws {
		got = append(got, w.Kind+" "+w.Phrase+" "+strings.Join(w.Templates, "|"))
	}
	want := []string{"unheard  fetch <empty>", "shared take air take <hat>|<action> <hat>"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLintFindsWhatATemplateIdLikeTheBasesShares(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion,
		Templates: []grammar.Template{{ID: grammar.SleepID, Text: "pick <hat>"}, {ID: "arch", Text: "pick air"}},
		Lists:     map[string][]grammar.Entry{"hat": grammar.Words("bomb", "air")}}
	ws, err := grammar.Lint(base.Default(), g, grammar.LintOptions{Templates: []string{"arch"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 || ws[0].Phrase != "pick air" {
		t.Errorf("got %+v", ws)
	}
}

func TestLintFindsEntriesOfAListHeardAlike(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion,
		Templates: grammar.Templates(grammar.ChainAlone, "say <term>"),
		Lists:     map[string][]grammar.Entry{"term": grammar.Words("pseudo-device", "Kripke frame", "pseudo device", "kripke frame")}}
	got := lint(t, g, nil)
	if !has(got, `same: list "term": "pseudo-device" and "pseudo device" are both heard "pseudo device"; the first takes it`) ||
		!has(got, `"Kripke frame" and "kripke frame"`) {
		t.Errorf("got %q", got)
	}
}

func TestLintFindsAListEntryWithNoWords(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion,
		Templates: grammar.Templates(grammar.ChainAlone, "say <term>"),
		Lists:     map[string][]grammar.Entry{"term": grammar.Words("++", "mail")}}
	if got := lint(t, g, nil); !has(got, `unheard: list "term": "++" is never heard: it has no letters or digits`) {
		t.Errorf("got %q", got)
	}
}

func TestLintLetsAListRepeatAnEntry(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion,
		Templates: grammar.Templates(grammar.ChainAlone, "say <term>"),
		Lists:     map[string][]grammar.Entry{"term": grammar.Words("pseudo-device", "pseudo-device")}}
	if got := lint(t, g, nil); has(got, "same:") {
		t.Errorf("got %q", got)
	}
}

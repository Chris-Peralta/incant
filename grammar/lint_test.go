package grammar_test

import (
	"strings"
	"testing"

	"voxmacs/helper/base"
	"voxmacs/helper/grammar"
)

func lint(t *testing.T, g grammar.Grammar, enc grammar.Encoder) []string {
	t.Helper()
	ws, err := grammar.Lint(base.Default(), g, enc)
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

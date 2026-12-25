package recognizer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
)

func cachedVocabulary(names ...string) Vocabulary {
	g := map[string]grammar.Grammar{
		names[0]: {Schema: 2, Templates: []grammar.Template{{ID: "go", Text: "go <place>"}}, Uses: []string{names[1]}},
		names[1]: {Schema: 2, Lists: map[string][]grammar.Entry{"place": grammar.Words("home", "work")}},
	}
	return Vocabulary{Client: g, Listen: names[:1], Base: base.Default()}
}

func TestACachedGraphIsFoundForTheSameGrammarsNamedOtherwise(t *testing.T) {
	c := graphCache{dir: t.TempDir(), keep: 4}
	cfg := Config{ModelDir: t.TempDir()}
	if err := c.put(c.key(cfg, cachedVocabulary("awake~0", "places"), 1, 0, 1, 0), newSearchGraph(newFst())); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.get(c.key(cfg, cachedVocabulary("awake", "spots"), 1, 0, 1, 0)); !ok {
		t.Error("the same grammars under other names are built again")
	}
	tagged := cachedVocabulary("awake", "spots")
	tagged.Client["awake"].Templates[0].When = []string{"travel"}
	if _, ok := c.get(c.key(cfg, tagged, 1, 0, 1, 0)); ok {
		t.Error("grammars with other tags found the cached graph")
	}
	other := cachedVocabulary("awake", "spots")
	other.Client["spots"] = grammar.Grammar{Schema: 2, Lists: map[string][]grammar.Entry{"place": grammar.Words("home")}}
	if _, ok := c.get(c.key(cfg, other, 1, 0, 1, 0)); ok {
		t.Error("other grammars found the cached graph")
	}
}

func TestACachedGraphIsNotFoundWithOtherTokens(t *testing.T) {
	c := graphCache{dir: t.TempDir(), keep: 4}
	cfg := Config{ModelDir: t.TempDir()}
	tokens := func(text string) {
		if err := os.WriteFile(filepath.Join(cfg.ModelDir, "tokens.txt"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	v := cachedVocabulary("awake", "places")
	tokens("a 0\nb 1\n")
	if err := c.put(c.key(cfg, v, 1, 0, 1, 0), newSearchGraph(newFst())); err != nil {
		t.Fatal(err)
	}
	tokens("a 0\nc 1\n")
	if _, ok := c.get(c.key(cfg, v, 1, 0, 1, 0)); ok {
		t.Error("a graph built for other tokens was found")
	}
}

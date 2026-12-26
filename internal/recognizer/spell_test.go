package recognizer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/vocabulary"
)

func ctcBuilder(t *testing.T) Builder {
	return builder(t, "ctc", "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms")
}

func builder(t *testing.T, mode, model string) Builder {
	models := filepath.Join("..", "..", "testdata", "external", "models")
	dir := filepath.Join(models, model)
	if _, err := os.Stat(dir); err != nil {
		t.Skip("model not downloaded:", err)
	}
	r, err := New(Config{Mode: mode, ModelDir: dir, VADModel: filepath.Join(models, "silero_vad.onnx"), Threads: 1, Int8: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r.(Builder)
}

func TestListEntriesTheModelCannotSpellAreLeftOutNamingEach(t *testing.T) {
	for _, c := range []struct{ mode, model string }{
		{"ctc", "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms"},
		{"offline", "sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8"},
	} {
		t.Run(c.mode, func(t *testing.T) { leftOut(t, builder(t, c.mode, c.model)) })
	}
}

func leftOut(t *testing.T, b Builder) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion, Templates: grammar.Templates("", "say <term>"),
		Lists: map[string][]grammar.Entry{"term": grammar.Words("café", "pseudo-device", "x11", "++")}}
	built, err := b.Build(Vocabulary{Client: map[string]grammar.Grammar{"7:words": g}, Listen: []string{"7:words"}, Base: base.Default()})
	if err != nil {
		t.Fatal(err)
	}
	want := []Unspelled{
		{"7:words", "term", "café", "the model's tokens have no 'é'"},
		{"7:words", "term", "x11", "the model's tokens have no '1'"},
		{"7:words", "term", "++", "it has no letters or digits"},
	}
	if !slices.Equal(built.Unspelled, want) {
		t.Errorf("left out %q, want %q", built.Unspelled, want)
	}
}

func TestKeywordSpottingTellsTheListEntriesItLeftOut(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "external", "models", "sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("model not downloaded:", err)
	}
	r, err := New(Config{Mode: "kws", ModelDir: dir, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	g := grammar.Grammar{Schema: grammar.SchemaVersion, Templates: grammar.Templates("", "say <term>"),
		Lists: map[string][]grammar.Entry{"term": grammar.Words("mail", "café", "++")}}
	if err := r.SetVocabulary(Vocabulary{Client: map[string]grammar.Grammar{"7:words": g}, Listen: []string{"7:words"}, Base: base.Default()}); err != nil {
		t.Fatal(err)
	}
	var entries []string
	for _, u := range r.(Speller).Unspelled() {
		entries = append(entries, u.Entry)
	}
	if !slices.Equal(entries, []string{"café", "++"}) {
		t.Errorf("left out %q", entries)
	}
}

func TestKeywordSpottingHearsOnlyTheVocabularysPhrases(t *testing.T) {
	need(t, englishWake)
	r, err := New(Config{Mode: "kws", ModelDir: filepath.Join(models, englishWake), Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	for phrase, want := range map[string][]string{"hello": {"hello"}, "front pink sun": nil} {
		f := vocabulary.File{Templates: map[string][]string{"awake": {phrase}}}
		set(t, r, Vocabulary{Grammar: f.Vocabulary("awake", base.Default()), Base: base.Default()})
		var heard []string
		play(t, r, slices.Concat(quiet(1), spoken(t, "say-hello-world"), quiet(1.5)), func(res Result) { heard = append(heard, res.Text) })
		if !slices.Equal(heard, want) {
			t.Errorf("with the command %q, heard %q, want %q", phrase, heard, want)
		}
	}
}

func TestAnEntryWithNoWordsIsLeftOutInEveryMode(t *testing.T) {
	models := filepath.Join("..", "..", "testdata", "external", "models")
	dir := filepath.Join(models, "sherpa-onnx-moonshine-tiny-en-quantized-2026-02-27")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("model not downloaded:", err)
	}
	r, err := New(Config{Mode: "offline", ModelDir: dir, VADModel: filepath.Join(models, "silero_vad.onnx"), Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	g := grammar.Grammar{Schema: grammar.SchemaVersion, Templates: grammar.Templates("", "say <term>"),
		Lists: map[string][]grammar.Entry{"term": grammar.Words("mail", "++")}}
	built, err := r.(Builder).Build(Vocabulary{Client: map[string]grammar.Grammar{"7:words": g}, Listen: []string{"7:words"}, Base: base.Default()})
	if err != nil {
		t.Fatal(err)
	}
	want := []Unspelled{{"7:words", "term", "++", "it has no letters or digits"}}
	if !slices.Equal(built.Unspelled, want) {
		t.Errorf("left out %q, want %q", built.Unspelled, want)
	}
}

func TestATemplateWordTheModelCannotSpellIsRefusedNamingTheTemplate(t *testing.T) {
	b := ctcBuilder(t)
	g := grammar.Grammar{Schema: grammar.SchemaVersion, Templates: grammar.Templates("", "open café")}
	_, err := b.Build(Vocabulary{Client: map[string]grammar.Grammar{"7:words": g}, Listen: []string{"7:words"}, Base: base.Default()})
	want := `grammar "7:words": template "open café": "café": the model's tokens have no 'é'`
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("%v, want %s", err, want)
	}
}

func TestAWakePhraseTheModelCannotSpellIsRefusedNamingIt(t *testing.T) {
	b := ctcBuilder(t)
	_, err := b.Build(Vocabulary{Asleep: true, Base: base.Default().Changed(grammar.BaseChange{Wake: "hey café"})})
	want := `the base's wake phrase: "café": the model's tokens have no 'é'`
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %s", err, want)
	}
}

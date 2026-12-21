package tokens

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const models = "../../testdata/external/models"

var kwsModel = filepath.Join(models, "sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01")

// keywords.txt was produced by the real sentencepiece encoder from keywords_raw.txt.
func TestMatchesSentencepieceOnShippedKeywords(t *testing.T) {
	v, err := Load(filepath.Join(kwsModel, "tokens.txt"), filepath.Join(kwsModel, "bpe.model"))
	if err != nil {
		t.Skip("model not downloaded:", err)
	}
	raw := readLines(t, filepath.Join(kwsModel, "keywords_raw.txt"))
	want := readLines(t, filepath.Join(kwsModel, "keywords.txt"))
	for i := range raw {
		got, err := v.Encode(raw[i])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, " ") != want[i] {
			t.Errorf("%q: got %q, want %q", raw[i], strings.Join(got, " "), want[i])
		}
	}
}

func readLines(t *testing.T, path string) []string {
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if s := strings.TrimSpace(sc.Text()); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Models without a sentencepiece file fall back to id-based scores. Check
// the fallbpack against exact scores on every vocabulary word.
func TestEstimatedScoresAgreeOnVocabulary(t *testing.T) {
	words := strings.Fields("take chuck bring blue green red pink yellow air bat cap drum each fine gust harp sit jury crunch look made near odd pit quench ram sun trap urge vest whale plex yank zip nope drowse hey voxmacs resume ocean iron north wolf zero victor echo scratch that sleep now")
	for _, m := range []struct{ tokens, spm string }{
		{filepath.Join(kwsModel, "tokens.txt"), filepath.Join(kwsModel, "bpe.model")},
		{filepath.Join(models, "sherpa-onnx-streaming-zipformer-en-20M-2023-02-17/tokens.txt"), filepath.Join(models, "librispeech-bpe500.model")},
	} {
		exact, err := Load(m.tokens, m.spm)
		if err != nil {
			t.Skip("model not downloaded:", err)
		}
		approx, _ := Load(m.tokens, "")
		mismatches := 0
		for _, w := range words {
			e, _ := exact.Encode(w)
			a, _ := approx.Encode(w)
			if strings.Join(e, " ") != strings.Join(a, " ") {
				t.Logf("%s %q: exact %v, estimated %v", filepath.Base(filepath.Dir(m.tokens)), w, e, a)
				mismatches++
			}
		}
		if mismatches > len(words)/10 {
			t.Errorf("%d of %d words segmented differently", mismatches, len(words))
		}
	}
}

func TestAnHLGGraphsSymbolsAreNotTokens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.txt")
	os.WriteFile(path, []byte("<blk> 0\n▁A 1\nB 2\n#0 3\n#1 4\n"), 0o644)
	v, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Size() != 3 || v.Has("#0") {
		t.Errorf("size %d, has #0 %v: want the model's 3 tokens", v.Size(), v.Has("#0"))
	}
}

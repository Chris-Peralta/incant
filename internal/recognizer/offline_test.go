package recognizer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Chris-Peralta/incant/base"
	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/fixture"
	"github.com/Chris-Peralta/incant/internal/tokens"
	"github.com/Chris-Peralta/incant/internal/wav"
	"github.com/Chris-Peralta/incant/vocabulary"
)

var models = filepath.Join("..", "..", "testdata", "external", "models")

// offlineModels are the small models that decode a segment once it ends,
// and their modes: a transducer, a CTC model and a model that is neither.
var offlineModels = map[string]string{
	"sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8": "offline",
	"sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8":        "ctc",
	"sherpa-onnx-moonshine-tiny-en-quantized-2026-02-27":          "offline",
}

func need(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range append(names, "silero_vad.onnx") {
		if _, err := os.Stat(filepath.Join(models, n)); err != nil {
			t.Skip("models not downloaded:", err)
		}
	}
}

func vocabularies(t *testing.T) (awake, asleep Vocabulary) {
	t.Helper()
	f, err := vocabulary.Load(fixture.Path("vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := base.Default()
	return Vocabulary{Seq: 1, Grammar: f.Vocabulary("awake", b), Base: b}, Vocabulary{Seq: 2, Asleep: true, Base: b}
}

// clip is the fixture's spoken command, "front pink sun", then silence
// past the endpoint.
func clip(t *testing.T) []float32 {
	t.Helper()
	a, err := wav.Read(fixture.Path("clips", "front-pink-sun.wav"))
	if err != nil {
		t.Fatal(err)
	}
	return append(a.Samples, make([]float32, 2*Rate)...)
}

// play feeds samples in tenths of a second, as a microphone does,
// calling heard on each final result.
func play(t *testing.T, r Recognizer, samples []float32, heard func(Result)) {
	t.Helper()
	for i := 0; i < len(samples); i += Rate / 10 {
		results, err := AcceptAll(r, samples[i:min(i+Rate/10, len(samples))])
		if err != nil {
			t.Fatal(err)
		}
		for _, res := range results {
			if res.Final {
				heard(res)
			}
		}
	}
}

func TestOfflineModelsHearTheFixturesCommand(t *testing.T) {
	awake, asleep := vocabularies(t)
	for name, mode := range offlineModels {
		t.Run(name, func(t *testing.T) {
			need(t, name)
			r, err := New(Config{Mode: mode, ModelDir: filepath.Join(models, name), VADModel: filepath.Join(models, "silero_vad.onnx"),
				Threads: 2, TrailingSilence: 0.9, Int8: true})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			for _, c := range []struct {
				v    Vocabulary
				want []string
			}{{awake, []string{"front pink sun"}}, {asleep, nil}} {
				r.(Restarter).Restart()
				if err := r.SetVocabulary(c.v); err != nil {
					t.Fatal(err)
				}
				var heard []string
				play(t, r, clip(t), func(res Result) {
					if !res.Rejected {
						heard = append(heard, res.Text)
					}
				})
				if len(heard) != len(c.want) || len(heard) > 0 && heard[0] != c.want[0] {
					t.Errorf("asleep %v: heard %q, want %q", c.v.Asleep, heard, c.want)
				}
			}
		})
	}
}

// fake decodes each segment whole as the next of its texts, after a
// pause, and as nothing once they run out.
type fake struct {
	texts []string
	pause time.Duration
}

func (f *fake) build(Config, Vocabulary, *grammar.Matcher, *tokens.Vocab, string) (decoder, bool, error) {
	return f, false, nil
}

func (f *fake) newStream() segment { return f }
func (*fake) partials() bool       { return false }
func (*fake) close()               {}
func (*fake) accept([]float32)     {}
func (*fake) heard() hypothesis    { return hypothesis{} }
func (*fake) reset()               {}

func (f *fake) end(_, _ int64) func() hypothesis {
	var text string
	if len(f.texts) > 0 {
		text, f.texts = f.texts[0], f.texts[1:]
	}
	return func() hypothesis {
		time.Sleep(f.pause)
		return hypothesis{text: text}
	}
}

// fakeASR segments for f, redictating with the dictation model named,
// if any.
func fakeASR(t *testing.T, f *fake, dictation string) *asr {
	t.Helper()
	// Any model: only its tokens are read.
	const model = "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms"
	cfg := Config{ModelDir: filepath.Join(models, model), VADModel: filepath.Join(models, "silero_vad.onnx"), Threads: 1, TrailingSilence: 0.9}
	need(t, model)
	if dictation != "" {
		need(t, dictation)
		cfg.DictationModel = filepath.Join(models, dictation)
	}
	a, err := newASR(cfg, f.build, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func TestASlowDecodeNeitherStallsListeningNorReordersPhrases(t *testing.T) {
	awake, _ := vocabularies(t)
	f := &fake{texts: []string{"front pink sun", "front blue sun"}, pause: time.Second}
	a := fakeASR(t, f, "")
	if err := a.SetVocabulary(awake); err != nil {
		t.Fatal(err)
	}
	speech := clip(t)
	samples := append(append([]float32{}, speech...), speech...)
	var heard []string
	deadline := time.Now().Add(10 * time.Second)
	for i := 0; i < len(samples) || len(heard) < 2 && time.Now().Before(deadline); i += Rate / 10 {
		chunk := samples[min(i, len(samples)):min(i+Rate/10, len(samples))]
		start := time.Now()
		results, err := a.Accept(chunk)
		if took := time.Since(start); took > f.pause/2 {
			t.Fatalf("hearing a tenth of a second took %v", took)
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range results {
			if r.Final && !r.Rejected {
				heard = append(heard, r.Text)
			}
		}
		if i >= len(samples) {
			select {
			case <-a.Done():
			case <-time.After(time.Second):
			}
		}
	}
	if len(heard) != 2 || heard[0] != "front pink sun" || heard[1] != "front blue sun" {
		t.Errorf("heard %q", heard)
	}
}

// wakeAndSay plays the fixture's clip, as many times as f has texts, to
// a recognizer listening for the wake phrase, switching to awake on the
// wake phrase, as the engine does, unless ignore says to ignore it. It
// returns what was heard.
func wakeAndSay(t *testing.T, f *fake, dictation string, ignore func(heard []string) bool) []string {
	awake, asleep := vocabularies(t)
	a := fakeASR(t, f, dictation)
	if err := a.SetVocabulary(asleep); err != nil {
		t.Fatal(err)
	}
	var heard []string
	var samples []float32
	for range f.texts {
		samples = append(samples, clip(t)...)
	}
	play(t, a, append(samples, make([]float32, 2*Rate)...), func(r Result) {
		if r.Rejected {
			t.Errorf("rejected %q", r.Text)
			return
		}
		heard = append(heard, r.Text)
		if r.Text == asleep.Base.Wake && !ignore(heard) {
			if err := a.SetVocabulary(awake); err != nil {
				t.Fatal(err)
			}
		}
	})
	return heard
}

func never([]string) bool { return false }

func TestACommandSaidRightAfterTheWakePhraseRunsOnce(t *testing.T) {
	wake := base.Default().Wake
	heard := wakeAndSay(t, &fake{texts: []string{wake + " front pink sun"}}, "", never)
	if len(heard) != 2 || heard[0] != wake || heard[1] != "front pink sun" {
		t.Errorf("heard %q", heard)
	}
}

func TestACommandAfterAWakePhraseIgnoredNeverRuns(t *testing.T) {
	wake := base.Default().Wake
	first := func(heard []string) bool { return len(heard) == 1 }
	heard := wakeAndSay(t, &fake{texts: []string{wake + " front pink sun", wake}}, "", first)
	if len(heard) != 2 || heard[0] != wake || heard[1] != wake {
		t.Errorf("heard %q", heard)
	}
}

// What follows the wake phrase is the offline model's reading, not
// redictated: the dictation model would hear the wake phrase too.
func TestDictationRightAfterTheWakePhraseKeepsItsWords(t *testing.T) {
	wake := base.Default().Wake
	heard := wakeAndSay(t, &fake{texts: []string{wake + " say hello world"}}, "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8", never)
	if len(heard) != 2 || heard[0] != wake || heard[1] != "say hello world" {
		t.Errorf("heard %q", heard)
	}
}

// As when push-to-talk is released, or a file ends, right after the
// wake phrase: no more audio comes to return the command after it.
func TestACommandAfterTheWakePhraseComesWithoutMoreAudio(t *testing.T) {
	awake, asleep := vocabularies(t)
	a := fakeASR(t, &fake{texts: []string{asleep.Base.Wake + " front pink sun"}}, "")
	if err := a.SetVocabulary(asleep); err != nil {
		t.Fatal(err)
	}
	samples := clip(t)
	woke := false
	for i := 0; i < len(samples) && !woke; i += Rate / 10 {
		results, err := AcceptAll(a, samples[i:min(i+Rate/10, len(samples))])
		if err != nil {
			t.Fatal(err)
		}
		woke = slices.ContainsFunc(results, func(r Result) bool { return r.Final && r.Text == asleep.Base.Wake })
	}
	if !woke {
		t.Fatal("no wake phrase")
	}
	// The engine's loop took the wake phrase on this signal.
	select {
	case <-a.Done():
	default:
	}
	if err := a.SetVocabulary(awake); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.Done():
	case <-time.After(time.Second):
		t.Fatal("nothing said the command was ready")
	}
	if got, _ := a.Accept(nil); len(got) != 1 || got[0].Text != "front pink sun" || got[0].Rejected {
		t.Errorf("heard %+v", got)
	}
}

// A pause before speaking, as after the last command, is not decoded: a
// model given seconds of silence may hear words in it.
func TestOfflineModelsHearACommandAfterAPause(t *testing.T) {
	awake, _ := vocabularies(t)
	const pause = 6
	for name, mode := range offlineModels {
		t.Run(name, func(t *testing.T) {
			need(t, name)
			r, err := New(Config{Mode: mode, ModelDir: filepath.Join(models, name), VADModel: filepath.Join(models, "silero_vad.onnx"),
				Threads: 2, TrailingSilence: 0.9, Int8: true})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if err := r.SetVocabulary(awake); err != nil {
				t.Fatal(err)
			}
			var heard []Result
			play(t, r, append(make([]float32, pause*Rate), clip(t)...), func(res Result) { heard = append(heard, res) })
			if len(heard) != 1 || heard[0].Text != "front pink sun" || heard[0].Rejected || heard[0].StartMs < (pause-1)*1000 {
				t.Errorf("heard %+v", heard)
			}
		})
	}
}

// Speech that never pauses long enough to end is decoded in parts, not
// kept until it does.
func TestSpeechWithoutEndIsDecodedInParts(t *testing.T) {
	awake, _ := vocabularies(t)
	a, err := wav.Read(fixture.Path("clips", "front-pink-sun.wav"))
	if err != nil {
		t.Fatal(err)
	}
	// The clip without the silence after its speech, which ends 1.4 s in.
	speech := a.Samples[:min(len(a.Samples), 14*Rate/10)]
	var samples []float32
	for len(samples) < (maxSegment+5)*Rate {
		samples = append(samples, speech...)
	}
	texts := make([]string, 10)
	for i := range texts {
		texts[i] = "front pink sun"
	}
	r := fakeASR(t, &fake{texts: texts}, "")
	if err := r.SetVocabulary(awake); err != nil {
		t.Fatal(err)
	}
	var heard []Result
	play(t, r, samples, func(res Result) { heard = append(heard, res) })
	if len(heard) == 0 || heard[0].StartMs > 1000 {
		t.Errorf("heard %+v in %d s of speech", heard, len(samples)/Rate)
	}
}

func TestACTCModelIsNoDictationModel(t *testing.T) {
	ctc := "sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8"
	need(t, ctc, "sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8")
	r, err := New(Config{Mode: "offline", ModelDir: filepath.Join(models, "sherpa-onnx-nemo-parakeet_tdt_transducer_110m-en-36000-int8"),
		VADModel: filepath.Join(models, "silero_vad.onnx"), Threads: 1, Int8: true, DictationModel: filepath.Join(models, ctc)})
	if err == nil {
		r.Close()
		t.Error("a CTC dictation model was loaded")
	}
}

// What is off lines up no dictation, also with an engine built for a
// grammar whose tags were others. The dictation model hears "front pink
// sun", which is no command as it is.
func TestDictationIsLinedUpWithOnlyWhatIsOn(t *testing.T) {
	b := base.Default()
	vocab := func(seq int64, tag string) Vocabulary {
		g := grammar.Grammar{Schema: grammar.SchemaVersion,
			Templates: []grammar.Template{{ID: "front", Text: "fronts <text>"}, {ID: "pick", Text: "fronts <pick> <text>"},
				{ID: "blue", Text: "fronts blue <text>", When: []string{tag}}},
			Rules: map[string][]grammar.Alternative{"pick": {{Text: "grab", When: []string{tag}}}}}
		return Vocabulary{Seq: seq, Client: map[string]grammar.Grammar{"g": g}, Listen: []string{"g"}, Base: b}
	}
	f := &fake{}
	a := fakeASR(t, f, "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8")
	for _, c := range []struct {
		v        Vocabulary
		on       []string
		graph    string
		rejected bool
	}{
		{vocab(1, "git"), nil, "fronts grab sun", false},
		{vocab(1, "git"), nil, "fronts blue sun", false},
		{vocab(2, "git"), []string{"git"}, "fronts grab sun", true},
		{vocab(3, "mail"), []string{"git"}, "fronts grab sun", false},
		{vocab(4, "mail"), []string{"mail"}, "fronts grab sun", true},
	} {
		a.Restart()
		if err := a.SetVocabulary(c.v); err != nil {
			t.Fatal(err)
		}
		a.SetTags(map[string][]string{"g": c.on})
		f.texts = []string{c.graph}
		var got []Result
		play(t, a, clip(t), func(r Result) { got = append(got, r) })
		if len(got) != 1 || got[0].Rejected != c.rejected || !c.rejected && got[0].Text != "fronts pink sun" {
			t.Errorf("%q with %q on: %+v", c.graph, c.on, got)
		}
	}
}

// A phrase before it, still to be answered, may turn it on.
func TestACommandThatIsOffIsLeftToTheEngine(t *testing.T) {
	g := grammar.Grammar{Schema: grammar.SchemaVersion, Templates: []grammar.Template{
		{ID: "commit", Text: "commit", When: []string{"git"}}, {ID: "front", Text: "fronts <text>", When: []string{"git"}}, {ID: "say", Text: "say <text>"}}}
	f := &fake{}
	a := fakeASR(t, f, "sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8")
	a.SetTags(map[string][]string{})
	v := Vocabulary{Seq: 1, Client: map[string]grammar.Grammar{"g": g}, Listen: []string{"g"}, Base: base.Default()}
	for _, c := range []struct {
		graph, want string
		rejected    bool
	}{{"commit", "commit", false}, {"fronts grab sun", "fronts pink sun", false}, {"commits", "commits", true}} {
		a.Restart()
		if err := a.SetVocabulary(v); err != nil {
			t.Fatal(err)
		}
		f.texts = []string{c.graph}
		var got []Result
		play(t, a, clip(t), func(r Result) { got = append(got, r) })
		if len(got) != 1 || got[0].Rejected != c.rejected || got[0].Text != c.want {
			t.Errorf("%q: %+v, want %q", c.graph, got, c.want)
		}
	}
}

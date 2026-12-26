package recognizer

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Chris-Peralta/incant/internal/fixture"
	"github.com/Chris-Peralta/incant/internal/wav"
	"github.com/Chris-Peralta/incant/vocabulary"
)

const (
	englishWake = "sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01"
	chineseWake = "sherpa-onnx-kws-zipformer-zh-en-3M-2025-12-20"
)

// sleeper hears the wake phrase with the keyword spotting model named and
// commands with a CTC model of kind, streaming or offline, and is asleep.
func sleeper(t *testing.T, kind, wake string) (r Recognizer, awake, asleep Vocabulary) {
	t.Helper()
	name, margin := "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms", float32(-0.5)
	if kind == "offline" {
		name, margin = "sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8", 0.05
	}
	need(t, name, wake)
	r, err := New(Config{Mode: "ctc", ModelDir: filepath.Join(models, name), VADModel: filepath.Join(models, "silero_vad.onnx"),
		WakeModel: filepath.Join(models, wake), Threads: 2, TrailingSilence: 0.9, SwitchMargin: margin, FrontEnd: "normalize", Int8: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	awake, asleep = vocabularies(t)
	set(t, r, asleep)
	return r, awake, asleep
}

func set(t *testing.T, r Recognizer, v Vocabulary) {
	t.Helper()
	if err := r.SetVocabulary(v); err != nil {
		t.Fatal(err)
	}
}

// spoken is a fixture's clip, only its speech.
func spoken(t *testing.T, name string) []float32 {
	t.Helper()
	a, err := wav.Read(fixture.Path("clips", name+".wav"))
	if err != nil {
		t.Fatal(err)
	}
	return a.Samples[Rate*3/10 : len(a.Samples)-Rate]
}

// quiet is s seconds of a faint hiss.
func quiet(s float64) []float32 {
	r := rand.New(rand.NewSource(1))
	out := make([]float32, int(s*Rate))
	for i := range out {
		out[i] = float32(r.NormFloat64() * 1e-3)
	}
	return out
}

// wakes plays the parts, waking on the wake phrase as the engine does, and
// checks what is heard, the wake phrase included.
func wakes(t *testing.T, r Recognizer, awake Vocabulary, want []string, parts ...[]float32) {
	t.Helper()
	var heard []string
	play(t, r, slices.Concat(parts...), func(res Result) {
		if res.Rejected {
			return
		}
		heard = append(heard, res.Text)
		if res.Text == awake.Base.Wake {
			set(t, r, awake)
		}
	})
	if !slices.Equal(heard, want) {
		t.Errorf("heard %q, want %q", heard, want)
	}
}

func TestACommandRightAfterTheWakePhraseIsHeardOnce(t *testing.T) {
	for _, kind := range []string{"streaming", "offline"} {
		t.Run(kind, func(t *testing.T) {
			r, awake, asleep := sleeper(t, kind, englishWake)
			for _, gap := range []float64{0, 0.15, 0.3, 2} {
				r.(Restarter).Restart()
				set(t, r, asleep)
				wakes(t, r, awake, []string{"wake up", "front pink sun"},
					quiet(1), spoken(t, "wake-up"), quiet(gap), spoken(t, "front-pink-sun"), quiet(2))
			}
		})
	}
}

func TestSleepingAndWakingAgain(t *testing.T) {
	r, awake, asleep := sleeper(t, "streaming", englishWake)
	for range 3 {
		wakes(t, r, awake, []string{"wake up", "front pink sun"}, quiet(1), spoken(t, "wake-up"), quiet(1.5), spoken(t, "front-pink-sun"), quiet(1.5))
		set(t, r, asleep)
	}
	wakes(t, r, awake, nil, spoken(t, "front-pink-sun"), quiet(2))
}

func TestTheWakePhraseAloneRunsNoFixedPhrase(t *testing.T) {
	r, awake, asleep := sleeper(t, "streaming", englishWake)
	f := vocabulary.File{Templates: map[string][]string{"awake": {"up", "down", "stop"}}}
	awake.Grammar = f.Vocabulary("awake", awake.Base)
	for i := range 24 {
		r.(Restarter).Restart()
		set(t, r, asleep)
		wakes(t, r, awake, []string{"wake up"}, quiet(1+0.013*float64(i)), spoken(t, "wake-up"), quiet(1.5))
	}
}

func TestTheWakePhraseIsHeardAfterAnySilence(t *testing.T) {
	r, awake, asleep := sleeper(t, "streaming", englishWake)
	for i := range 8 {
		r.(Restarter).Restart()
		set(t, r, asleep)
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			wakes(t, r, awake, []string{"wake up"}, quiet(10+0.2*float64(i)), spoken(t, "wake-up"), quiet(1))
		})
	}
}

func TestTheWakePhraseIsHeardAfterOtherSpeech(t *testing.T) {
	r, awake, asleep := sleeper(t, "streaming", englishWake)
	for i := range 12 {
		gap := 0.15 * float64(i)
		t.Run(fmt.Sprintf("%.2f s", gap), func(t *testing.T) {
			set(t, r, asleep)
			wakes(t, r, awake, []string{"wake up"}, quiet(1), spoken(t, "front-pink-sun"), quiet(gap), spoken(t, "wake-up"), quiet(1.5))
		})
	}
}

func TestARenamedWakePhraseWakes(t *testing.T) {
	for _, model := range []string{englishWake, chineseWake} {
		t.Run(model, func(t *testing.T) {
			r, awake, asleep := sleeper(t, "streaming", model)
			wakes(t, r, awake, []string{"wake up"}, quiet(1), spoken(t, "wake-up"), quiet(2))
			awake.Base.Wake, asleep.Base.Wake = "front pink sun", "front pink sun"
			set(t, r, asleep)
			wakes(t, r, awake, nil, quiet(1), spoken(t, "wake-up"), quiet(2))
			wakes(t, r, awake, []string{"front pink sun"}, spoken(t, "front-pink-sun"), quiet(2))
		})
	}
}

func TestAWakePhraseSaidPartlyBeforeAPauseDoesNotWake(t *testing.T) {
	r, awake, _ := sleeper(t, "streaming", englishWake)
	s := spoken(t, "wake-up")
	wakes(t, r, awake, nil, quiet(1), s[:len(s)*2/3])
	r.(Pauser).Paused()
	wakes(t, r, awake, nil, s[len(s)*2/3:], quiet(2))
}

func TestTheCommandModelHearsAWakePhraseTheWakeModelCannotSpell(t *testing.T) {
	var said []string
	model := "sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms"
	need(t, model)
	r, err := New(Config{Mode: "ctc", ModelDir: filepath.Join(models, model), VADModel: filepath.Join(models, "silero_vad.onnx"),
		WakeModel: t.TempDir(), Threads: 2, TrailingSilence: 0.9, SwitchMargin: -0.5,
		Log: func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	awake, asleep := vocabularies(t)
	set(t, r, asleep)
	wakes(t, r, awake, []string{"wake up"}, quiet(1), spoken(t, "wake-up"), quiet(2))
	if !strings.Contains(strings.Join(said, "\n"), "command model") {
		t.Errorf("logged %q", said)
	}
}

func TestCheckWakeSaysWhatAModelCannotSpell(t *testing.T) {
	for model, phrase := range map[string]string{englishWake: "wake 7", chineseWake: "wake voxmacs"} {
		need(t, model)
		if err := CheckWake(filepath.Join(models, model), "wake up"); err != nil {
			t.Error(err)
		}
		if err := CheckWake(filepath.Join(models, model), phrase); err == nil || !strings.Contains(err.Error(), strings.Fields(phrase)[1]) {
			t.Errorf("%s spells %q: %v", model, phrase, err)
		}
	}
}

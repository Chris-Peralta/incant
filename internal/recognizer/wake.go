package recognizer

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/tokens"
)

const (
	wakeThreshold = 0.02
	wakeScore     = 2
	// spotSilence is how many seconds of silence stop the spotter.
	spotSilence = 0.9
	// spotLookahead is how many seconds of audio past what it has decoded
	// the spotter was given when it fires, and spotMargin how many before
	// that the audio replayed to the next vocabulary starts.
	spotLookahead = 0.15
	spotMargin    = 0.3
	// echoLimit is how many seconds after the wake phrase speech that is
	// only its replayed end may last, as the VAD hears it.
	echoLimit = 0.6
)

// spotter hears one phrase with a keyword spotting model, as the decoder
// of the wake-only vocabulary. Its stream runs only around speech
// (asr.spot).
type spotter struct {
	kws    *sherpa.KeywordSpotter
	phrase string
}

func newSpotter(dir, phrase string) (*spotter, error) {
	phrase = grammar.Normalize(phrase)
	pieces, err := spellKeyword(dir, phrase)
	if err != nil {
		return nil, err
	}
	m := sherpa.OnlineModelConfig{Tokens: filepath.Join(dir, "tokens.txt"), NumThreads: 1, Provider: "cpu"}
	t := &m.Transducer
	for dst, name := range map[*string]string{&t.Encoder: "encoder", &t.Decoder: "decoder", &t.Joiner: "joiner"} {
		// Some models come in several chunk sizes.
		if *dst, err = pick(dir, name+"*chunk-16-", false); err == nil {
			continue
		}
		if *dst, err = pick(dir, name, false); err != nil {
			return nil, fmt.Errorf("not a keyword spotting model: %w", err)
		}
	}
	// Sherpa adds the keywords a spotter is made with to every stream, so
	// each phrase has a spotter of its own.
	c := sherpa.KeywordSpotterConfig{
		FeatConfig:        sherpa.FeatureConfig{SampleRate: Rate, FeatureDim: 80},
		ModelConfig:       m,
		MaxActivePaths:    4,
		KeywordsScore:     wakeScore,
		KeywordsThreshold: wakeThreshold,
		KeywordsBuf:       strings.Join(pieces, " ") + "\n",
	}
	c.KeywordsBufSize = len(c.KeywordsBuf)
	kws := sherpa.NewKeywordSpotter(&c)
	if kws == nil {
		return nil, fmt.Errorf("cannot load %s", dir)
	}
	return &spotter{kws: kws, phrase: phrase}, nil
}

// CheckWake loads the keyword spotting model in dir to hear phrase,
// failing when it cannot.
func CheckWake(dir, phrase string) error {
	s, err := newSpotter(dir, phrase)
	if err == nil {
		s.close()
	}
	return err
}

// spellKeyword is phrase in the tokens of the model in dir: word pieces,
// or the phones its dictionary gives.
func spellKeyword(dir, phrase string) ([]string, error) {
	spm, dict := filepath.Join(dir, "bpe.model"), filepath.Join(dir, "en.phone")
	if !exists(spm) && !exists(dict) {
		return nil, fmt.Errorf("%s has neither bpe.model nor en.phone to spell a phrase with", dir)
	}
	if exists(spm) {
		tv, err := tokens.Load(filepath.Join(dir, "tokens.txt"), spm)
		if err != nil {
			return nil, err
		}
		return tv.Encode(phrase)
	}
	tv, err := tokens.Load(filepath.Join(dir, "tokens.txt"), "")
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dict)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	words := strings.Fields(strings.ToUpper(phrase))
	phones := map[string][]string{}
	for _, w := range words {
		phones[w] = nil
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		if p, ok := phones[fields[0]]; ok && p == nil {
			phones[fields[0]] = fields[1:]
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	var out []string
	for _, w := range words {
		if phones[w] == nil {
			return nil, fmt.Errorf("%q is not in the model's dictionary", strings.ToLower(w))
		}
		for _, p := range phones[w] {
			if !tv.Has(p) {
				return nil, fmt.Errorf("%q: the model's tokens have no %q", strings.ToLower(w), p)
			}
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *spotter) newStream() segment { return &spotting{spotter: s} }
func (*spotter) partials() bool       { return true }
func (s *spotter) close()             { sherpa.DeleteKeywordSpotter(s.kws) }

// spotting is a spotter's stream, open while there is speech.
type spotting struct {
	*spotter
	stream *sherpa.OnlineStream
}

// hear returns how many of samples it had taken when it heard the
// phrase, or -1.
func (s *spotting) hear(samples []float32) int {
	const step = Rate / 50
	heard := -1
	for i := 0; i < len(samples); i += step {
		to := min(i+step, len(samples))
		s.stream.AcceptWaveform(Rate, samples[i:to])
		for s.kws.IsReady(s.stream) {
			s.kws.Decode(s.stream)
			if s.kws.GetResult(s.stream).Keyword != "" {
				s.kws.Reset(s.stream)
				heard = to
			}
		}
	}
	return heard
}

func (s *spotting) accept([]float32)                 {}
func (s *spotting) heard() hypothesis                { return hypothesis{} }
func (s *spotting) end(_, _ int64) func() hypothesis { return s.heard }

func (s *spotting) reset() {
	if s.stream != nil {
		sherpa.DeleteOnlineStream(s.stream)
		s.stream = nil
	}
}

func (s *spotting) close() { s.reset() }

// spot listens for the wake phrase with the spotter, from just before the
// VAD hears speech until it has heard silence for a while. Sherpa's
// spotter forgets what it heard every 1.5 s of silence, and would lose a
// phrase said just then.
func (a *asr) spot(s *spotting, samples []float32) {
	a.fed += int64(len(samples))
	a.vad.accept(samples)
	if s.stream == nil {
		if a.vad.sinceOnset() < 0 {
			return
		}
		s.stream = sherpa.NewKeywordStream(s.kws)
		samples = a.ring.since(a.speechStart())
	}
	if n := s.hear(samples); n >= 0 {
		at := a.ring.total - int64(len(samples)-n) - int64(spotLookahead*Rate)
		a.phraseEnd = at - int64(spotMargin*Rate)
		a.woke, a.echoUntil = s.phrase, at+int64(echoLimit*Rate)
		a.out.add(Result{Text: s.phrase, Final: true, Seq: a.seq, StartMs: ms(at), EndMs: ms(at)})
	}
	if a.vad.silentFor() >= int64(spotSilence*Rate) {
		s.reset()
		a.vad.mark()
		// The VAD may not have noticed yet that speech began again.
		a.segStart = a.fed - int64(speechLead*Rate)
	}
}

// echo reports whether text is only the end of the wake phrase, heard
// again in the replay.
func (u *utterance) echo(text string) bool {
	return u.woke != "" && strings.HasSuffix(" "+u.woke, " "+text)
}

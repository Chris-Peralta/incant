package recognizer

import (
	"github.com/Chris-Peralta/incant/grammar"
	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// decoder is a model built for one vocabulary: it turns the audio of a
// segment into words.
type decoder interface {
	newStream() segment
	// partials reports whether a segment's words are known while it is
	// spoken, rather than only once it ends.
	partials() bool
	close()
}

// segment decodes the audio of one utterance, from its last reset.
type segment interface {
	accept(samples []float32)
	// heard is what is decoded so far: empty without partials.
	heard() hypothesis
	// end returns the decode of the segment from skip samples in, whose
	// last silent samples are silence, to run on any goroutine; the
	// segment may be reset and fed meanwhile.
	end(skip, silent int64) func() hypothesis
	reset()
	close()
}

// tagSegment is a segment that hears nothing said only with tags that are
// off, by the grammars' places (Vocabulary.placedTags). Every tag is on
// until told.
type tagSegment interface {
	segment
	setTags(on map[string][]string)
}

// hypothesis is decoded text, with token times in seconds from the
// start of its segment, when the model gives them.
type hypothesis struct {
	text  string
	times []float32
	every func() hypothesis // with every tag on; nil when it hears the same
}

// online decodes with a streaming model as audio arrives.
type online struct{ rec *sherpa.OnlineRecognizer }

func (o online) newStream() segment {
	return &onlineSegment{rec: o.rec, s: sherpa.NewOnlineStream(o.rec)}
}

func (online) partials() bool { return true }
func (o online) close()       { sherpa.DeleteOnlineRecognizer(o.rec) }

type onlineSegment struct {
	rec *sherpa.OnlineRecognizer
	s   *sherpa.OnlineStream
}

func (o *onlineSegment) accept(samples []float32) {
	o.s.AcceptWaveform(Rate, samples)
	for o.rec.IsReady(o.s) {
		o.rec.Decode(o.s)
	}
}

func (o *onlineSegment) heard() hypothesis {
	res := o.rec.GetResult(o.s)
	return hypothesis{text: grammar.Normalize(res.Text), times: res.Timestamps}
}

func (o *onlineSegment) end(_, _ int64) func() hypothesis {
	h := o.heard()
	return func() hypothesis { return h }
}

func (o *onlineSegment) reset() { o.rec.Reset(o.s) }
func (o *onlineSegment) close() { sherpa.DeleteOnlineStream(o.s) }

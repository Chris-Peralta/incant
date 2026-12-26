// Package scorer runs a NeMo CTC model: audio in, log probabilities out.
// What runs the model is known only here.
package scorer

// Info is what a model is.
type Info struct {
	Streaming     bool
	FrameSeconds  float64 // of audio to a row
	WindowSeconds float64 // of audio to a run, streaming
}

type Config struct {
	Model, Tokens string // files
	Threads       int
}

// Model scores 16 kHz mono audio, -1 to 1. A row is a frame's log
// probabilities by token id, the caller's to keep. Several goroutines
// may use a Model at once.
type Model interface {
	// NewStream starts a stream of a streaming model.
	NewStream() (Stream, error)
	// Score gives the rows of a whole segment, of a model that is not
	// streaming: none when it is too short.
	Score(samples []float32) ([][]float32, error)
	// Close frees the model, once its streams are closed.
	Close()
}

// Stream scores audio as it arrives, on one goroutine at a time.
type Stream interface {
	// Accept returns the rows the samples complete, often none.
	Accept(samples []float32) ([][]float32, error)
	// Reset starts the model afresh; the audio goes on.
	Reset()
	Close()
}

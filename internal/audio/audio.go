// Package audio supplies 16 kHz mono samples from a microphone or a file.
package audio

import (
	"context"
	"io"
	"time"

	"github.com/Chris-Peralta/incant/internal/wav"
)

const (
	Rate        = wav.Rate
	ChunkFrames = Rate / 50 // 20 ms
)

// Source delivers chunks of samples until ctx ends, then closes the
// channel. A file source sends one empty chunk when the file ends and then
// continues with silence, as a live microphone would.
type Source interface {
	Start(ctx context.Context) (<-chan []float32, error)
	Close() error
}

// FileSource plays a WAV file, or raw 16-bit PCM from a reader, either in
// real time or as fast as the consumer accepts it.
type FileSource struct {
	Samples  []float32
	Realtime bool
}

func NewFileSource(path string, r io.Reader, realtime bool) (*FileSource, error) {
	if path == "-" {
		data, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		return &FileSource{Samples: wav.FromPCM16(data), Realtime: realtime}, nil
	}
	a, err := wav.Read(path)
	if err != nil {
		return nil, err
	}
	return &FileSource{Samples: wav.Resample(a, Rate).Samples, Realtime: realtime}, nil
}

func (f *FileSource) Start(ctx context.Context) (<-chan []float32, error) {
	ch := make(chan []float32, 8)
	go func() {
		defer close(ch)
		start := time.Now()
		quiet := make([]float32, ChunkFrames)
		send := func(c []float32) bool {
			select {
			case ch <- c:
				return true
			case <-ctx.Done():
				return false
			}
		}
		for off := 0; ; off += ChunkFrames {
			if f.Realtime {
				time.Sleep(time.Until(start.Add(time.Duration(off) * time.Second / Rate)))
			}
			var c []float32
			switch {
			case off < len(f.Samples):
				c = f.Samples[off:min(off+ChunkFrames, len(f.Samples))]
			case off < len(f.Samples)+ChunkFrames:
				if !send([]float32{}) {
					return
				}
				c = quiet
			default:
				c = quiet
			}
			if !send(c) {
				return
			}
			if !f.Realtime && off > len(f.Samples)+10*Rate {
				return // fast mode: ten seconds of trailing silence is plenty
			}
		}
	}()
	return ch, nil
}

func (f *FileSource) Close() error { return nil }

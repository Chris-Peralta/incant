package wav

import (
	"encoding/binary"
	"os"
)

// Recorder appends 16-bit mono audio to a WAV file, keeping the header
// valid after every write so a crash still leaves a playable file.
type Recorder struct {
	f *os.File
	n int64 // samples written
}

// NewRecorder starts a new file at path, readable by the user only. It
// refuses a path that exists, so it never writes through a link left
// there.
func NewRecorder(path string) (*Recorder, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	r := &Recorder{f: f}
	return r, Encode(f, Audio{Rate: Rate})
}

func (r *Recorder) Write(samples []float32) error {
	if _, err := r.f.Write(PCM16(samples)); err != nil {
		return err
	}
	r.n += int64(len(samples))
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], uint32(36+2*r.n))
	if _, err := r.f.WriteAt(b[:], 4); err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(b[:], uint32(2*r.n))
	_, err := r.f.WriteAt(b[:], 40)
	return err
}

func (r *Recorder) Close() error { return r.f.Close() }

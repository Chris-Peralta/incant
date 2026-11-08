// Package wav reads and writes mono PCM WAV files and does the small amount
// of DSP the test tools need.
package wav

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

const Rate = 16000

type Audio struct {
	Rate    int
	Samples []float32 // mono, in [-1, 1]
}

func (a Audio) Duration() float64 { return float64(len(a.Samples)) / float64(a.Rate) }

// Read decodes a PCM16, PCM24, PCM32 or float32 WAV file, mixing channels to mono.
func Read(path string) (Audio, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Audio{}, err
	}
	a, err := Decode(data)
	if err != nil {
		return Audio{}, fmt.Errorf("%s: %w", path, err)
	}
	return a, nil
}

func Decode(data []byte) (Audio, error) {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return Audio{}, errors.New("not a WAV file")
	}
	var format, channels, bits int
	var rate int
	for p := 12; p+8 <= len(data); {
		id := string(data[p : p+4])
		size := int(binary.LittleEndian.Uint32(data[p+4 : p+8]))
		body := data[p+8 : min(len(data), p+8+size)]
		switch id {
		case "fmt ":
			format = int(binary.LittleEndian.Uint16(body[0:2]))
			channels = int(binary.LittleEndian.Uint16(body[2:4]))
			rate = int(binary.LittleEndian.Uint32(body[4:8]))
			bits = int(binary.LittleEndian.Uint16(body[14:16]))
			if format == 0xFFFE && len(body) >= 26 {
				format = int(binary.LittleEndian.Uint16(body[24:26]))
			}
		case "data":
			if channels == 0 {
				return Audio{}, errors.New("data before fmt")
			}
			return Audio{Rate: rate, Samples: decodeSamples(body, format, channels, bits)}, nil
		}
		p += 8 + size + size%2
	}
	return Audio{}, errors.New("no data chunk")
}

func decodeSamples(body []byte, format, channels, bits int) []float32 {
	width := bits / 8
	frames := len(body) / (width * channels)
	out := make([]float32, frames)
	for i := 0; i < frames; i++ {
		var sum float64
		for c := 0; c < channels; c++ {
			b := body[(i*channels+c)*width:]
			switch {
			case format == 3 && bits == 32:
				sum += float64(math.Float32frombits(binary.LittleEndian.Uint32(b)))
			case bits == 16:
				sum += float64(int16(binary.LittleEndian.Uint16(b))) / 32768
			case bits == 24:
				v := int32(b[0]) | int32(b[1])<<8 | int32(int8(b[2]))<<16
				sum += float64(v) / 8388608
			case bits == 32:
				sum += float64(int32(binary.LittleEndian.Uint32(b))) / 2147483648
			case bits == 8:
				sum += (float64(b[0]) - 128) / 128
			}
		}
		out[i] = float32(sum / float64(channels))
	}
	return out
}

// Write saves audio as 16-bit mono PCM.
func Write(path string, a Audio) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := Encode(f, a); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func Encode(w io.Writer, a Audio) error {
	n := len(a.Samples)
	hdr := make([]byte, 44)
	copy(hdr[0:], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:], uint32(36+2*n))
	copy(hdr[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(hdr[16:], 16)
	binary.LittleEndian.PutUint16(hdr[20:], 1)
	binary.LittleEndian.PutUint16(hdr[22:], 1)
	binary.LittleEndian.PutUint32(hdr[24:], uint32(a.Rate))
	binary.LittleEndian.PutUint32(hdr[28:], uint32(2*a.Rate))
	binary.LittleEndian.PutUint16(hdr[32:], 2)
	binary.LittleEndian.PutUint16(hdr[34:], 16)
	copy(hdr[36:], "data")
	binary.LittleEndian.PutUint32(hdr[40:], uint32(2*n))
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(PCM16(a.Samples))
	return err
}

func PCM16(samples []float32) []byte {
	buf := make([]byte, 2*len(samples))
	for i, s := range samples {
		v := math.Round(float64(s) * 32767)
		v = math.Max(-32768, math.Min(32767, v))
		binary.LittleEndian.PutUint16(buf[2*i:], uint16(int16(v)))
	}
	return buf
}

func FromPCM16(buf []byte) []float32 {
	out := make([]float32, len(buf)/2)
	for i := range out {
		out[i] = float32(int16(binary.LittleEndian.Uint16(buf[2*i:]))) / 32768
	}
	return out
}

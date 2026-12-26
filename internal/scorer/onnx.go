package scorer

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
)

// A model file is a protobuf message, onnx.proto's ModelProto. These are
// the fields read of it.
const (
	modelGraph    = 7
	modelMetadata = 14
	graphInput    = 11
	graphOutput   = 12
	entryKey      = 1 // of StringStringEntryProto
	entryValue    = 2
	valueName     = 1 // of ValueInfoProto
)

// file reads the fields of a protobuf file, seeking past those not asked
// for, such as the weights.
type file struct {
	f  *os.File
	r  *bufio.Reader
	at int64
}

func (f *file) ReadByte() (byte, error) {
	b, err := f.r.ReadByte()
	if err == nil {
		f.at++
	}
	return b, err
}

func (f *file) skipTo(at int64) error {
	if n := at - f.at; n >= 0 && n <= int64(f.r.Buffered()) {
		f.r.Discard(int(n))
	} else {
		if _, err := f.f.Seek(at, io.SeekStart); err != nil {
			return err
		}
		f.r.Reset(f.f)
	}
	f.at = at
	return nil
}

// fields calls field with the number and end of each length-delimited
// field from here to end.
func (f *file) fields(end int64, field func(number int, end int64) error) error {
	for f.at < end {
		tag, err := binary.ReadUvarint(f)
		if err != nil {
			return err
		}
		to := f.at
		switch tag & 7 {
		case 0:
			if _, err := binary.ReadUvarint(f); err != nil {
				return err
			}
			to = f.at
		case 1:
			to += 8
		case 5:
			to += 4
		case 2:
			n, err := binary.ReadUvarint(f)
			if err != nil {
				return err
			}
			if n > uint64(end-f.at) {
				return io.ErrUnexpectedEOF
			}
			to = f.at + int64(n)
			if err := field(int(tag>>3), to); err != nil {
				return err
			}
		default:
			return errors.New("not a protobuf file")
		}
		if to > end {
			return io.ErrUnexpectedEOF
		}
		if err := f.skipTo(to); err != nil {
			return err
		}
	}
	return nil
}

// texts are the text fields numbered, from here to end.
func (f *file) texts(end int64, numbers ...int) ([]string, error) {
	out := make([]string, len(numbers))
	err := f.fields(end, func(n int, end int64) error {
		i := slices.Index(numbers, n)
		if i < 0 {
			return nil
		}
		b := make([]byte, end-f.at)
		_, err := io.ReadFull(f.r, b)
		f.at = end
		out[i] = string(b)
		return err
	})
	return out, err
}

// header is what a model file says of the model beside its weights.
type header struct {
	metadata        map[string]string
	inputs, outputs []string // read only when asked for
}

func readHeader(path string, names bool) (header, error) {
	h := header{metadata: map[string]string{}}
	f, err := os.Open(path)
	if err != nil {
		return h, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return h, err
	}
	r := &file{f: f, r: bufio.NewReader(f)}
	err = r.fields(info.Size(), func(n int, end int64) error {
		switch {
		case n == modelMetadata:
			kv, err := r.texts(end, entryKey, entryValue)
			h.metadata[kv[0]] = kv[1]
			return err
		case n == modelGraph && names:
			return r.fields(end, func(n int, end int64) error {
				if n != graphInput && n != graphOutput {
					return nil
				}
				name, err := r.texts(end, valueName)
				if n == graphInput {
					h.inputs = append(h.inputs, name[0])
				} else {
					h.outputs = append(h.outputs, name[0])
				}
				return err
			})
		}
		return nil
	})
	if err != nil {
		return h, fmt.Errorf("%s is not an ONNX model: %w", path, err)
	}
	return h, nil
}

// shape is what running a model takes of its metadata.
type shape struct {
	perFeature    bool // each mel bin is normalized over the segment
	subsampling   int  // feature frames to a row
	window, shift int  // feature frames to a run and between runs, streaming
	channel, time [3]int64
}

func (s shape) info() Info {
	return Info{Streaming: s.window > 0, FrameSeconds: float64(s.subsampling*hop) / rate, WindowSeconds: float64(s.window*hop) / rate}
}

// Describe reads what a model is from its file, without loading it. It
// refuses a model this package cannot run.
func Describe(model string) (Info, error) {
	h, err := readHeader(model, false)
	if err != nil {
		return Info{}, err
	}
	s, err := h.shape(model)
	return s.info(), err
}

func (h header) shape(model string) (shape, error) {
	refuse := func(why string, args ...any) (shape, error) {
		return shape{}, fmt.Errorf("%s is not a NeMo CTC model Incant can run: %s", model, fmt.Sprintf(why, args...))
	}
	var s shape
	m := h.metadata
	switch t := m["model_type"]; t {
	case "EncDecCTCModelBPE", "EncDecHybridRNNTCTCBPEModel":
	default:
		return refuse("its model_type is %q", t)
	}
	if v := m["is_giga_am"]; v != "" && v != "0" {
		return refuse("it is a GigaAM model")
	}
	normalize, ok := m["normalize_type"]
	switch {
	case !ok:
		return refuse("it has no normalize_type")
	case normalize == "per_feature":
		s.perFeature = true
	case normalize != "" && normalize != "NA":
		return refuse("its normalize_type is %q", normalize)
	}
	missing := ""
	number := func(key string) int {
		n, err := strconv.Atoi(m[key])
		if (err != nil || n <= 0) && missing == "" {
			missing = key
		}
		return n
	}
	s.subsampling = number("subsampling_factor")
	if _, ok := m["cache_last_channel_dim1"]; ok {
		s.window, s.shift = number("window_size"), number("chunk_shift")
		for i := range s.channel {
			s.channel[i] = int64(number(fmt.Sprintf("cache_last_channel_dim%d", i+1)))
			s.time[i] = int64(number(fmt.Sprintf("cache_last_time_dim%d", i+1)))
		}
		if s.perFeature {
			return refuse("it is streaming, but normalizes whole segments")
		}
	} else if _, ok := m["window_size"]; ok {
		return refuse("it is streaming, but has no cache_last_channel_dim1")
	}
	if missing != "" {
		return refuse("it has no %s", missing)
	}
	return s, nil
}

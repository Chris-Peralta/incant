// Package tokens encodes text into a model's sentencepiece unigram pieces.
//
// Scores come from the sentencepiece model when one is available.
// Otherwise they are estimated from tokens.txt: sentencepiece stores pieces
// in decreasing score order, so a Zipf curve over the id, fitted to the
// gigaspeech and librispeech models, is a usable stand-in.
package tokens

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode"
)

const wordStart = "▁"

type Vocab struct {
	ids       map[string]int
	pieces    []string // by id
	scores    map[string]float64
	chars     map[rune]bool // in some piece
	maxLen    int
	uppercase bool
	Exact     bool // scores came from a sentencepiece model
}

// Load reads tokens.txt, and the sentencepiece model at spm if it is not empty.
func Load(tokensPath, spm string) (*Vocab, error) {
	ids, err := readTokens(tokensPath)
	if err != nil {
		return nil, err
	}
	v := &Vocab{ids: ids, scores: map[string]float64{}}
	v.pieces = make([]string, v.Size())
	for p, id := range ids {
		v.pieces[id] = p
	}
	if spm != "" {
		pieces, err := readSentencepiece(spm)
		if err != nil {
			return nil, err
		}
		for p, s := range pieces {
			if _, ok := ids[p]; ok && !special(p) {
				v.scores[p] = s
			}
		}
		v.Exact = true
	} else {
		for p, id := range ids {
			if !special(p) {
				v.scores[p] = -2 - math.Log(float64(id+1))
			}
		}
	}
	upper, lower := 0, 0
	v.chars = map[rune]bool{}
	for p := range v.scores {
		if n := len([]rune(p)); n > v.maxLen {
			v.maxLen = n
		}
		for _, r := range p {
			v.chars[r] = true
			if unicode.IsUpper(r) {
				upper++
			} else if unicode.IsLower(r) {
				lower++
			}
		}
	}
	v.uppercase = upper > lower
	return v, nil
}

// Piece returns the piece of id.
func (v *Vocab) Piece(id int) string { return v.pieces[id] }

// ID returns the id of piece, or -1.
func (v *Vocab) ID(piece string) int {
	if id, ok := v.ids[piece]; ok {
		return id
	}
	return -1
}

// readTokens returns every token's id, including specials such as <blk>.
func readTokens(path string) (map[string]int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ids := map[string]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 2 {
			continue
		}
		id, err := strconv.Atoi(fields[1])
		if err != nil {
			return nil, fmt.Errorf("%s: %q: %w", path, sc.Text(), err)
		}
		if disambiguation(fields[0]) {
			continue
		}
		ids[fields[0]] = id
	}
	return ids, sc.Err()
}

// readSentencepiece reads piece scores from a ModelProto: field 1 holds
// repeated pieces with the string in field 1 and the score in field 2.
func readSentencepiece(path string) (map[string]float64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]float64{}
	err = walkProto(data, func(field int, sub []byte) error {
		if field != 1 {
			return nil
		}
		var piece string
		var score float32
		err := walkProtoFull(sub, func(f int, b []byte, fixed32 uint32) {
			switch f {
			case 1:
				piece = string(b)
			case 2:
				score = math.Float32frombits(fixed32)
			}
		})
		out[piece] = float64(score)
		return err
	})
	return out, err
}

func walkProto(data []byte, fn func(int, []byte) error) error {
	var inner error
	err := walkProtoFull(data, func(f int, b []byte, _ uint32) {
		if b != nil && inner == nil {
			inner = fn(f, b)
		}
	})
	if err != nil {
		return err
	}
	return inner
}

func walkProtoFull(data []byte, fn func(field int, bytes []byte, fixed32 uint32)) error {
	for len(data) > 0 {
		key, n := binary.Uvarint(data)
		if n <= 0 {
			return fmt.Errorf("bad protobuf key")
		}
		data = data[n:]
		field := int(key >> 3)
		switch key & 7 {
		case 0:
			_, n = binary.Uvarint(data)
			if n <= 0 {
				return fmt.Errorf("bad varint")
			}
			data = data[n:]
		case 1:
			data = data[8:]
		case 2:
			l, n := binary.Uvarint(data)
			if n <= 0 || int(l) > len(data)-n {
				return fmt.Errorf("bad length")
			}
			fn(field, data[n:n+int(l)], 0)
			data = data[n+int(l):]
		case 5:
			fn(field, nil, binary.LittleEndian.Uint32(data))
			data = data[4:]
		default:
			return fmt.Errorf("unsupported wire type %d", key&7)
		}
	}
	return nil
}

// disambiguation is an HLG graph's symbol (#0, #1, ...), listed after
// the model's own tokens though the model never emits it.
func disambiguation(p string) bool {
	_, err := strconv.Atoi(strings.TrimPrefix(p, "#"))
	return strings.HasPrefix(p, "#") && len(p) > 1 && err == nil
}

func special(p string) bool { return strings.HasPrefix(p, "<") && strings.HasSuffix(p, ">") }

func (v *Vocab) Has(piece string) bool {
	_, ok := v.scores[piece]
	return ok
}

// Encode returns the highest-scoring segmentation of text into pieces.
func (v *Vocab) Encode(text string) ([]string, error) {
	if v.uppercase {
		text = strings.ToUpper(text)
	} else {
		text = strings.ToLower(text)
	}
	var out []string
	for _, word := range strings.Fields(text) {
		pieces, err := v.encodeWord([]rune(wordStart + word))
		if err != nil {
			return nil, fmt.Errorf("%q: %w", word, err)
		}
		out = append(out, pieces...)
	}
	return out, nil
}

func (v *Vocab) encodeWord(rs []rune) ([]string, error) {
	n := len(rs)
	best := make([]float64, n+1)
	from := make([]int, n+1)
	for i := 1; i <= n; i++ {
		best[i] = math.Inf(-1)
		for j := max(0, i-v.maxLen); j < i; j++ {
			if s, ok := v.scores[string(rs[j:i])]; ok && best[j]+s > best[i] {
				best[i], from[i] = best[j]+s, j
			}
		}
	}
	if math.IsInf(best[n], -1) {
		for _, r := range rs {
			if !v.chars[r] {
				return nil, fmt.Errorf("the model's tokens have no %q", r)
			}
		}
		return nil, fmt.Errorf("the model's tokens cannot spell it")
	}
	var pieces []string
	for i := n; i > 0; i = from[i] {
		pieces = append([]string{string(rs[from[i]:i])}, pieces...)
	}
	return pieces, nil
}

// WriteSentencepieceVocab writes "piece<TAB>score" lines, the format
// sherpa-onnx reads as bpe_vocab.
func (v *Vocab) WriteSentencepieceVocab(path string) error {
	var b strings.Builder
	for p, s := range v.scores {
		fmt.Fprintf(&b, "%s\t%g\n", p, s)
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// Case returns text in the case the model's tokens use.
func (v *Vocab) Case(text string) string {
	if v.uppercase {
		return strings.ToUpper(text)
	}
	return strings.ToLower(text)
}

// Size is one more than the largest token id.
func (v *Vocab) Size() int {
	n := 0
	for _, id := range v.ids {
		n = max(n, id+1)
	}
	return n
}

// StartsWord reports whether the token with this id begins a new word.
func (v *Vocab) StartsWord(id int) bool {
	return strings.HasPrefix(v.pieces[id], wordStart) && !special(v.pieces[id])
}

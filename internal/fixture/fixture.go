// Package fixture finds Incant's fixture grammar from a test in any of
// its packages.
package fixture

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
)

// Path is a file of testdata/fixture, found from the working directory
// up to the module's root.
func Path(parts ...string) string {
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(append([]string{dir, "testdata", "fixture"}, parts...)...)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			panic("fixture: no go.mod above the working directory")
		}
		dir = parent
	}
}

// ONNX is a model file with this metadata and no model.
func ONNX(metadata map[string]string) []byte {
	field := func(number int, value string) string {
		return string(append(binary.AppendUvarint([]byte{byte(number<<3 | 2)}, uint64(len(value))), value...))
	}
	// Its version, a graph, then the metadata.
	out := "\x08\x08" + field(7, strings.Repeat("w", 100))
	for k, v := range metadata {
		out += field(14, field(1, k)+field(2, v))
	}
	return []byte(out)
}

// CTCMetadata is that of a NeMo CTC model, streaming or not.
func CTCMetadata(streaming bool) map[string]string {
	if !streaming {
		return map[string]string{"model_type": "EncDecCTCModelBPE", "normalize_type": "per_feature", "subsampling_factor": "4"}
	}
	return map[string]string{"model_type": "EncDecHybridRNNTCTCBPEModel", "normalize_type": "", "subsampling_factor": "8", "window_size": "65", "chunk_shift": "56",
		"cache_last_channel_dim1": "17", "cache_last_channel_dim2": "70", "cache_last_channel_dim3": "512",
		"cache_last_time_dim1": "17", "cache_last_time_dim2": "512", "cache_last_time_dim3": "8"}
}

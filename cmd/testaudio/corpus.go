package main

import (
	"bytes"
	"fmt"
	"os/exec"

	"github.com/Chris-Peralta/incant/internal/wav"
)

// decode reads any audio file ffmpeg understands as 16 kHz mono.
func decode(path string) ([]float32, error) {
	var out, errb bytes.Buffer
	cmd := exec.Command("ffmpeg", "-v", "error", "-i", path, "-f", "s16le", "-ac", "1", "-ar", fmt.Sprint(wav.Rate), "-")
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg %s: %v: %s", path, err, errb.String())
	}
	return wav.FromPCM16(out.Bytes()), nil
}

func silence(seconds float64) []float32 { return make([]float32, int(seconds*wav.Rate)) }

func fade(s []float32, seconds float64) []float32 {
	n := min(len(s)/2, int(seconds*wav.Rate))
	for i := 0; i < n; i++ {
		g := float32(i) / float32(n)
		s[i] *= g
		s[len(s)-1-i] *= g
	}
	return s
}

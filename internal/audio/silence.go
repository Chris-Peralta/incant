package audio

// SilenceCheck notices a capture that starts with nothing but exact zeros,
// as a denied macOS microphone or a muted input delivers. Real microphones
// are never digitally silent.
type SilenceCheck struct {
	Samples int // how long the start must be silent to count
	seen    int
	done    bool
}

// Silent reports true once, when the first Samples samples were all zero.
func (c *SilenceCheck) Silent(s []float32) bool {
	if c.done {
		return false
	}
	for _, v := range s {
		if v != 0 {
			c.done = true
			return false
		}
	}
	c.seen += len(s)
	if c.seen >= c.Samples {
		c.done = true
		return true
	}
	return false
}

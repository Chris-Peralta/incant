package recognizer

import "testing"

func TestFrontEndRefusesAnUnknownStep(t *testing.T) {
	if _, err := newFrontEnd("highpass+loudness"); err == nil {
		t.Error("accepted an unknown step")
	}
	if _, err := newFrontEnd("highpass+normalize"); err != nil {
		t.Error(err)
	}
}

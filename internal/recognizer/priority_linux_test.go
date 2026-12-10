package recognizer

import (
	"syscall"
	"testing"
)

func TestABuildAheadYieldsToRecognition(t *testing.T) {
	nice := func() int {
		// The syscall returns 20 minus the nice value.
		p, err := syscall.Getpriority(syscall.PRIO_PROCESS, syscall.Gettid())
		if err != nil {
			t.Fatal(err)
		}
		return 20 - p
	}
	before := nice()
	var during int
	LowPriority(func() error { during = nice(); return nil })
	if during != min(before+aheadNice, 19) {
		t.Errorf("a build ahead ran at nice %d, recognition at %d", during, before)
	}
	if after := nice(); after != before {
		t.Errorf("recognition's thread changed priority: %d, then %d", before, after)
	}
}

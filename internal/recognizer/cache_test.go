package recognizer

import (
	"slices"
	"testing"
)

func TestCacheClosesTheLeastRecentlyUsed(t *testing.T) {
	var closed []string
	c := newCache(2, func(v string) { closed = append(closed, v) })
	c.put("a", "A")
	c.put("b", "B")
	c.get("a")
	c.put("c", "C")
	if _, ok := c.get("b"); ok || !slices.Equal(closed, []string{"B"}) {
		t.Fatalf("closed %v, want B", closed)
	}
	for _, k := range []string{"a", "c"} {
		if _, ok := c.get(k); !ok {
			t.Errorf("%s was dropped", k)
		}
	}
	c.clear()
	if !slices.Equal(closed, []string{"B", "A", "C"}) {
		t.Errorf("closed %v after clear", closed)
	}
}

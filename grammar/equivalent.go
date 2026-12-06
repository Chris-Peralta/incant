package grammar

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// SameGraph returns an error naming the first phrase on which two
// minimized graphs differ, or nil when they accept the same phrases with
// the same free, link and ender states.
func SameGraph(a, b *Graph) error {
	if (a.Ender < 0) != (b.Ender < 0) {
		return fmt.Errorf("only one graph has an ender")
	}
	pair := map[int]int{}
	type item struct {
		a, b int
		path []string
	}
	queue := []item{{0, 0, nil}, {a.Command, b.Command, []string{"<command>"}}}
	if a.Ender >= 0 {
		queue = append(queue, item{a.Ender, b.Ender, []string{"<ender>"}})
	}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		if seen, ok := pair[it.a]; ok {
			if seen != it.b {
				return fmt.Errorf("after %q the graphs go on differently", strings.Join(it.path, " "))
			}
			continue
		}
		pair[it.a] = it.b
		flags := func(g *Graph, s int) [4]bool { return [4]bool{g.Final[s], g.Free[s], g.Endable[s], g.Link[s]} }
		if flags(a, it.a) != flags(b, it.b) {
			return fmt.Errorf("after %q: final, free, endable, link %v and %v", strings.Join(it.path, " "), flags(a, it.a), flags(b, it.b))
		}
		wa, wb := slices.Sorted(maps.Keys(a.Next[it.a])), slices.Sorted(maps.Keys(b.Next[it.b]))
		if !slices.Equal(wa, wb) {
			return fmt.Errorf("after %q the next words differ: %v and %v", strings.Join(it.path, " "), wa, wb)
		}
		for _, w := range wa {
			queue = append(queue, item{a.Next[it.a][w], b.Next[it.b][w], append(slices.Clone(it.path), w)})
		}
	}
	return nil
}

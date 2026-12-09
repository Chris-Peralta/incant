package recognizer

import "slices"

// cache keeps the most recently used values up to a size, closing those
// it drops. It never drops the value just put, nor one keep holds.
type cache[V any] struct {
	size   int
	close  func(V)
	keep   func(V) bool
	values map[string]V
	order  []string // least recently used first
}

func newCache[V any](size int, close func(V)) *cache[V] {
	return &cache[V]{size: size, close: close, values: map[string]V{}}
}

func (c *cache[V]) get(k string) (V, bool) {
	v, ok := c.values[k]
	if ok {
		c.touch(k)
	}
	return v, ok
}

// take removes and returns k's value without closing it.
func (c *cache[V]) take(k string) (V, bool) {
	v, ok := c.values[k]
	if ok {
		delete(c.values, k)
		c.order = slices.DeleteFunc(c.order, func(o string) bool { return o == k })
	}
	return v, ok
}

func (c *cache[V]) put(k string, v V) {
	c.values[k] = v
	c.touch(k)
	for i := 0; len(c.order) > c.size && i < len(c.order)-1; {
		old := c.order[i]
		if c.keep != nil && c.keep(c.values[old]) {
			i++
			continue
		}
		c.order = slices.Delete(c.order, i, i+1)
		c.close(c.values[old])
		delete(c.values, old)
	}
}

func (c *cache[V]) touch(k string) {
	for i, o := range c.order {
		if o == k {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
	c.order = append(c.order, k)
}

func (c *cache[V]) clear() {
	for _, k := range c.order {
		c.close(c.values[k])
	}
	c.values, c.order = map[string]V{}, nil
}

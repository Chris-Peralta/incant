package recognizer

import "slices"

// cache keeps the most recently used values up to a size, closing those
// it drops. The current value is never dropped, since it is the newest.
type cache[V any] struct {
	size   int
	close  func(V)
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
	for len(c.order) > c.size {
		old := c.order[0]
		c.order = c.order[1:]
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

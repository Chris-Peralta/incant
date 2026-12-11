package grammar

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Extension reads its data in a grammar that declares it, and adds its
// reading to that grammar's commands.
//
// A new extension is its own package that calls Register in its init,
// imported (blank, if nothing else) by each binary that checks grammars:
// incant, the bake-off and testaudio. The schema file names it in the
// extensions enum and its key under properties; a test fails until it
// does. meanings is the example.
type Extension interface {
	// Name is the name and version a grammar declares, as meanings/1.
	Name() string
	// Read checks g's data under the extension's key, nil when g has
	// none, and returns what reads g's commands.
	Read(g Grammar, b Base, data json.RawMessage) (Reader, error)
}

// Reader is an extension's reading of one grammar's commands.
type Reader interface {
	// Read is the reading of s, or nil when the extension has none.
	Read(s Spoken) json.RawMessage
}

var registry = map[string]Extension{}

// Register makes x known to every grammar's Check, by its name.
func Register(x Extension) { registry[x.Name()] = x }

// Unregister forgets the extension named name.
func Unregister(name string) { delete(registry, name) }

// Registered are the names of the known extensions, sorted.
func Registered() []string { return slices.Sorted(maps.Keys(registry)) }

// DataKey is the key an extension's data and readings go under: its name
// before the slash, kept across versions.
func DataKey(name string) string {
	k, _, _ := strings.Cut(name, "/")
	return k
}

// Readers checks the extensions g declares and the data it holds, and
// returns each extension's reader by its key.
func (g Grammar) Readers(b Base) (map[string]Reader, error) {
	declared := map[string]Extension{}
	for _, name := range g.Extensions {
		x, ok := registry[name]
		if !ok {
			return nil, fmt.Errorf("unknown extension %q (known: %s)", name, strings.Join(Registered(), ", "))
		}
		k := DataKey(name)
		if other, twice := declared[k]; twice {
			return nil, fmt.Errorf("extensions %s and %s share the key %q: declare one", other.Name(), name, k)
		}
		declared[k] = x
	}
	for _, k := range slices.Sorted(maps.Keys(g.Data)) {
		if _, ok := declared[k]; ok {
			continue
		}
		for _, name := range Registered() {
			if DataKey(name) == k {
				return nil, fmt.Errorf("undeclared extension: %q is read under %s, which the grammar does not declare", k, name)
			}
		}
		return nil, fmt.Errorf("unknown key %q", k)
	}
	readers := map[string]Reader{}
	for k, x := range declared {
		r, err := x.Read(g, b, g.Data[k])
		if err != nil {
			return nil, err
		}
		readers[k] = r
	}
	return readers, nil
}

// grammarKeys are the keys of the core schema; every other key is an
// extension's.
var grammarKeys = []string{"schema", "extensions", "uses", "templates", "lists", "rules"}

type grammarCore Grammar

func (g Grammar) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(grammarCore(g))
	if err != nil || len(g.Data) == 0 {
		return data, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	maps.Copy(all, g.Data)
	return json.Marshal(all)
}

func (g *Grammar) UnmarshalJSON(data []byte) error {
	var c grammarCore
	if err := json.Unmarshal(data, &c); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	for _, k := range grammarKeys {
		delete(all, k)
	}
	if len(all) > 0 {
		c.Data = all
	}
	*g = Grammar(c)
	return nil
}

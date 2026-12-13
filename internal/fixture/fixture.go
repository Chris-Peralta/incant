// Package fixture finds Incant's fixture grammar from a test in any of
// its packages.
package fixture

import (
	"os"
	"path/filepath"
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

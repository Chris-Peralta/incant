// Package base is the base vocabulary the engine ships: the words every
// client's grammars share (base.json), versioned apart from the engine
// and the grammar schema. The grammar package reads what its number
// rules stand for.
package base

import (
	_ "embed"
	"encoding/json"

	"voxmacs/helper/internal/grammar"
)

//go:embed base.json
var data []byte

// Default is the shipped base.
func Default() grammar.Base {
	var b grammar.Base
	if err := json.Unmarshal(data, &b); err != nil {
		panic("base.json: " + err.Error())
	}
	return b
}

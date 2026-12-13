// Package base is the base vocabulary the engine ships: the words every
// client's grammars share (base.json), versioned apart from the engine
// and the grammar schema. The grammar package reads what its number
// rules stand for.
package base

import (
	_ "embed"
	"encoding/json"

	"github.com/Chris-Peralta/incant/grammar"
)

//go:embed base.json
var data []byte

// Shipped is the shipped base as base.json has it.
func Shipped() []byte { return data }

// Default is the shipped base.
func Default() grammar.Base {
	var b grammar.Base
	if err := json.Unmarshal(data, &b); err != nil {
		panic("base.json: " + err.Error())
	}
	return b
}

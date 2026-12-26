package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Chris-Peralta/incant/grammar"
	"github.com/Chris-Peralta/incant/internal/daemon"
)

// config is what Incant keeps across runs, changed from the shell
// (approvals, debug, the base) or by an owner (the microphone).
type config struct {
	// Model is the command model chosen, by name, and Mode the mode it
	// runs; Dictation the dictation model; Wake the one that hears the
	// wake phrase; either may be none. incant model set sets them.
	Model     string `json:"model,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Dictation string `json:"dictation,omitempty"`
	Wake      string `json:"wakeModel,omitempty"`
	// Microphone is the device chosen, by name; empty for the default.
	Microphone string `json:"microphone,omitempty"`
	// Approved are the executables the user lets connect.
	Approved []string `json:"approved,omitempty"`
	// Debug lets the daemon's log hold the words it hears.
	Debug bool `json:"debug,omitempty"`
	// Base is the user's change to the base vocabulary.
	Base grammar.BaseChange `json:"base,omitzero"`
	// GlobalOrder names clients: on a tie their global grammars win in
	// this order, then by client name.
	GlobalOrder []string `json:"globalOrder,omitempty"`
	// Limits bound what one client may send.
	Limits limits `json:"limits,omitzero"`
}

// limits bound a client's grammars, so none stalls the daemon for the
// others; zero is the default, well above Tome's.
type limits struct {
	Grammars     int `json:"grammars,omitempty"`     // a client's
	Templates    int `json:"templates,omitempty"`    // a grammar's
	Entries      int `json:"entries,omitempty"`      // a grammar's lists', all told
	ListEntries  int `json:"listEntries,omitempty"`  // one list's
	Alternatives int `json:"alternatives,omitempty"` // a grammar's rules', all told
	Tags         int `json:"tags,omitempty"`         // in a grammar's `when`s, all told
	Overlaps     int `json:"overlaps,omitempty"`     // reported for two clients
}

func (l limits) withDefaults() limits {
	def := limits{Grammars: 64, Templates: 5000, Entries: 100000, ListEntries: 50000, Alternatives: 20000, Tags: 50000, Overlaps: 20}
	for _, f := range []struct{ v, d *int }{{&l.Grammars, &def.Grammars}, {&l.Templates, &def.Templates},
		{&l.Entries, &def.Entries}, {&l.ListEntries, &def.ListEntries}, {&l.Alternatives, &def.Alternatives},
		{&l.Tags, &def.Tags}, {&l.Overlaps, &def.Overlaps}} {
		if *f.v <= 0 {
			*f.v = *f.d
		}
	}
	return l
}

func (c config) approved(identity string) bool {
	return identity != "" && slices.Contains(c.Approved, identity)
}

// configDir is Incant's config directory: INCANT_CONFIG_DIR when set,
// as tests set it.
func configDir() (string, error) {
	if dir := os.Getenv("INCANT_CONFIG_DIR"); dir != "" {
		return dir, nil
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "incant"), nil
}

func configPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

func loadConfig() (config, error) {
	var c config
	p, err := configPath()
	if err != nil {
		return c, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(data, &c)
}

// updateConfig changes the config file, holding a lock on it so the
// shell and the daemon do not lose each other's changes.
func updateConfig(change func(*config)) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(p+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := daemon.Lock(lock, true); err != nil {
		return err
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	change(&c)
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".new"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// configStamp says when the config file last changed, to read it again.
func configStamp() string {
	p, err := configPath()
	if err != nil {
		return ""
	}
	info, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return fmt.Sprint(info.ModTime().UnixNano(), info.Size())
}

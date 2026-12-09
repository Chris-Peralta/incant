package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"voxmacs/helper/internal/grammar"
)

// config is what Incant keeps across runs, changed from the shell
// (approvals, debug, the base) or by an owner (the microphone).
type config struct {
	// Microphone is the device chosen, by name; empty for the default.
	Microphone string `json:"microphone,omitempty"`
	// Approved are the executables the user lets connect.
	Approved []string `json:"approved,omitempty"`
	// Debug lets the daemon's log hold the words it hears.
	Debug bool `json:"debug,omitempty"`
	// Base is the user's change to the base vocabulary.
	Base grammar.BaseChange `json:"base,omitzero"`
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
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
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

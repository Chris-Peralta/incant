package main

import (
	"strings"
	"testing"
)

func TestIncantBaseChangesTheUsersBase(t *testing.T) {
	h := newHome(t)
	out, err := h.incant("base", "rename", "air", "arch")
	if err != nil || !strings.Contains(out, "renamed: air to arch") {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := h.incant("base", "wake", "hey", "computer"); err != nil || !strings.Contains(out, "wake: hey computer") {
		t.Errorf("%v: %s", err, out)
	}
	if out, err := h.incant("base", "rename", "nope", "x"); err == nil {
		t.Errorf("renamed a word the base lacks: %s", out)
	}
	out, err = h.incant("base", "reset")
	if err != nil || strings.Contains(out, "renamed") || !strings.Contains(out, "wake: wake up") {
		t.Errorf("%v: %s", err, out)
	}
}

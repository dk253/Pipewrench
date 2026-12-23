package secrets

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryBackend(t *testing.T) {
	UseMemory()
	if _, err := Get("x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := Set("x", "one"); err != nil {
		t.Fatal(err)
	}
	if err := Set("x", "two"); err != nil {
		t.Fatal(err)
	}
	if s, err := Get("x"); err != nil || s != "two" {
		t.Fatalf("got %q %v", s, err)
	}
	if err := Delete("x"); err != nil {
		t.Fatal(err)
	}
	if err := Delete("x"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
	if _, err := Get("x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound after delete, got %v", err)
	}
}

func TestAccounts(t *testing.T) {
	a := PassphraseAccount("~/.ssh/../.ssh/id_rsa")
	if !strings.HasPrefix(a, "passphrase:") || !filepath.IsAbs(strings.TrimPrefix(a, "passphrase:")) || strings.Contains(a, "..") || strings.Contains(a, "~") {
		t.Fatalf("bad passphrase account %q", a)
	}
	if got := PasswordAccount("root", "db.example.com", 22); got != "password:root@db.example.com:22" {
		t.Fatalf("got %q", got)
	}
}

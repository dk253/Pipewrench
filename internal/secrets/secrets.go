// Package secrets stores SSH passphrases and passwords in the OS credential
// store: macOS Keychain (native Security.framework, so the item's access list
// trusts PipeWrench itself, not /usr/bin/security) and Windows Credential
// Manager. Secrets never touch config files, logs or the control API.
package secrets

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/dk253/pipewrench/internal/config"
)

// Service is the keychain service name / credential target prefix.
const Service = "PipeWrench"

// ErrNotFound is returned by Get when no secret is stored for the account.
var ErrNotFound = errors.New("secret not found")

type backend interface {
	get(account string) (string, error)
	set(account, secret string) error
	del(account string) error
}

var (
	mu      sync.RWMutex
	current = newPlatformBackend()
)

// UseMemory switches to an in-process store. Tests in any package must call
// this so they never touch the real keychain.
func UseMemory() {
	mu.Lock()
	defer mu.Unlock()
	current = newMemoryBackend()
}

func active() backend {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

// Get returns the secret for account, or ErrNotFound.
func Get(account string) (string, error) { return active().get(account) }

// Set stores (or replaces) the secret for account.
func Set(account, secret string) error { return active().set(account, secret) }

// Delete removes the secret for account. Deleting a missing secret is not an error.
func Delete(account string) error { return active().del(account) }

// PassphraseAccount is the account name for a key file's passphrase.
// Passphrases belong to the key file, so every tunnel using it shares one.
func PassphraseAccount(keyPath string) string {
	p := config.ExpandHome(keyPath)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return "passphrase:" + filepath.Clean(p)
}

// PasswordAccount is the account name for an SSH password.
func PasswordAccount(user, host string, port int) string {
	return fmt.Sprintf("password:%s@%s:%d", user, host, port)
}

// memoryBackend is an in-process store for tests and platforms without a
// supported credential store. Nothing is persisted.
type memoryBackend struct {
	mu sync.Mutex
	m  map[string]string
}

func newMemoryBackend() *memoryBackend { return &memoryBackend{m: map[string]string{}} }

func (b *memoryBackend) get(a string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.m[a]
	if !ok {
		return "", ErrNotFound
	}
	return s, nil
}

func (b *memoryBackend) set(a, s string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.m[a] = s
	return nil
}

func (b *memoryBackend) del(a string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, a)
	return nil
}

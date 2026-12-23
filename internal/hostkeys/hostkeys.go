// Package hostkeys verifies SSH server identities against known_hosts files.
//
// Two files are consulted: PipeWrench's own known_hosts (read/write) and the
// user's ~/.ssh/known_hosts (read-only). If PipeWrench's file has any entry for
// a host, it is authoritative for that host; that lets the user explicitly
// replace a changed key without editing ~/.ssh/known_hosts.
package hostkeys

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // OpenSSH hashed known_hosts format uses HMAC-SHA1
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// UnknownError means the host has never been seen. The user must decide
// whether to trust it.
type UnknownError struct {
	Host        string
	Key         ssh.PublicKey
	Fingerprint string
}

func (e *UnknownError) Error() string {
	return fmt.Sprintf("first time connecting to %s (%s)", e.Host, e.Fingerprint)
}

// ChangedError means the host presented a different key than the one on file.
type ChangedError struct {
	Host           string
	Key            ssh.PublicKey
	Fingerprint    string
	OldFingerprint string
}

func (e *ChangedError) Error() string {
	return fmt.Sprintf("%s is presenting a different identity (%s, expected %s)", e.Host, e.Fingerprint, e.OldFingerprint)
}

// Store checks and records host keys.
type Store struct {
	mu       sync.Mutex
	appPath  string
	userPath string
}

// New creates a store. userPath may be empty.
func New(appPath, userPath string) *Store {
	return &Store{appPath: appPath, userPath: userPath}
}

// Address returns the known_hosts style address for host and port.
func Address(host string, port int) string {
	return knownhosts.Normalize(net.JoinHostPort(host, fmt.Sprint(port)))
}

func loadDB(path string) (ssh.HostKeyCallback, bool) {
	if path == "" {
		return nil, false
	}
	if _, err := os.Stat(path); err != nil {
		return nil, false
	}
	cb, err := knownhosts.New(path)
	if err != nil {
		return nil, false
	}
	return cb, true
}

// Callback returns an ssh.HostKeyCallback for one connection.
func (s *Store) Callback() ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		fp := ssh.FingerprintSHA256(key)
		host := hostOnly(hostname)
		// App file is authoritative if it knows the host.
		if cb, ok := loadDB(s.appPath); ok {
			err := cb(hostname, remote, key)
			if err == nil {
				return nil
			}
			var ke *knownhosts.KeyError
			if errors.As(err, &ke) && len(ke.Want) > 0 {
				return &ChangedError{Host: host, Key: key, Fingerprint: fp, OldFingerprint: ssh.FingerprintSHA256(ke.Want[0].Key)}
			}
			if !errors.As(err, &ke) {
				return err
			}
		}
		if cb, ok := loadDB(s.userPath); ok {
			err := cb(hostname, remote, key)
			if err == nil {
				return nil
			}
			var ke *knownhosts.KeyError
			if errors.As(err, &ke) && len(ke.Want) > 0 {
				return &ChangedError{Host: host, Key: key, Fingerprint: fp, OldFingerprint: ssh.FingerprintSHA256(ke.Want[0].Key)}
			}
			if !errors.As(err, &ke) {
				return err
			}
		}
		return &UnknownError{Host: host, Key: key, Fingerprint: fp}
	}
}

// KnownAlgorithms returns host key algorithms to request from the server,
// based on the key types already on file for the address. If nothing is on
// file it returns nil (use library defaults). This mirrors OpenSSH: a server
// with a known ECDSA key is asked for ECDSA first, so a new ED25519 key isn't
// mistaken for a changed identity.
func (s *Store) KnownAlgorithms(host string, port int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	addr := Address(host, port)
	types := keyTypesFor(s.appPath, addr)
	if len(types) == 0 {
		types = keyTypesFor(s.userPath, addr)
	}
	if len(types) == 0 {
		return nil
	}
	var algos []string
	for t := range types {
		switch t {
		case ssh.KeyAlgoRSA:
			algos = append(algos, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA)
		default:
			algos = append(algos, t)
		}
	}
	return algos
}

func keyTypesFor(path, addr string) map[string]bool {
	out := map[string]bool{}
	if path == "" {
		return out
	}
	b, err := os.ReadFile(path) //nolint:gosec // known_hosts path (app or ~/.ssh)
	if err != nil {
		return out
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "@") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if !hostsMatch(fields[0], addr) {
			continue
		}
		out[fields[1]] = true
	}
	return out
}

func hostsMatch(field, addr string) bool {
	for _, h := range strings.Split(field, ",") {
		if strings.HasPrefix(h, "|1|") {
			if hashedMatch(h, addr) {
				return true
			}
			continue
		}
		if strings.EqualFold(h, addr) {
			return true
		}
	}
	return false
}

// Trust records key for host:port in the app's known_hosts. Existing app
// entries for the same address are replaced.
func (s *Store) Trust(host string, port int, key ssh.PublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	addr := Address(host, port)
	if err := os.MkdirAll(filepath.Dir(s.appPath), 0o700); err != nil {
		return err
	}
	var kept []string
	if b, err := os.ReadFile(s.appPath); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			t := strings.TrimSpace(line)
			if t == "" {
				continue
			}
			f := strings.Fields(t)
			if len(f) >= 1 && hostsMatch(f[0], addr) {
				continue
			}
			kept = append(kept, t)
		}
	}
	kept = append(kept, knownhosts.Line([]string{addr}, key))
	return os.WriteFile(s.appPath, []byte(strings.Join(kept, "\n")+"\n"), 0o600) //nolint:gosec // app known_hosts path
}

func hostOnly(hostport string) string {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return hostport
	}
	return h
}

// hashedMatch checks an OpenSSH hashed host entry (|1|salt|hash).
func hashedMatch(entry, addr string) bool {
	parts := strings.Split(entry, "|")
	if len(parts) != 4 || parts[1] != "1" {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	mac := hmac.New(sha1.New, salt)
	mac.Write([]byte(addr))
	return hmac.Equal(mac.Sum(nil), want)
}

// Package auth builds SSH authentication methods without ever prompting.
//
// It uses, in order: keys in the ssh-agent, key files (decrypting them with a
// passphrase from this session or the OS keychain), and a saved password.
// When something is missing, the attempt records it, and Classify turns an
// auth failure into a Need that the UI can ask the user about.
package auth

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/secrets"
)

// Need kinds.
const (
	NeedPassphrase  = "passphrase"
	NeedPassword    = "password"
	NeedAgentEmpty  = "agentEmpty"
	NeedKeyRejected = "keyRejected"
)

// Need describes what the user must provide before auth can succeed.
type Need struct {
	Kind    string `json:"kind"`
	KeyPath string `json:"keyPath,omitempty"`
	Message string `json:"message"`
}

// Request describes who to sign in as.
type Request struct {
	User         string
	Host         string
	Port         int
	Method       string
	IdentityFile string
}

// Attempt records what one auth attempt had available.
type Attempt struct {
	req               Request
	AgentReachable    bool
	AgentKeys         int
	FileKeys          int
	MissingPassphrase []string
	WrongPassphrase   []string
	PasswordAvailable bool
	cleanup           []func()
}

// Close releases agent connections.
func (a *Attempt) Close() {
	for _, f := range a.cleanup {
		f()
	}
	a.cleanup = nil
}

// Provider supplies credentials. It's safe for concurrent use.
type Provider struct {
	mu      sync.Mutex
	session map[string]string // secrets provided this session but not saved
	// DialAgent connects to the ssh-agent. Defaults to the platform agent.
	DialAgent func() (net.Conn, error)
	// DefaultKeys are tried when a tunnel has no identity file.
	DefaultKeys []string
}

// NewProvider returns a provider using the platform ssh-agent and the usual
// default key files.
func NewProvider() *Provider {
	home, _ := os.UserHomeDir()
	return &Provider{
		session:   map[string]string{},
		DialAgent: dialAgent,
		DefaultKeys: []string{
			filepath.Join(home, ".ssh", "id_ed25519"),
			filepath.Join(home, ".ssh", "id_ecdsa"),
			filepath.Join(home, ".ssh", "id_rsa"),
		},
	}
}

// Provide stores a secret for this session and, if remember is set, in the
// OS keychain.
func (p *Provider) Provide(account, secret string, remember bool) error {
	p.mu.Lock()
	if p.session == nil {
		p.session = map[string]string{}
	}
	p.session[account] = secret
	p.mu.Unlock()
	if remember {
		return secrets.Set(account, secret)
	}
	return nil
}

// Forget removes a secret from the session and keychain.
func (p *Provider) Forget(account string) {
	p.mu.Lock()
	delete(p.session, account)
	p.mu.Unlock()
	_ = secrets.Delete(account)
}

func (p *Provider) lookup(account string) (string, bool) {
	p.mu.Lock()
	s, ok := p.session[account]
	p.mu.Unlock()
	if ok {
		return s, true
	}
	if s, err := secrets.Get(account); err == nil {
		return s, true
	}
	return "", false
}

// CheckPassphrase reports whether passphrase decrypts the key file.
func CheckPassphrase(keyPath, passphrase string) error {
	b, err := os.ReadFile(config.ExpandHome(keyPath))
	if err != nil {
		return err
	}
	if _, err := ssh.ParsePrivateKeyWithPassphrase(b, []byte(passphrase)); err != nil {
		return errors.New("that passphrase didn't unlock the key")
	}
	return nil
}

// AgentKeyCount returns the number of keys in the ssh-agent, or -1 if the
// agent isn't reachable.
func (p *Provider) AgentKeyCount() int {
	if p.DialAgent == nil {
		return -1
	}
	c, err := p.DialAgent()
	if err != nil {
		return -1
	}
	defer c.Close() //nolint:errcheck // read-only probe
	keys, err := agent.NewClient(c).List()
	if err != nil {
		return -1
	}
	return len(keys)
}

// Methods builds auth methods for req. Call Attempt.Close when done.
func (p *Provider) Methods(req Request) ([]ssh.AuthMethod, *Attempt) {
	a := &Attempt{req: req}
	var signers []ssh.Signer
	method := req.Method
	if method == "" {
		method = config.AuthAuto
	}

	// Public keys of the requested identity file (if any), so matching agent
	// keys are offered first and unrelated ones aren't sprayed at the server.
	var wantPub ssh.PublicKey
	if req.IdentityFile != "" {
		wantPub = readPublicKey(config.ExpandHome(req.IdentityFile))
	}

	if method == config.AuthAuto || method == config.AuthAgent || method == config.AuthKey {
		if p.DialAgent != nil {
			if conn, err := p.DialAgent(); err == nil {
				a.AgentReachable = true
				a.cleanup = append(a.cleanup, func() { conn.Close() }) //nolint:errcheck,gosec // best effort
				ac := agent.NewClient(conn)
				if agentSigners, err := ac.Signers(); err == nil {
					a.AgentKeys = len(agentSigners)
					signers = append(signers, orderSigners(agentSigners, wantPub, req.IdentityFile != "")...)
				}
			}
		}
	}

	if method == config.AuthAuto || method == config.AuthKey {
		var files []string
		if req.IdentityFile != "" {
			files = []string{config.ExpandHome(req.IdentityFile)}
		} else {
			files = p.DefaultKeys
		}
		for _, f := range files {
			s, status := p.loadKey(f)
			switch status {
			case keyOK:
				a.FileKeys++
				if !containsKey(signers, s.PublicKey()) {
					signers = append(signers, s)
				}
			case keyNeedsPassphrase:
				a.MissingPassphrase = append(a.MissingPassphrase, f)
			case keyWrongPassphrase:
				a.WrongPassphrase = append(a.WrongPassphrase, f)
			}
		}
	}

	var methods []ssh.AuthMethod
	if len(signers) > 0 {
		methods = append(methods, ssh.PublicKeys(signers...))
	}
	if method == config.AuthAuto || method == config.AuthPassword {
		if pw, ok := p.lookup(secrets.PasswordAccount(req.User, req.Host, req.Port)); ok {
			a.PasswordAvailable = true
			methods = append(methods,
				ssh.Password(pw),
				ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
					answers := make([]string, len(questions))
					for i := range questions {
						if !echos[i] {
							answers[i] = pw
						}
					}
					return answers, nil
				}),
			)
		}
	}
	return methods, a
}

// Classify explains an authentication failure as a Need.
func (a *Attempt) Classify(err error) *Need {
	if err == nil {
		return nil
	}
	if len(a.WrongPassphrase) > 0 {
		return &Need{
			Kind: NeedPassphrase, KeyPath: a.WrongPassphrase[0],
			Message: fmt.Sprintf("The saved passphrase for %s didn't work", tildePath(a.WrongPassphrase[0])),
		}
	}
	if len(a.MissingPassphrase) > 0 {
		return &Need{
			Kind: NeedPassphrase, KeyPath: a.MissingPassphrase[0],
			Message: "Needs your key passphrase",
		}
	}
	if a.req.Method == config.AuthPassword && !a.PasswordAvailable {
		return &Need{Kind: NeedPassword, Message: "Needs your password"}
	}
	if a.AgentKeys == 0 && a.FileKeys == 0 {
		if a.req.Method == config.AuthAuto && !a.PasswordAvailable && !hasAnyKeyFile(a) {
			return &Need{Kind: NeedPassword, Message: "Needs your password"}
		}
		return &Need{Kind: NeedAgentEmpty, Message: "Your SSH key isn't loaded"}
	}
	return &Need{
		Kind:    NeedKeyRejected,
		Message: fmt.Sprintf("%s didn't accept your key for %s", a.req.Host, a.req.User),
	}
}

func hasAnyKeyFile(a *Attempt) bool {
	return len(a.MissingPassphrase)+len(a.WrongPassphrase)+a.FileKeys > 0
}

// IsAuthError reports whether err is an SSH authentication failure.
func IsAuthError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "unable to authenticate") || strings.Contains(msg, "no supported methods remain")
}

type keyStatus int

const (
	keyMissing keyStatus = iota
	keyOK
	keyNeedsPassphrase
	keyWrongPassphrase
)

func (p *Provider) loadKey(path string) (ssh.Signer, keyStatus) {
	b, err := os.ReadFile(path) //nolint:gosec // the user-chosen SSH key file
	if err != nil {
		return nil, keyMissing
	}
	s, err := ssh.ParsePrivateKey(b)
	if err == nil {
		return s, keyOK
	}
	var pm *ssh.PassphraseMissingError
	if !errors.As(err, &pm) {
		return nil, keyMissing
	}
	pass, ok := p.lookup(secrets.PassphraseAccount(path))
	if !ok {
		return nil, keyNeedsPassphrase
	}
	s, err = ssh.ParsePrivateKeyWithPassphrase(b, []byte(pass))
	if err != nil {
		return nil, keyWrongPassphrase
	}
	return s, keyOK
}

func readPublicKey(privPath string) ssh.PublicKey {
	if b, err := os.ReadFile(privPath + ".pub"); err == nil { //nolint:gosec // the user-chosen SSH key file
		if k, _, _, _, err := ssh.ParseAuthorizedKey(b); err == nil {
			return k
		}
	}
	// Unencrypted private keys carry their public half.
	if b, err := os.ReadFile(privPath); err == nil { //nolint:gosec // the user-chosen SSH key file
		if s, err := ssh.ParsePrivateKey(b); err == nil {
			return s.PublicKey()
		}
		var pm *ssh.PassphraseMissingError
		if _, err := ssh.ParsePrivateKey(b); errors.As(err, &pm) && pm.PublicKey != nil {
			return pm.PublicKey
		}
	}
	return nil
}

// orderSigners puts the agent key matching want first. With a specific
// identity file whose public key we know, unrelated agent keys are dropped
// to avoid "too many authentication failures".
func orderSigners(in []ssh.Signer, want ssh.PublicKey, specific bool) []ssh.Signer {
	if want == nil {
		return in
	}
	var match, rest []ssh.Signer
	for _, s := range in {
		if keysEqual(s.PublicKey(), want) {
			match = append(match, s)
		} else {
			rest = append(rest, s)
		}
	}
	if specific {
		return match
	}
	return append(match, rest...)
}

func containsKey(list []ssh.Signer, k ssh.PublicKey) bool {
	for _, s := range list {
		if keysEqual(s.PublicKey(), k) {
			return true
		}
	}
	return false
}

func keysEqual(a, b ssh.PublicKey) bool {
	return a != nil && b != nil && string(a.Marshal()) == string(b.Marshal())
}

func tildePath(p string) string {
	if h, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, h) {
		return "~" + strings.TrimPrefix(p, h)
	}
	return p
}

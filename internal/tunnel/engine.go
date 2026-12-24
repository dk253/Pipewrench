// Package tunnel is the SSH port forwarding engine.
//
// The promise: a tunnel that's on stays on until the user turns it off. No
// failure turns a tunnel off; each one is classified as transient (retry with
// backoff), needs-you (wait for the user or for the condition to clear),
// problem (wait for the cause to be fixed) or degraded (SSH is fine, the
// remote service isn't answering).
//
// Tunnels that go through the same SSH server share one SSH connection.
package tunnel

import (
	"context"
	"sync"
	"time"

	"github.com/dk253/pipewrench/internal/auth"
	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/hostkeys"
)

// State of a tunnel.
type State string

// Tunnel states.
const (
	StateOff          State = "off"
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
	StateDegraded     State = "degraded"
	StateNeedsYou     State = "needsYou"
	StateProblem      State = "problem"
)

// Problem kinds.
const (
	ProblemPortInUse      = "portInUse"
	ProblemHostKeyChanged = "hostKeyChanged"
	ProblemInvalid        = "invalid"
)

// Problem describes a failure the user (or time) must fix.
type Problem struct {
	Kind          string `json:"kind"`
	Port          int    `json:"port,omitempty"`
	OwnerTunnelID string `json:"ownerTunnelId,omitempty"`
	OwnerName     string `json:"ownerName,omitempty"`
}

// HostKeyInfo describes a server identity awaiting a decision.
type HostKeyInfo struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Fingerprint    string `json:"fingerprint"`
	OldFingerprint string `json:"oldFingerprint,omitempty"`
	KeyType        string `json:"keyType"`
	Changed        bool   `json:"changed"`
}

// Status is a snapshot of one tunnel.
type Status struct {
	ID          string       `json:"id"`
	State       State        `json:"state"`
	Message     string       `json:"message"`
	Detail      string       `json:"detail,omitempty"`
	Since       time.Time    `json:"since"`
	NextRetry   *time.Time   `json:"nextRetry,omitempty"`
	Need        *auth.Need   `json:"need,omitempty"`
	Problem     *Problem     `json:"problem,omitempty"`
	HostKey     *HostKeyInfo `json:"hostKey,omitempty"`
	ActiveConns int          `json:"activeConns"`
	BytesIn     int64        `json:"bytesIn"`
	BytesOut    int64        `json:"bytesOut"`
	ServerKey   string       `json:"serverKey"`
	ServerState State        `json:"serverState"`
}

// Options configure an Engine.
type Options struct {
	Auth     *auth.Provider
	HostKeys *hostkeys.Store
	// OnChange is called (from engine goroutines) whenever a tunnel's status
	// may have changed. It must not block.
	OnChange func(id string)
	// Log records a human-readable activity line for a tunnel.
	Log func(id, msg string)
	// PortOwner names the process listening on a port ("" if unknown).
	PortOwner func(port int) string
	// HoldTimeout is how long incoming connections wait for SSH during a
	// reconnect. Default 15s.
	HoldTimeout time.Duration
	// Backoff overrides the retry schedule (tests).
	Backoff []time.Duration
	// PortRetry is how often a busy port is re-probed. Default 10s.
	PortRetry time.Duration
	// AgentRecheck is how often needs-you auth states retry. Default 30s.
	AgentRecheck time.Duration
	// SSM opens AWS Session Manager sessions. Nil disables SSM tunnels.
	SSM SSMProvider
	// DialTimeout for the TCP + SSH handshake. Default 10s.
	DialTimeout time.Duration
}

// Engine runs tunnels.
type Engine struct {
	opts    Options
	mu      sync.Mutex
	tunnels map[string]*tunnelRunner
	servers map[string]upstream
	wg      sync.WaitGroup
}

// New creates an engine.
func New(opts Options) *Engine {
	if opts.HoldTimeout == 0 {
		opts.HoldTimeout = 15 * time.Second
	}
	if len(opts.Backoff) == 0 {
		opts.Backoff = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second}
	}
	if opts.PortRetry == 0 {
		opts.PortRetry = 10 * time.Second
	}
	if opts.AgentRecheck == 0 {
		opts.AgentRecheck = 30 * time.Second
	}
	if opts.DialTimeout == 0 {
		opts.DialTimeout = 10 * time.Second
	}
	if opts.OnChange == nil {
		opts.OnChange = func(string) {}
	}
	if opts.Log == nil {
		opts.Log = func(string, string) {}
	}
	if opts.PortOwner == nil {
		opts.PortOwner = func(int) string { return "" }
	}
	if opts.Auth == nil {
		opts.Auth = auth.NewProvider()
	}
	return &Engine{opts: opts, tunnels: map[string]*tunnelRunner{}, servers: map[string]upstream{}}
}

// Start turns a tunnel on. If it's already on with a different config, it
// restarts it. Starting an already-running identical tunnel is a no-op.
func (e *Engine) Start(c config.Connection) {
	e.mu.Lock()
	if t, ok := e.tunnels[c.ID]; ok {
		if sameRuntimeConfig(t.cfg, c) {
			t.cfg.Name = c.Name
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
		e.Stop(c.ID)
		e.mu.Lock()
	}
	srv := e.acquireServerLocked(c)
	t := newTunnelRunner(e, c, srv)
	e.tunnels[c.ID] = t
	e.mu.Unlock()
	e.opts.Log(c.ID, "Turned on")
	t.start()
	e.opts.OnChange(c.ID)
}

// Stop turns a tunnel off. It's idempotent.
func (e *Engine) Stop(id string) {
	e.mu.Lock()
	t, ok := e.tunnels[id]
	if ok {
		delete(e.tunnels, id)
	}
	e.mu.Unlock()
	if !ok {
		return
	}
	t.stop()
	e.releaseServer(t.up)
	e.opts.Log(id, "Turned off")
	e.opts.OnChange(id)
}

// StopAll turns everything off and waits (up to timeout) for goroutines.
func (e *Engine) StopAll(timeout time.Duration) {
	e.mu.Lock()
	ids := make([]string, 0, len(e.tunnels))
	for id := range e.tunnels {
		ids = append(ids, id)
	}
	e.mu.Unlock()
	for _, id := range ids {
		e.Stop(id)
	}
	done := make(chan struct{})
	go func() { e.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// IsOn reports whether the tunnel is on.
func (e *Engine) IsOn(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.tunnels[id]
	return ok
}

// RunningOnPort returns the ID of a running tunnel bound to port, if any.
func (e *Engine) RunningOnPort(port int, except string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, t := range e.tunnels {
		if id != except && t.cfg.LocalPort == port && t.isListening() {
			return id
		}
	}
	return ""
}

// Status returns a tunnel's current status.
func (e *Engine) Status(id string) Status {
	e.mu.Lock()
	t, ok := e.tunnels[id]
	e.mu.Unlock()
	if !ok {
		return Status{ID: id, State: StateOff, Message: "Off"}
	}
	return t.status()
}

// Kick retries a tunnel's server and port binding immediately.
func (e *Engine) Kick(id string) {
	e.mu.Lock()
	t, ok := e.tunnels[id]
	e.mu.Unlock()
	if ok {
		t.kick()
		t.up.kick()
	}
}

// RetryAll immediately retries everything that's waiting (network change).
// Connected servers get a keepalive probe.
func (e *Engine) RetryAll() {
	e.mu.Lock()
	servers := make([]upstream, 0, len(e.servers))
	for _, s := range e.servers {
		servers = append(servers, s)
	}
	tunnels := make([]*tunnelRunner, 0, len(e.tunnels))
	for _, t := range e.tunnels {
		tunnels = append(tunnels, t)
	}
	e.mu.Unlock()
	for _, s := range servers {
		s.networkChanged()
	}
	for _, t := range tunnels {
		t.kick()
	}
}

// Wake force-reconnects every server (the machine just woke from sleep).
func (e *Engine) Wake() {
	e.mu.Lock()
	servers := make([]upstream, 0, len(e.servers))
	for _, s := range e.servers {
		servers = append(servers, s)
	}
	e.mu.Unlock()
	for _, s := range servers {
		s.forceReconnect("Woke from sleep")
	}
}

// TrustHostKey trusts the server identity a tunnel is waiting on and retries.
func (e *Engine) TrustHostKey(id string) error {
	e.mu.Lock()
	t, ok := e.tunnels[id]
	e.mu.Unlock()
	if !ok {
		return errNotRunning
	}
	return t.up.trustPending()
}

func (e *Engine) acquireServerLocked(c config.Connection) upstream {
	key := c.ServerKey()
	s, ok := e.servers[key]
	if !ok {
		s = e.newUpstream(key, c)
		e.servers[key] = s
	}
	s.addRef(c.ID)
	if !ok {
		s.start()
	}
	return s
}

func (e *Engine) releaseServer(s upstream) {
	e.mu.Lock()
	last := s.release()
	if last {
		delete(e.servers, s.key())
	}
	e.mu.Unlock()
	if last {
		s.stop()
	}
}

func (e *Engine) tunnelsForServer(key string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var ids []string
	for id, t := range e.tunnels {
		if t.up.key() == key {
			ids = append(ids, id)
		}
	}
	return ids
}

func (e *Engine) notifyServer(key string) {
	for _, id := range e.tunnelsForServer(key) {
		e.opts.OnChange(id)
	}
}

func (e *Engine) logServer(key, msg string) {
	for _, id := range e.tunnelsForServer(key) {
		e.opts.Log(id, msg)
	}
}

func (e *Engine) go_(f func()) {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		f()
	}()
}

func sameRuntimeConfig(a, b config.Connection) bool {
	return a.ServerKey() == b.ServerKey() && a.LocalBind == b.LocalBind && a.LocalPort == b.LocalPort &&
		a.RemoteHost == b.RemoteHost && a.RemotePort == b.RemotePort &&
		a.KeepAliveSec == b.KeepAliveSec && a.KeepAliveMaxMissed == b.KeepAliveMaxMissed &&
		a.Transport == b.Transport && a.AWSProfile == b.AWSProfile && a.AWSRegion == b.AWSRegion &&
		a.SSMTarget == b.SSMTarget
}

// NeedsRestart reports whether changing a running tunnel from a to b requires
// a restart to take effect.
func NeedsRestart(a, b config.Connection) bool { return !sameRuntimeConfig(a, b) }

type engineError string

func (e engineError) Error() string { return string(e) }

const errNotRunning = engineError("tunnel is not on")

// Ensure context is referenced for tooling even if unused in this file.
var _ = context.Background

// newUpstream picks the transport for a tunnel.
func (e *Engine) newUpstream(key string, c config.Connection) upstream {
	if c.IsSSM() {
		return newSSMSession(e, key, c)
	}
	return newServer(e, key, c)
}

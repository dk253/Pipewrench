package tunnel

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/dk253/pipewrench/internal/auth"
	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/hostkeys"
)

// server is one pooled SSH connection shared by all tunnels to the same
// user@host:port with the same credentials.
type server struct {
	e    *Engine
	skey string
	cfg  config.Connection // the first tunnel's config; only server fields are used

	mu        sync.Mutex
	refs      map[string]bool
	client    *ssh.Client
	state     State
	message   string
	detail    string
	since     time.Time
	nextRetry time.Time
	need      *auth.Need
	hostKey   *HostKeyInfo
	pending   ssh.PublicKey
	problem   *Problem
	ready     chan struct{} // closed while connected
	kickCh    chan struct{}
	forceCh   chan string
	probeCh   chan struct{}
	cancel    context.CancelFunc
	done      chan struct{}
}

func newServer(e *Engine, key string, c config.Connection) *server {
	return &server{
		e: e, skey: key, cfg: c, refs: map[string]bool{},
		state: StateConnecting, message: "Connecting…", since: time.Now(),
		ready:   make(chan struct{}),
		kickCh:  make(chan struct{}, 1),
		forceCh: make(chan string, 1),
		probeCh: make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
}

func (s *server) addRef(id string) {
	s.mu.Lock()
	s.refs[id] = true
	s.mu.Unlock()
}

func (s *server) release() (last bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Called with engine lock held; the tunnel was already removed from
	// e.tunnels, so count remaining references from the engine's view.
	for id := range s.refs {
		if _, ok := s.e.tunnels[id]; !ok {
			delete(s.refs, id)
		}
	}
	return len(s.refs) == 0
}

// start runs the server for as long as tunnels reference it; its lifetime is
// deliberately independent of whichever request turned the first tunnel on.
//
//nolint:contextcheck // detached on purpose
func (s *server) start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.e.go_(func() {
		defer close(s.done)
		s.run(ctx)
	})
}

func (s *server) stop() {
	if s.cancel != nil {
		s.cancel()
	}
	<-s.done
}

func (s *server) kick() {
	select {
	case s.kickCh <- struct{}{}:
	default:
	}
}

func (s *server) forceReconnect(reason string) {
	select {
	case s.forceCh <- reason:
	default:
	}
	s.kick()
}

func (s *server) networkChanged() {
	select {
	case s.probeCh <- struct{}{}:
	default:
	}
	s.kick()
}

type serverSnapshot struct {
	state     State
	message   string
	detail    string
	since     time.Time
	nextRetry time.Time
	need      *auth.Need
	hostKey   *HostKeyInfo
	problem   *Problem
}

func (s *server) snapshot() serverSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return serverSnapshot{s.state, s.message, s.detail, s.since, s.nextRetry, s.need, s.hostKey, s.problem}
}

func (s *server) set(state State, msg, detail string, mut func()) {
	s.mu.Lock()
	changed := s.state != state || s.message != msg
	if s.state != state {
		s.since = time.Now()
	}
	s.state, s.message, s.detail = state, msg, detail
	s.need, s.hostKey, s.problem, s.nextRetry = nil, nil, nil, time.Time{}
	if mut != nil {
		mut()
	}
	s.mu.Unlock()
	if changed {
		logMsg := msg
		if state == StateConnected {
			logMsg = "Connected to " + s.cfg.ServerLabel()
		}
		s.e.logServer(s.skey, logMsg)
	}
	s.e.notifyServer(s.skey)
}

// waitClient returns the SSH client, waiting up to d for a (re)connect.
func (s *server) waitClient(ctx context.Context, d time.Duration) *ssh.Client {
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		c, ready := s.client, s.ready
		s.mu.Unlock()
		if c != nil {
			return c
		}
		select {
		case <-ready:
		case <-deadline.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

func (s *server) run(ctx context.Context) {
	attempt := 0
	for ctx.Err() == nil {
		s.set(StateConnecting, "Connecting…", "", nil)
		client, err := s.dial(ctx)
		if ctx.Err() != nil {
			if client != nil {
				client.Close() //nolint:errcheck,gosec // shutting down
			}
			return
		}
		if err == nil {
			connectedAt := time.Now()
			s.mu.Lock()
			s.client = client
			close(s.ready)
			s.mu.Unlock()
			s.set(StateConnected, "Connected", "", nil)
			reason := s.supervise(ctx, client)
			s.mu.Lock()
			s.client = nil
			s.ready = make(chan struct{})
			s.mu.Unlock()
			client.Close() //nolint:errcheck,gosec // already dead or being replaced
			if ctx.Err() != nil {
				return
			}
			if time.Since(connectedAt) > 60*time.Second {
				attempt = 0
			}
			// A forced reconnect (wake) retries immediately.
			if reason == reasonForced {
				attempt = 0
				continue
			}
			err = errors.New(reason)
		}

		wait, retry := s.classify(err, attempt)
		if !retry {
			s.waitKick(ctx, wait)
			attempt = 0
			continue
		}
		attempt++
		s.waitKick(ctx, wait)
	}
}

const reasonForced = "forced"

// supervise blocks until the client dies, keepalives fail, a forced
// reconnect arrives, or ctx is cancelled. It returns a reason.
func (s *server) supervise(ctx context.Context, client *ssh.Client) string {
	dead := make(chan struct{})
	go func() {
		_ = client.Wait()
		close(dead)
	}()
	interval := time.Duration(s.cfg.KeepAliveSec) * time.Second
	if interval <= 0 {
		interval = config.DefaultKeepAliveSec * time.Second
	}
	maxMissed := s.cfg.KeepAliveMaxMissed
	if maxMissed <= 0 {
		maxMissed = config.DefaultKeepAliveMaxMissed
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	missed := 0
	probe := func() bool {
		res := make(chan error, 1)
		go func() {
			_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
			res <- err
		}()
		t := time.NewTimer(interval)
		defer t.Stop()
		select {
		case err := <-res:
			return err == nil
		case <-t.C:
			return false
		case <-dead:
			return false
		}
	}
	for {
		select {
		case <-ctx.Done():
			return "stopped"
		case <-dead:
			return "Lost connection to " + s.cfg.ServerLabel()
		case r := <-s.forceCh:
			s.e.logServer(s.skey, r+" — reconnecting")
			return reasonForced
		case <-s.probeCh:
			if !probe() {
				return "Lost connection to " + s.cfg.ServerLabel()
			}
		case <-ticker.C:
			if probe() {
				missed = 0
				continue
			}
			missed++
			if missed >= maxMissed {
				return fmt.Sprintf("%s stopped answering", s.cfg.ServerLabel())
			}
		}
	}
}

// classify updates state for a failed attempt and returns how long to wait
// and whether this is a transient (backoff) failure.
func (s *server) classify(err error, attempt int) (time.Duration, bool) {
	var unk *hostkeys.UnknownError
	var chg *hostkeys.ChangedError
	var ae *authFailure
	switch {
	case errors.As(err, &unk):
		s.set(StateNeedsYou, "Waiting for you to trust this server", err.Error(), func() {
			s.pending = unk.Key
			s.hostKey = &HostKeyInfo{Host: s.cfg.SSHHost, Port: s.cfg.SSHPort, Fingerprint: unk.Fingerprint, KeyType: unk.Key.Type()}
		})
		return 0, false // wait for the user
	case errors.As(err, &chg):
		s.set(StateProblem, fmt.Sprintf("%s is presenting a different identity than last time", s.cfg.SSHHost), err.Error(), func() {
			s.pending = chg.Key
			s.hostKey = &HostKeyInfo{Host: s.cfg.SSHHost, Port: s.cfg.SSHPort, Fingerprint: chg.Fingerprint, OldFingerprint: chg.OldFingerprint, KeyType: chg.Key.Type(), Changed: true}
			s.problem = &Problem{Kind: ProblemHostKeyChanged}
		})
		return 0, false
	case errors.As(err, &ae):
		need := ae.need
		s.set(StateNeedsYou, need.Message, ae.err.Error(), func() { s.need = need })
		// The agent may get keys later (e.g. the user runs ssh in a terminal).
		return s.e.opts.AgentRecheck, false
	}
	d := s.backoff(attempt)
	next := time.Now().Add(d)
	msg := friendlyDialError(err, s.cfg)
	s.set(StateReconnecting, msg, err.Error(), func() { s.nextRetry = next })
	return d, true
}

func (s *server) backoff(attempt int) time.Duration {
	b := s.e.opts.Backoff
	if attempt >= len(b) {
		attempt = len(b) - 1
	}
	d := b[attempt]
	// ±20% jitter
	j := time.Duration(float64(d) * (rand.Float64()*0.4 - 0.2)) //nolint:gosec // jitter, not crypto
	return d + j
}

// waitKick waits for d (0 = forever), a kick, or ctx.
func (s *server) waitKick(ctx context.Context, d time.Duration) {
	var timer <-chan time.Time
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		timer = t.C
	}
	select {
	case <-ctx.Done():
	case <-s.kickCh:
	case <-timer:
	}
}

func (s *server) trustPending() error {
	s.mu.Lock()
	key := s.pending
	s.mu.Unlock()
	if key == nil {
		return errors.New("no server identity is waiting for approval")
	}
	if err := s.e.opts.HostKeys.Trust(s.cfg.SSHHost, s.cfg.SSHPort, key); err != nil {
		return err
	}
	s.e.logServer(s.skey, "Trusted "+s.cfg.ServerLabel()+" ("+ssh.FingerprintSHA256(key)+")")
	s.kick()
	return nil
}

type authFailure struct {
	need *auth.Need
	err  error
}

func (a *authFailure) Error() string { return a.err.Error() }

func (s *server) dial(ctx context.Context) (*ssh.Client, error) {
	return dialSSH(ctx, s.e.opts, s.cfg)
}

func dialSSH(ctx context.Context, opts Options, c config.Connection) (*ssh.Client, error) {
	methods, attempt := opts.Auth.Methods(auth.Request{
		User: c.SSHUser, Host: c.SSHHost, Port: c.SSHPort,
		Method: c.AuthMethod, IdentityFile: c.IdentityFile,
	})
	defer attempt.Close()

	var hostKeyErr error
	baseCB := opts.HostKeys.Callback()
	cfg := &ssh.ClientConfig{
		User: c.SSHUser,
		Auth: methods,
		HostKeyCallback: func(h string, r net.Addr, k ssh.PublicKey) error {
			err := baseCB(h, r, k)
			hostKeyErr = err
			return err
		},
		HostKeyAlgorithms: opts.HostKeys.KnownAlgorithms(c.SSHHost, c.SSHPort),
		Timeout:           opts.DialTimeout,
		ClientVersion:     "SSH-2.0-PipeWrench",
	}
	addr := net.JoinHostPort(c.SSHHost, fmt.Sprint(c.SSHPort))
	d := net.Dialer{Timeout: opts.DialTimeout, KeepAlive: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(opts.DialTimeout + 10*time.Second))
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec // failed handshake
		if hostKeyErr != nil {
			return nil, hostKeyErr
		}
		if auth.IsAuthError(err) || len(methods) == 0 {
			if len(methods) == 0 {
				err = fmt.Errorf("no credentials available: %w", err)
			}
			return nil, &authFailure{need: attempt.Classify(err), err: err}
		}
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(sc, chans, reqs), nil
}

// friendlyDialError turns a network error into a short sentence.
func friendlyDialError(err error, c config.Connection) string {
	host := c.ServerLabel()
	msg := err.Error()
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return fmt.Sprintf("Can't find %s — are you online?", c.SSHHost)
	}
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "connection refused"):
		return fmt.Sprintf("%s refused the connection on port %d", c.SSHHost, c.SSHPort)
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "timed out") ||
		strings.Contains(lower, "no route to host") || strings.Contains(lower, "network is unreachable") ||
		strings.Contains(lower, "host is down"):
		if isPrivateHost(c.SSHHost) {
			return fmt.Sprintf("Can't reach %s. Are you on the VPN?", c.SSHHost)
		}
		return fmt.Sprintf("Can't reach %s", host)
	case strings.HasPrefix(msg, "Lost connection") || strings.Contains(msg, "stopped answering"):
		return msg
	}
	return fmt.Sprintf("Lost connection to %s", host)
}

func isPrivateHost(h string) bool {
	ip := net.ParseIP(h)
	return ip != nil && ip.IsPrivate()
}

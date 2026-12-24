package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/dk253/pipewrench/internal/config"
)

type tunnelRunner struct {
	e   *Engine
	cfg config.Connection
	srv *server

	mu        sync.Mutex
	listeners []net.Listener
	problem   *Problem
	probMsg   string
	degraded  string
	since     time.Time
	active    atomic.Int64
	bytesIn   atomic.Int64
	bytesOut  atomic.Int64
	kickCh    chan struct{}
	cancel    context.CancelFunc
	done      chan struct{}
	connsMu   sync.Mutex
	conns     map[net.Conn]struct{}
}

func newTunnelRunner(e *Engine, c config.Connection, s *server) *tunnelRunner {
	return &tunnelRunner{
		e: e, cfg: c, srv: s, since: time.Now(),
		kickCh: make(chan struct{}, 1), done: make(chan struct{}),
		conns: map[net.Conn]struct{}{},
	}
}

// start runs the listener until Stop; detached from the caller on purpose.
//
//nolint:contextcheck // detached on purpose
func (t *tunnelRunner) start() {
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	t.e.go_(func() {
		defer close(t.done)
		t.run(ctx)
	})
}

func (t *tunnelRunner) stop() {
	t.cancel()
	<-t.done
}

func (t *tunnelRunner) kick() {
	select {
	case t.kickCh <- struct{}{}:
	default:
	}
}

func (t *tunnelRunner) isListening() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.listeners) > 0
}

func (t *tunnelRunner) changed() { t.e.opts.OnChange(t.cfg.ID) }

func (t *tunnelRunner) run(ctx context.Context) {
	defer t.closeAll()
	// Bind first; if the port is busy, re-probe until it frees up.
	for {
		lns, err := t.listen(ctx)
		if err == nil {
			t.mu.Lock()
			t.listeners = lns
			t.problem, t.probMsg = nil, ""
			t.mu.Unlock()
			t.changed()
			break
		}
		t.setProblem(err)
		timer := time.NewTimer(t.e.opts.PortRetry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-t.kickCh:
		case <-timer.C:
		}
		timer.Stop()
	}

	var wg sync.WaitGroup
	t.mu.Lock()
	lns := t.listeners
	t.mu.Unlock()
	for _, ln := range lns {
		wg.Add(1)
		go func(ln net.Listener) {
			defer wg.Done()
			t.acceptLoop(ctx, ln)
		}(ln)
	}
	<-ctx.Done()
	t.closeAll()
	wg.Wait()
}

type portInUseError struct {
	port  int
	owner string
	ours  string
}

func (p *portInUseError) Error() string { return fmt.Sprintf("port %d is in use", p.port) }

func (t *tunnelRunner) setProblem(err error) {
	var pe *portInUseError
	prob := &Problem{Kind: ProblemInvalid}
	msg := err.Error()
	if errors.As(err, &pe) {
		prob = &Problem{Kind: ProblemPortInUse, Port: pe.port, OwnerTunnelID: pe.ours, OwnerName: pe.owner}
		switch {
		case pe.ours != "":
			msg = fmt.Sprintf("Port %d is used by another tunnel", pe.port)
		case pe.owner != "":
			msg = fmt.Sprintf("Port %d is used by %s", pe.port, pe.owner)
		default:
			msg = fmt.Sprintf("Port %d is used by another app", pe.port)
		}
	}
	t.mu.Lock()
	first := t.problem == nil || t.probMsg != msg
	t.problem, t.probMsg = prob, msg
	t.since = time.Now()
	t.mu.Unlock()
	if first {
		t.e.opts.Log(t.cfg.ID, msg)
	}
	t.changed()
}

// listen binds every address for the tunnel, or none. Before binding it
// checks whether anything already answers on the loopback addresses: on
// macOS a wildcard bind can silently coexist with another process's
// 127.0.0.1 listener, and clients would then reach the wrong service.
func (t *tunnelRunner) listen(ctx context.Context) ([]net.Listener, error) {
	port := t.cfg.LocalPort
	if ours := t.e.RunningOnPort(port, t.cfg.ID); ours != "" {
		return nil, &portInUseError{port: port, ours: ours}
	}
	probe := []string{net.JoinHostPort("127.0.0.1", fmt.Sprint(port)), net.JoinHostPort("::1", fmt.Sprint(port))}
	for _, a := range config.BindAddresses(t.cfg.LocalBind, port) {
		h, _, _ := net.SplitHostPort(a)
		if ip := net.ParseIP(h); ip != nil && !ip.IsUnspecified() && !ip.IsLoopback() {
			probe = append(probe, a)
		}
	}
	for _, a := range probe {
		d := net.Dialer{Timeout: 300 * time.Millisecond}
		c, err := d.DialContext(ctx, "tcp", a)
		if err == nil {
			c.Close() //nolint:errcheck,gosec // probe only
			return nil, &portInUseError{port: port, owner: t.e.opts.PortOwner(port)}
		}
	}

	var lns []net.Listener
	var bound int
	for _, a := range config.BindAddresses(t.cfg.LocalBind, port) {
		h, _, _ := net.SplitHostPort(a)
		network := "tcp4"
		if ip := net.ParseIP(h); ip != nil && ip.To4() == nil {
			network = "tcp6"
		}
		var lc net.ListenConfig
		ln, err := lc.Listen(ctx, network, a)
		if err != nil {
			if isAddrInUse(err) {
				for _, l := range lns {
					l.Close() //nolint:errcheck,gosec // rollback
				}
				return nil, &portInUseError{port: port, owner: t.e.opts.PortOwner(port)}
			}
			if network == "tcp6" {
				continue // IPv6 unavailable on this machine: fine
			}
			for _, l := range lns {
				l.Close() //nolint:errcheck,gosec // rollback
			}
			return nil, fmt.Errorf("can't open %s: %w", a, err)
		}
		lns = append(lns, ln)
		bound++
	}
	if bound == 0 {
		return nil, fmt.Errorf("can't open port %d on %s", port, t.cfg.LocalBind)
	}
	return lns, nil
}

func isAddrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || strings.Contains(strings.ToLower(err.Error()), "address already in use") ||
		strings.Contains(err.Error(), "Only one usage of each socket address")
}

func (t *tunnelRunner) closeAll() {
	t.mu.Lock()
	lns := t.listeners
	t.listeners = nil
	t.mu.Unlock()
	for _, l := range lns {
		l.Close() //nolint:errcheck,gosec // shutdown
	}
	t.connsMu.Lock()
	for c := range t.conns {
		c.Close() //nolint:errcheck,gosec // shutdown
	}
	t.connsMu.Unlock()
}

func (t *tunnelRunner) track(c net.Conn, add bool) {
	t.connsMu.Lock()
	if add {
		t.conns[c] = struct{}{}
	} else {
		delete(t.conns, c)
	}
	t.connsMu.Unlock()
}

func (t *tunnelRunner) acceptLoop(ctx context.Context, ln net.Listener) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			t.handle(ctx, c)
		}()
	}
}

func (t *tunnelRunner) handle(ctx context.Context, local net.Conn) {
	t.track(local, true)
	defer t.track(local, false)
	defer local.Close() //nolint:errcheck // done
	// Hold the connection while SSH (re)connects.
	client := t.srv.waitClient(ctx, t.e.opts.HoldTimeout)
	if client == nil {
		return
	}
	remoteAddr := net.JoinHostPort(t.cfg.RemoteHost, fmt.Sprint(t.cfg.RemotePort))
	// Bound the dial: a firewall that silently drops packets would otherwise
	// hold the client for the OS TCP timeout (often over a minute).
	dctx, cancel := context.WithTimeout(ctx, t.e.opts.DialTimeout)
	remote, err := client.DialContext(dctx, "tcp", remoteAddr)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			t.setDegraded(fmt.Sprintf("Connected, but nothing is answering on %s on the server", remoteAddr), err)
		}
		return
	}
	t.setDegraded("", nil)
	t.track(remote, true)
	defer t.track(remote, false)
	defer remote.Close() //nolint:errcheck // done

	t.active.Add(1)
	t.changed()
	defer func() { t.active.Add(-1); t.changed() }()

	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(remote, local)
		t.bytesOut.Add(n)
		closeWrite(remote)
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(local, remote)
		t.bytesIn.Add(n)
		closeWrite(local)
		done <- struct{}{}
	}()
	select {
	case <-done:
		// Give the other direction a moment to drain after a half-close.
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
		}
	case <-ctx.Done():
	}
}

func closeWrite(c net.Conn) {
	type cw interface{ CloseWrite() error }
	if w, ok := c.(cw); ok {
		_ = w.CloseWrite()
		return
	}
	_ = c.Close()
}

func (t *tunnelRunner) setDegraded(msg string, err error) {
	t.mu.Lock()
	changed := t.degraded != msg
	t.degraded = msg
	t.mu.Unlock()
	if changed {
		if msg != "" {
			t.e.opts.Log(t.cfg.ID, msg+" ("+err.Error()+")")
		} else {
			t.e.opts.Log(t.cfg.ID, "Service is answering again")
		}
		t.changed()
	}
}

func (t *tunnelRunner) status() Status {
	t.mu.Lock()
	prob, probMsg, degraded, since := t.problem, t.probMsg, t.degraded, t.since
	t.mu.Unlock()
	ss := t.srv.snapshot()
	st := Status{
		ID: t.cfg.ID, ServerKey: t.srv.key, ServerState: ss.state,
		ActiveConns: int(t.active.Load()), BytesIn: t.bytesIn.Load(), BytesOut: t.bytesOut.Load(),
	}
	switch {
	case prob != nil:
		st.State, st.Message, st.Problem, st.Since = StateProblem, probMsg, prob, since
	case ss.state == StateConnected && degraded != "":
		st.State, st.Message, st.Since = StateDegraded, degraded, ss.since
	case ss.state == StateConnected:
		st.State, st.Message, st.Since = StateConnected, t.cfg.LocalAddress(), ss.since
	default:
		st.State, st.Message, st.Detail, st.Since = ss.state, ss.message, ss.detail, ss.since
		st.Need, st.HostKey, st.Problem = ss.need, ss.hostKey, ss.problem
		if !ss.nextRetry.IsZero() {
			nr := ss.nextRetry
			st.NextRetry = &nr
		}
	}
	if st.HostKey == nil && ss.hostKey != nil {
		st.HostKey = ss.hostKey
	}
	return st
}

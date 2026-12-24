package tunnel

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
	"golang.org/x/crypto/ssh"

	"github.com/dk253/pipewrench/internal/auth"
	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/hostkeys"
	"github.com/dk253/pipewrench/internal/secrets"
)

func TestMain(m *testing.M) {
	secrets.UseMemory()
	goleak.VerifyTestMain(m)
}

// testSSHD is a minimal in-process SSH server that supports password auth,
// keepalive requests and direct-tcpip forwarding.
type testSSHD struct {
	t        *testing.T
	ln       net.Listener
	hostKey  ssh.Signer
	password string
	mu       sync.Mutex
	conns    []net.Conn
	wg       sync.WaitGroup
	dropKA   bool
	// release unblocks channel opens to blackholeHost when the test ends.
	release chan struct{}
}

// blackholeHost makes the test server sit on a direct-tcpip open without
// answering, like a firewall that silently drops packets.
const blackholeHost = "blackhole.invalid"

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func startSSHD(t *testing.T) *testSSHD {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	d := &testSSHD{t: t, ln: ln, hostKey: newSigner(t), password: "s3cret", release: make(chan struct{})}
	d.wg.Add(1)
	go d.serve()
	t.Cleanup(d.Close)
	return d
}

func (d *testSSHD) port() int { return d.ln.Addr().(*net.TCPAddr).Port }

func (d *testSSHD) Close() {
	d.ln.Close()
	close(d.release)
	d.KillConns()
	d.wg.Wait()
}

func (d *testSSHD) KillConns() {
	d.mu.Lock()
	for _, c := range d.conns {
		c.Close()
	}
	d.conns = nil
	d.mu.Unlock()
}

func (d *testSSHD) serve() {
	defer d.wg.Done()
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == d.password {
				return nil, nil
			}
			return nil, fmt.Errorf("bad password")
		},
	}
	cfg.AddHostKey(d.hostKey)
	for {
		c, err := d.ln.Accept()
		if err != nil {
			return
		}
		d.mu.Lock()
		d.conns = append(d.conns, c)
		d.mu.Unlock()
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.handle(c, cfg)
		}()
	}
}

func (d *testSSHD) handle(c net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		c.Close()
		return
	}
	defer sc.Close()
	go func() {
		for r := range reqs {
			d.mu.Lock()
			drop := d.dropKA
			d.mu.Unlock()
			if r.WantReply && !drop {
				_ = r.Reply(true, nil)
			}
		}
	}()
	var wg sync.WaitGroup
	for nc := range chans {
		if nc.ChannelType() != "direct-tcpip" {
			_ = nc.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		var p struct {
			Host  string
			Port  uint32
			OHost string
			OPort uint32
		}
		if err := ssh.Unmarshal(nc.ExtraData(), &p); err != nil {
			_ = nc.Reject(ssh.ConnectionFailed, "bad")
			continue
		}
		if p.Host == blackholeHost {
			d.wg.Add(1)
			go func(nc ssh.NewChannel) {
				defer d.wg.Done()
				<-d.release
				_ = nc.Reject(ssh.ConnectionFailed, "timed out")
			}(nc)
			continue
		}
		target, err := net.Dial("tcp", net.JoinHostPort(p.Host, fmt.Sprint(p.Port)))
		if err != nil {
			_ = nc.Reject(ssh.ConnectionFailed, "connect failed")
			continue
		}
		ch, creqs, err := nc.Accept()
		if err != nil {
			target.Close()
			continue
		}
		go ssh.DiscardRequests(creqs)
		wg.Add(1)
		go func() {
			defer wg.Done()
			go func() { _, _ = io.Copy(target, ch); target.Close() }()
			_, _ = io.Copy(ch, target)
			ch.Close()
		}()
	}
	wg.Wait()
}

func startEcho(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() { defer wg.Done(); _, _ = io.Copy(c, c); c.Close() }()
		}
	}()
	t.Cleanup(func() { ln.Close(); wg.Wait() })
	return ln.Addr().(*net.TCPAddr).Port
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return p
}

type harness struct {
	t      *testing.T
	e      *Engine
	sshd   *testSSHD
	echo   int
	ap     *auth.Provider
	hk     *hostkeys.Store
	conn   config.Connection
	events chan string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	h := &harness{t: t, sshd: startSSHD(t), echo: startEcho(t), events: make(chan string, 1000)}
	h.ap = &auth.Provider{DialAgent: nil}
	h.hk = hostkeys.New(filepath.Join(dir, "known_hosts"), "")
	h.e = New(Options{
		Auth: h.ap, HostKeys: h.hk,
		OnChange: func(id string) {
			select {
			case h.events <- id:
			default:
			}
		},
		Backoff:      []time.Duration{50 * time.Millisecond, 100 * time.Millisecond},
		PortRetry:    100 * time.Millisecond,
		AgentRecheck: 200 * time.Millisecond,
		HoldTimeout:  3 * time.Second,
		DialTimeout:  2 * time.Second,
	})
	t.Cleanup(func() { h.e.StopAll(5 * time.Second) })
	c := config.NewConnection()
	c.Name = "Test"
	c.SSHHost = "127.0.0.1"
	c.SSHPort = h.sshd.port()
	c.SSHUser = "tester"
	c.AuthMethod = config.AuthPassword
	c.LocalBind = "127.0.0.1"
	c.LocalPort = freePort(t)
	c.RemoteHost = "127.0.0.1"
	c.RemotePort = h.echo
	c.KeepAliveSec = 1
	c.KeepAliveMaxMissed = 2
	h.conn = c
	return h
}

func (h *harness) savePassword() {
	_ = h.ap.Provide(secrets.PasswordAccount(h.conn.SSHUser, h.conn.SSHHost, h.conn.SSHPort), h.sshd.password, false)
}

func (h *harness) trustServer() {
	if err := h.hk.Trust(h.conn.SSHHost, h.conn.SSHPort, h.sshd.hostKey.PublicKey()); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) waitState(want State, timeout time.Duration) Status {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := h.e.Status(h.conn.ID)
		if st.State == want {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := h.e.Status(h.conn.ID)
	h.t.Fatalf("state = %s (%s), want %s", st.State, st.Message, want)
	return st
}

func roundTrip(t *testing.T, port int, msg string) {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != msg {
		t.Fatalf("got %q want %q", buf, msg)
	}
}

func TestConnectAndForward(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	h.e.Start(h.conn)
	st := h.waitState(StateConnected, 5*time.Second)
	if st.Message != h.conn.LocalAddress() {
		t.Errorf("message = %q", st.Message)
	}
	roundTrip(t, h.conn.LocalPort, "hello through the pipe")
	h.e.Stop(h.conn.ID)
	if st := h.e.Status(h.conn.ID); st.State != StateOff {
		t.Fatalf("after stop: %s", st.State)
	}
	// Port is released.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", h.conn.LocalPort))
	if err != nil {
		t.Fatalf("port not released: %v", err)
	}
	ln.Close()
}

func TestUnknownHostNeedsYouThenTrust(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.e.Start(h.conn)
	st := h.waitState(StateNeedsYou, 5*time.Second)
	if st.HostKey == nil || st.HostKey.Fingerprint == "" || st.HostKey.Changed {
		t.Fatalf("host key info missing: %+v", st.HostKey)
	}
	if !h.e.IsOn(h.conn.ID) {
		t.Fatal("tunnel must stay on while it needs the user")
	}
	if err := h.e.TrustHostKey(h.conn.ID); err != nil {
		t.Fatal(err)
	}
	h.waitState(StateConnected, 5*time.Second)
}

func TestChangedHostKeyIsProblem(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	if err := h.hk.Trust(h.conn.SSHHost, h.conn.SSHPort, newSigner(t).PublicKey()); err != nil {
		t.Fatal(err)
	}
	h.e.Start(h.conn)
	st := h.waitState(StateProblem, 5*time.Second)
	if st.HostKey == nil || !st.HostKey.Changed || st.HostKey.OldFingerprint == "" {
		t.Fatalf("expected changed host key, got %+v", st.HostKey)
	}
	if st.Problem == nil || st.Problem.Kind != ProblemHostKeyChanged {
		t.Fatalf("problem = %+v", st.Problem)
	}
}

func TestMissingPasswordNeedsYouThenProvide(t *testing.T) {
	h := newHarness(t)
	h.trustServer()
	h.e.Start(h.conn)
	st := h.waitState(StateNeedsYou, 5*time.Second)
	if st.Need == nil || st.Need.Kind != auth.NeedPassword {
		t.Fatalf("need = %+v", st.Need)
	}
	h.savePassword()
	h.e.Kick(h.conn.ID)
	h.waitState(StateConnected, 5*time.Second)
}

func TestWrongPasswordIsKeyRejectedNeedsYou(t *testing.T) {
	h := newHarness(t)
	h.trustServer()
	_ = h.ap.Provide(secrets.PasswordAccount(h.conn.SSHUser, h.conn.SSHHost, h.conn.SSHPort), "nope", false)
	h.e.Start(h.conn)
	st := h.waitState(StateNeedsYou, 5*time.Second)
	if st.Need == nil {
		t.Fatal("expected a need")
	}
}

func TestPortInUseByOtherProcessThenFrees(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	blocker, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", h.conn.LocalPort))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := blocker.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	h.e.Start(h.conn)
	st := h.waitState(StateProblem, 5*time.Second)
	if st.Problem == nil || st.Problem.Kind != ProblemPortInUse || st.Problem.Port != h.conn.LocalPort {
		t.Fatalf("problem = %+v", st.Problem)
	}
	blocker.Close()
	h.waitState(StateConnected, 5*time.Second)
}

func TestWildcardBindRefusedWhenLoopbackTaken(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	h.conn.LocalBind = "*"
	blocker, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", h.conn.LocalPort))
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	go func() {
		for {
			c, err := blocker.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	h.e.Start(h.conn)
	st := h.waitState(StateProblem, 5*time.Second)
	if st.Problem == nil || st.Problem.Kind != ProblemPortInUse {
		t.Fatalf("wildcard bind must not shadow a loopback listener: %+v", st)
	}
}

func TestPortClashBetweenOurTunnels(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	other := h.conn
	other.ID = "other"
	other.Name = "Other"
	h.e.Start(other)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := h.e.Status("other")
		if st.State == StateProblem {
			if st.Problem.OwnerTunnelID != h.conn.ID {
				t.Fatalf("owner = %q", st.Problem.OwnerTunnelID)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("second tunnel state = %s", h.e.Status("other").State)
}

func TestReconnectAfterServerDrop(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	h.sshd.KillConns()
	// Connection held during reconnect: this round trip must succeed.
	roundTrip(t, h.conn.LocalPort, "survives the blip")
	h.waitState(StateConnected, 5*time.Second)
}

func TestKeepaliveTimeoutReconnects(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	h.sshd.mu.Lock()
	h.sshd.dropKA = true
	h.sshd.mu.Unlock()
	h.waitState(StateReconnecting, 10*time.Second)
	h.sshd.mu.Lock()
	h.sshd.dropKA = false
	h.sshd.mu.Unlock()
	h.waitState(StateConnected, 10*time.Second)
}

func TestUnreachableServerRetriesWithoutTurningOff(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.conn.SSHPort = freePort(t) // nothing listening
	h.e.Start(h.conn)
	st := h.waitState(StateReconnecting, 5*time.Second)
	if st.NextRetry == nil {
		t.Fatal("expected a next retry time")
	}
	if !h.e.IsOn(h.conn.ID) {
		t.Fatal("must stay on")
	}
}

func TestRemoteServiceDownIsDegraded(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	h.conn.RemotePort = freePort(t)
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", h.conn.LocalPort))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _ = c.Read(make([]byte, 1))
	c.Close()
	h.waitState(StateDegraded, 5*time.Second)
}

func TestBlackholedRemoteTestFailsFast(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	h.conn.RemoteHost = blackholeHost
	start := time.Now()
	err := h.e.Test(h.conn, 2*time.Second)
	if err == nil {
		t.Fatal("Test succeeded against a black-holed remote")
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("Test took %v; should give up near its 2s timeout", d)
	}
	if !strings.Contains(err.Error(), "nothing answered") {
		t.Errorf("err = %q, want a 'nothing answered' message", err)
	}
}

func TestBlackholedRemoteIsDegraded(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	h.conn.RemoteHost = blackholeHost
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", h.conn.LocalPort))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// DialTimeout is 2s in the harness; the client must be released well
	// before the OS TCP timeout.
	_ = c.SetReadDeadline(time.Now().Add(6 * time.Second))
	start := time.Now()
	_, _ = c.Read(make([]byte, 1))
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("client held %v; dial should time out after ~2s", d)
	}
	h.waitState(StateDegraded, 5*time.Second)
}

func TestSharedServerConnection(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	a := h.conn
	b := h.conn
	b.ID, b.Name, b.LocalPort = "b", "B", freePort(t)
	h.e.Start(a)
	h.e.Start(b)
	h.waitState(StateConnected, 5*time.Second)
	h.e.mu.Lock()
	n := len(h.e.servers)
	h.e.mu.Unlock()
	if n != 1 {
		t.Fatalf("servers = %d, want 1 shared", n)
	}
	roundTrip(t, b.LocalPort, "b works")
	h.e.Stop(a.ID)
	roundTrip(t, b.LocalPort, "b still works after a stops")
}

func TestStartStopNoLeaks(t *testing.T) {
	h := newHarness(t)
	h.savePassword()
	h.trustServer()
	for i := 0; i < 30; i++ {
		h.e.Start(h.conn)
		h.e.Stop(h.conn.ID)
	}
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	h.e.Stop(h.conn.ID)
}

var _ = binary.BigEndian

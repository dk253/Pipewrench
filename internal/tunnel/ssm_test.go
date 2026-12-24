package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dk253/pipewrench/internal/auth"
	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/hostkeys"
)

// fakeSSM is an SSMProvider whose sessions dial the remote directly.
type fakeSSM struct {
	mu       sync.Mutex
	errs     []error // returned by successive Open calls before succeeding
	opens    int
	closes   int
	noMux    bool
	sessions []*fakeSession
}

func (f *fakeSSM) Open(ctx context.Context, c config.Connection) (SSMSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens++
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return nil, err
	}
	s := &fakeSession{f: f, remote: net.JoinHostPort(c.RemoteHost, fmt.Sprint(c.RemotePort)), mux: !f.noMux, done: make(chan struct{})}
	f.sessions = append(f.sessions, s)
	return s, nil
}

func (f *fakeSSM) setErrs(errs ...error) {
	f.mu.Lock()
	f.errs = errs
	f.mu.Unlock()
}

func (f *fakeSSM) counts() (opens, closes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens, f.closes
}

func (f *fakeSSM) last() *fakeSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[len(f.sessions)-1]
}

type fakeSession struct {
	f      *fakeSSM
	remote string
	mux    bool

	mu     sync.Mutex
	open   int
	err    error
	done   chan struct{}
	closed bool
}

func (s *fakeSession) OpenStream(ctx context.Context) (net.Conn, error) {
	s.mu.Lock()
	if !s.mux && s.open > 0 {
		s.mu.Unlock()
		return nil, ErrSSMBusy
	}
	s.open++
	s.mu.Unlock()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", s.remote)
	if err != nil {
		// Like SSM: the stream opens, then closes with nothing.
		a, b := net.Pipe()
		_ = b.Close()
		s.release()
		return a, nil //nolint:nilerr // mimic SSM: the stream opens, then closes empty
	}
	return &countedConn{Conn: c, s: s}, nil
}

func (s *fakeSession) release() {
	s.mu.Lock()
	s.open--
	s.mu.Unlock()
}

type countedConn struct {
	net.Conn
	s    *fakeSession
	once sync.Once
}

func (c *countedConn) Close() error {
	c.once.Do(c.s.release)
	return c.Conn.Close()
}

func (s *fakeSession) Multiplexed() bool     { return s.mux }
func (s *fakeSession) Done() <-chan struct{} { return s.done }
func (s *fakeSession) Target() string        { return "i-0123456789abcdef0" }

func (s *fakeSession) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// end simulates AWS ending the session.
func (s *fakeSession) end(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed, s.err = true, err
		close(s.done)
	}
}

func (s *fakeSession) Close() error {
	s.f.mu.Lock()
	s.f.closes++
	s.f.mu.Unlock()
	s.end(errors.New("closed"))
	return nil
}

type ssmHarness struct {
	*harness
	fake *fakeSSM
}

func newSSMHarness(t *testing.T) *ssmHarness {
	t.Helper()
	h := &harness{t: t, echo: startEcho(t), events: make(chan string, 1000)}
	fake := &fakeSSM{}
	h.e = New(Options{
		Auth:     &auth.Provider{},
		HostKeys: hostkeys.New(filepath.Join(t.TempDir(), "kh"), ""),
		SSM:      fake,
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
	c.Name = "SSM Test"
	c.Transport = config.TransportSSM
	c.SSMTarget = "tag:Name=runner"
	c.AWSProfile = "dev"
	c.LocalBind = "127.0.0.1"
	c.LocalPort = freePort(t)
	c.RemoteHost = "127.0.0.1"
	c.RemotePort = h.echo
	h.conn = c
	return &ssmHarness{harness: h, fake: fake}
}

func (h *ssmHarness) roundTrip() error {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.conn.LocalPort), 2*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("ping\n")); err != nil {
		return err
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c, buf); err != nil {
		return err
	}
	if string(buf) != "ping\n" {
		return fmt.Errorf("got %q", buf)
	}
	return nil
}

func TestSSMConnectAndForward(t *testing.T) {
	h := newSSMHarness(t)
	h.e.Start(h.conn)
	st := h.waitState(StateConnected, 5*time.Second)
	if !strings.HasPrefix(st.ServerKey, "ssm|") {
		t.Errorf("server key %q", st.ServerKey)
	}
	if err := h.roundTrip(); err != nil {
		t.Fatal(err)
	}
}

func TestSSMSignInNeededRecoversWithoutClick(t *testing.T) {
	h := newSSMHarness(t)
	h.fake.setErrs(&SSMError{Kind: SSMNeedSignIn, Message: "Sign in to AWS", Profile: "dev"})
	h.e.Start(h.conn)
	st := h.waitState(StateNeedsYou, 5*time.Second)
	if st.Need == nil || st.Need.Kind != NeedAWSSignIn || st.Need.KeyPath != "dev" {
		t.Fatalf("need = %+v", st.Need)
	}
	// The user signs in elsewhere; the recheck picks it up.
	h.waitState(StateConnected, 5*time.Second)
	if !h.e.IsOn(h.conn.ID) {
		t.Fatal("tunnel turned itself off")
	}
}

func TestSSMDeniedAndAmbiguousAreProblems(t *testing.T) {
	for _, k := range []SSMErrorKind{SSMDenied, SSMAmbiguous} {
		t.Run(string(k), func(t *testing.T) {
			h := newSSMHarness(t)
			h.fake.setErrs(&SSMError{Kind: k, Message: "nope"})
			h.e.Start(h.conn)
			st := h.waitState(StateProblem, 5*time.Second)
			if st.Problem == nil {
				t.Fatal("no problem kind")
			}
			h.waitState(StateConnected, 5*time.Second) // policy fixed → recovers on recheck
		})
	}
}

func TestSSMUnreachableBacksOffThenConnects(t *testing.T) {
	h := newSSMHarness(t)
	h.fake.setErrs(&SSMError{Kind: SSMUnreachable, Message: "runner isn't reachable through AWS right now"},
		errors.New("dial tcp: i/o timeout"))
	h.e.Start(h.conn)
	h.waitState(StateReconnecting, 5*time.Second)
	h.waitState(StateConnected, 5*time.Second)
	if opens, _ := h.fake.counts(); opens != 3 {
		t.Errorf("opens = %d, want 3", opens)
	}
}

func TestSSMSessionEndReconnectsAndHoldsClients(t *testing.T) {
	h := newSSMHarness(t)
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	h.fake.mu.Lock()
	h.fake.errs = []error{&SSMError{Kind: SSMUnreachable, Message: "blip"}}
	h.fake.mu.Unlock()
	h.fake.last().end(errors.New("session idle timeout"))
	// A client arriving during the reconnect is held, then served.
	if err := h.roundTrip(); err != nil {
		t.Fatalf("held connection failed: %v", err)
	}
	if opens, _ := h.fake.counts(); opens < 3 {
		t.Errorf("opens = %d, want a reconnect", opens)
	}
}

func TestSSMWakeForcesNewSession(t *testing.T) {
	h := newSSMHarness(t)
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	h.e.Wake()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if opens, closes := h.fake.counts(); opens >= 2 && closes >= 1 {
			h.waitState(StateConnected, 5*time.Second)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("wake didn't restart the session")
}

func TestSSMOldAgentOneConnectionAtATime(t *testing.T) {
	h := newSSMHarness(t)
	h.fake.noMux = true
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	first, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", h.conn.LocalPort))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	_, _ = first.Write([]byte("x"))
	_ = first.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = first.Read(make([]byte, 1)) // first connection is open and working
	second, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", h.conn.LocalPort))
	if err != nil {
		t.Fatal(err)
	}
	_ = second.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _ = second.Read(make([]byte, 1))
	second.Close()
	st := h.waitState(StateDegraded, 5*time.Second)
	if !strings.Contains(st.Message, "one connection at a time") {
		t.Errorf("message = %q", st.Message)
	}
}

func TestSSMRemoteRefusedIsDegradedThenClears(t *testing.T) {
	h := newSSMHarness(t)
	h.conn.RemotePort = freePort(t) // nothing listening
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	for range 3 {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", h.conn.LocalPort))
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _ = c.Read(make([]byte, 1))
		c.Close()
	}
	st := h.waitState(StateDegraded, 5*time.Second)
	if !strings.Contains(st.Message, "nothing is answering") {
		t.Errorf("message = %q", st.Message)
	}
}

func TestSSMStopClosesSession(t *testing.T) {
	h := newSSMHarness(t)
	h.e.Start(h.conn)
	h.waitState(StateConnected, 5*time.Second)
	h.e.Stop(h.conn.ID)
	if _, closes := h.fake.counts(); closes < 1 {
		t.Fatal("session not closed on stop")
	}
}

// speakFirst is a service that sends a banner before reading (like MySQL).
func speakFirst(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("hello\n"))
			c.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestSSMTest(t *testing.T) {
	h := newSSMHarness(t)

	c := h.conn
	c.RemotePort = speakFirst(t)
	if err := h.e.Test(c, 5*time.Second); err != nil {
		t.Errorf("speak-first: %v", err)
	}

	c.RemotePort = h.echo // echo waits for the client: unconfirmed, not a false green
	var ue *UnconfirmedError
	if err := h.e.Test(c, 5*time.Second); !errors.As(err, &ue) {
		t.Errorf("silent service: err = %v, want UnconfirmedError", err)
	}

	c.RemotePort = freePort(t)
	if err := h.e.Test(c, 5*time.Second); err == nil || errors.As(err, &ue) {
		t.Errorf("refused: err = %v, want a failure", err)
	}

	h.fake.setErrs(&SSMError{Kind: SSMNeedSignIn, Message: "No AWS sign-in for profile dev", Profile: "dev", SSO: true})
	if err := h.e.Test(c, 5*time.Second); err == nil || !strings.Contains(err.Error(), "aws sso login --profile dev") {
		t.Errorf("sign-in: err = %v", err)
	}
	// Not an SSO profile: don't suggest aws sso login.
	h.fake.setErrs(&SSMError{Kind: SSMNeedSignIn, Message: "No AWS sign-in for profile dev", Profile: "dev"})
	if err := h.e.Test(c, 5*time.Second); err == nil || strings.Contains(err.Error(), "sso login") {
		t.Errorf("non-SSO sign-in: err = %v", err)
	}
}

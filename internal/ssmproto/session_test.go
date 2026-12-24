package ssmproto_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"go.uber.org/goleak"

	"github.com/dk253/pipewrench/internal/ssmproto"
	"github.com/dk253/pipewrench/internal/ssmproto/ssmfake"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// echoServer echoes every connection; it's the "remote service".
func echoServer(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer c.Close() //nolint:errcheck // test
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	t.Cleanup(func() { _ = l.Close(); wg.Wait() })
	return l.Addr().String()
}

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

func (l *logs) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func opts(lg *logs) ssmproto.Options {
	return ssmproto.Options{
		AWS: aws.Config{
			Region:      "us-east-2",
			Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", ""),
		},
		Region:             "us-east-2",
		TrustedStreamHosts: []string{"127.0.0.1"},
		Logf:               lg.logf,
		Debug:              true,
		HandshakeTimeout:   5 * time.Second,
	}
}

func start(f *ssmfake.Server) ssmproto.Start {
	return ssmproto.Start{SessionID: f.SessionID, StreamURL: f.StreamURL(), TokenValue: f.Token()}
}

func dial(t *testing.T, f *ssmfake.Server, o ssmproto.Options) *ssmproto.Session {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := ssmproto.Dial(ctx, o, start(f), "i-0123456789abcdef0")
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	return s
}

func echo(t *testing.T, c net.Conn, n int) {
	t.Helper()
	data := make([]byte, n)
	_, _ = rand.Read(data)
	errc := make(chan error, 1)
	go func() { _, err := c.Write(data); errc <- err }()
	got := make([]byte, n)
	_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	_ = c.SetReadDeadline(time.Time{})
	if err := <-errc; err != nil {
		t.Fatalf("write: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("echo mismatch")
	}
}

func waitDone(t *testing.T, s *ssmproto.Session) error {
	t.Helper()
	select {
	case <-s.Done():
		return s.Err()
	case <-time.After(15 * time.Second):
		t.Fatal("session didn't end")
		return nil
	}
}

func TestMultiplexedConcurrentStreams(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoServer(t)})
	defer f.Close()
	lg := &logs{}
	s := dial(t, f, opts(lg))

	if !s.Multiplexed() || s.AgentVersion() != "3.3.0.0" {
		t.Fatalf("mux=%v agent=%q", s.Multiplexed(), s.AgentVersion())
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := s.OpenStream(context.Background())
			if err != nil {
				t.Errorf("OpenStream: %v", err)
				return
			}
			defer c.Close() //nolint:errcheck // test
			echo(t, c, 20_000)
		}()
	}
	wg.Wait()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.Err(), ssmproto.ErrClosed) {
		t.Fatalf("Err = %v", s.Err())
	}
	st := f.Stats()
	if !st.Terminated || st.Streams != 6 || !st.SignedConnection || st.HandshakeClient == "" {
		t.Fatalf("stats = %+v", st)
	}
	if _, err := s.OpenStream(context.Background()); !errors.Is(err, ssmproto.ErrClosed) {
		t.Fatalf("OpenStream after Close = %v", err)
	}
}

func TestBasicForwardingOneAtATime(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoServer(t), AgentVersion: "3.0.100.0"})
	defer f.Close()
	s := dial(t, f, opts(&logs{}))
	defer s.Close() //nolint:errcheck // test

	if s.Multiplexed() {
		t.Fatal("expected basic forwarding")
	}
	c, err := s.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	echo(t, c, 5_000)
	if _, err := s.OpenStream(context.Background()); !errors.Is(err, ssmproto.ErrBusy) {
		t.Fatalf("second OpenStream = %v, want ErrBusy", err)
	}
	_ = c.Close()

	// After the first closes (DisconnectToPort sent), a new one works.
	var c2 net.Conn
	deadline := time.Now().Add(5 * time.Second)
	for {
		c2, err = s.OpenStream(context.Background())
		if err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return f.Stats().Disconnects == 1 })
	echo(t, c2, 3_000)
	_ = c2.Close()
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestIdleTimeoutEndsSession(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoServer(t), IdleAfter: 300 * time.Millisecond})
	defer f.Close()
	s := dial(t, f, opts(&logs{}))
	defer s.Close() //nolint:errcheck // test
	err := waitDone(t, s)
	if !errors.Is(err, ssmproto.ErrIdleTimeout) {
		t.Fatalf("Err = %v, want ErrIdleTimeout", err)
	}
	var cc *ssmproto.ChannelClosedError
	if !errors.As(err, &cc) || cc.Output != ssmfake.IdleOutput {
		t.Fatalf("Err = %#v", err)
	}
}

func TestTerminatedByAWS(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoServer(t)})
	defer f.Close()
	s := dial(t, f, opts(&logs{}))
	defer s.Close() //nolint:errcheck // test
	f.EndSession("Session terminated by an administrator.")
	if err := waitDone(t, s); !errors.Is(err, ssmproto.ErrTerminated) {
		t.Fatalf("Err = %v", err)
	}
}

func TestWebsocketDropWithoutResume(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoServer(t)})
	defer f.Close()
	s := dial(t, f, opts(&logs{}))
	defer s.Close() //nolint:errcheck // test
	f.DropWebsocket()
	if err := waitDone(t, s); !errors.Is(err, ssmproto.ErrConnectionLost) {
		t.Fatalf("Err = %v, want ErrConnectionLost", err)
	}
}

func TestWebsocketDropResumes(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoServer(t)})
	defer f.Close()
	lg := &logs{}
	o := opts(lg)
	var resumes atomic.Int32
	o.Resume = func(context.Context) (string, string, error) {
		resumes.Add(1)
		return f.NewToken(), "", nil
	}
	s := dial(t, f, o)
	defer s.Close() //nolint:errcheck // test

	c, err := s.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck // test
	echo(t, c, 4_000)

	f.DropWebsocket()
	waitFor(t, func() bool { return f.Stats().Connects == 2 })
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("client log:\n%s\nfake: %+v", lg.all(), f.Stats())
		}
	})
	// The same stream keeps working across the resume, and new ones open.
	echo(t, c, 4_000)
	c2, err := s.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	echo(t, c2, 2_000)
	_ = c2.Close()
	if s.Err() != nil || resumes.Load() != 1 {
		t.Fatalf("err=%v resumes=%d", s.Err(), resumes.Load())
	}

	// Tokens and the stream URL never reach the log.
	out := lg.all()
	for _, tok := range f.Stats().Tokens {
		if strings.Contains(out, tok) {
			t.Fatal("token leaked into log")
		}
	}
	if strings.Contains(out, f.StreamURL()) || strings.Contains(out, "fake-token") {
		t.Fatalf("secret leaked into log:\n%s", out)
	}
}

func TestDataInFlightSurvivesResume(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoServer(t)})
	defer f.Close()
	o := opts(&logs{})
	o.Resume = func(context.Context) (string, string, error) { return f.NewToken(), "", nil }
	s := dial(t, f, o)
	defer s.Close() //nolint:errcheck // test
	c, err := s.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck // test
	go func() {
		time.Sleep(5 * time.Millisecond)
		f.DropWebsocket()
	}()
	echo(t, c, 200_000)
	if s.Err() != nil {
		t.Fatal(s.Err())
	}
}

func TestResumeWhenSessionGone(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoServer(t)})
	defer f.Close()
	o := opts(&logs{})
	o.Resume = func(context.Context) (string, string, error) { return "", "", nil }
	s := dial(t, f, o)
	defer s.Close() //nolint:errcheck // test
	f.DropWebsocket()
	if err := waitDone(t, s); !errors.Is(err, ssmproto.ErrTerminated) {
		t.Fatalf("Err = %v", err)
	}
}

func TestRetransmitsLostMessages(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoServer(t), DropAckEvery: 3})
	defer f.Close()
	s := dial(t, f, opts(&logs{}))
	defer s.Close() //nolint:errcheck // test
	c, err := s.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck // test
	echo(t, c, 30_000)
}

func TestRemoteRefused(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: "127.0.0.1:1", RefuseTarget: true})
	defer f.Close()
	o := opts(&logs{})
	var refused atomic.Int32
	o.OnRemoteDialError = func() { refused.Add(1) }
	s := dial(t, f, o)
	defer s.Close() //nolint:errcheck // test
	c, err := s.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck // test
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(make([]byte, 10)); err == nil {
		t.Fatalf("read %d bytes from a refused remote", n)
	}
	waitFor(t, func() bool { return refused.Load() == 1 })
}

func TestBlackholedRemoteSendsNothing(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{BlackholeTarget: true})
	defer f.Close()
	s := dial(t, f, opts(&logs{}))
	defer s.Close() //nolint:errcheck // test
	c, err := s.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close() //nolint:errcheck // test
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, err = c.Read(make([]byte, 10))
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("Read = %v, want timeout", err)
	}
}

func TestRejectsNonPortSession(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{SessionType: "Standard_Stream"})
	defer f.Close()
	_, err := ssmproto.Dial(context.Background(), opts(&logs{}), start(f), "i-0123456789abcdef0")
	if !errors.Is(err, ssmproto.ErrUnsupportedSession) {
		t.Fatalf("Dial = %v", err)
	}
}

func TestNoHandshakeTimesOut(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{NoHandshake: true})
	defer f.Close()
	o := opts(&logs{})
	o.HandshakeTimeout = 300 * time.Millisecond
	_, err := ssmproto.Dial(context.Background(), o, start(f), "i-0123456789abcdef0")
	if !errors.Is(err, ssmproto.ErrUnsupportedSession) {
		t.Fatalf("Dial = %v", err)
	}
}

func TestWrongTokenFails(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{})
	defer f.Close()
	st := start(f)
	st.TokenValue = "not-the-token"
	o := opts(&logs{})
	o.HandshakeTimeout = 30 * time.Second
	_, err := ssmproto.Dial(context.Background(), o, st, "i-0123456789abcdef0")
	if !errors.Is(err, ssmproto.ErrConnectionLost) {
		t.Fatalf("Dial = %v, want ErrConnectionLost", err)
	}
	if f.Stats().RejectedTokens != 1 {
		t.Fatalf("stats = %+v", f.Stats())
	}
}

func TestRejectsUntrustedStreamURL(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{})
	defer f.Close()
	o := opts(&logs{})
	o.TrustedStreamHosts = nil
	if _, err := ssmproto.Dial(context.Background(), o, start(f), "i-0123456789abcdef0"); err == nil ||
		!strings.Contains(err.Error(), "not a recognized AWS stream endpoint") {
		t.Fatalf("Dial = %v", err)
	}
	// A real AWS-shaped URL passes validation (then fails to connect, offline).
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := ssmproto.Dial(ctx, o, ssmproto.Start{
		SessionID: "s", TokenValue: "t",
		StreamURL: "wss://ssmmessages.us-east-2.amazonaws.com/v1/data-channel/s?role=publish_subscribe",
	}, "i-0123456789abcdef0")
	if err == nil || strings.Contains(err.Error(), "not a recognized") {
		t.Fatalf("Dial = %v", err)
	}
}

package awsx

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"github.com/dk253/pipewrench/internal/ssmproto/ssmfake"
)

// fakeSSMAPI hands out the fake agent's stream URL and token.
type fakeSSMAPI struct {
	f          *ssmfake.Server
	mu         sync.Mutex
	started    []*ssm.StartSessionInput
	terminated int
	resumed    int
}

func (a *fakeSSMAPI) StartSession(_ context.Context, in *ssm.StartSessionInput, _ ...func(*ssm.Options)) (*ssm.StartSessionOutput, error) {
	a.mu.Lock()
	a.started = append(a.started, in)
	a.mu.Unlock()
	return &ssm.StartSessionOutput{
		SessionId: aws.String(a.f.SessionID), StreamUrl: aws.String(a.f.StreamURL()), TokenValue: aws.String(a.f.Token()),
	}, nil
}

func (a *fakeSSMAPI) TerminateSession(context.Context, *ssm.TerminateSessionInput, ...func(*ssm.Options)) (*ssm.TerminateSessionOutput, error) {
	a.mu.Lock()
	a.terminated++
	a.mu.Unlock()
	return &ssm.TerminateSessionOutput{}, nil
}

func (a *fakeSSMAPI) ResumeSession(context.Context, *ssm.ResumeSessionInput, ...func(*ssm.Options)) (*ssm.ResumeSessionOutput, error) {
	a.mu.Lock()
	a.resumed++
	a.mu.Unlock()
	return &ssm.ResumeSessionOutput{
		SessionId: aws.String(a.f.SessionID), StreamUrl: aws.String(a.f.StreamURL()), TokenValue: aws.String(a.f.NewToken()),
	}, nil
}

func echoListener(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
		}
	}()
	return ln.Addr().String()
}

func roundTrip(t *testing.T, c net.Conn, msg string) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != msg {
		t.Fatalf("echo = %q", got)
	}
}

// Provider.Open drives the real protocol client against the fake agent:
// StartSession parameters, streams, resume after a websocket drop, and
// TerminateSession on close, with no secrets in the log.
func TestOpenEndToEnd(t *testing.T) {
	f := ssmfake.New(ssmfake.Options{Target: echoListener(t)})
	defer f.Close()
	api := &fakeSSMAPI{f: f}
	var logMu sync.Mutex
	var logs []string
	p := &Provider{
		Log: func(_, msg string) { logMu.Lock(); logs = append(logs, msg); logMu.Unlock() },
		LoadConfig: func(context.Context, string, string) (aws.Config, error) {
			return aws.Config{Region: "us-east-2", Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", "")}, nil
		},
		NewSSM:             func(aws.Config) SSMAPI { return api },
		TrustedStreamHosts: []string{"127.0.0.1"},
	}
	c := ssmConn()
	c.SSMTarget = "i-0123456789abcdef0"

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := p.Open(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	in := api.started[0]
	if aws.ToString(in.Target) != c.SSMTarget || aws.ToString(in.DocumentName) != PortForwardDocument ||
		in.Parameters["host"][0] != c.RemoteHost || in.Parameters["portNumber"][0] != "3306" {
		t.Errorf("StartSession input: %+v", in)
	}
	if !strings.Contains(s.Target(), c.SSMTarget) {
		t.Errorf("Target() = %q", s.Target())
	}

	conn, err := s.OpenStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, conn, "hello")

	f.DropWebsocket()
	conn2, err := s.OpenStream(ctx)
	if err != nil {
		t.Fatalf("stream after websocket drop: %v", err)
	}
	roundTrip(t, conn2, "again")
	_ = conn.Close()
	_ = conn2.Close()
	api.mu.Lock()
	resumed := api.resumed
	api.mu.Unlock()
	if resumed == 0 {
		t.Error("expected ResumeSession after the websocket dropped")
	}

	if err := s.Close(); err != nil {
		t.Logf("close: %v", err)
	}
	api.mu.Lock()
	if api.terminated != 1 {
		t.Errorf("TerminateSession calls = %d, want 1", api.terminated)
	}
	api.mu.Unlock()
	logMu.Lock()
	defer logMu.Unlock()
	for _, l := range logs {
		if strings.Contains(l, f.Token()) || strings.Contains(l, "AKIDEXAMPLE") {
			t.Errorf("secret in log: %s", l)
		}
	}
}

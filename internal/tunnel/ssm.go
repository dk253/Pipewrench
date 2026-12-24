package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/dk253/pipewrench/internal/auth"
	"github.com/dk253/pipewrench/internal/config"
)

// SSMProvider is how the engine reaches AWS Session Manager. internal/awsx
// implements it; tests use a fake. Errors should be *SSMError so the engine
// can classify them; anything else is treated as transient.
type SSMProvider interface {
	// Open signs in, resolves the target, starts a port-forwarding session
	// to c.RemoteHost:c.RemotePort and completes the data-channel handshake.
	Open(ctx context.Context, c config.Connection) (SSMSession, error)
}

// SSMSession is one live AWS Session Manager port-forwarding session.
type SSMSession interface {
	// OpenStream opens one TCP connection to the remote service.
	OpenStream(ctx context.Context) (net.Conn, error)
	// Multiplexed reports whether the target's agent allows many
	// connections at once (SSM Agent >= 3.0.196.0).
	Multiplexed() bool
	// Done is closed when the session ends; Err says why.
	Done() <-chan struct{}
	Err() error
	// Close ends the session at AWS (best effort) and closes the channel.
	Close() error
	// Target is the resolved instance ID, for the activity log.
	Target() string
}

// SSMErrorKind classifies AWS failures (SSM-PLAN.md §4.4).
type SSMErrorKind string

// SSM failure kinds.
const (
	SSMNeedSignIn  SSMErrorKind = "signIn"      // no credentials, expired SSO token, unknown profile
	SSMNeedMFA     SSMErrorKind = "mfa"         // profile needs an MFA code
	SSMDenied      SSMErrorKind = "denied"      // IAM said no
	SSMAmbiguous   SSMErrorKind = "ambiguous"   // tag matches more than one running instance
	SSMUnreachable SSMErrorKind = "unreachable" // target offline/stopped, no match, network, throttling
	SSMNoRegion    SSMErrorKind = "noRegion"    // no region on the tunnel or the profile
	SSMNoProfile   SSMErrorKind = "noProfile"   // the named profile isn't in the AWS config
)

// SSMError is a classified AWS failure.
type SSMError struct {
	Kind    SSMErrorKind
	Message string // user-facing sentence
	Profile string // for sign-in fixes
	SSO     bool   // the profile signs in with AWS SSO (so "Sign in to AWS" can fix it)
	Err     error
}

func (e *SSMError) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *SSMError) Unwrap() error { return e.Err }

// ErrSSMBusy is returned by OpenStream when the agent can't multiplex and a
// connection is already open.
var ErrSSMBusy = errors.New("the target's SSM Agent allows only one connection at a time")

// Needs and problems specific to AWS.
const (
	NeedAWSSignIn  = "awsSignIn"
	NeedAWSMFA     = "awsMFA"
	NeedAWSRegion  = "awsRegion"
	NeedAWSProfile = "awsProfile"

	ProblemAWSDenied    = "awsDenied"
	ProblemSSMAmbiguous = "ssmAmbiguous"
)

// SSO login command users can copy.
func ssoLoginCommand(profile string) string {
	if profile == "" {
		return "aws sso login"
	}
	return "aws sso login --profile " + profile
}

// ssmSession is the upstream for one SSM tunnel. Unlike SSH there's no
// pooling: a session carries exactly one remote host:port.
type ssmSession struct {
	e    *Engine
	skey string
	cfg  config.Connection

	mu        sync.Mutex
	refs      map[string]bool
	sess      SSMSession
	state     State
	message   string
	detail    string
	since     time.Time
	nextRetry time.Time
	need      *auth.Need
	problem   *Problem
	ready     chan struct{}
	kickCh    chan struct{}
	forceCh   chan string
	cancel    context.CancelFunc
	done      chan struct{}
}

var _ upstream = (*ssmSession)(nil)

func newSSMSession(e *Engine, key string, c config.Connection) *ssmSession {
	return &ssmSession{
		e: e, skey: key, cfg: c, refs: map[string]bool{},
		state: StateConnecting, message: "Connecting through AWS…", since: time.Now(),
		ready:   make(chan struct{}),
		kickCh:  make(chan struct{}, 1),
		forceCh: make(chan string, 1),
		done:    make(chan struct{}),
	}
}

func (s *ssmSession) key() string { return s.skey }

func (s *ssmSession) addRef(id string) {
	s.mu.Lock()
	s.refs[id] = true
	s.mu.Unlock()
}

func (s *ssmSession) release() (last bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.refs {
		if _, ok := s.e.tunnels[id]; !ok {
			delete(s.refs, id)
		}
	}
	return len(s.refs) == 0
}

//nolint:contextcheck // detached on purpose: lives as long as the tunnel
func (s *ssmSession) start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.e.go_(func() {
		defer close(s.done)
		s.run(ctx)
	})
}

func (s *ssmSession) stop() {
	if s.cancel != nil {
		s.cancel()
	}
	<-s.done
}

func (s *ssmSession) kick() {
	select {
	case s.kickCh <- struct{}{}:
	default:
	}
}

func (s *ssmSession) forceReconnect(reason string) {
	select {
	case s.forceCh <- reason:
	default:
	}
	s.kick()
}

// networkChanged: a live session has its own reconnect logic, so only a dead
// one is retried now.
func (s *ssmSession) networkChanged() { s.kick() }

func (s *ssmSession) trustPending() error {
	return errors.New("AWS Session Manager tunnels have no server identity to trust")
}

func (s *ssmSession) snapshot() serverSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return serverSnapshot{s.state, s.message, s.detail, s.since, s.nextRetry, s.need, nil, s.problem}
}

func (s *ssmSession) set(state State, msg, detail string, mut func()) {
	s.mu.Lock()
	changed := s.state != state || s.message != msg
	if s.state != state {
		s.since = time.Now()
	}
	s.state, s.message, s.detail = state, msg, detail
	s.need, s.problem, s.nextRetry = nil, nil, time.Time{}
	if mut != nil {
		mut()
	}
	s.mu.Unlock()
	if changed {
		s.e.logServer(s.skey, msg)
	}
	s.e.notifyServer(s.skey)
}

func (s *ssmSession) logf(format string, args ...any) {
	s.e.logServer(s.skey, fmt.Sprintf(format, args...))
}

func (s *ssmSession) dialRemote(ctx context.Context, hold, timeout time.Duration, _ string, _ int) (net.Conn, error) {
	deadline := time.NewTimer(hold)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		sess, ready := s.sess, s.ready
		s.mu.Unlock()
		if sess != nil {
			dctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			return sess.OpenStream(dctx)
		}
		select {
		case <-ready:
		case <-deadline.C:
			return nil, errUpstreamNotReady
		case <-ctx.Done():
			return nil, errUpstreamNotReady
		}
	}
}

func (s *ssmSession) run(ctx context.Context) {
	attempt := 0
	for ctx.Err() == nil {
		s.set(StateConnecting, "Connecting through AWS…", "", nil)
		if s.e.opts.SSM == nil {
			s.set(StateProblem, "AWS Session Manager isn't available in this build", "", func() {
				s.problem = &Problem{Kind: ProblemAWSDenied}
			})
			s.waitKick(ctx, 0)
			continue
		}
		sess, err := s.e.opts.SSM.Open(ctx, s.cfg)
		if ctx.Err() != nil {
			if sess != nil {
				_ = sess.Close()
			}
			return
		}
		if err == nil {
			attempt = s.serve(ctx, sess, attempt)
			continue
		}
		wait := s.classify(err, attempt)
		attempt++
		s.waitKick(ctx, wait)
	}
}

// serve runs one connected session until it ends; it returns the next
// backoff attempt number.
func (s *ssmSession) serve(ctx context.Context, sess SSMSession, attempt int) int {
	connectedAt := time.Now()
	s.mu.Lock()
	s.sess = sess
	close(s.ready)
	s.mu.Unlock()
	msg := "Connected through AWS to " + s.cfg.ServerLabel()
	if !sess.Multiplexed() {
		s.logf("%s's SSM Agent is old: only one connection at a time will work. Updating the agent fixes this.", s.cfg.ServerLabel())
	}
	s.set(StateConnected, msg, sess.Target(), nil)

	var reason string
	select {
	case <-ctx.Done():
	case <-sess.Done():
		reason = endReason(sess.Err())
	case r := <-s.forceCh:
		reason = r
	}
	s.mu.Lock()
	s.sess = nil
	s.ready = make(chan struct{})
	s.mu.Unlock()
	_ = sess.Close() // terminates at AWS; also fine if it already ended
	if ctx.Err() != nil {
		return attempt
	}
	// Sessions end routinely (idle timeout, max duration). If it lasted a
	// while, reconnect straight away so new connections barely notice.
	if time.Since(connectedAt) > 60*time.Second {
		s.logf("%s; reconnecting. Apps holding old connections will reconnect.", reason)
		return 0
	}
	d := s.backoff(attempt)
	next := time.Now().Add(d)
	s.set(StateReconnecting, reason, "", func() { s.nextRetry = next })
	s.waitKick(ctx, d)
	return attempt + 1
}

func endReason(err error) string {
	if err == nil {
		return "AWS ended the session"
	}
	m := err.Error()
	switch {
	case strings.Contains(strings.ToLower(m), "idle"):
		return "AWS ended the idle session"
	case strings.Contains(strings.ToLower(m), "duration") || strings.Contains(strings.ToLower(m), "time limit"):
		return "AWS session reached its time limit"
	}
	return "Lost the AWS session (" + m + ")"
}

// classify updates state for a failed attempt and returns how long to wait.
func (s *ssmSession) classify(err error, attempt int) time.Duration {
	var se *SSMError
	if !errors.As(err, &se) {
		se = &SSMError{Kind: SSMUnreachable, Message: "Can't reach AWS right now", Err: err}
	}
	recheck := s.e.opts.AgentRecheck // 30s in production
	switch se.Kind {
	case SSMNeedSignIn:
		s.set(StateNeedsYou, se.Message, err.Error(), func() {
			s.need = &auth.Need{Kind: NeedAWSSignIn, KeyPath: se.Profile, Message: se.Message}
		})
		return recheck
	case SSMNeedMFA:
		s.set(StateNeedsYou, se.Message, err.Error(), func() {
			s.need = &auth.Need{Kind: NeedAWSMFA, KeyPath: se.Profile, Message: se.Message}
		})
		return recheck
	case SSMNoRegion:
		s.set(StateNeedsYou, se.Message, err.Error(), func() {
			s.need = &auth.Need{Kind: NeedAWSRegion, KeyPath: se.Profile, Message: se.Message}
		})
		return recheck
	case SSMNoProfile:
		s.set(StateNeedsYou, se.Message, err.Error(), func() {
			s.need = &auth.Need{Kind: NeedAWSProfile, KeyPath: se.Profile, Message: se.Message}
		})
		return recheck
	case SSMDenied:
		s.set(StateProblem, se.Message, err.Error(), func() { s.problem = &Problem{Kind: ProblemAWSDenied} })
		return 2 * recheck
	case SSMAmbiguous:
		s.set(StateProblem, se.Message, err.Error(), func() { s.problem = &Problem{Kind: ProblemSSMAmbiguous} })
		return 2 * recheck
	}
	d := s.backoff(attempt)
	next := time.Now().Add(d)
	s.set(StateReconnecting, se.Message, err.Error(), func() { s.nextRetry = next })
	return d
}

func (s *ssmSession) backoff(attempt int) time.Duration {
	return (&server{e: s.e}).backoff(attempt)
}

func (s *ssmSession) waitKick(ctx context.Context, d time.Duration) {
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

// testSSM checks an SSM tunnel end to end without opening the local port.
// A speak-first service sending bytes confirms it; silence for 2s is
// reported as unconfirmed rather than a false green (SSM-REVIEW R2).
func (e *Engine) testSSM(ctx context.Context, c config.Connection) error {
	if e.opts.SSM == nil {
		return errors.New("AWS Session Manager isn't available in this build")
	}
	sess, err := e.opts.SSM.Open(ctx, c)
	if err != nil {
		var se *SSMError
		if errors.As(err, &se) {
			if se.Kind == SSMNeedSignIn && se.SSO {
				return fmt.Errorf("%s (run %s, or use Sign in to AWS in PipeWrench)", se.Message, ssoLoginCommand(se.Profile))
			}
			return errors.New(se.Message)
		}
		return fmt.Errorf("can't reach AWS: %w", err)
	}
	defer sess.Close() //nolint:errcheck // test session
	remote := net.JoinHostPort(c.RemoteHost, fmt.Sprint(c.RemotePort))
	conn, err := sess.OpenStream(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("connected through AWS to %s, but nothing answered on %s before the test timed out (a firewall may be dropping the connection)", c.ServerLabel(), remote)
		}
		return fmt.Errorf("connected through AWS to %s, but nothing is answering on %s", c.ServerLabel(), remote)
	}
	defer conn.Close() //nolint:errcheck // test connection
	wait := 2 * time.Second
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait {
		wait = time.Until(dl)
	}
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	n, rerr := conn.Read(make([]byte, 1))
	switch {
	case n > 0:
		return nil
	case isTimeout(rerr):
		return &UnconfirmedError{Msg: fmt.Sprintf("connected through AWS to %s; couldn't confirm anything is answering on %s (services that wait for the client to speak first look like this)", c.ServerLabel(), remote)}
	default:
		return fmt.Errorf("connected through AWS to %s, but %s closed the connection straight away (nothing is listening there, or a firewall refused it)", c.ServerLabel(), remote)
	}
}

// UnconfirmedError means the path works but the remote service didn't speak.
// Callers should report it as a pass with a caveat.
type UnconfirmedError struct{ Msg string }

func (e *UnconfirmedError) Error() string { return e.Msg }

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

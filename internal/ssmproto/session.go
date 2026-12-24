// Package ssmproto is an in-process AWS Session Manager port-forwarding
// client. It speaks the same data-channel protocol as AWS's
// session-manager-plugin (whose protocol code is vendored under internal/),
// so PipeWrench needs no plugin binary and never puts a session token on a
// command line.
//
// The caller calls ssm.StartSession itself (document
// AWS-StartPortForwardingSessionToRemoteHost), passes the result to Dial, and
// gets a Session that opens one remote TCP connection per OpenStream. The
// caller also calls ssm.TerminateSession after Close.
//
// The session layer here is a PipeWrench re-implementation of the plugin's
// sessionmanagerplugin/session and portsession packages (which exit the
// process, print to stdout and use package globals). The wire behaviour (open
// data channel, handshake incl. KMS, sequence numbers, acknowledgements,
// retransmission, smux multiplexing or basic forwarding, flags, resume) is
// the plugin's. See UPSTREAM.md.
package ssmproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/xtaci/smux"

	"github.com/dk253/pipewrench/internal/ssmproto/internal/communicator"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/config"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/datachannel"
	plog "github.com/dk253/pipewrench/internal/ssmproto/internal/log"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/message"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/streamurl"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/uuid"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/version"
)

// Why a session ended. Session.Err wraps one of these.
var (
	// ErrClosed: the caller called Close.
	ErrClosed = errors.New("ssm session closed")
	// ErrIdleTimeout: AWS ended the session because it was idle.
	ErrIdleTimeout = errors.New("AWS ended the idle session")
	// ErrMaxDuration: AWS ended the session at its maximum duration.
	ErrMaxDuration = errors.New("AWS ended the session at its time limit")
	// ErrTerminated: the session was terminated (TerminateSession, or it no longer exists).
	ErrTerminated = errors.New("AWS terminated the session")
	// ErrChannelClosed: AWS closed the channel for a reason the protocol didn't say.
	ErrChannelClosed = errors.New("AWS closed the session")
	// ErrConnectionLost: the websocket dropped and couldn't be resumed.
	ErrConnectionLost = errors.New("lost the connection to AWS")
	// ErrStreamTimeout: the agent stopped acknowledging data (upstream's 5-minute resend limit).
	ErrStreamTimeout = errors.New("the target stopped responding")
	// ErrUnsupportedSession: the agent didn't start a local port-forwarding session.
	ErrUnsupportedSession = errors.New("the target didn't start a port-forwarding session")
	// ErrBusy: basic (non-multiplexed) forwarding carries one connection at a time.
	ErrBusy = errors.New("this target's SSM Agent only supports one connection at a time")
)

// Options configures Dial.
type Options struct {
	// AWS supplies credentials for signing the data-channel websocket (as the
	// plugin does) and for KMS when the agent requests session encryption.
	AWS aws.Config
	// Region of the session (required; used to validate the stream URL and to sign).
	Region string
	// SSMEndpoint is a custom SSM endpoint, if one was used for StartSession.
	SSMEndpoint string
	// Logf receives log lines (session token and stream URL are redacted). Nil discards.
	Logf func(format string, args ...any)
	// Debug includes the protocol's debug lines in Logf.
	Debug bool
	// Resume is called when the websocket drops, like the plugin's ResumeSession
	// call. It returns a fresh token (and optionally a new stream URL). An empty
	// token means the session no longer exists. Nil: a drop ends the session.
	Resume func(ctx context.Context) (token, streamURL string, err error)
	// OnRemoteDialError is called when the agent reports it couldn't connect
	// to the remote host:port (the ConnectToPortError flag).
	OnRemoteDialError func()
	// HandshakeTimeout bounds the wait for the agent's handshake (default 20s).
	HandshakeTimeout time.Duration
	// TrustedStreamHosts are extra stream URL hosts to accept (tests, private
	// endpoints). Same as the plugin's AWS_SSM_PLUGIN_ADDITIONAL_STREAM_HOSTS.
	TrustedStreamHosts []string
}

// Start is the part of ssm.StartSessionOutput Dial needs.
type Start struct {
	SessionID, StreamURL, TokenValue string
}

// Session is an open port-forwarding session.
type Session struct {
	opts   Options
	log    *plog.Func
	dc     *datachannel.DataChannel
	ws     *communicator.WebSocketChannel
	st     Start
	target string

	agentVersion string
	mux          bool

	// mux mode
	smuxSess *smux.Session
	mgsSide  net.Conn // the datachannel end of the pipe carrying smux

	// basic mode
	basicMu sync.Mutex
	basic   *bufConn

	streamReady chan struct{} // closed once streams can be carried
	handshaked  atomic.Bool   // set before streamReady; read on the reader goroutine

	endOnce  sync.Once
	done     chan struct{}
	err      error
	tornDown chan struct{}
	wg       sync.WaitGroup
	closeMu  sync.Mutex
	resuming sync.Mutex
}

// Dial opens the data channel for a started session, completes the
// handshake, and returns a Session ready for OpenStream.
func Dial(ctx context.Context, opts Options, st Start, target string) (*Session, error) {
	if opts.HandshakeTimeout == 0 {
		opts.HandshakeTimeout = 20 * time.Second
	}
	lg := plog.New(opts.Logf, opts.Debug)
	lg.AddSecret(st.TokenValue)
	lg.AddSecret(st.StreamURL)
	if st.SessionID == "" || st.StreamURL == "" {
		return nil, errors.New("StartSession response is missing SessionId or StreamUrl")
	}
	// Validate only runs the SDK's local endpoint rules (no I/O), so it takes no context.
	if err := streamurl.Validate(st.StreamURL, opts.Region, opts.SSMEndpoint, opts.TrustedStreamHosts); err != nil { //nolint:contextcheck // no I/O
		return nil, errors.New(lg.Redact(err.Error()))
	}

	s := &Session{
		opts:        opts,
		log:         lg,
		st:          st,
		target:      target,
		streamReady: make(chan struct{}),
		done:        make(chan struct{}),
		tornDown:    make(chan struct{}),
	}

	signer, creds := s.signing(ctx)

	s.dc = &datachannel.DataChannel{}
	s.dc.Initialize(lg, uuid.NewV4().String(), st.SessionID, target, false)
	s.dc.AWSConfig = opts.AWS
	s.ws = &communicator.WebSocketChannel{}
	s.dc.SetWsChannel(s.ws)
	s.dc.SetWebsocket(lg, st.StreamURL, st.TokenValue, opts.Region, signer, creds)
	s.ws.SetOnMessage(s.onMessage)
	s.ws.SetOnError(s.onWSError)
	s.dc.RegisterOutputStreamHandler(s.processStreamMessage, true)

	if err := s.dc.OpenContext(ctx, lg); err != nil {
		s.dc.Shutdown()
		_ = s.ws.Close(lg)
		s.ws.Wait()
		return nil, fmt.Errorf("couldn't open the session's data channel: %s", lg.Redact(err.Error()))
	}

	// Scheduler for resending of data, and the plugin's resend-timeout watcher.
	_ = s.dc.ResendStreamDataMessageScheduler(lg)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-s.dc.IsStreamMessageResendTimeout():
			_ = s.log.Errorf("Ending session: the stream data was not acknowledged before timeout.")
			s.end(ErrStreamTimeout)
		case <-s.done:
		}
	}()

	if err := s.awaitHandshake(ctx); err != nil {
		s.end(err)
		<-s.tornDown
		return nil, err
	}
	return s, nil
}

func (s *Session) signing(ctx context.Context) (*v4.Signer, aws.Credentials) {
	presigned, err := communicator.IsPresignedURL(s.st.StreamURL)
	if err != nil || presigned || s.opts.AWS.Credentials == nil {
		return nil, aws.Credentials{}
	}
	creds, err := s.opts.AWS.Credentials.Retrieve(ctx)
	if err != nil {
		s.log.Debugf("Failed to get credential for sign: %v", err)
		return nil, aws.Credentials{}
	}
	return v4.NewSigner(), creds
}

// awaitHandshake waits for the session type (set by the handshake) and
// prepares port forwarding, like the plugin's Execute + PortSession.Initialize.
func (s *Session) awaitHandshake(ctx context.Context) error {
	t := time.NewTimer(s.opts.HandshakeTimeout)
	defer t.Stop()
	var ok bool
	select {
	case ok = <-s.dc.IsSessionTypeSet():
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return fmt.Errorf("%w: no handshake from the target's SSM Agent", ErrUnsupportedSession)
	case <-s.done:
		return s.err
	}
	if !ok {
		return fmt.Errorf("%w: the SSM Agent is too old to report a session type", ErrUnsupportedSession)
	}
	if err := validatePortSession(s.dc.GetSessionType(), s.dc.GetSessionProperties()); err != nil {
		return err
	}
	s.agentVersion = s.dc.GetAgentVersion()
	s.mux = version.DoesAgentSupportTCPMultiplexing(s.log, s.agentVersion)

	if s.mux {
		cliSide, mgsSide := net.Pipe()
		cfg := smux.DefaultConfig()
		if version.DoesAgentSupportDisableSmuxKeepAlive(s.log, s.agentVersion) {
			// Disable smux KeepAlive or else it breaks Session Manager idle timeout.
			cfg.KeepAliveDisabled = true
		}
		sess, err := smux.Client(cliSide, cfg)
		if err != nil {
			_ = cliSide.Close()
			_ = mgsSide.Close()
			return err
		}
		s.smuxSess, s.mgsSide = sess, mgsSide
		s.wg.Add(1)
		go s.transferDataToServer(mgsSide)
	}
	s.handshaked.Store(true)
	close(s.streamReady)
	s.log.Debugf("Connected to %s (agent %s, multiplexed=%v)", s.target, s.agentVersion, s.mux)
	return nil
}

type portProperties struct {
	Type                string `json:"type"`
	LocalConnectionType string `json:"localConnectionType"`
}

func validatePortSession(sessionType string, props any) error {
	if sessionType != config.PortPluginName {
		return fmt.Errorf("%w: got a %q session", ErrUnsupportedSession, sessionType)
	}
	b, err := json.Marshal(props)
	if err != nil {
		return fmt.Errorf("%w: unreadable session properties", ErrUnsupportedSession)
	}
	var p portProperties
	if err := json.Unmarshal(b, &p); err != nil {
		return fmt.Errorf("%w: unreadable session properties", ErrUnsupportedSession)
	}
	if p.Type != "LocalPortForwarding" {
		return fmt.Errorf("%w: session type %q isn't local port forwarding", ErrUnsupportedSession, p.Type)
	}
	if p.LocalConnectionType == "unix" {
		return fmt.Errorf("%w: the target asked for a Unix-socket listener", ErrUnsupportedSession)
	}
	return nil
}

// Multiplexed reports whether many connections can share the session.
func (s *Session) Multiplexed() bool { return s.mux }

// AgentVersion is the target's SSM Agent version from the handshake.
func (s *Session) AgentVersion() string { return s.agentVersion }

// SessionID returns the session's ID.
func (s *Session) SessionID() string { return s.st.SessionID }

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err reports why the session ended (nil while it's open).
func (s *Session) Err() error {
	select {
	case <-s.done:
		return s.err
	default:
		return nil
	}
}

// OpenStream opens one TCP connection to the remote service through the
// session. Safe for concurrent use. In basic (non-multiplexed) mode only one
// connection can be open at a time; a second returns ErrBusy.
func (s *Session) OpenStream(ctx context.Context) (net.Conn, error) {
	select {
	case <-s.done:
		return nil, s.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.streamReady:
	}
	if s.mux {
		st, err := s.smuxSess.OpenStream()
		if err != nil {
			if e := s.Err(); e != nil {
				return nil, e
			}
			return nil, err
		}
		return st, nil
	}
	return s.openBasic()
}

// Close sends the plugin's TerminateSession flag, closes the data channel and
// waits for all goroutines. The caller should also call ssm.TerminateSession.
func (s *Session) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	select {
	case <-s.done:
	default:
		if s.mux || version.DoesAgentSupportTerminateSessionFlag(s.log, s.agentVersion) {
			if err := s.dc.SendFlag(s.log, message.TerminateSession); err != nil {
				s.log.Debugf("Failed to send TerminateSession flag: %v", err)
			}
		}
		s.end(ErrClosed)
	}
	<-s.tornDown
	return nil
}

// end records why the session ended and tears it down in the background (it
// may be called from the websocket reader, which teardown waits for).
func (s *Session) end(err error) {
	s.endOnce.Do(func() {
		s.err = err
		close(s.done)
		go s.teardown()
	})
}

func (s *Session) teardown() {
	s.dc.Shutdown()
	_ = s.dc.Close(s.log)
	if s.smuxSess != nil {
		_ = s.smuxSess.Close()
	}
	if s.mgsSide != nil {
		_ = s.mgsSide.Close()
	}
	s.basicMu.Lock()
	if s.basic != nil {
		_ = s.basic.Close()
	}
	s.basicMu.Unlock()
	s.resuming.Lock()     // let an in-flight resume finish (it re-checks done)
	_ = s.dc.Close(s.log) // in case it reopened the websocket meanwhile
	s.resuming.Unlock()
	s.ws.Wait()
	s.wg.Wait()
	close(s.tornDown)
}

// onMessage is the websocket message handler (PortSession.Initialize's).
func (s *Session) onMessage(input []byte) {
	if s.handshaked.Load() && s.streamNotSet() {
		out := &message.ClientMessage{}
		if err := out.DeserializeClientMessage(s.log, input); err != nil {
			s.log.Debugf("Ignore message deserialize error while stream connection had not set.")
			return
		}
		if out.MessageType == message.OutputStreamMessage {
			// The agent retransmits until a stream exists and acknowledges it.
			return
		}
	}
	if err := s.dc.OutputMessageHandler(s.log, s.onChannelClosed, s.st.SessionID, input); err != nil {
		s.log.Debugf("Processing message failed: %v", err)
	}
}

func (s *Session) streamNotSet() bool {
	if s.mux {
		return s.mgsSide == nil
	}
	return false // basic: data for a closed connection is acknowledged and dropped
}

// processStreamMessage is the session-specific output handler (WriteStream).
func (s *Session) processStreamMessage(_ plog.T, msg message.ClientMessage) (bool, error) {
	select {
	case <-s.streamReady:
	default:
		return false, nil
	}
	switch message.PayloadType(msg.PayloadType) {
	case message.Output:
		if s.mux {
			_, err := s.mgsSide.Write(msg.Payload)
			return true, err
		}
		s.basicMu.Lock()
		c := s.basic
		s.basicMu.Unlock()
		if c != nil {
			c.deliver(msg.Payload)
		}
		return true, nil
	case message.Flag:
		var flag message.PayloadTypeFlag
		_ = binary.Read(bytes.NewReader(msg.Payload), binary.BigEndian, &flag)
		if flag == message.ConnectToPortError {
			s.log.Debugf("Connection to destination port failed.")
			if s.opts.OnRemoteDialError != nil {
				s.opts.OnRemoteDialError()
			}
		}
	}
	return true, nil
}

// transferDataToServer reads smux frames and sends them over the data
// channel, in the plugin's StreamDataPayloadSize chunks (with its 1 ms pause).
func (s *Session) transferDataToServer(mgsSide net.Conn) {
	defer s.wg.Done()
	buf := make([]byte, config.StreamDataPayloadSize)
	for {
		n, err := mgsSide.Read(buf)
		if err != nil {
			return
		}
		if err := s.dc.SendInputDataMessage(s.log, message.Output, buf[:n]); err != nil {
			s.log.Debugf("Failed to send packet on data channel: %v", err)
			s.end(connLost(s, err))
			return
		}
		// sleep to process more data (upstream)
		time.Sleep(time.Millisecond)
	}
}

func (s *Session) onChannelClosed() {
	s.end(classifyChannelClosed(s.dc.ChannelClosedOutput))
}

// ChannelClosedError carries the text AWS sent with channel_closed.
type ChannelClosedError struct {
	Reason error
	Output string
}

func (e *ChannelClosedError) Error() string {
	if e.Output == "" {
		return e.Reason.Error()
	}
	return e.Reason.Error() + ": " + strings.TrimSpace(e.Output)
}
func (e *ChannelClosedError) Unwrap() error { return e.Reason }

func classifyChannelClosed(output string) error {
	o := strings.ToLower(output)
	reason := ErrChannelClosed
	switch {
	case strings.Contains(o, "inactiv"), strings.Contains(o, "idle"), strings.Contains(o, "timed out"):
		reason = ErrIdleTimeout
	case strings.Contains(o, "maximum session duration"), strings.Contains(o, "max session"):
		reason = ErrMaxDuration
	case strings.Contains(o, "terminat"):
		reason = ErrTerminated
	}
	return &ChannelClosedError{Reason: reason, Output: output}
}

// onWSError runs when the websocket read loop gives up (plugin: OnError →
// ResumeSessionHandler with exponential retries).
func (s *Session) onWSError(err error) {
	select {
	case <-s.done:
		return
	default:
	}
	if s.opts.Resume == nil {
		s.end(connLost(s, err))
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.resume(err)
	}()
}

func (s *Session) resume(cause error) {
	s.resuming.Lock()
	defer s.resuming.Unlock()
	// Jitter only (upstream's retry); not security-sensitive.
	delay := time.Duration(rand.IntN(config.DataChannelRetryInitialDelayMillis)+config.DataChannelRetryInitialDelayMillis) * time.Millisecond //nolint:gosec // jitter
	last := cause
	for attempt := 0; attempt <= config.DataChannelNumMaxRetries; attempt++ {
		select {
		case <-s.done:
			return
		default:
		}
		if attempt > 0 {
			select {
			case <-s.done:
				return
			case <-time.After(delay):
			}
			delay *= config.RetryBase
			if delay > config.DataChannelRetryMaxIntervalMillis*time.Millisecond {
				delay = time.Duration(config.DataChannelRetryInitialDelayMillis) * time.Millisecond
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		token, streamURL, err := s.opts.Resume(ctx)
		if err != nil {
			cancel()
			last = err
			s.log.Debugf("Resume session failed: %v", err)
			continue
		}
		if token == "" {
			cancel()
			s.end(fmt.Errorf("%w (the session no longer exists)", ErrTerminated))
			return
		}
		s.log.AddSecret(token)
		if streamURL != "" {
			s.log.AddSecret(streamURL)
			if err := streamurl.Validate(streamURL, s.opts.Region, s.opts.SSMEndpoint, s.opts.TrustedStreamHosts); err != nil {
				cancel()
				s.end(fmt.Errorf("%w: %s", ErrConnectionLost, s.log.Redact(err.Error())))
				return
			}
			s.ws.SetStreamUrl(streamURL)
		}
		s.ws.SetChannelToken(token)
		if s.ws.Signer != nil && s.opts.AWS.Credentials != nil {
			if creds, err := s.opts.AWS.Credentials.Retrieve(ctx); err == nil {
				s.ws.SetCredentials(creds)
			}
		}
		select {
		case <-s.done:
			cancel()
			return
		default:
		}
		_ = s.dc.Close(s.log)
		err = s.dc.OpenContext(ctx, s.log)
		cancel()
		if err == nil {
			s.log.Debugf("Resumed the session's data channel")
			return
		}
		last = err
	}
	s.end(fmt.Errorf("%w: %s", ErrConnectionLost, s.log.Redact(fmt.Sprint(last))))
}

// ---- basic (non-multiplexed) forwarding, the plugin's BasicPortForwarding ----

func (s *Session) openBasic() (net.Conn, error) {
	s.basicMu.Lock()
	defer s.basicMu.Unlock()
	if s.basic != nil && !s.basic.isClosed() {
		return nil, ErrBusy
	}
	c := newBufConn()
	s.basic = c
	s.wg.Add(1)
	go s.basicReadStream(c)
	return c, nil
}

// basicReadStream sends what the app writes; when the app closes the
// connection it sends DisconnectToPort so the agent closes its side too.
func (s *Session) basicReadStream(c *bufConn) {
	defer s.wg.Done()
	buf := make([]byte, config.StreamDataPayloadSize)
	for {
		n, err := c.readOutgoing(buf)
		if err != nil {
			select {
			case <-s.done:
				return
			default:
			}
			if err := s.dc.SendFlag(s.log, message.DisconnectToPort); err != nil {
				s.log.Debugf("Failed to send DisconnectToPort: %v", err)
			}
			s.basicMu.Lock()
			if s.basic == c {
				s.basic = nil
			}
			s.basicMu.Unlock()
			return
		}
		if err := s.dc.SendInputDataMessage(s.log, message.Output, buf[:n]); err != nil {
			s.log.Debugf("Failed to send packet: %v", err)
			_ = c.Close()
			s.end(connLost(s, err))
			return
		}
		// Sleep to process more data (upstream)
		time.Sleep(time.Millisecond)
	}
}

// connLost snapshots a transport error's text. Wrapping the websocket error
// itself would keep a reference to state that teardown mutates concurrently
// (a data race), and could carry the stream URL into logs.
func connLost(s *Session, err error) error {
	return fmt.Errorf("%w: %s", ErrConnectionLost, s.log.Redact(err.Error()))
}

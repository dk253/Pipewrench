// Package ssmfake is an in-process fake of the AWS side of a Session Manager
// port-forwarding session (MGS + SSM Agent), for tests. It speaks the same
// data-channel protocol as the real service: open_data_channel with a token,
// handshake request/response/complete, sequenced stream messages with
// acknowledgements and retransmission, smux multiplexing (agent ≥ 3.0.196.0)
// or basic forwarding, flags, and channel_closed. Each remote connection is
// forwarded to Options.Target.
//
// Not covered: KMS session encryption, MGS start/pause_publication, the
// agent's own retransmission timing (a fixed 300 ms here).
package ssmfake

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/xtaci/smux"

	"github.com/dk253/pipewrench/internal/ssmproto/internal/config"
	plog "github.com/dk253/pipewrench/internal/ssmproto/internal/log"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/message"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/service"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/uuid"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/version"
)

// IdleOutput is what the fake sends in channel_closed for an idle timeout.
const IdleOutput = "Your session timed out due to inactivity and has been terminated."

// Options configures the fake.
type Options struct {
	// Target is the host:port remote connections are forwarded to.
	Target string
	// AgentVersion reported in the handshake (default 3.3.0.0: multiplexed,
	// smux keepalive disabled). Below 3.0.196.0 the fake uses basic forwarding.
	AgentVersion string
	// RefuseTarget: don't dial Target; report ConnectToPortError instead.
	RefuseTarget bool
	// BlackholeTarget: accept connections but never connect or answer.
	BlackholeTarget bool
	// IdleAfter ends the session (channel_closed with IdleOutput) this long
	// after the handshake completes.
	IdleAfter time.Duration
	// SessionType / PortType override the handshake's session type (default
	// Port / LocalPortForwarding), for negative tests.
	SessionType, PortType string
	// NoHandshake: never send a handshake request (very old agent).
	NoHandshake bool
	// DropAckEvery, if > 0, ignores every Nth client message (no ack, no
	// processing) to exercise the client's retransmission.
	DropAckEvery int
}

// Server is a running fake session.
type Server struct {
	opts      Options
	srv       *httptest.Server
	SessionID string

	mu    sync.Mutex
	token string
	ws    *websocket.Conn
	wsMu  sync.Mutex // write lock for ws
	ended bool

	// reliable layer
	outSeq     int64
	unacked    []outMsg
	inExpected int64
	inBuf      map[int64]message.ClientMessage
	inCount    int

	handshakeDone bool
	mux           bool
	agentSide     net.Conn // our end of the pipe smux runs over
	smuxSrv       *smux.Session
	basic         net.Conn

	stats Stats

	closed chan struct{}
	once   sync.Once
	wg     sync.WaitGroup
	log    plog.T
}

// Stats are observations for assertions.
type Stats struct {
	Connects         int      // websocket connections accepted (token OK)
	RejectedTokens   int      // open_data_channel with the wrong token
	HandshakeClient  string   // ClientVersion in the handshake response
	Streams          int      // remote connections opened
	Terminated       bool     // client sent the TerminateSession flag
	Disconnects      int      // client sent DisconnectToPort
	Retransmits      int      // agent resent an unacknowledged message
	DuplicatesAcked  int      // client resent a message the agent already had
	Tokens           []string // every token presented
	SignedConnection bool     // the websocket upgrade carried an Authorization header
}

type outMsg struct {
	seq  int64
	raw  []byte
	sent time.Time
}

// New starts a fake session. Close it when done.
func New(opts Options) *Server {
	if opts.AgentVersion == "" {
		opts.AgentVersion = "3.3.0.0"
	}
	if opts.SessionType == "" {
		opts.SessionType = config.PortPluginName
	}
	if opts.PortType == "" {
		opts.PortType = "LocalPortForwarding"
	}
	f := &Server{
		opts:      opts,
		SessionID: "pipewrench-test-" + strings.ReplaceAll(uuid.NewV4().String(), "-", "")[:17],
		token:     "fake-token-" + uuid.NewV4().String(),
		inBuf:     map[int64]message.ClientMessage{},
		closed:    make(chan struct{}),
		log:       plog.Discard,
		mux:       version.DoesAgentSupportTCPMultiplexing(plog.Discard, opts.AgentVersion),
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	f.wg.Add(1)
	go f.resender()
	return f
}

// StreamURL is the ws:// URL to pass as Start.StreamURL. Its host (127.0.0.1)
// must be in Options.TrustedStreamHosts.
func (f *Server) StreamURL() string {
	return "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/v1/data-channel/" + f.SessionID + "?role=publish_subscribe"
}

// Token is the currently valid token.
func (f *Server) Token() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.token
}

// NewToken issues a fresh token (what ResumeSession would return) and
// invalidates the old one.
func (f *Server) NewToken() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token = "fake-token-" + uuid.NewV4().String()
	return f.token
}

// Ended reports whether the session ended (idle, terminated, or EndSession).
func (f *Server) Ended() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ended
}

// Stats returns a snapshot of observations.
func (f *Server) Stats() Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.stats
	s.Tokens = append([]string(nil), f.stats.Tokens...)
	return s
}

// DropWebsocket abruptly closes the current websocket (no close frame), like a
// network failure. Session state is kept, so the client can resume.
func (f *Server) DropWebsocket() {
	f.mu.Lock()
	ws := f.ws
	f.ws = nil
	f.mu.Unlock()
	if ws != nil {
		_ = ws.UnderlyingConn().Close()
	}
}

// EndSession sends channel_closed with output and closes the websocket.
func (f *Server) EndSession(output string) {
	f.mu.Lock()
	if f.ended {
		f.mu.Unlock()
		return
	}
	f.ended = true
	ws := f.ws
	f.ws = nil
	raw := f.channelClosed(output)
	f.mu.Unlock()
	if ws != nil {
		f.wsMu.Lock()
		_ = ws.WriteMessage(websocket.BinaryMessage, raw)
		f.wsMu.Unlock()
		time.Sleep(50 * time.Millisecond)
		_ = ws.Close()
	}
	f.stopForwarding()
}

// Close shuts the fake down and waits for its goroutines.
func (f *Server) Close() {
	f.once.Do(func() {
		close(f.closed)
		f.mu.Lock()
		f.ended = true
		ws := f.ws
		f.ws = nil
		f.mu.Unlock()
		if ws != nil {
			_ = ws.Close()
		}
		f.stopForwarding()
		f.srv.CloseClientConnections()
		f.srv.Close()
		f.wg.Wait()
	})
}

func (f *Server) stopForwarding() {
	f.mu.Lock()
	sm, side, basic := f.smuxSrv, f.agentSide, f.basic
	f.smuxSrv, f.agentSide, f.basic = nil, nil, nil
	f.mu.Unlock()
	if sm != nil {
		_ = sm.Close()
	}
	if side != nil {
		_ = side.Close()
	}
	if basic != nil {
		_ = basic.Close()
	}
}

var upgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

func (f *Server) handle(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/v1/data-channel/"+f.SessionID) {
		http.NotFound(w, r)
		return
	}
	if f.Ended() {
		http.Error(w, "session ended", http.StatusBadRequest)
		return
	}
	signed := r.Header.Get("Authorization") != ""
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	// First message: open_data_channel (text) with the token.
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	mt, raw, err := ws.ReadMessage()
	if err != nil || mt != websocket.TextMessage {
		_ = ws.Close()
		return
	}
	var in service.OpenDataChannelInput
	if json.Unmarshal(raw, &in) != nil || in.TokenValue == nil {
		_ = ws.Close()
		return
	}
	f.mu.Lock()
	f.stats.Tokens = append(f.stats.Tokens, *in.TokenValue)
	if *in.TokenValue != f.token || f.ended {
		f.stats.RejectedTokens++
		f.mu.Unlock()
		_ = ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "invalid token"))
		_ = ws.Close()
		return
	}
	f.stats.Connects++
	f.stats.SignedConnection = f.stats.SignedConnection || signed
	old := f.ws
	f.ws = ws
	first := f.stats.Connects == 1
	f.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	_ = ws.SetReadDeadline(time.Time{})

	if first && !f.opts.NoHandshake {
		f.sendHandshakeRequest()
	} else {
		f.resendAll()
	}

	for {
		mt, raw, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if mt != websocket.BinaryMessage {
			continue
		}
		f.onClientMessage(raw) //nolint:contextcheck // the fake's lifetime is Close, not a context
	}
}

func (f *Server) onClientMessage(raw []byte) {
	var m message.ClientMessage
	if err := m.DeserializeClientMessage(f.log, raw); err != nil {
		return
	}
	if err := m.Validate(); err != nil {
		return
	}
	switch m.MessageType {
	case message.AcknowledgeMessage:
		ack, err := m.DeserializeDataStreamAcknowledgeContent(f.log)
		if err != nil {
			return
		}
		f.mu.Lock()
		for i, o := range f.unacked {
			if o.seq == ack.SequenceNumber {
				f.unacked = append(f.unacked[:i], f.unacked[i+1:]...)
				break
			}
		}
		f.mu.Unlock()
	case message.InputStreamMessage:
		f.mu.Lock()
		f.inCount++
		drop := f.opts.DropAckEvery > 0 && f.inCount%f.opts.DropAckEvery == 0
		f.mu.Unlock()
		if drop {
			return
		}
		f.ack(m)
		f.mu.Lock()
		switch {
		case m.SequenceNumber < f.inExpected:
			f.stats.DuplicatesAcked++
			f.mu.Unlock()
			return
		case m.SequenceNumber > f.inExpected:
			f.inBuf[m.SequenceNumber] = m
			f.mu.Unlock()
			return
		}
		var ready []message.ClientMessage
		ready = append(ready, m)
		f.inExpected++
		for {
			next, ok := f.inBuf[f.inExpected]
			if !ok {
				break
			}
			delete(f.inBuf, f.inExpected)
			ready = append(ready, next)
			f.inExpected++
		}
		f.mu.Unlock()
		for _, r := range ready {
			f.process(r)
		}
	}
}

func (f *Server) process(m message.ClientMessage) {
	switch message.PayloadType(m.PayloadType) {
	case message.HandshakeResponsePayloadType:
		var resp message.HandshakeResponsePayload
		_ = json.Unmarshal(m.Payload, &resp)
		f.mu.Lock()
		f.stats.HandshakeClient = resp.ClientVersion
		already := f.handshakeDone
		f.handshakeDone = true
		f.mu.Unlock()
		if already {
			return
		}
		f.startForwarding()
		b, _ := json.Marshal(message.HandshakeCompletePayload{HandshakeTimeToComplete: 50 * time.Millisecond})
		f.sendOutput(message.HandshakeCompletePayloadType, b)
		if f.opts.IdleAfter > 0 {
			f.wg.Add(1)
			go func() {
				defer f.wg.Done()
				select {
				case <-time.After(f.opts.IdleAfter):
					f.EndSession(IdleOutput)
				case <-f.closed:
				}
			}()
		}
	case message.Output:
		f.mu.Lock()
		side, mux := f.agentSide, f.mux
		f.mu.Unlock()
		if mux {
			if side != nil {
				_, _ = side.Write(m.Payload)
			}
			return
		}
		f.basicWrite(m.Payload)
	case message.Flag:
		var flag message.PayloadTypeFlag
		_ = binary.Read(bytes.NewReader(m.Payload), binary.BigEndian, &flag)
		switch flag {
		case message.TerminateSession:
			f.mu.Lock()
			f.stats.Terminated = true
			f.mu.Unlock()
			f.EndSession("")
		case message.DisconnectToPort:
			f.mu.Lock()
			f.stats.Disconnects++
			c := f.basic
			f.basic = nil
			f.mu.Unlock()
			if c != nil {
				_ = c.Close()
			}
		}
	}
}

func (f *Server) ack(m message.ClientMessage) {
	raw, err := message.SerializeClientMessageWithAcknowledgeContent(f.log, message.AcknowledgeContent{
		MessageType:         m.MessageType,
		MessageId:           m.MessageId.String(),
		SequenceNumber:      m.SequenceNumber,
		IsSequentialMessage: true,
	})
	if err == nil {
		f.write(raw)
	}
}

func (f *Server) write(raw []byte) {
	f.mu.Lock()
	ws := f.ws
	f.mu.Unlock()
	if ws == nil {
		return
	}
	f.wsMu.Lock()
	_ = ws.WriteMessage(websocket.BinaryMessage, raw)
	f.wsMu.Unlock()
}

// sendOutput sends a sequenced output_stream_data message, kept until acked.
func (f *Server) sendOutput(pt message.PayloadType, payload []byte) {
	f.mu.Lock()
	if f.ended {
		f.mu.Unlock()
		return
	}
	m := message.ClientMessage{
		MessageType:    message.OutputStreamMessage,
		SchemaVersion:  1,
		CreatedDate:    uint64(time.Now().UnixMilli()),
		SequenceNumber: f.outSeq,
		MessageId:      uuid.NewV4(),
		PayloadType:    uint32(pt),
		Payload:        payload,
	}
	raw, err := m.SerializeClientMessage(f.log)
	if err != nil {
		f.mu.Unlock()
		return
	}
	f.unacked = append(f.unacked, outMsg{seq: f.outSeq, raw: raw, sent: time.Now()})
	f.outSeq++
	ws := f.ws
	// Hold mu while writing so messages go out in sequence order.
	if ws != nil {
		f.wsMu.Lock()
		_ = ws.WriteMessage(websocket.BinaryMessage, raw)
		f.wsMu.Unlock()
	}
	f.mu.Unlock()
}

func (f *Server) channelClosed(output string) []byte {
	b, _ := json.Marshal(message.ChannelClosed{
		MessageId:     uuid.NewV4().String(),
		CreatedDate:   time.Now().UTC().Format(time.RFC3339),
		SessionId:     f.SessionID,
		MessageType:   message.ChannelClosedMessage,
		SchemaVersion: 1,
		Output:        output,
	})
	m := message.ClientMessage{
		MessageType:    message.ChannelClosedMessage,
		SchemaVersion:  1,
		CreatedDate:    uint64(time.Now().UnixMilli()),
		SequenceNumber: f.outSeq,
		MessageId:      uuid.NewV4(),
		PayloadType:    uint32(message.Output),
		Payload:        b,
	}
	raw, _ := m.SerializeClientMessage(f.log)
	return raw
}

func (f *Server) resendAll() {
	f.mu.Lock()
	ws := f.ws
	msgs := append([]outMsg(nil), f.unacked...)
	f.mu.Unlock()
	if ws == nil {
		return
	}
	for _, o := range msgs {
		f.wsMu.Lock()
		_ = ws.WriteMessage(websocket.BinaryMessage, o.raw)
		f.wsMu.Unlock()
	}
}

func (f *Server) resender() {
	defer f.wg.Done()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-f.closed:
			return
		case <-t.C:
		}
		f.mu.Lock()
		ws := f.ws
		var due [][]byte
		now := time.Now()
		for i := range f.unacked {
			if now.Sub(f.unacked[i].sent) > 300*time.Millisecond {
				due = append(due, f.unacked[i].raw)
				f.unacked[i].sent = now
				f.stats.Retransmits++
			}
		}
		if ws != nil {
			for _, raw := range due {
				f.wsMu.Lock()
				_ = ws.WriteMessage(websocket.BinaryMessage, raw)
				f.wsMu.Unlock()
			}
		}
		f.mu.Unlock()
	}
}

func (f *Server) sendHandshakeRequest() {
	params, _ := json.Marshal(message.SessionTypeRequest{
		SessionType: f.opts.SessionType,
		Properties:  map[string]string{"type": f.opts.PortType, "portNumber": "0"},
	})
	b, _ := json.Marshal(message.HandshakeRequestPayload{
		AgentVersion: f.opts.AgentVersion,
		RequestedClientActions: []message.RequestedClientAction{
			{ActionType: message.SessionType, ActionParameters: params},
		},
	})
	f.sendOutput(message.HandshakeRequestPayloadType, b)
}

// ---- forwarding ----

func (f *Server) startForwarding() {
	if !f.mux {
		return
	}
	cliSide, agentSide := net.Pipe()
	cfg := smux.DefaultConfig()
	if version.DoesAgentSupportDisableSmuxKeepAlive(f.log, f.opts.AgentVersion) {
		cfg.KeepAliveDisabled = true
	}
	srv, err := smux.Server(cliSide, cfg)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.smuxSrv, f.agentSide = srv, agentSide
	f.mu.Unlock()
	// smux output → data channel.
	f.wg.Add(2)
	go func() {
		defer f.wg.Done()
		buf := make([]byte, config.StreamDataPayloadSize)
		for {
			n, err := agentSide.Read(buf)
			if err != nil {
				return
			}
			f.sendOutput(message.Output, append([]byte(nil), buf[:n]...))
		}
	}()
	go func() {
		defer f.wg.Done()
		for {
			st, err := srv.AcceptStream()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.stats.Streams++
			f.mu.Unlock()
			f.wg.Add(1)
			go func() {
				defer f.wg.Done()
				f.serveStream(st)
			}()
		}
	}()
}

func (f *Server) serveStream(st *smux.Stream) {
	defer st.Close() //nolint:errcheck // fake
	switch {
	case f.opts.BlackholeTarget:
		select {
		case <-st.GetDieCh():
		case <-f.closed:
		}
		return
	case f.opts.RefuseTarget:
		f.sendConnectError()
		return
	}
	c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(context.Background(), "tcp", f.opts.Target)
	if err != nil {
		f.sendConnectError()
		return
	}
	defer c.Close() //nolint:errcheck // fake
	proxy(st, c)
}

// sendConnectError sends the agent's ConnectToPortError flag.
func (f *Server) sendConnectError() {
	b := new(bytes.Buffer)
	_ = binary.Write(b, binary.BigEndian, message.ConnectToPortError)
	f.sendOutput(message.Flag, b.Bytes())
}

// basicWrite forwards client bytes in basic mode, dialing the target on the
// first data after a (re)connect, like the agent.
func (f *Server) basicWrite(p []byte) {
	f.mu.Lock()
	c := f.basic
	f.mu.Unlock()
	if c == nil {
		if f.opts.RefuseTarget {
			f.sendConnectError()
			return
		}
		if f.opts.BlackholeTarget {
			return
		}
		var err error
		c, err = (&net.Dialer{Timeout: 3 * time.Second}).DialContext(context.Background(), "tcp", f.opts.Target)
		if err != nil {
			f.sendConnectError()
			return
		}
		f.mu.Lock()
		f.basic = c
		f.stats.Streams++
		f.mu.Unlock()
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			buf := make([]byte, config.StreamDataPayloadSize)
			for {
				n, err := c.Read(buf)
				if err != nil {
					return
				}
				f.sendOutput(message.Output, append([]byte(nil), buf[:n]...))
			}
		}()
	}
	_, _ = c.Write(p)
}

func proxy(a, b io.ReadWriteCloser) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(a, b); _ = a.Close() }()
	go func() { defer wg.Done(); _, _ = io.Copy(b, a); _ = b.Close() }()
	wg.Wait()
}

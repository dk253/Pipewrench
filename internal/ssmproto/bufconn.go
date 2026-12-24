package ssmproto

import (
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// bufConn is the app-facing net.Conn for basic (non-multiplexed) forwarding.
// Data from the agent is buffered (deliver never blocks, so a slow app can't
// stall the websocket reader and with it acknowledgements); data the app
// writes is handed to the session's sender via readOutgoing.
type bufConn struct {
	mu       sync.Mutex
	cond     *sync.Cond
	in       []byte // from the agent, for Read
	out      []byte // from the app, for readOutgoing
	closed   bool
	deadline time.Time
	timer    *time.Timer
}

func newBufConn() *bufConn {
	c := &bufConn{}
	c.cond = sync.NewCond(&c.mu)
	return c
}

func (c *bufConn) deliver(p []byte) {
	c.mu.Lock()
	if !c.closed {
		c.in = append(c.in, p...)
		c.cond.Broadcast()
	}
	c.mu.Unlock()
}

func (c *bufConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// readOutgoing blocks for app data; io.EOF once closed and drained.
func (c *bufConn) readOutgoing(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.out) == 0 && !c.closed {
		c.cond.Wait()
	}
	if len(c.out) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.out)
	c.out = c.out[n:]
	return n, nil
}

func (c *bufConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.in) == 0 && !c.closed {
		if !c.deadline.IsZero() && !time.Now().Before(c.deadline) {
			return 0, os.ErrDeadlineExceeded
		}
		c.cond.Wait()
	}
	if len(c.in) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.in)
	c.in = c.in[n:]
	return n, nil
}

func (c *bufConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, net.ErrClosed
	}
	c.out = append(c.out, p...)
	c.cond.Broadcast()
	return len(p), nil
}

func (c *bufConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.closed = true
		if c.timer != nil {
			c.timer.Stop()
		}
		c.cond.Broadcast()
	}
	return nil
}

type ssmAddr struct{}

func (ssmAddr) Network() string { return "ssm" }
func (ssmAddr) String() string  { return "ssm" }

func (c *bufConn) LocalAddr() net.Addr  { return ssmAddr{} }
func (c *bufConn) RemoteAddr() net.Addr { return ssmAddr{} }

func (c *bufConn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }

func (c *bufConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadline = t
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if !t.IsZero() {
		c.timer = time.AfterFunc(time.Until(t), func() {
			c.mu.Lock()
			c.cond.Broadcast()
			c.mu.Unlock()
		})
	}
	c.cond.Broadcast()
	return nil
}

// SetWriteDeadline is a no-op: writes never block.
func (c *bufConn) SetWriteDeadline(time.Time) error { return nil }

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"
)

// upstream is what a tunnel forwards through: a pooled SSH connection or an
// AWS Session Manager session. The local side (listener, port probing,
// counters, hold-during-reconnect, degraded detection) is shared.
type upstream interface {
	start()
	stop()
	addRef(id string)
	release() (last bool)
	kick()
	forceReconnect(reason string)
	networkChanged()
	snapshot() serverSnapshot
	// dialRemote opens one connection to host:port as seen from the far
	// side, waiting up to hold for a (re)connect. It returns
	// errUpstreamNotReady if the upstream didn't come up in time; any other
	// error means the upstream is up but the remote service didn't answer.
	dialRemote(ctx context.Context, hold, timeout time.Duration, host string, port int) (net.Conn, error)
	trustPending() error
	key() string
}

// errUpstreamNotReady: the SSH connection / AWS session wasn't up within the hold.
var errUpstreamNotReady = errors.New("not connected")

var _ upstream = (*server)(nil)

func (s *server) key() string { return s.skey }

func (s *server) dialRemote(ctx context.Context, hold, timeout time.Duration, host string, port int) (net.Conn, error) {
	client := s.waitClient(ctx, hold)
	if client == nil {
		return nil, errUpstreamNotReady
	}
	// Bound the dial: a firewall that silently drops packets would otherwise
	// hold the client for the OS TCP timeout (often over a minute).
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return client.DialContext(dctx, "tcp", net.JoinHostPort(host, fmt.Sprint(port)))
}

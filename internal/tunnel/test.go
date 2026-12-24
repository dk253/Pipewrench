package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/hostkeys"
)

// Test connects, signs in and opens the remote service once, without binding
// the local port. It returns a friendly error describing the first failure.
//
//nolint:contextcheck // bounded by its own timeout
func (e *Engine) Test(c config.Connection, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if c.IsSSM() {
		return e.testSSM(ctx, c)
	}
	client, err := dialSSH(ctx, e.opts, c)
	if err != nil {
		var unk *hostkeys.UnknownError
		var chg *hostkeys.ChangedError
		var af *authFailure
		switch {
		case errors.As(err, &unk):
			return fmt.Errorf("first time connecting to %s — open PipeWrench to trust it (%s)", c.SSHHost, unk.Fingerprint)
		case errors.As(err, &chg):
			return fmt.Errorf("%s is presenting a different identity than last time", c.SSHHost)
		case errors.As(err, &af):
			return errors.New(af.need.Message)
		}
		return errors.New(friendlyDialError(err, c))
	}
	defer client.Close() //nolint:errcheck // test connection
	remote := net.JoinHostPort(c.RemoteHost, fmt.Sprint(c.RemotePort))
	rc, err := client.DialContext(ctx, "tcp", remote)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("connected to %s, but nothing answered on %s before the test timed out (a firewall may be dropping the connection)", c.ServerLabel(), remote)
		}
		return fmt.Errorf("connected to %s, but nothing is answering on %s on the server", c.ServerLabel(), remote)
	}
	rc.Close() //nolint:errcheck,gosec // test connection
	return nil
}

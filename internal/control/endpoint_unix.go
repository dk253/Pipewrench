//go:build !windows

package control

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/dk253/pipewrench/internal/platform"
)

// SocketPath is the control socket location.
func SocketPath() string {
	if p := os.Getenv("PIPEWRENCH_SOCKET"); p != "" {
		return p
	}
	return platform.MustPath("control.sock")
}

// Dial connects to the running app's control socket.
//
//nolint:contextcheck // short, self-bounded dial
func Dial() (net.Conn, error) {
	d := net.Dialer{Timeout: 2 * time.Second}
	return d.DialContext(context.Background(), "unix", SocketPath())
}

func listen() (net.Listener, error) {
	p := SocketPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(p) // stale socket from a crash; Listen() already checked nobody answers
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "unix", p)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(p, 0o600); err != nil {
		ln.Close() //nolint:errcheck,gosec // failing
		return nil, err
	}
	return ln, nil
}

func cleanup() { _ = os.Remove(SocketPath()) }

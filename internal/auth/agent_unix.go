//go:build !windows

package auth

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/dk253/pipewrench/internal/platform"
)

func dialAgent() (net.Conn, error) {
	sock := platform.AgentSocketPath()
	if sock == "" {
		return nil, errors.New("no ssh-agent (SSH_AUTH_SOCK is not set)")
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	return d.DialContext(context.Background(), "unix", sock)
}

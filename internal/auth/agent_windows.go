//go:build windows

package auth

import (
	"net"
	"time"

	"github.com/Microsoft/go-winio"

	"github.com/dk253/pipewrench/internal/platform"
)

func dialAgent() (net.Conn, error) {
	timeout := 2 * time.Second
	return winio.DialPipe(platform.AgentSocketPath(), &timeout)
}

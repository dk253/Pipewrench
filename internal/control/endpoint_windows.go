//go:build windows

package control

import (
	"net"
	"os"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func userSID() string {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return "unknown"
	}
	return u.User.Sid.String()
}

// SocketPath is the control named pipe.
func SocketPath() string {
	if p := os.Getenv("PIPEWRENCH_SOCKET"); p != "" {
		return p
	}
	return `\\.\pipe\PipeWrench-` + userSID()
}

// Dial connects to the running app's control pipe.
//
//nolint:contextcheck // short, self-bounded dial
func Dial() (net.Conn, error) {
	t := 2 * time.Second
	return winio.DialPipe(SocketPath(), &t)
}

func listen() (net.Listener, error) {
	// Only the current user (and nobody else, not even admins) may connect.
	sd := "D:P(A;;GA;;;" + userSID() + ")"
	return winio.ListenPipe(SocketPath(), &winio.PipeConfig{SecurityDescriptor: sd})
}

func cleanup() {}

// peerAllowed: the pipe's DACL already restricts access to this user.
func peerAllowed(net.Conn) bool { return true }

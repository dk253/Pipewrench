//go:build !windows

package platform

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// AgentSocketPath returns the ssh-agent socket. GUI apps launched by launchd
// normally inherit SSH_AUTH_SOCK; if not, ask launchctl.
func AgentSocketPath() string { return agentSocketPath(context.Background()) }

func agentSocketPath(parent context.Context) string {
	if s := os.Getenv("SSH_AUTH_SOCK"); s != "" {
		return s
	}
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "/bin/launchctl", "getenv", "SSH_AUTH_SOCK").Output(); err == nil {
			return strings.TrimSpace(string(out))
		}
	}
	return ""
}

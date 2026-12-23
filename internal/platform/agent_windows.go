//go:build windows

package platform

// AgentSocketPath is the Windows OpenSSH agent named pipe.
func AgentSocketPath() string { return `\\.\pipe\openssh-ssh-agent` }

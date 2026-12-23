//go:build darwin

package platform

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// LoadAppleKeychainKeys asks Apple's ssh-agent to load keys whose
// passphrases are stored in the macOS Keychain. No secrets are passed.
func LoadAppleKeychainKeys(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/ssh-add", "--apple-load-keychain")
	cmd.Env = os.Environ()
	if sock := agentSocketPath(ctx); sock != "" && os.Getenv("SSH_AUTH_SOCK") == "" {
		cmd.Env = append(cmd.Env, "SSH_AUTH_SOCK="+sock)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh-add --apple-load-keychain: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// OpenPath reveals a file or folder in Finder.
func OpenPath(path string) error {
	return exec.CommandContext(context.Background(), "/usr/bin/open", path).Start() //nolint:gosec // path is an app-chosen location
}

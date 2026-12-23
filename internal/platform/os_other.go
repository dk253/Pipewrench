//go:build !darwin && !windows

package platform

import (
	"context"
	"os/exec"
)

// LoadAppleKeychainKeys is macOS only.
func LoadAppleKeychainKeys(context.Context) error { return ErrUnsupported }

// OpenPath opens a file or folder with xdg-open.
func OpenPath(path string) error {
	return exec.CommandContext(context.Background(), "xdg-open", path).Start() //nolint:gosec // path is an app-chosen location
}

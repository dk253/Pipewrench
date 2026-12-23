//go:build windows

package platform

import (
	"context"
	"os/exec"
)

// LoadAppleKeychainKeys is macOS only.
func LoadAppleKeychainKeys(context.Context) error { return ErrUnsupported }

// OpenPath reveals a file or folder in Explorer.
func OpenPath(path string) error {
	return exec.CommandContext(context.Background(), "explorer", path).Start() //nolint:gosec // path is an app-chosen location
}

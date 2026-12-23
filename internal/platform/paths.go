// Package platform holds OS-specific helpers: app data paths, port owner
// lookup, sleep/wake and network change detection.
package platform

import (
	"os"
	"path/filepath"
	"runtime"
)

// AppName is used for data directories and keychain service names.
const AppName = "PipeWrench"

// dataDirOverride lets tests and headless runs use a private directory.
var dataDirOverride = os.Getenv("PIPEWRENCH_DATA_DIR")

// SetDataDir overrides the app data directory (tests, --data-dir).
func SetDataDir(dir string) { dataDirOverride = dir }

// DataDir returns the app data directory, creating it with 0700 permissions.
//
//	macOS:   ~/Library/Application Support/PipeWrench
//	Windows: %APPDATA%\PipeWrench
func DataDir() (string, error) {
	dir := dataDirOverride
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, AppName)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dir, 0o700) //nolint:gosec // directories need the execute bit; 0700 is owner-only
	}
	return dir, nil
}

// MustPath joins name onto the data directory, panicking if it can't be created.
func MustPath(name string) string {
	d, err := DataDir()
	if err != nil {
		panic(err)
	}
	return filepath.Join(d, name)
}

// ConfigPath is the config file location.
func ConfigPath() string { return MustPath("config.json") }

// KnownHostsPath is PipeWrench's own known_hosts file.
func KnownHostsPath() string { return MustPath("known_hosts") }

// LogDir is where log files live.
func LogDir() string {
	p := MustPath("logs")
	_ = os.MkdirAll(p, 0o700)
	return p
}

// UserKnownHostsPath is ~/.ssh/known_hosts.
func UserKnownHostsPath() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".ssh", "known_hosts")
}

// UserSSHConfigPath is ~/.ssh/config.
func UserSSHConfigPath() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".ssh", "config")
}

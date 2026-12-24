package awsx

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

var pathOnce sync.Once

// FixGUIPath adds the usual tool directories to PATH. Apps opened from
// Finder get only /usr/bin:/bin:/usr/sbin:/sbin, so a profile's
// credential_process (aws-vault, granted, 1Password's op…) would fail even
// though it works in a terminal (SSM-REVIEW R7).
func FixGUIPath() {
	pathOnce.Do(func() {
		if runtime.GOOS != "darwin" {
			return
		}
		home, _ := os.UserHomeDir()
		extra := []string{"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin")}
		cur := filepath.SplitList(os.Getenv("PATH"))
		have := map[string]bool{}
		for _, p := range cur {
			have[p] = true
		}
		var add []string
		for _, p := range extra {
			if !have[p] {
				add = append(add, p)
			}
		}
		if len(add) > 0 {
			_ = os.Setenv("PATH", strings.Join(append(cur, add...), string(os.PathListSeparator)))
		}
	})
}

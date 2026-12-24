// Package share reads and writes .pipewrench files, which carry tunnel
// definitions between colleagues (docs/SHARE-PLAN.md). The file has an
// allow-list of fields: never key paths, secrets, or per-machine settings.
// Files are treated as untrusted input.
package share

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/dk253/pipewrench/internal/config"
)

// Format identifies a PipeWrench tunnel file.
const Format = "pipewrench-tunnels"

// Version is the file format version this build writes and reads.
const Version = 1

// Extension is the file name extension, with the dot.
const Extension = ".pipewrench"

// Limits for untrusted files.
const (
	MaxFileBytes = 1 << 20
	MaxTunnels   = 500
)

// File is a .pipewrench file.
type File struct {
	Format     string    `json:"format"`
	Version    int       `json:"version"`
	ExportedAt time.Time `json:"exportedAt"`
	App        string    `json:"app,omitempty"`
	Tunnels    []Tunnel  `json:"tunnels"`
}

// Tunnel is the shareable part of a config.Connection.
type Tunnel struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Transport  string `json:"transport,omitempty"`
	SSHHost    string `json:"sshHost,omitempty"`
	SSHPort    int    `json:"sshPort,omitempty"`
	SSHUser    string `json:"sshUser,omitempty"`
	SSMTarget  string `json:"ssmTarget,omitempty"`
	AWSProfile string `json:"awsProfile,omitempty"`
	AWSRegion  string `json:"awsRegion,omitempty"`
	RemoteHost string `json:"remoteHost"`
	RemotePort int    `json:"remotePort"`
	LocalBind  string `json:"localBind,omitempty"`
	LocalPort  int    `json:"localPort"`
}

// ExportOptions control what an export includes.
type ExportOptions struct {
	// IncludeUsers keeps SSH sign-in names (teams often share logins such as
	// "ubuntu"). When false, the importer is asked for their own.
	IncludeUsers bool
	App          string
	Now          time.Time
}

// Export writes tunnels as a .pipewrench file.
func Export(conns []config.Connection, o ExportOptions) ([]byte, error) {
	if len(conns) == 0 {
		return nil, errors.New("choose at least one tunnel to export")
	}
	if len(conns) > MaxTunnels {
		return nil, fmt.Errorf("a file can hold at most %d tunnels", MaxTunnels)
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	f := File{Format: Format, Version: Version, ExportedAt: now.UTC().Truncate(time.Second), App: o.App}
	for _, c := range conns {
		t := Tunnel{
			ID: c.ID, Name: c.Name, RemoteHost: c.RemoteHost, RemotePort: c.RemotePort,
			LocalBind: c.LocalBind, LocalPort: c.LocalPort,
		}
		if c.IsSSM() {
			t.Transport = config.TransportSSM
			t.SSMTarget, t.AWSProfile, t.AWSRegion = c.SSMTarget, c.AWSProfile, c.AWSRegion
		} else {
			t.SSHHost, t.SSHPort = c.SSHHost, c.SSHPort
			if o.IncludeUsers {
				t.SSHUser = c.SSHUser
			}
		}
		if t.LocalBind == config.DefaultLocalBind {
			t.LocalBind = "" // the default; keeps files short
		}
		f.Tunnels = append(f.Tunnels, t)
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Errors from Parse.
var (
	ErrNotPipeWrench = errors.New("this isn't a PipeWrench tunnels file")
	ErrTooNew        = errors.New("this file is from a newer PipeWrench; update PipeWrench to import it")
	ErrTooBig        = fmt.Errorf("this file is too big to be a PipeWrench tunnels file (over %d KB)", MaxFileBytes/1024)
)

// Parse reads a .pipewrench file. It checks the format and limits; the
// tunnels themselves are validated by ToConnections and the importer.
func Parse(data []byte) (File, error) {
	if len(data) > MaxFileBytes {
		return File{}, ErrTooBig
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // BOM from Windows editors
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, ErrNotPipeWrench
	}
	if f.Format != Format {
		return File{}, ErrNotPipeWrench
	}
	if f.Version > Version {
		return File{}, ErrTooNew
	}
	if f.Version < 1 {
		return File{}, ErrNotPipeWrench
	}
	if len(f.Tunnels) > MaxTunnels {
		return File{}, fmt.Errorf("this file has %d tunnels; the most PipeWrench imports at once is %d", len(f.Tunnels), MaxTunnels)
	}
	return f, nil
}

// ImportOptions adapt a file to the importer's machine.
type ImportOptions struct {
	// User fills SSH tunnels that have no sign-in name.
	User string
	// Profiles maps exported AWS profile names to the importer's ("" means
	// their default credentials).
	Profiles map[string]string
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

// ToConnections turns file tunnels into connections, applying the
// importer's username and profile choices. Every result is off, isn't
// started at launch, and has no key path; callers still Validate.
func ToConnections(f File, o ImportOptions) []config.Connection {
	out := make([]config.Connection, 0, len(f.Tunnels))
	for _, t := range f.Tunnels {
		c := config.NewConnection()
		if idRe.MatchString(t.ID) {
			c.ID = t.ID // keeps re-imports from duplicating
		}
		c.Name = cleanText(t.Name, 80)
		c.Transport = strings.ToLower(strings.TrimSpace(t.Transport))
		c.RemoteHost, c.RemotePort = cleanText(t.RemoteHost, 255), t.RemotePort
		c.LocalBind, c.LocalPort = cleanText(t.LocalBind, 64), t.LocalPort
		if c.IsSSM() {
			c.SSMTarget = cleanText(t.SSMTarget, 300)
			c.AWSProfile = cleanText(t.AWSProfile, 128)
			if p, ok := o.Profiles[c.AWSProfile]; ok {
				c.AWSProfile = p
			}
			c.AWSRegion = cleanText(t.AWSRegion, 32)
		} else {
			c.SSHHost, c.SSHPort = cleanText(t.SSHHost, 255), t.SSHPort
			c.SSHUser = cleanText(t.SSHUser, 64)
			if c.SSHUser == "" {
				c.SSHUser = o.User
			}
		}
		c.StartOnLaunch = false
		c.Trim()
		c.ApplyDefaults()
		if c.Name == "" {
			c.Name = "Imported tunnel"
		}
		out = append(out, c)
	}
	return out
}

// NeedsUser reports whether any SSH tunnel in f has no sign-in name.
func NeedsUser(f File) bool {
	for _, t := range f.Tunnels {
		if !strings.EqualFold(strings.TrimSpace(t.Transport), config.TransportSSM) && strings.TrimSpace(t.SSHUser) == "" {
			return true
		}
	}
	return false
}

// Profiles lists the distinct AWS profile names the file's tunnels use.
func Profiles(f File) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range f.Tunnels {
		if !strings.EqualFold(strings.TrimSpace(t.Transport), config.TransportSSM) {
			continue
		}
		p := cleanText(t.AWSProfile, 128)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// cleanText trims, drops control and format characters (which can disguise
// text), and caps the length.
func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

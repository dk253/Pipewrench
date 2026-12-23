// Package securepipes imports tunnels from Secure Pipes (macOS).
//
// It reads ~/Library/Preferences/net.edgeservices.connections.plist and the
// per-connection known_hosts files in ~/Library/Application Support/Secure
// Pipes. It never writes to either location.
package securepipes

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"howett.net/plist"

	"github.com/dk253/pipewrench/internal/config"
)

const localForwardsSection = "Local Forwards"

// DefaultPlistPath is where Secure Pipes stores its connections.
func DefaultPlistPath() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library", "Preferences", "net.edgeservices.connections.plist")
}

// DefaultSupportDir is where Secure Pipes stores per-connection files.
func DefaultSupportDir() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library", "Application Support", "Secure Pipes")
}

// Available reports whether a Secure Pipes config exists on this machine.
func Available() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	_, err := os.Stat(DefaultPlistPath())
	return err == nil
}

// Warning is a human-readable import note, optionally about one tunnel.
type Warning struct {
	Tunnel  string `json:"tunnel,omitempty"`
	Message string `json:"message"`
}

// Result is the outcome of parsing a Secure Pipes config.
type Result struct {
	Connections []config.Connection `json:"connections"`
	Warnings    []Warning           `json:"warnings"`
	Skipped     []string            `json:"skipped"`
}

// ParseFile reads and parses a Secure Pipes plist (binary or XML).
func ParseFile(path string) (*Result, error) {
	b, err := os.ReadFile(path) //nolint:gosec // path is the user's own Secure Pipes config
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Parse parses Secure Pipes plist data (binary or XML).
func Parse(data []byte) (*Result, error) {
	var root map[string]any
	if _, err := plist.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("read Secure Pipes config: %w", err)
	}
	res := &Result{}
	now := time.Now().UTC()

	sections := make([]string, 0, len(root))
	for k := range root {
		sections = append(sections, k)
	}
	sort.Strings(sections)
	for _, sec := range sections {
		if sec != localForwardsSection {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: only local forwards are supported", sec))
			continue
		}
		secDict, _ := root[sec].(map[string]any)
		children, _ := secDict["children"].(map[string]any)
		names := make([]string, 0, len(children))
		for k := range children {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, key := range names {
			entry, _ := children[key].(map[string]any)
			if t, ok := toInt(entry["type"]); !ok || t != 1 {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: unsupported connection type", key))
				continue
			}
			cfg, _ := entry["config"].(map[string]any)
			if cfg == nil {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: no settings found", key))
				continue
			}
			c, warns := mapConnection(key, cfg, now)
			if err := c.Validate(nil); err != nil {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", c.Name, err))
				continue
			}
			res.Connections = append(res.Connections, c)
			res.Warnings = append(res.Warnings, warns...)
		}
	}

	sort.SliceStable(res.Connections, func(i, j int) bool {
		return strings.ToLower(res.Connections[i].Name) < strings.ToLower(res.Connections[j].Name)
	})
	res.Warnings = append(res.Warnings, aggregateWarnings(res.Connections)...)
	return res, nil
}

func mapConnection(key string, cfg map[string]any, now time.Time) (config.Connection, []Warning) {
	c := config.Connection{
		ID:                 str(cfg["UUID"]),
		Name:               str(cfg["name"]),
		SSHHost:            str(cfg["sshServer"]),
		SSHPort:            port(cfg["sshPort"], config.DefaultSSHPort),
		SSHUser:            str(cfg["sshUsername"]),
		AuthMethod:         config.AuthAuto,
		LocalBind:          str(cfg["localBindAddress"]),
		LocalPort:          port(cfg["localBindPort"], 0),
		RemoteHost:         str(cfg["remoteHost"]),
		RemotePort:         port(cfg["remotePort"], 0),
		StartOnLaunch:      truthy(cfg["startOnLaunch"]),
		ShowInMenu:         truthyDefault(cfg["includeInMenu"], true),
		KeepAliveSec:       config.DefaultKeepAliveSec,
		KeepAliveMaxMissed: config.DefaultKeepAliveMaxMissed,
		Legacy: &config.LegacyOptions{
			Compress:          truthy(cfg["compressData"]),
			StrictHostKeys:    truthy(cfg["strictHostKeys"]),
			AutoReconnect:     truthy(cfg["autoReconnect"]),
			ReconnectDelaySec: intOr(cfg["reconnectInterval"], 0),
		},
		Revision:  1,
		UpdatedAt: now,
		UpdatedBy: config.ByImport,
	}
	if c.Name == "" {
		c.Name = strings.TrimSpace(key)
	}
	if truthy(cfg["useCustomIdentity"]) {
		c.IdentityFile = str(cfg["sshIdentityFile"])
	}
	if c.LocalBind == "" {
		c.LocalBind = "localhost"
	}
	if c.RemoteHost == "" {
		c.RemoteHost = "localhost"
	}
	c.ApplyDefaults()

	var warns []Warning
	w := func(msg string) { warns = append(warns, Warning{Tunnel: c.Name, Message: msg}) }
	if c.IsLANExposed() {
		w(fmt.Sprintf("Open to everyone on your network (bind %s:%d)", c.LocalBind, c.LocalPort))
	}
	if truthy(cfg["useHTTPProxy"]) {
		w("Connecting through a web proxy isn't supported yet; it will connect directly")
	}
	if truthy(cfg["useScriptForHostname"]) {
		w("Using a script for the server address isn't supported yet; the saved address will be used")
	}
	if truthy(cfg["managedConnection"]) {
		w("Managed connections aren't supported; it was imported as a normal tunnel")
	}
	if str(cfg["bonjourServiceName"]) != "" {
		w("Bonjour advertising isn't supported")
	}
	if c.Legacy.Compress {
		w("Compression isn't supported; it will connect without it")
	}
	return c, warns
}

func aggregateWarnings(conns []config.Connection) []Warning {
	var out []Warning
	exposed := 0
	byPort := map[int][]string{}
	for _, c := range conns {
		if c.IsLANExposed() {
			exposed++
		}
		byPort[c.LocalPort] = append(byPort[c.LocalPort], c.Name)
	}
	if exposed > 0 {
		noun := "tunnels are"
		if exposed == 1 {
			noun = "tunnel is"
		}
		out = append(out, Warning{Message: fmt.Sprintf("%d %s open to everyone on your network.", exposed, noun)})
	}
	ports := make([]int, 0, len(byPort))
	for p := range byPort {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	for _, p := range ports {
		if names := byPort[p]; len(names) > 1 {
			out = append(out, Warning{Message: fmt.Sprintf("%d tunnels share port %d (%s). Only one can be on at a time. That's fine.",
				len(names), p, strings.Join(names, ", "))})
		}
	}
	return out
}

// MigrateKnownHosts copies host keys from Secure Pipes' per-connection
// known_hosts files into dest, rewriting the UUID host alias to the real
// server address. Existing lines in dest are not duplicated. supportDir is
// only read, never written.
func MigrateKnownHosts(supportDir string, conns []config.Connection, dest string) (int, error) {
	existing := map[string]bool{}
	if b, err := os.ReadFile(dest); err == nil { //nolint:gosec // our own known_hosts
		for _, l := range strings.Split(string(b), "\n") {
			if n := normalizeLine(l); n != "" {
				existing[n] = true
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}

	var add []string
	for _, c := range conns {
		if c.ID == "" {
			continue
		}
		data, ok := readKnownHosts(supportDir, c.ID)
		if !ok {
			continue
		}
		hostEntry := c.SSHHost
		if c.SSHPort != 0 && c.SSHPort != config.DefaultSSHPort {
			hostEntry = fmt.Sprintf("[%s]:%d", c.SSHHost, c.SSHPort)
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "|") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 3 {
				continue
			}
			hosts := strings.Split(fields[0], ",")
			replaced := false
			out := make([]string, 0, len(hosts))
			for _, h := range hosts {
				if strings.EqualFold(h, c.ID) {
					if !replaced {
						out = append(out, hostEntry)
						replaced = true
					}
					continue
				}
				out = append(out, h)
			}
			if !replaced {
				continue
			}
			fields[0] = strings.Join(out, ",")
			newLine := strings.Join(fields, " ")
			n := normalizeLine(newLine)
			if existing[n] {
				continue
			}
			existing[n] = true
			add = append(add, newLine)
		}
	}
	if len(add) == 0 {
		return 0, nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // our own known_hosts
	if err != nil {
		return 0, err
	}
	defer f.Close() //nolint:errcheck // checked via Sync below
	// Ensure we start on a fresh line.
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		if b, err := os.ReadFile(dest); err == nil && len(b) > 0 && b[len(b)-1] != '\n' { //nolint:gosec // our own file
			if _, err := f.WriteString("\n"); err != nil {
				return 0, err
			}
		}
	}
	if _, err := f.WriteString(strings.Join(add, "\n") + "\n"); err != nil {
		return 0, err
	}
	return len(add), f.Sync()
}

func readKnownHosts(dir, id string) ([]byte, bool) {
	for _, name := range []string{id, strings.ToUpper(id), strings.ToLower(id)} {
		b, err := os.ReadFile(filepath.Join(dir, name+".known_hosts")) //nolint:gosec // Secure Pipes data dir, read only
		if err == nil {
			return b, true
		}
	}
	return nil, false
}

func normalizeLine(l string) string {
	f := strings.Fields(strings.TrimSpace(l))
	if len(f) < 3 || strings.HasPrefix(f[0], "#") {
		return ""
	}
	return strings.ToLower(f[0]) + " " + f[1] + " " + f[2]
}

// --- tolerant value helpers ---

func str(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func toInt(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), true
	case uint64:
		if t > math.MaxInt32 {
			return 0, false
		}
		return int(t), true //nolint:gosec // bounded above
	case int32:
		return int(t), true
	case float64:
		return int(t), true
	case float32:
		return int(t), true
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		return n, err == nil
	}
	return 0, false
}

func intOr(v any, def int) int {
	if n, ok := toInt(v); ok {
		return n
	}
	return def
}

func port(v any, def int) int {
	n, ok := toInt(v)
	if !ok || n == 0 {
		return def
	}
	return n
}

func truthy(v any) bool { return truthyDefault(v, false) }

func truthyDefault(v any, def bool) bool {
	switch t := v.(type) {
	case nil:
		return def
	case bool:
		return t
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "1", "yes", "true", "y":
			return true
		case "0", "no", "false", "n":
			return false
		case "":
			return def
		}
		return def
	}
	if n, ok := toInt(v); ok {
		return n != 0
	}
	return def
}

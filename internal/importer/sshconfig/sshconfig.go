// Package sshconfig reads ~/.ssh/config (read-only) to suggest hosts and
// import LocalForward tunnels, and parses pasted `ssh -L` commands.
//
// Nothing here ever executes a command.
package sshconfig

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	sshcfg "github.com/kevinburke/ssh_config"

	"github.com/dk253/pipewrench/internal/config"
)

// Host is a concrete Host alias from an SSH config file.
type Host struct {
	Alias        string `json:"alias"`
	HostName     string `json:"hostName"`
	User         string `json:"user"`
	Port         int    `json:"port"`
	IdentityFile string `json:"identityFile,omitempty"`
	// UsesJump is true if the host needs ProxyJump/ProxyCommand, which
	// PipeWrench doesn't support yet.
	UsesJump bool `json:"usesJump"`
}

var presets = map[int]string{
	80:    "HTTP",
	443:   "HTTPS",
	1433:  "SQL Server",
	3000:  "Grafana",
	3306:  "MySQL",
	5432:  "Postgres",
	5672:  "RabbitMQ",
	6379:  "Redis",
	8080:  "HTTP",
	9200:  "Elasticsearch",
	11211: "Memcached",
	15672: "RabbitMQ Admin",
	27017: "MongoDB",
}

// PresetName returns the well-known service name for a port, or "".
func PresetName(port int) string { return presets[port] }

// DefaultName builds a tunnel name from a server and remote port, e.g.
// "staging MySQL" or "10.0.0.4 8081".
func DefaultName(server string, remotePort int) string {
	short := shortName(server)
	if p := PresetName(remotePort); p != "" {
		return short + " " + p
	}
	return fmt.Sprintf("%s %d", short, remotePort)
}

func shortName(host string) string {
	h := strings.Trim(host, "[]")
	if net.ParseIP(h) != nil {
		return h
	}
	if i := strings.IndexByte(h, '.'); i > 0 {
		return h[:i]
	}
	return h
}

// load parses path and any Include'd files (best effort), returning the
// root config (used for value lookups, which follow Includes) and every
// concrete alias found across all files, in file order.
func load(path string) (*sshcfg.Config, []string, error) {
	root, err := decodeFile(path)
	if err != nil || root == nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	var aliases []string
	visited := map[string]bool{}
	var walk func(p string, c *sshcfg.Config, depth int)
	walk = func(p string, c *sshcfg.Config, depth int) {
		abs, _ := filepath.Abs(p)
		if visited[abs] || depth > 5 {
			return
		}
		visited[abs] = true
		for _, h := range c.Hosts {
			for _, pat := range h.Patterns {
				a := pat.String()
				if a == "" || strings.ContainsAny(a, "*?!") || seen[a] {
					continue
				}
				seen[a] = true
				aliases = append(aliases, a)
			}
			for _, n := range h.Nodes {
				inc, ok := n.(*sshcfg.Include)
				if !ok {
					continue
				}
				for _, f := range includeFiles(p, inc) {
					if sub, err := decodeFile(f); err == nil && sub != nil {
						walk(f, sub, depth+1)
					}
				}
			}
		}
	}
	walk(path, root, 0)
	return root, aliases, nil
}

func decodeFile(path string) (*sshcfg.Config, error) {
	f, err := os.Open(path) //nolint:gosec // user's own ssh config, read only
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read only
	return sshcfg.Decode(f)
}

// includeFiles expands the globs of an Include directive. Relative paths
// are resolved against ~/.ssh, like OpenSSH does for user configs.
func includeFiles(from string, inc *sshcfg.Include) []string {
	fields := strings.Fields(inc.String())
	if len(fields) < 2 {
		return nil
	}
	sshDir := filepath.Dir(from)
	if h, err := os.UserHomeDir(); err == nil {
		sshDir = filepath.Join(h, ".ssh")
	}
	var out []string
	for _, g := range fields[1:] {
		if strings.HasPrefix(g, "#") {
			break
		}
		g = config.ExpandHome(strings.Trim(g, `"`))
		if !filepath.IsAbs(g) {
			g = filepath.Join(sshDir, g)
		}
		matches, _ := filepath.Glob(g)
		sort.Strings(matches)
		out = append(out, matches...)
	}
	return out
}

// LoadHosts returns the concrete Host aliases in an SSH config file.
// A missing file returns nil, nil.
func LoadHosts(path string) ([]Host, error) {
	cfg, aliases, err := load(path)
	if err != nil || cfg == nil {
		return nil, err
	}
	hosts := make([]Host, 0, len(aliases))
	for _, a := range aliases {
		hosts = append(hosts, resolveHost(cfg, a))
	}
	return hosts, nil
}

func get(cfg *sshcfg.Config, alias, key string) string {
	v, _ := cfg.Get(alias, key)
	return strings.TrimSpace(v)
}

func resolveHost(cfg *sshcfg.Config, alias string) Host {
	h := Host{Alias: alias, HostName: get(cfg, alias, "HostName"), User: get(cfg, alias, "User"), Port: config.DefaultSSHPort}
	if h.HostName == "" {
		h.HostName = alias
	}
	h.HostName = strings.ReplaceAll(h.HostName, "%h", alias)
	if p, err := strconv.Atoi(get(cfg, alias, "Port")); err == nil && p > 0 {
		h.Port = p
	}
	if ids, _ := cfg.GetAll(alias, "IdentityFile"); len(ids) > 0 {
		h.IdentityFile = strings.Trim(strings.TrimSpace(ids[0]), `"`)
	}
	pj := strings.ToLower(get(cfg, alias, "ProxyJump"))
	h.UsesJump = (pj != "" && pj != "none") || get(cfg, alias, "ProxyCommand") != ""
	return h
}

// CurrentUser is the computer's username (without a Windows domain), the
// usual default for SSH sign-in.
func CurrentUser() string { return currentUser() }

func currentUser() string {
	if u, err := user.Current(); err == nil {
		name := u.Username
		if i := strings.LastIndexByte(name, '\\'); i >= 0 { // DOMAIN\user on Windows
			name = name[i+1:]
		}
		return name
	}
	return ""
}

// LocalForwards turns every LocalForward under a concrete Host into a
// suggested tunnel. A missing file returns nil, nil.
func LocalForwards(path string) ([]config.Connection, error) {
	cfg, aliases, err := load(path)
	if err != nil || cfg == nil {
		return nil, err
	}
	now := time.Now().UTC()
	var out []config.Connection
	for _, a := range aliases {
		vals, _ := cfg.GetAll(a, "LocalForward")
		if len(vals) == 0 {
			continue
		}
		h := resolveHost(cfg, a)
		for _, v := range vals {
			bind, lport, rhost, rport, err := parseLocalForwardDirective(v)
			if err != nil {
				continue
			}
			c := config.NewConnection()
			c.Name = DefaultName(a, rport)
			c.SSHHost = h.HostName
			c.SSHPort = h.Port
			c.SSHUser = h.User
			if c.SSHUser == "" {
				c.SSHUser = currentUser()
			}
			c.IdentityFile = h.IdentityFile
			c.LocalBind = bind
			c.LocalPort = lport
			c.RemoteHost = rhost
			c.RemotePort = rport
			c.Revision = 1
			c.UpdatedAt = now
			c.UpdatedBy = config.ByImport
			out = append(out, c)
		}
	}
	return out, nil
}

// parseLocalForwardDirective parses an ssh_config LocalForward value:
// "[bind:]port host:hostport" (space separated).
func parseLocalForwardDirective(v string) (bind string, lport int, rhost string, rport int, err error) {
	f := strings.Fields(v)
	if len(f) != 2 {
		return "", 0, "", 0, fmt.Errorf("LocalForward %q: expected two values", v)
	}
	parts, err := splitColon(f[0])
	if err != nil {
		return "", 0, "", 0, err
	}
	bind = config.DefaultLocalBind
	switch len(parts) {
	case 1:
		lport, err = parsePort(parts[0])
	case 2:
		bind = normalizeBind(parts[0])
		lport, err = parsePort(parts[1])
	default:
		err = fmt.Errorf("bad local address %q", f[0])
	}
	if err != nil {
		return "", 0, "", 0, err
	}
	rp, err := splitColon(f[1])
	if err != nil || len(rp) != 2 {
		return "", 0, "", 0, fmt.Errorf("bad remote address %q", f[1])
	}
	rport, err = parsePort(rp[1])
	if err != nil {
		return "", 0, "", 0, err
	}
	return bind, lport, rp[0], rport, nil
}

// normalizeBind maps an explicit bind address. An empty bind address
// (":8080") means all interfaces, like OpenSSH.
func normalizeBind(b string) string {
	if b == "" {
		return "*"
	}
	return b
}

// splitColon splits on ':' while keeping [ipv6] brackets together
// (brackets are removed from the returned parts).
func splitColon(s string) ([]string, error) {
	var parts []string
	var cur strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '[':
			depth++
		case r == ']':
			if depth == 0 {
				return nil, fmt.Errorf("unbalanced ] in %q", s)
			}
			depth--
		case r == ':' && depth == 0:
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	if depth != 0 {
		return nil, fmt.Errorf("unbalanced [ in %q", s)
	}
	return append(parts, cur.String()), nil
}

func parsePort(s string) (int, error) {
	p, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("%q isn't a valid port (1–65535)", s)
	}
	return p, nil
}

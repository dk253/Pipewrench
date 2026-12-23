package sshconfig

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/dk253/pipewrench/internal/config"
)

// ParseSSHCommand turns a pasted `ssh -L ...` command into tunnels.
// The text is only tokenized and parsed; it is never executed.
// Each -L becomes one tunnel. notes explains anything ignored.
func ParseSSHCommand(cmd string) (conns []config.Connection, notes []string, err error) {
	args, err := tokenize(cmd)
	if err != nil {
		return nil, nil, err
	}
	if len(args) > 0 && (args[0] == "ssh" || strings.HasSuffix(args[0], "/ssh") || strings.EqualFold(args[0], "ssh.exe")) {
		args = args[1:]
	}
	if len(args) == 0 {
		return nil, nil, errors.New("paste an ssh command, like: ssh -L 3307:localhost:3306 user@host")
	}

	var (
		forwards []string
		port     int
		user     string
		identity string
		dest     string
	)
	note := func(format string, a ...any) { notes = append(notes, fmt.Sprintf(format, a...)) }
	// Flags that take a value, per ssh(1). Ones we don't use are noted.
	valueFlags := "BbcDEeFIiJLlmOoPpQRSWw"

	for i := 0; i < len(args); i++ {
		a := args[i]
		if dest != "" {
			// Everything after the destination is a remote command.
			note("The remote command %q is ignored", strings.Join(args[i:], " "))
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			dest = a
			continue
		}
		if a == "--" {
			if i+1 < len(args) {
				dest = args[i+1]
				i++
			}
			continue
		}
		// Walk a cluster of single-letter flags like -NfL.
		for j := 1; j < len(a); j++ {
			f := a[j]
			if !strings.ContainsRune(valueFlags, rune(f)) {
				switch f {
				case 'C':
					note("Compression (-C) isn't supported; ignored")
				case 'N', 'f', 'T', 'q', 'v', 'n', 'g', 'A', 'a', 'x', 'X', 'Y', 't', 'k', 'K', 's', 'G', 'M', '4', '6', 'V':
					// Harmless or irrelevant for a tunnel.
				default:
					note("Option -%c is ignored", f)
				}
				continue
			}
			// Value is the rest of this arg, or the next arg.
			val := a[j+1:]
			if val == "" {
				if i+1 >= len(args) {
					return nil, notes, fmt.Errorf("option -%c needs a value", f)
				}
				i++
				val = args[i]
			}
			switch f {
			case 'L':
				forwards = append(forwards, val)
			case 'p':
				p, perr := parsePort(val)
				if perr != nil {
					return nil, notes, fmt.Errorf("-p: %w", perr)
				}
				port = p
			case 'l':
				user = val
			case 'i':
				identity = val
			case 'J':
				note("Jump hosts (-J) aren't supported yet; the tunnel will connect directly")
			case 'o':
				k, v, _ := strings.Cut(val, "=")
				if v == "" {
					k, v, _ = strings.Cut(val, " ")
				}
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "port":
					p, perr := parsePort(v)
					if perr != nil {
						return nil, notes, fmt.Errorf("-o Port: %w", perr)
					}
					port = p
				case "user":
					user = strings.TrimSpace(v)
				case "identityfile":
					identity = strings.TrimSpace(v)
				case "localforward":
					fwd := strings.Fields(v)
					if len(fwd) == 2 {
						forwards = append(forwards, fwd[0]+":"+fwd[1])
					}
				case "proxyjump", "proxycommand":
					note("Jump hosts aren't supported yet; the tunnel will connect directly")
				default:
					note("Option -o %s is ignored", strings.TrimSpace(k))
				}
			case 'R':
				note("Remote forwards (-R) aren't supported; ignored")
			case 'D':
				note("SOCKS proxies (-D) aren't supported; ignored")
			default:
				note("Option -%c is ignored", f)
			}
			break // the value consumed the rest of the cluster
		}
	}

	if dest == "" {
		return nil, notes, errors.New("no server found; the command needs user@host at the end")
	}
	host, destUser, destPort, err := parseDestination(dest)
	if err != nil {
		return nil, notes, err
	}
	if destUser != "" {
		user = destUser
	}
	if destPort != 0 {
		port = destPort
	}
	if port == 0 {
		port = config.DefaultSSHPort
	}
	if user == "" {
		user = currentUser()
		note("No user given; using %q", user)
	}
	if len(forwards) == 0 {
		return nil, notes, errors.New("no -L port forward found; add one like -L 3307:localhost:3306")
	}

	now := time.Now().UTC()
	for _, f := range forwards {
		bind, lport, rhost, rport, ferr := parseDashL(f)
		if ferr != nil {
			return nil, notes, ferr
		}
		c := config.NewConnection()
		c.Name = DefaultName(host, rport)
		c.SSHHost = host
		c.SSHPort = port
		c.SSHUser = user
		c.IdentityFile = identity
		c.LocalBind = bind
		c.LocalPort = lport
		c.RemoteHost = rhost
		c.RemotePort = rport
		c.Revision = 1
		c.UpdatedAt = now
		c.UpdatedBy = config.ByUI
		conns = append(conns, c)
	}
	return conns, notes, nil
}

// parseDashL parses a -L value: [bind:]lport:rhost:rport.
func parseDashL(v string) (bind string, lport int, rhost string, rport int, err error) {
	parts, err := splitColon(v)
	if err != nil {
		return "", 0, "", 0, fmt.Errorf("-L %s: %w", v, err)
	}
	bind = config.DefaultLocalBind
	switch len(parts) {
	case 3:
	case 4:
		bind = normalizeBind(parts[0])
		parts = parts[1:]
	default:
		return "", 0, "", 0, fmt.Errorf("-L %s: expected localport:host:remoteport", v)
	}
	if lport, err = parsePort(parts[0]); err != nil {
		return "", 0, "", 0, fmt.Errorf("-L %s: local port %w", v, err)
	}
	rhost = strings.TrimSpace(parts[1])
	if rhost == "" {
		return "", 0, "", 0, fmt.Errorf("-L %s: missing remote host", v)
	}
	if rport, err = parsePort(parts[2]); err != nil {
		return "", 0, "", 0, fmt.Errorf("-L %s: remote port %w", v, err)
	}
	return bind, lport, rhost, rport, nil
}

// parseDestination parses [user@]host or ssh://[user@]host[:port].
func parseDestination(d string) (host, user string, port int, err error) {
	if strings.HasPrefix(d, "ssh://") {
		u, perr := url.Parse(d)
		if perr != nil || u.Hostname() == "" {
			return "", "", 0, fmt.Errorf("can't read server address %q", d)
		}
		if u.Port() != "" {
			if port, err = parsePort(u.Port()); err != nil {
				return "", "", 0, err
			}
		}
		return u.Hostname(), u.User.Username(), port, nil
	}
	if i := strings.LastIndexByte(d, '@'); i >= 0 {
		user, d = d[:i], d[i+1:]
	}
	host = strings.Trim(d, "[]")
	if host == "" || strings.ContainsAny(host, "/ ") {
		return "", "", 0, fmt.Errorf("can't read server address %q", d)
	}
	return host, user, 0, nil
}

// tokenize splits a command line like a POSIX shell would for quoting and
// backslashes. It doesn't expand variables or globs, and never runs anything.
// Line continuations ("\" + newline) are joined.
func tokenize(s string) ([]string, error) {
	var (
		out     []string
		cur     strings.Builder
		inTok   bool
		single  bool
		double  bool
		escaped bool
	)
	for _, r := range s {
		switch {
		case escaped:
			if r != '\n' {
				cur.WriteRune(r)
				inTok = true
			}
			escaped = false
		case single:
			if r == '\'' {
				single = false
			} else {
				cur.WriteRune(r)
			}
		case double:
			switch r {
			case '"':
				double = false
			case '\\':
				escaped = true
			default:
				cur.WriteRune(r)
			}
		case r == '\\':
			escaped = true
		case r == '\'':
			single, inTok = true, true
		case r == '"':
			double, inTok = true, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
		case r == ';' || r == '|' || r == '&':
			// Stop at shell control operators; only the first command matters.
			if inTok {
				out = append(out, cur.String())
			}
			return out, nil
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}
	if single || double {
		return nil, errors.New("unclosed quote in the command")
	}
	if inTok {
		out = append(out, cur.String())
	}
	// Drop a leading "$ " prompt if someone pasted it.
	if len(out) > 0 && (out[0] == "$" || out[0] == "%" || out[0] == ">") {
		out = out[1:]
	}
	return out, nil
}

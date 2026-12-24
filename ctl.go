package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dk253/pipewrench/internal/control"
)

// runCtl implements `pipewrench ctl …`.
func runCtl(args []string) int {
	if len(args) == 0 {
		fmt.Println(usage)
		return 2
	}
	jsonOut := false
	restart := false
	allowLAN := false
	var pos []string
	for _, a := range args {
		switch a {
		case "--json":
			jsonOut = true
		case "--restart":
			restart = true
		case "--allow-lan":
			allowLAN = true
		default:
			pos = append(pos, a)
		}
	}
	c, err := control.Connect(control.ClientCLI)
	if err != nil {
		fmt.Fprintln(os.Stderr, "PipeWrench isn't running. Open it first.")
		return 1
	}
	defer c.Close() //nolint:errcheck // exiting

	cmd := pos[0]
	arg := strings.Join(pos[1:], " ")
	var out json.RawMessage
	switch cmd {
	case "list", "ls", "status":
		err = c.Call("list", nil, &out)
		if err == nil && !jsonOut {
			var ts []control.TunnelInfo
			_ = json.Unmarshal(out, &ts)
			printTable(ts)
			return 0
		}
	case "get", "show":
		err = c.Call("get", map[string]any{"id": arg}, &out)
		if err == nil && !jsonOut {
			var t control.TunnelInfo
			_ = json.Unmarshal(out, &t)
			printTunnel(t)
			return 0
		}
	case "on", "up", "start":
		err = c.Call("start", map[string]any{"id": arg}, &out)
		if err == nil && !jsonOut {
			var t control.TunnelInfo
			_ = json.Unmarshal(out, &t)
			fmt.Printf("%s: %s\n", t.Name, describe(t))
			return 0
		}
	case "off", "down", "stop":
		err = c.Call("stop", map[string]any{"id": arg}, &out)
		if err == nil && !jsonOut {
			fmt.Printf("%s: off\n", arg)
			return 0
		}
	case "add":
		b, rerr := io.ReadAll(os.Stdin)
		if rerr != nil {
			err = rerr
			break
		}
		var spec map[string]any
		if err = json.Unmarshal(b, &spec); err != nil {
			err = fmt.Errorf("stdin must be a JSON tunnel spec: %w", err)
			break
		}
		err = c.Call("add", map[string]any{"tunnel": spec, "allowLanExposure": allowLAN}, &out)
	case "set":
		if len(pos) < 3 {
			err = errors.New("usage: pipewrench ctl set NAME key=value …")
			break
		}
		name := pos[1]
		changes := map[string]any{}
		for _, kv := range pos[2:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				err = fmt.Errorf("expected key=value, got %q", kv)
				break
			}
			changes[k] = parseValue(v)
		}
		if err == nil {
			err = c.Call("update", map[string]any{"id": name, "changes": changes, "restart": restart, "allowLanExposure": allowLAN}, &out)
		}
	case "rm", "remove", "delete":
		err = c.Call("remove", map[string]any{"id": arg}, &out)
		if err == nil && !jsonOut {
			fmt.Printf("Deleted %s (undo: pipewrench ctl undo)\n", arg)
			return 0
		}
	case "undo":
		err = c.Call("undo", nil, &out)
	case "test":
		err = c.Call("test", map[string]any{"id": arg}, &out)
		if err == nil && !jsonOut {
			var r struct {
				OK        bool   `json:"ok"`
				Confirmed *bool  `json:"confirmed"`
				Error     string `json:"error"`
				Message   string `json:"message"`
			}
			_ = json.Unmarshal(out, &r)
			if r.OK && r.Confirmed != nil && !*r.Confirmed {
				fmt.Println("~", r.Message)
				return 0
			}
			if r.OK {
				fmt.Println("✓", r.Message)
				return 0
			}
			fmt.Println("✕", r.Error)
			return 1
		}
	case "export":
		return ctlExport(c, pos[1:])
	case "import":
		return ctlImport(c, pos[1:], jsonOut, allowLAN)
	case "open":
		err = c.Call("show", nil, &out)
	default:
		fmt.Fprintln(os.Stderr, "unknown command:", cmd)
		fmt.Println(usage)
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(out) > 0 {
		var pretty any
		_ = json.Unmarshal(out, &pretty)
		b, _ := json.MarshalIndent(pretty, "", "  ")
		fmt.Println(string(b))
	}
	return 0
}

func parseValue(v string) any {
	if i, err := strconv.Atoi(v); err == nil {
		return i
	}
	if b, err := strconv.ParseBool(v); err == nil {
		return b
	}
	return v
}

func describe(t control.TunnelInfo) string {
	switch t.State {
	case "connected":
		return "on — connect to " + t.ConnectTo
	case "off":
		return "off"
	}
	s := string(t.State) + " — " + t.Message
	if t.NextRetry != nil {
		s += fmt.Sprintf(" (next try in %s)", time.Until(*t.NextRetry).Round(time.Second))
	}
	return s
}

func printTable(ts []control.TunnelInfo) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "\tNAME\tLOCAL\tVIA\tSTATE") //nolint:errcheck // stdout
	for _, t := range ts {
		glyph := "○"
		switch t.State {
		case "connected":
			glyph = "●"
		case "connecting":
			glyph = "◌"
		case "reconnecting", "degraded":
			glyph = "◐"
		case "needsYou":
			glyph = "!"
		case "problem":
			glyph = "✕"
		}
		local := fmt.Sprintf("%s:%d", t.LocalBind, t.LocalPort)
		if t.LANExposed {
			local += " ⚠"
		}
		via := viaLabel(t)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", glyph, t.Name, local, via, describe(t)) //nolint:errcheck // stdout
	}
	_ = w.Flush()
}

func viaLabel(t control.TunnelInfo) string {
	if t.Transport == "ssm" {
		via := t.SSMTarget + " (AWS"
		if t.AWSProfile != "" {
			via += " " + t.AWSProfile
		}
		if t.AWSRegion != "" {
			via += " " + t.AWSRegion
		}
		return via + ")"
	}
	via := t.SSHUser + "@" + t.SSHHost
	if t.SSHPort != 22 {
		via += fmt.Sprintf(":%d", t.SSHPort)
	}
	return via
}

func printTunnel(t control.TunnelInfo) {
	fmt.Printf("%s\n  %s\n  via %s → %s:%d, open on %s:%d\n", t.Name, describe(t), viaLabel(t), t.RemoteHost, t.RemotePort, t.LocalBind, t.LocalPort)
	if t.Waiting != "" {
		fmt.Println("  " + t.Waiting)
	}
	if len(t.Activity) > 0 {
		fmt.Println("  Activity:")
		start := 0
		if len(t.Activity) > 15 {
			start = len(t.Activity) - 15
		}
		for _, a := range t.Activity[start:] {
			fmt.Printf("    %s  %s\n", a.Time.Format("15:04:05"), a.Message)
		}
	}
}

// takeFlag removes "--name value" (or "--name=value") from args.
func takeFlag(args []string, names ...string) (string, []string, bool) {
	for i := 0; i < len(args); i++ {
		for _, n := range names {
			if args[i] == n && i+1 < len(args) {
				return args[i+1], append(append([]string{}, args[:i]...), args[i+2:]...), true
			}
			if v, ok := strings.CutPrefix(args[i], n+"="); ok {
				return v, append(append([]string{}, args[:i]...), args[i+1:]...), true
			}
		}
	}
	return "", args, false
}

func takeBool(args []string, name string) (bool, []string) {
	for i, a := range args {
		if a == name {
			return true, append(append([]string{}, args[:i]...), args[i+1:]...)
		}
	}
	return false, args
}

// ctlExport: pipewrench ctl export NAME… [--no-users] [-o FILE]
func ctlExport(c *control.Client, args []string) int {
	file, args, _ := takeFlag(args, "-o", "--output")
	noUsers, args := takeBool(args, "--no-users")
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, `usage: pipewrench ctl export "Tunnel name" … [--no-users] [-o team.pipewrench]`)
		return 2
	}
	var out struct {
		Data string `json:"data"`
	}
	if err := c.Call("export", map[string]any{"names": args, "includeUsers": !noUsers}, &out); err != nil {
		fmt.Fprintln(os.Stderr, sentence(err))
		return 1
	}
	if file == "" {
		fmt.Print(out.Data)
		return 0
	}
	if !strings.HasSuffix(strings.ToLower(file), ".pipewrench") {
		file += ".pipewrench"
	}
	if err := os.WriteFile(file, []byte(out.Data), 0o600); err != nil { //nolint:gosec // the user named this file
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "Exported %d tunnel(s) to %s. No passwords or key files are included.\n", len(args), file)
	return 0
}

// ctlImport: pipewrench ctl import FILE [--user NAME] [--profile OLD=NEW]… [--allow-lan] [--dry-run]
// Tunnels from a file are made private (127.0.0.1) unless --allow-lan.
func ctlImport(c *control.Client, args []string, jsonOut, allowLAN bool) int {
	user, args, _ := takeFlag(args, "--user")
	profiles := map[string]string{}
	for {
		v, rest, ok := takeFlag(args, "--profile")
		if !ok {
			break
		}
		args = rest
		from, to, found := strings.Cut(v, "=")
		if !found {
			fmt.Fprintln(os.Stderr, "--profile takes OLD=NEW (NEW may be empty for your default credentials)")
			return 2
		}
		profiles[from] = to
	}
	dry, args := takeBool(args, "--dry-run")
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: pipewrench ctl import FILE [--user NAME] [--profile OLD=NEW] [--allow-lan] [--dry-run]")
		return 2
	}
	data, err := os.ReadFile(args[0]) //nolint:gosec // the user named this file
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var prev struct {
		Tunnels []struct {
			Name      string `json:"name"`
			LocalPort int    `json:"localPort"`
			LocalBind string `json:"localBind"`
		} `json:"tunnels"`
		Skipped         []string `json:"skipped"`
		Existing        int      `json:"existing"`
		NeedsUser       bool     `json:"needsUser"`
		DefaultUser     string   `json:"defaultUser"`
		MissingProfiles []string `json:"missingProfiles"`
		Clashes         []string `json:"clashes"`
	}
	var raw json.RawMessage
	if err := c.Call("importPreview", map[string]any{"data": string(data)}, &raw); err != nil {
		fmt.Fprintln(os.Stderr, sentence(err))
		return 1
	}
	_ = json.Unmarshal(raw, &prev)
	if dry && jsonOut {
		fmt.Println(string(raw))
		return 0
	}
	if len(prev.Tunnels) > 0 {
		fmt.Printf("%d new tunnel(s) in %s:\n", len(prev.Tunnels), args[0])
	}
	lan := 0
	for _, t := range prev.Tunnels {
		fmt.Printf("  %s  (localhost:%d)\n", t.Name, t.LocalPort)
		if t.LocalBind != "" && t.LocalBind != "127.0.0.1" && t.LocalBind != "localhost" && t.LocalBind != "::1" {
			lan++
		}
	}
	if prev.Existing > 0 {
		fmt.Printf("  You already have %d of them; those are skipped.\n", prev.Existing)
	}
	for _, s := range prev.Skipped {
		fmt.Println("  Skipped:", s)
	}
	for _, s := range prev.Clashes {
		fmt.Println("  Note: port", s)
	}
	if len(prev.Tunnels) == 0 {
		fmt.Println("Nothing new to import.")
		return 0
	}
	if prev.NeedsUser && user == "" {
		fmt.Printf("  Some servers have no username in the file; using %q (change with --user).\n", prev.DefaultUser)
	}
	for _, p := range prev.MissingProfiles {
		if _, ok := profiles[p]; !ok {
			fmt.Printf("  You have no AWS profile named %q; map it with --profile %s=YOURS.\n", p, p)
		}
	}
	if lan > 0 {
		if allowLAN {
			fmt.Printf("  %d will be open to everyone on your network (--allow-lan).\n", lan)
		} else {
			fmt.Printf("  %d asked to be open to your network; they'll be private to this computer (add --allow-lan to keep that).\n", lan)
		}
	}
	if dry {
		return 0
	}
	var res struct {
		Imported int `json:"imported"`
	}
	err = c.Call("import", map[string]any{"data": string(data), "import": map[string]any{
		"user": user, "profiles": profiles, "makePrivate": !allowLAN,
	}}, &res)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("Imported %d tunnel(s). They're off until you turn them on.\n", res.Imported)
	return 0
}

// sentence capitalises an error message for people to read.
func sentence(err error) string {
	m := err.Error()
	if m == "" {
		return m
	}
	return strings.ToUpper(m[:1]) + m[1:]
}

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

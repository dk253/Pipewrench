// PipeWrench keeps SSH and AWS Session Manager tunnels open.
//
//	pipewrench              run the menu bar / tray app
//	pipewrench --background run the app without opening its window (login)
//	pipewrench --headless   run tunnels + control API with no UI (tests, servers)
//	pipewrench ctl …        control the running app from a terminal
//	pipewrench mcp          MCP server for Claude (stdio)
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/dk253/pipewrench/internal/control"
	"github.com/dk253/pipewrench/internal/manager"
	"github.com/dk253/pipewrench/internal/mcp"
	"github.com/dk253/pipewrench/internal/platform"
	"github.com/dk253/pipewrench/internal/ui"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	args := os.Args[1:]
	background, headless := false, false
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--background":
			background = true
		case a == "--headless":
			headless = true
		case a == "--data-dir" && i+1 < len(args):
			platform.SetDataDir(args[i+1])
			i++
		case strings.HasPrefix(a, "--data-dir="):
			platform.SetDataDir(strings.TrimPrefix(a, "--data-dir="))
		case strings.HasPrefix(a, "-psn_"): // macOS Finder launch arg
		default:
			rest = append(rest, a)
		}
	}
	if len(rest) > 0 {
		switch rest[0] {
		case "mcp":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			err := mcp.Run(ctx, mcp.Options{})
			stop()
			if err != nil && !errors.Is(err, context.Canceled) {
				fmt.Fprintln(os.Stderr, "pipewrench mcp:", err)
				os.Exit(1)
			}
			return
		case "ctl":
			attachConsole()
			os.Exit(runCtl(rest[1:]))
		case "version", "--version":
			attachConsole()
			fmt.Println("PipeWrench", manager.Version)
			return
		case "help", "--help", "-h":
			attachConsole()
			fmt.Println(usage)
			return
		}
	}
	if err := runApp(headless, background); err != nil {
		fmt.Fprintln(os.Stderr, "PipeWrench:", err)
		os.Exit(1)
	}
}

const usage = `PipeWrench keeps SSH and AWS Session Manager tunnels open.

  pipewrench                 open the app
  pipewrench ctl list        list tunnels and their state
  pipewrench ctl on NAME     turn a tunnel on (also: up)
  pipewrench ctl off NAME    turn a tunnel off (also: down)
  pipewrench ctl get NAME    details and recent activity
  pipewrench ctl add         create a tunnel from JSON on stdin
  pipewrench ctl set NAME key=value… [--restart] [--allow-lan]
  pipewrench ctl rm NAME     delete a tunnel (undo: pipewrench ctl undo)
  pipewrench ctl test NAME   check sign-in and the remote service
  pipewrench ctl export NAME… [--no-users] [-o FILE]   share tunnels (no secrets)
  pipewrench ctl import FILE [--user NAME] [--profile OLD=NEW] [--allow-lan] [--dry-run]
  pipewrench mcp             MCP server for Claude (stdio)`

func runApp(headless, background bool) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	srv := &control.Server{}
	if err := srv.Listen(); err != nil {
		if errors.Is(err, control.ErrAlreadyRunning) {
			// Hand off to the running instance: open its window.
			if c, cerr := control.Connect(control.ClientCLI); cerr == nil {
				_ = c.Call("show", nil, nil)
				_ = c.Close()
			}
			return nil
		}
		return fmt.Errorf("control socket: %w", err)
	}

	m, err := manager.New(manager.Options{Headless: headless})
	if err != nil {
		return err
	}
	defer m.Shutdown()
	m.Run(ctx)

	var showMu sync.Mutex
	var show func()
	srv.M = m
	srv.OnShow = func() {
		showMu.Lock()
		f := show
		showMu.Unlock()
		if f != nil {
			f()
		}
	}
	go srv.Serve(ctx)

	if headless {
		<-ctx.Done()
		return nil
	}
	dist, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		return err
	}
	snap := m.Snapshot()
	showOnStart := !background || snap.Notice != "" || len(snap.Tunnels) == 0
	return ui.Run(ctx, m, dist, showOnStart, func(f func()) {
		showMu.Lock()
		show = f
		showMu.Unlock()
	})
}

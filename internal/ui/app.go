// Package ui wires the manager to Wails: the tray menu, the windows, OS
// notifications, and the service the frontend calls.
package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/dock"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/dk253/pipewrench/internal/awsx"
	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/importer/sshconfig"
	"github.com/dk253/pipewrench/internal/manager"
	"github.com/dk253/pipewrench/internal/platform"
	"github.com/dk253/pipewrench/internal/tunnel"
	"github.com/dk253/pipewrench/internal/update"
)

// Shell is the running GUI.
type Shell struct {
	// pendingFile is the .pipewrench file being previewed for import.
	pendingMu   sync.Mutex
	pendingFile []byte

	m           *manager.Manager
	app         *application.App
	tray        *application.SystemTray
	main        *application.WebviewWindow
	notes       *notifications.NotificationService
	dock        *dock.DockService
	menuMu      sync.Mutex
	lastMenuKey string
	trayState   string
	upd         *updater
	windowShown atomic.Bool
}

// Run starts the GUI and blocks until quit.
func Run(ctx context.Context, m *manager.Manager, assets fs.FS, showOnStart bool, onReady func(show func())) error {
	s := &Shell{m: m, notes: notifications.New(), dock: dock.New()}
	svc := &Service{s: s}
	s.upd = newUpdater(s)
	s.app = application.New(application.Options{
		Name:        "PipeWrench",
		Description: "Keeps your SSH tunnels open",
		Services: []application.Service{
			application.NewService(svc),
			application.NewService(s.notes),
			application.NewService(s.dock),
		},
		Assets: application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Mac: application.MacOptions{
			ActivationPolicy: application.ActivationPolicyAccessory,
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Windows: application.WindowsOptions{},
	})

	s.main = s.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:      "main",
		Title:     "PipeWrench",
		Width:     860,
		Height:    560,
		MinWidth:  640,
		MinHeight: 420,
		Hidden:    true,
		URL:       "/",
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 38,
			TitleBar:                application.MacTitleBarHiddenInsetUnified,
			Backdrop:                application.MacBackdropNormal,
		},
		BackgroundType: application.BackgroundTypeSolid,
	})
	s.main.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		s.hideMain()
	})

	s.tray = s.app.SystemTray.New()
	s.tray.SetTooltip("PipeWrench")
	s.setTrayIcon(TrayIdle)
	if runtime.GOOS == "windows" {
		s.tray.OnClick(func() { s.tray.OpenMenu() })
		s.tray.OnDoubleClick(func() { s.ShowMain("") })
	}
	s.rebuildMenu(true)

	// Reopen (clicking the app in Finder / Spotlight while running).
	s.app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) {
		s.ShowMain("")
	})

	m.OnNotify(func(n manager.Notification) { s.sendNotification(n) })
	s.notes.OnNotificationResponse(func(r notifications.NotificationResult) {
		if r.Error != nil {
			return
		}
		id, _ := r.Response.UserInfo["tunnelId"].(string)
		s.ShowMain(id)
	})

	// Rebuild tray + push state to the window on every change (debounced).
	ch, unsub := m.Subscribe()
	defer unsub()
	go func() {
		var pending bool
		t := time.NewTimer(time.Hour)
		t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
				if !pending {
					pending = true
					t.Reset(200 * time.Millisecond)
				}
			case <-t.C:
				pending = false
				s.rebuildMenu(false)
				s.app.Event.Emit("pw:changed")
			}
		}
	}()
	// Countdown text ("next try in 12s") needs a periodic refresh.
	go func() {
		tk := time.NewTicker(time.Second)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
				s.rebuildMenu(false)
			}
		}
	}()

	s.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		if runtime.GOOS == "darwin" {
			_, _ = s.notes.RequestNotificationAuthorization()
		}
		if showOnStart {
			s.ShowMain("")
		}
		if onReady != nil {
			onReady(func() { s.ShowMain("") })
		}
		go s.upd.run(ctx)
	})
	go func() {
		<-ctx.Done()
		s.app.Quit()
	}()
	return s.app.Run()
}

// ShowMain opens the main window, optionally selecting a tunnel.
func (s *Shell) ShowMain(tunnelID string) {
	// The dock helpers dispatch_sync onto the main queue, so they must run on
	// a background goroutine; ShowMain itself may be called on the main thread.
	s.windowShown.Store(true)
	go func() {
		if runtime.GOOS == "darwin" {
			s.dock.ShowAppIcon()
		}
		application.InvokeAsync(func() {
			s.main.Show()
			s.main.Focus()
			s.app.Show()
			if tunnelID != "" {
				s.app.Event.Emit("pw:select", tunnelID)
			}
		})
	}()
}

// ShowSettings opens the settings view.
func (s *Shell) ShowSettings() {
	s.ShowMain("")
	s.app.Event.Emit("pw:settings")
}

func (s *Shell) hideMain() {
	s.windowShown.Store(false)
	application.InvokeAsync(func() {
		s.main.Hide()
	})
	if runtime.GOOS == "darwin" {
		go s.dock.HideAppIcon()
	}
}

func (s *Shell) setTrayIcon(state string) {
	if s.trayState == state {
		return
	}
	s.trayState = state
	dark, light := TrayIcon(state)
	if runtime.GOOS == "darwin" {
		s.tray.SetTemplateIcon(dark)
		return
	}
	s.tray.SetIcon(dark)
	s.tray.SetDarkModeIcon(light)
}

func (s *Shell) sendNotification(n manager.Notification) {
	_ = s.notes.SendNotification(notifications.NotificationOptions{
		ID:    fmt.Sprintf("pw-%d", time.Now().UnixNano()),
		Title: n.Title,
		Body:  n.Body,
		Data:  map[string]any{"tunnelId": n.TunnelID},
	})
}

// --- tray menu ---

// stateDot is a colour dot for a tray menu row, so open tunnels stand out.
// Emoji rather than menu-item images: Wails' NSMenuItem images don't show in
// the macOS status menu, and emoji render in colour on every platform.
func stateDot(s tunnel.State) string {
	switch s {
	case tunnel.StateConnected:
		return "🟢"
	case tunnel.StateConnecting, tunnel.StateReconnecting, tunnel.StateDegraded:
		return "🟡"
	case tunnel.StateNeedsYou:
		return "🟠"
	case tunnel.StateProblem:
		return "🔴"
	default:
		return "⚪"
	}
}

// caption is the second, indented line shown under an "on" tunnel.
func caption(v manager.TunnelView) (text string, actionable bool) {
	st := v.Status
	switch st.State {
	case tunnel.StateOff:
		return "", false
	case tunnel.StateConnected:
		return v.Config.LocalAddress(), false
	case tunnel.StateConnecting:
		return "Connecting…", false
	case tunnel.StateReconnecting:
		msg := st.Message
		if st.NextRetry != nil {
			secs := int(time.Until(*st.NextRetry).Round(time.Second).Seconds())
			if secs > 0 {
				return fmt.Sprintf("%s · retrying in %ds", msg, secs), false
			}
		}
		return msg + " · retrying…", false
	case tunnel.StateDegraded:
		return st.Message, false
	case tunnel.StateNeedsYou, tunnel.StateProblem:
		return st.Message + "…", true
	}
	return st.Message, false
}

func (s *Shell) rebuildMenu(force bool) {
	snap := s.m.Snapshot()
	// Key on what's visible so the 1s ticker doesn't rebuild needlessly.
	var key strings.Builder
	anyOn, attention, allHealthy := false, false, true
	for _, v := range snap.Tunnels {
		if !v.Config.ShowInMenu {
			continue
		}
		cap, _ := caption(v)
		fmt.Fprintf(&key, "%s|%s|%s|%s|%v\n", v.Config.ID, v.Config.Name, v.Folder, v.Status.State, cap)
		if v.On {
			anyOn = true
			switch v.Status.State {
			case tunnel.StateNeedsYou, tunnel.StateProblem:
				attention = true
				allHealthy = false
			case tunnel.StateConnected:
			case tunnel.StateReconnecting, tunnel.StateConnecting, tunnel.StateDegraded:
				allHealthy = false
				if !v.Status.Since.IsZero() && time.Since(v.Status.Since) > 60*time.Second {
					attention = true
				}
			}
		}
	}
	trayState := TrayIdle
	switch {
	case attention:
		trayState = TrayAttention
	case anyOn && allHealthy:
		trayState = TrayHealthy
	case anyOn:
		trayState = TrayHealthy
	}
	s.menuMu.Lock()
	defer s.menuMu.Unlock()
	upVer, showUp := s.upd.readyVersion()
	k := fmt.Sprintf("%s%s|%s%v", key.String(), trayState, upVer, showUp)
	if !force && k == s.lastMenuKey {
		return
	}
	s.lastMenuKey = k

	menu := s.app.NewMenu()
	if len(snap.Tunnels) == 0 {
		menu.Add("No tunnels yet").SetEnabled(false)
		menu.Add("New Tunnel…").OnClick(func(*application.Context) { s.ShowMain(""); s.app.Event.Emit("pw:new") })
	}
	for i, v := range trayOrder(snap) {
		if v.header != "" {
			if i > 0 {
				menu.AddSeparator()
			}
			menu.Add(v.header).SetEnabled(false)
			continue
		}
		if v.separator {
			menu.AddSeparator()
			continue
		}
		v := v.TunnelView
		state := v.Status.State
		if !v.On {
			state = tunnel.StateOff
		}
		item := menu.Add(stateDot(state) + "  " + v.Config.Name)
		item.OnClick(func(*application.Context) { _ = s.m.Toggle(v.Config.ID) })
		if cap, actionable := caption(v); cap != "" {
			ci := menu.Add("      " + cap)
			switch {
			case actionable:
				ci.OnClick(func(*application.Context) { s.ShowMain(v.Config.ID) })
			case v.Status.State == tunnel.StateConnected:
				// Clicking the address copies it.
				addr := v.Config.LocalAddress()
				ci.SetTooltip("Click to copy " + addr)
				ci.OnClick(func(*application.Context) { s.app.Clipboard.SetText(addr) })
			default:
				ci.SetEnabled(false)
			}
		}
	}
	menu.AddSeparator()
	if anyOn {
		menu.Add("Turn All Off").OnClick(func(*application.Context) { s.m.TurnAllOff() })
		menu.AddSeparator()
	}
	if showUp {
		menu.Add("Restart to Update to " + upVer).OnClick(func(*application.Context) { go s.upd.Install(true) })
		menu.AddSeparator()
	}
	menu.Add("Open PipeWrench…").SetAccelerator("CmdOrCtrl+O").OnClick(func(*application.Context) { s.ShowMain("") })
	menu.Add("Settings…").SetAccelerator("CmdOrCtrl+,").OnClick(func(*application.Context) { s.ShowSettings() })
	menu.Add("About PipeWrench…").OnClick(func(*application.Context) { s.ShowAbout() })
	menu.Add("Quit PipeWrench").SetAccelerator("CmdOrCtrl+Q").OnClick(func(*application.Context) { s.quit() })
	application.InvokeAsync(func() {
		s.tray.SetMenu(menu)
		s.setTrayIcon(trayState)
	})
}

// trayItem is a tunnel row, a folder header, or a separator.
type trayItem struct {
	manager.TunnelView
	header    string
	separator bool
}

// trayOrder lists tunnels shown in the menu: each folder (alphabetical)
// under its name, then the tunnels not in a folder. Without folders it's the
// plain alphabetical list.
func trayOrder(snap manager.Snapshot) []trayItem {
	byFolder := map[string][]manager.TunnelView{}
	for _, v := range snap.Tunnels {
		if v.Config.ShowInMenu {
			byFolder[v.Folder] = append(byFolder[v.Folder], v)
		}
	}
	var out []trayItem
	for _, d := range snap.Folders {
		if len(byFolder[d.Name]) == 0 {
			continue
		}
		out = append(out, trayItem{header: d.Name})
		for _, v := range byFolder[d.Name] {
			out = append(out, trayItem{TunnelView: v})
		}
	}
	if loose := byFolder[""]; len(loose) > 0 {
		if len(out) > 0 {
			out = append(out, trayItem{separator: true})
		}
		for _, v := range loose {
			out = append(out, trayItem{TunnelView: v})
		}
	}
	return out
}

// --- frontend service ---

// Service is bound to the frontend. Every method is an explicit, narrow
// operation: no generic exec, file read or config write.
type Service struct{ s *Shell }

// ServiceName for Wails.
func (svc *Service) ServiceName() string { return "PipeWrench" }

// Snapshot returns all tunnels and settings.
func (svc *Service) Snapshot() manager.Snapshot { return svc.s.m.Snapshot() }

// Activity returns a tunnel's recent events.
func (svc *Service) Activity(id string) []manager.ActivityEntry { return svc.s.m.Activity(id) }

// Toggle turns a tunnel on or off.
func (svc *Service) Toggle(id string) error { return svc.s.m.Toggle(id) }

// SetOn turns a tunnel on or off explicitly.
func (svc *Service) SetOn(id string, on bool) error {
	if on {
		_, err := svc.s.m.TurnOn(id)
		return err
	}
	return svc.s.m.TurnOff(id)
}

// SaveResult is returned by Save.
type SaveResult struct {
	Tunnel         config.Connection   `json:"tunnel"`
	PendingRestart bool                `json:"pendingRestart"`
	Errors         []config.FieldError `json:"errors,omitempty"`
}

// Save creates (empty ID) or updates a tunnel. Validation errors come back
// in Errors rather than as an exception.
func (svc *Service) Save(c config.Connection, restart, turnOn bool) (SaveResult, error) {
	var res SaveResult
	var err error
	if c.ID == "" {
		res.Tunnel, err = svc.s.m.Add(c, config.ByUI)
	} else {
		var ur manager.UpdateResult
		ur, err = svc.s.m.Update(c, c.Revision, restart, config.ByUI)
		res.Tunnel, res.PendingRestart = ur.Tunnel, ur.PendingRestart
	}
	var ve *config.ValidationError
	if errors.As(err, &ve) {
		res.Errors = ve.Fields
		return res, nil
	}
	if err != nil {
		return res, err
	}
	if turnOn {
		_, _ = svc.s.m.TurnOn(res.Tunnel.ID)
	}
	return res, nil
}

// Validate checks a tunnel without saving it.
func (svc *Service) Validate(c config.Connection) []config.FieldError {
	c.Trim()
	c.ApplyDefaults()
	snap := svc.s.m.Snapshot()
	others := make([]config.Connection, 0, len(snap.Tunnels))
	for _, v := range snap.Tunnels {
		others = append(others, v.Config)
	}
	var ve *config.ValidationError
	if err := c.Validate(others); errors.As(err, &ve) {
		return ve.Fields
	}
	return nil
}

// NewTunnel returns a blank tunnel with defaults.
func (svc *Service) NewTunnel() config.Connection {
	c := config.NewConnection()
	c.ID = ""
	return c
}

// Remove deletes a tunnel (undoable).
func (svc *Service) Remove(id string) error {
	_, err := svc.s.m.Remove(id, config.ByUI)
	return err
}

// Undo restores the last deleted tunnel.
func (svc *Service) Undo() (config.Connection, error) { return svc.s.m.Undo(config.ByUI) }

// Duplicate copies a tunnel.
func (svc *Service) Duplicate(id string) (config.Connection, error) {
	return svc.s.m.Duplicate(id, config.ByUI)
}

// CreateFolder adds an empty folder.
func (svc *Service) CreateFolder(name string) (config.Folder, error) {
	return svc.s.m.CreateFolder(name, config.ByUI)
}

// RenameFolder renames a folder.
func (svc *Service) RenameFolder(id, name string) (config.Folder, error) {
	return svc.s.m.RenameFolder(id, name, config.ByUI)
}

// DeleteFolder removes a folder, keeping its tunnels. It returns the IDs of
// the tunnels that were in it, for Undo.
func (svc *Service) DeleteFolder(id string) ([]string, error) {
	return svc.s.m.DeleteFolder(id, config.ByUI)
}

// MoveToFolder files tunnels under a folder ("" for none).
func (svc *Service) MoveToFolder(ids []string, folderID string) (int, error) {
	return svc.s.m.MoveToFolder(ids, folderID, config.ByUI)
}

// TurnAllOff stops every tunnel.
func (svc *Service) TurnAllOff() { svc.s.m.TurnAllOff() }

// Retry retries a tunnel now.
func (svc *Service) Retry(id string) { svc.s.m.Retry(id) }

// ProvidePassphrase unlocks a key.
func (svc *Service) ProvidePassphrase(keyPath, passphrase string, remember bool) error {
	return svc.s.m.ProvidePassphrase(keyPath, passphrase, remember)
}

// ProvidePassword stores a password for a tunnel's server.
func (svc *Service) ProvidePassword(id, password string, remember bool) error {
	return svc.s.m.ProvidePassword(id, password, remember)
}

// LoadKeychainKeys loads SSH keys from the macOS Keychain into the agent.
func (svc *Service) LoadKeychainKeys() error { return svc.s.m.LoadKeychainKeys() }

// TrustHostKey trusts the identity a tunnel is waiting on.
func (svc *Service) TrustHostKey(id string) error { return svc.s.m.TrustHostKey(id) }

// TakeOverPort stops the tunnel using this one's port and starts this one.
func (svc *Service) TakeOverPort(id string) error { return svc.s.m.TakeOverPort(id) }

// UseFreePort moves a tunnel to the next free port.
func (svc *Service) UseFreePort(id string) (config.Connection, error) { return svc.s.m.UseFreePort(id) }

// MakePrivate rebinds tunnels to 127.0.0.1 (all exposed ones if ids is empty).
func (svc *Service) MakePrivate(ids []string) (int, error) {
	return svc.s.m.MakePrivate(ids, config.ByUI)
}

// PreviewSecurePipes reads Secure Pipes' tunnels without changing anything.
func (svc *Service) PreviewSecurePipes() (manager.ImportPreview, error) {
	return svc.s.m.PreviewSecurePipes()
}

// PreviewSSHConfig reads LocalForward entries from ~/.ssh/config.
func (svc *Service) PreviewSSHConfig() (manager.ImportPreview, error) {
	conns, err := sshconfig.LocalForwards(platform.UserSSHConfigPath())
	if err != nil {
		return manager.ImportPreview{}, err
	}
	return manager.ImportPreview{Tunnels: conns}, nil
}

// ImportTunnels adds tunnels from a preview.
func (svc *Service) ImportTunnels(conns []config.Connection, makePrivate, fromSecurePipes bool) (int, error) {
	return svc.s.m.ImportTunnels(conns, makePrivate, fromSecurePipes, config.ByUI)
}

// SSHHosts lists Host aliases from ~/.ssh/config for autocomplete.
func (svc *Service) SSHHosts() []sshconfig.Host {
	h, _ := sshconfig.LoadHosts(platform.UserSSHConfigPath())
	return h
}

// AWSProfiles lists profile names (and regions) from ~/.aws/config for the
// SSM form's autocomplete. No secrets are read.
func (svc *Service) AWSProfiles() []awsx.Profile { return svc.s.m.AWSProfiles() }

// AWSSignInPrompt is shown while the user approves AWS sign-in in the browser.
type AWSSignInPrompt struct {
	Profile  string `json:"profile"`
	UserCode string `json:"userCode"`
	URL      string `json:"url"`
}

// AWSSignIn starts AWS SSO sign-in for a profile: it opens the browser and
// returns the code to show. When the user finishes, it emits
// "pw:awsSignIn" with {profile, error}; waiting tunnels retry by themselves.
func (svc *Service) AWSSignIn(profile string) (AWSSignInPrompt, error) {
	if profile == "" {
		profile = "default"
	}
	if !awsx.IsSSOProfile(context.Background(), profile) {
		return AWSSignInPrompt{}, fmt.Errorf("profile %s doesn't sign in with AWS SSO; check its settings in ~/.aws/config", profile)
	}
	promptCh := make(chan awsx.SSOPrompt, 1)
	errCh := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		err := svc.s.m.AWSSignIn(ctx, profile, func(p awsx.SSOPrompt) { promptCh <- p })
		errCh <- err
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		svc.s.app.Event.Emit("pw:awsSignIn", map[string]string{"profile": profile, "error": msg})
	}()
	select {
	case p := <-promptCh:
		_ = svc.s.app.Browser.OpenURL(p.URL)
		return AWSSignInPrompt{Profile: profile, UserCode: p.UserCode, URL: p.URL}, nil
	case err := <-errCh:
		return AWSSignInPrompt{}, err
	case <-time.After(30 * time.Second):
		return AWSSignInPrompt{}, errors.New("AWS didn't respond to the sign-in request; check your connection and try again")
	}
}

// ParseResult is the outcome of parsing a pasted ssh command.
type ParseResult struct {
	Tunnels []config.Connection `json:"tunnels"`
	Notes   []string            `json:"notes"`
	Error   string              `json:"error,omitempty"`
}

// ParseSSHCommand parses (never runs) a pasted `ssh -L …` command.
func (svc *Service) ParseSSHCommand(cmd string) ParseResult {
	conns, notes, err := sshconfig.ParseSSHCommand(cmd)
	r := ParseResult{Tunnels: conns, Notes: notes}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}

// PresetName names a well-known service port ("MySQL").
func (svc *Service) PresetName(port int) string { return sshconfig.PresetName(port) }

// UpdateSettings saves app settings.
func (svc *Service) UpdateSettings(st config.Settings) error {
	return svc.s.m.UpdateSettings(st, config.ByUI)
}

// SetLaunchAtLogin turns launch-at-login on or off.
func (svc *Service) SetLaunchAtLogin(on bool) error {
	var err error
	if on {
		err = svc.s.app.Autostart.EnableWithOptions(application.AutostartOptions{Arguments: []string{"--background"}})
	} else {
		err = svc.s.app.Autostart.Disable()
	}
	if err != nil {
		return err
	}
	st := svc.s.m.Settings()
	st.LaunchAtLogin = on
	st.LoginOfferShown = true
	return svc.s.m.UpdateSettings(st, config.ByUI)
}

// LaunchAtLoginEnabled reports the OS's actual autostart state.
func (svc *Service) LaunchAtLoginEnabled() bool {
	on, err := svc.s.app.Autostart.IsEnabled()
	return err == nil && on
}

// DismissLoginOffer records that the "start at login" offer was declined.
func (svc *Service) DismissLoginOffer() error {
	st := svc.s.m.Settings()
	st.LoginOfferShown = true
	return svc.s.m.UpdateSettings(st, config.ByUI)
}

// DismissNotice hides the one-time banner.
func (svc *Service) DismissNotice() { svc.s.m.DismissNotice() }

// CopyText puts text on the clipboard.
func (svc *Service) CopyText(text string) bool { return svc.s.app.Clipboard.SetText(text) }

// OpenLogs reveals the log folder.
func (svc *Service) OpenLogs() error { return platform.OpenPath(platform.LogDir()) }

// SecurePipesRunning reports whether the old app is still running.
func (svc *Service) SecurePipesRunning() bool { return manager.SecurePipesRunning() }

// ClaudeSetup describes how to connect Claude.
type ClaudeSetup struct {
	ClaudeOnPath  bool   `json:"claudeOnPath"`
	Command       string `json:"command"`
	DesktopConfig string `json:"desktopConfig"`
}

func appBinary() string {
	exe, err := os.Executable()
	if err != nil {
		return "pipewrench"
	}
	return exe
}

// ClaudeSetupInfo returns setup commands for Claude Code and Claude Desktop.
func (svc *Service) ClaudeSetupInfo() ClaudeSetup {
	_, err := exec.LookPath("claude")
	bin := appBinary()
	desktop, _ := json.MarshalIndent(map[string]any{
		"mcpServers": map[string]any{"pipewrench": map[string]any{"command": bin, "args": []string{"mcp"}}},
	}, "", "  ")
	return ClaudeSetup{
		ClaudeOnPath:  err == nil,
		Command:       fmt.Sprintf("claude mcp add --scope user pipewrench -- %q mcp", bin),
		DesktopConfig: string(desktop),
	}
}

// ConnectClaudeCode registers the MCP server with Claude Code.
func (svc *Service) ConnectClaudeCode() (string, error) {
	path, err := exec.LookPath("claude")
	if err != nil {
		return "", errors.New("the claude command isn't installed; copy the command instead")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, path, "mcp", "remove", "--scope", "user", "pipewrench").Run()                                           //nolint:gosec // fixed args
	out, err := exec.CommandContext(ctx, path, "mcp", "add", "--scope", "user", "pipewrench", "--", appBinary(), "mcp").CombinedOutput() //nolint:gosec // fixed args
	if err != nil {
		return string(out), fmt.Errorf("claude mcp add failed: %s", strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// Quit stops all tunnels and exits.
func (svc *Service) Quit() { svc.s.quit() }

// quit installs a waiting update (automatic mode), stops tunnels and exits.
func (s *Shell) quit() {
	s.upd.atQuit()
	s.m.Shutdown()
	s.app.Quit()
}

// UpdateStatus reports what Settings shows about updates.
func (svc *Service) UpdateStatus() UpdateStatus { return svc.s.upd.Status() }

// CheckForUpdates checks (and downloads) now; progress arrives as pw:update.
func (svc *Service) CheckForUpdates() { svc.s.upd.CheckNow() }

// OpenReleasePage opens the newest release in the browser (for copies that
// can't update themselves). The URL comes from the updater, not the page.
func (svc *Service) OpenReleasePage() error {
	url := svc.s.upd.Status().URL
	if !strings.HasPrefix(url, "https://github.com/"+update.Repo+"/releases/") {
		url = "https://github.com/" + update.Repo + "/releases/latest"
	}
	return svc.s.app.Browser.OpenURL(url)
}

// OpenLink opens one of PipeWrench's own pages in the browser. The frontend
// names the page; it can't pass a URL.
func (svc *Service) OpenLink(kind string) error {
	repo := "https://github.com/" + update.Repo
	var url string
	switch kind {
	case "repo":
		url = repo
	case "releaseNotes":
		url = repo + "/releases"
		if v := manager.Version; !strings.Contains(v, "dev") {
			url += "/tag/v" + strings.TrimPrefix(v, "v")
		}
	case "issues":
		url = repo + "/issues"
	case "license":
		url = repo + "/blob/main/LICENSE"
	case "website":
		url = "https://seamless.partners/pipewrench"
	default:
		return fmt.Errorf("unknown link %q", kind)
	}
	return svc.s.app.Browser.OpenURL(url)
}

// ShowAbout opens the About view.
func (s *Shell) ShowAbout() {
	s.ShowMain("")
	s.app.Event.Emit("pw:about")
}

// RestartToUpdate installs the downloaded update and restarts.
func (svc *Service) RestartToUpdate() { go svc.s.upd.Install(true) }

// HideWindow closes the main window (the app keeps running in the tray).
func (svc *Service) HideWindow() { svc.s.hideMain() }

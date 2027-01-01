// Package manager is the single owner of PipeWrench's config and tunnels.
//
// Every mutation, from the UI, the tray, the CLI or Claude, goes through a
// Manager method, so validation, live apply, audit and events behave the same
// whoever made the change.
package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dk253/pipewrench/internal/auth"
	"github.com/dk253/pipewrench/internal/awsx"
	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/hostkeys"
	"github.com/dk253/pipewrench/internal/importer/securepipes"
	"github.com/dk253/pipewrench/internal/platform"
	"github.com/dk253/pipewrench/internal/secrets"
	"github.com/dk253/pipewrench/internal/tunnel"
)

// Version is set at build time from the release tag (-ldflags -X).
var Version = "0.0.0-dev"

// ActivityEntry is one human-readable event for a tunnel.
type ActivityEntry struct {
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}

// TunnelView is a tunnel's config plus its live status.
type TunnelView struct {
	Config          config.Connection `json:"config"`
	Status          tunnel.Status     `json:"status"`
	On              bool              `json:"on"`
	Server          string            `json:"server"`
	ServerKey       string            `json:"serverKey"`
	Folder          string            `json:"folder,omitempty"` // folder name; "" if none
	LANExposed      bool              `json:"lanExposed"`
	SharesPortWith  []string          `json:"sharesPortWith,omitempty"`
	ChangedByClaude *time.Time        `json:"changedByClaude,omitempty"`
}

// Snapshot is everything the UI needs.
type Snapshot struct {
	Tunnels              []TunnelView    `json:"tunnels"`
	Folders              []config.Folder `json:"folders"`
	Settings             config.Settings `json:"settings"`
	SecurePipesAvailable bool            `json:"securePipesAvailable"`
	Notice               string          `json:"notice,omitempty"`
	CanUndo              string          `json:"canUndo,omitempty"`
	Version              string          `json:"version"`
	OS                   string          `json:"os"`
	ClaudeLastUsed       *time.Time      `json:"claudeLastUsed,omitempty"`
}

// Notification is something worth telling the user about.
type Notification struct {
	Title    string `json:"title"`
	Body     string `json:"body"`
	TunnelID string `json:"tunnelId"`
}

// Options configure a Manager.
type Options struct {
	ConfigPath     string
	KnownHostsPath string
	UserKnownHosts string
	DataDir        string
	// Headless managers (tests, CLI) skip platform watchers.
	Headless bool
	Engine   *tunnel.Options // optional overrides (tests)
}

// Manager owns config and tunnels.
type Manager struct {
	opts     Options
	mu       sync.Mutex
	cfg      *config.File
	engine   *tunnel.Engine
	aws      *awsx.Provider
	auth     *auth.Provider
	hostKeys *hostkeys.Store
	activity map[string][]ActivityEntry
	deleted  []config.Connection
	notice   string
	claudeAt *time.Time
	// updatedFrom is the version that restarted us for an update, if any.
	updatedFrom string

	subMu    sync.Mutex
	subs     map[int]chan struct{}
	nextSub  int
	notifyFn func(Notification)

	health map[string]*healthTrack
}

type healthTrack struct {
	downSince time.Time
	lostSent  bool
	needSent  string
	lastState tunnel.State
	serverKey string
}

// New loads (or creates) the config and builds the engine. It does not start
// any tunnels; call Run.
func New(opts Options) (*Manager, error) {
	if opts.ConfigPath == "" {
		opts.ConfigPath = platform.ConfigPath()
	}
	if opts.KnownHostsPath == "" {
		opts.KnownHostsPath = platform.KnownHostsPath()
	}
	if opts.UserKnownHosts == "" {
		opts.UserKnownHosts = platform.UserKnownHostsPath()
	}
	if opts.DataDir == "" {
		opts.DataDir = filepath.Dir(opts.ConfigPath)
	}
	m := &Manager{
		opts:     opts,
		auth:     auth.NewProvider(),
		hostKeys: hostkeys.New(opts.KnownHostsPath, opts.UserKnownHosts),
		activity: map[string][]ActivityEntry{},
		subs:     map[int]chan struct{}{},
		health:   map[string]*healthTrack{},
	}
	cfg, err := config.Load(opts.ConfigPath)
	switch {
	case errors.Is(err, config.ErrNotFound):
		cfg = config.New()
		if !opts.Headless && securepipes.Available() {
			if n, err := m.importSecurePipesInto(cfg); err == nil && n > 0 {
				m.notice = fmt.Sprintf("Imported %d tunnels from Secure Pipes. They're all off until you turn them on.", n)
			}
			cfg.Settings.SecurePipesImportDone = true
		}
		if err := config.Save(opts.ConfigPath, cfg); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	}
	cfg.Sort()
	m.cfg = cfg

	eo := tunnel.Options{}
	if opts.Engine != nil {
		eo = *opts.Engine
	}
	if eo.Auth == nil {
		eo.Auth = m.auth
	} else {
		m.auth = eo.Auth
	}
	if eo.HostKeys == nil {
		eo.HostKeys = m.hostKeys
	} else {
		m.hostKeys = eo.HostKeys
	}
	eo.OnChange = func(id string) { m.onChange(id) }
	eo.Log = func(id, msg string) { m.log(id, msg) }
	if eo.SSM == nil {
		m.aws = awsx.New(func(id, msg string) { m.log(id, msg) })
		eo.SSM = m.aws
	}
	eo.PortOwner = portOwnerName
	m.engine = tunnel.New(eo)
	return m, nil
}

// importSecurePipesInto adds Secure Pipes tunnels to cfg and migrates host
// keys. It returns the number imported.
func (m *Manager) importSecurePipesInto(cfg *config.File) (int, error) {
	res, err := securepipes.ParseFile(securepipes.DefaultPlistPath())
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range res.Connections {
		if cfg.Find(c.ID) >= 0 {
			continue
		}
		c.Name = cfg.UniqueName(c.Name)
		cfg.Connections = append(cfg.Connections, c)
		n++
	}
	_, _ = securepipes.MigrateKnownHosts(securepipes.DefaultSupportDir(), res.Connections, m.opts.KnownHostsPath)
	return n, nil
}

// Run starts tunnels marked "turn on when PipeWrench starts" and platform
// watchers. It returns immediately; watchers stop when ctx is cancelled.
func (m *Manager) Run(ctx context.Context) {
	resume, from := m.takeResume()
	want := map[string]bool{}
	for _, id := range resume {
		want[id] = true
	}
	m.mu.Lock()
	var start []config.Connection
	for _, c := range m.cfg.Connections {
		if c.StartOnLaunch || want[c.ID] {
			start = append(start, c)
		}
	}
	m.mu.Unlock()
	if from != "" && from != Version {
		m.mu.Lock()
		m.updatedFrom = from
		m.mu.Unlock()
	}
	for _, c := range start {
		m.engine.Start(c)
	}
	if m.opts.Headless {
		return
	}
	go platform.WatchWake(ctx, 5*time.Second, func(slept time.Duration) {
		for _, id := range m.onIDs() {
			m.log(id, fmt.Sprintf("Woke from sleep (%s)", slept.Round(time.Second)))
		}
		m.engine.Wake()
	})
	go platform.WatchNetwork(ctx, 3*time.Second, func() {
		for _, id := range m.onIDs() {
			m.log(id, "Network changed — checking connection")
		}
		m.engine.RetryAll()
	})
	go m.healthLoop(ctx)
}

// Shutdown turns every tunnel off (2s max).
func (m *Manager) Shutdown() { m.engine.StopAll(2 * time.Second) }

func (m *Manager) onIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for _, c := range m.cfg.Connections {
		if m.engine.IsOn(c.ID) {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// Subscribe returns a channel that receives a value whenever anything
// changes. Call the returned func to unsubscribe.
func (m *Manager) Subscribe() (<-chan struct{}, func()) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	id := m.nextSub
	m.nextSub++
	ch := make(chan struct{}, 1)
	m.subs[id] = ch
	return ch, func() {
		m.subMu.Lock()
		delete(m.subs, id)
		m.subMu.Unlock()
	}
}

// OnNotify registers the notification sink (the UI layer).
func (m *Manager) OnNotify(f func(Notification)) {
	m.subMu.Lock()
	m.notifyFn = f
	m.subMu.Unlock()
}

func (m *Manager) broadcast() {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	for _, ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) notify(n Notification) {
	m.subMu.Lock()
	f := m.notifyFn
	m.subMu.Unlock()
	if f != nil {
		f(n)
	}
}

func (m *Manager) onChange(string) { m.broadcast() }

func (m *Manager) log(id, msg string) {
	m.mu.Lock()
	list := m.activity[id]
	list = append(list, ActivityEntry{Time: time.Now(), Message: msg})
	if len(list) > 50 {
		list = list[len(list)-50:]
	}
	m.activity[id] = list
	m.mu.Unlock()
	appendLog(m.opts.DataDir, id, msg)
	m.broadcast()
}

// Activity returns recent events for a tunnel, newest last.
func (m *Manager) Activity(id string) []ActivityEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]ActivityEntry(nil), m.activity[id]...)
}

// Snapshot returns the full UI state.
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	conns := append([]config.Connection(nil), m.cfg.Connections...)
	folders := append([]config.Folder{}, m.cfg.Folders...)
	folderNames := map[string]string{}
	for _, d := range folders {
		folderNames[d.ID] = d.Name
	}
	settings := m.cfg.Settings
	notice := m.notice
	var undo string
	if len(m.deleted) > 0 {
		undo = m.deleted[len(m.deleted)-1].Name
	}
	claudeAt := m.claudeAt
	m.mu.Unlock()

	ports := map[int][]string{}
	for _, c := range conns {
		ports[c.LocalPort] = append(ports[c.LocalPort], c.Name)
	}
	views := make([]TunnelView, 0, len(conns))
	for _, c := range conns {
		v := TunnelView{
			Config: c, Status: m.engine.Status(c.ID), On: m.engine.IsOn(c.ID),
			Server: c.ServerLabel(), ServerKey: c.ServerKey(), LANExposed: c.IsLANExposed(),
			Folder: folderNames[c.FolderID],
		}
		for _, n := range ports[c.LocalPort] {
			if n != c.Name {
				v.SharesPortWith = append(v.SharesPortWith, n)
			}
		}
		if c.UpdatedBy == config.ByClaude && time.Since(c.UpdatedAt) < 24*time.Hour {
			t := c.UpdatedAt
			v.ChangedByClaude = &t
		}
		views = append(views, v)
	}
	return Snapshot{
		Tunnels: views, Folders: folders, Settings: settings, SecurePipesAvailable: securepipes.Available(),
		Notice: notice, CanUndo: undo, Version: Version, OS: runtime.GOOS, ClaudeLastUsed: claudeAt,
	}
}

// Get returns one tunnel view.
func (m *Manager) Get(idOrName string) (TunnelView, error) {
	snap := m.Snapshot()
	for _, v := range snap.Tunnels {
		if v.Config.ID == idOrName {
			return v, nil
		}
	}
	for _, v := range snap.Tunnels {
		if strings.EqualFold(v.Config.Name, idOrName) {
			return v, nil
		}
	}
	return TunnelView{}, ErrNotFound
}

// ErrNotFound means no tunnel matched.
var ErrNotFound = errors.New("no tunnel with that id or name")

// DismissNotice clears the one-time banner.
func (m *Manager) DismissNotice() {
	m.mu.Lock()
	m.notice = ""
	m.mu.Unlock()
	m.broadcast()
}

// TouchClaude records that Claude used the API.
func (m *Manager) TouchClaude() {
	now := time.Now()
	m.mu.Lock()
	m.claudeAt = &now
	m.mu.Unlock()
}

// --- mutations ---

func (m *Manager) save(by, action, detail string) error {
	// A tunnel can only be filed under a folder that exists (undo, import,
	// or an edit that raced a folder delete).
	m.cfg.DropMissingFolders()
	if err := snapshotHistory(m.opts.DataDir, m.opts.ConfigPath); err != nil {
		m.log("", "history snapshot failed: "+err.Error())
	}
	if err := config.Save(m.opts.ConfigPath, m.cfg); err != nil {
		return err
	}
	audit(m.opts.DataDir, by, action, detail)
	return nil
}

// Add creates a tunnel. Zero fields get defaults.
func (m *Manager) Add(c config.Connection, by string) (config.Connection, error) {
	c.Trim()
	c.ID = ""
	c.ApplyDefaults()
	if c.LocalPort == 0 {
		c.LocalPort = c.RemotePort
	}
	c.Revision = 1
	c.UpdatedAt = time.Now()
	c.UpdatedBy = by
	m.mu.Lock()
	if err := c.Validate(m.cfg.Connections); err != nil {
		m.mu.Unlock()
		return c, err
	}
	m.cfg.Connections = append(m.cfg.Connections, c)
	m.cfg.Sort()
	err := m.save(by, "add", c.Name)
	m.mu.Unlock()
	if err != nil {
		return c, err
	}
	m.log(c.ID, describeBy(by, "Created"))
	return c, nil
}

// UpdateResult reports the outcome of an update.
type UpdateResult struct {
	Tunnel         config.Connection `json:"tunnel"`
	PendingRestart bool              `json:"pendingRestart"`
	Restarted      bool              `json:"restarted"`
}

// ErrConflict means the tunnel changed since the caller read it.
var ErrConflict = errors.New("this tunnel was changed by someone else; reload and try again")

// Update replaces a tunnel's config. If revision > 0 it must match. If the
// tunnel is on and the change affects the connection, it's restarted when
// restart is true; otherwise the change applies next time it's turned on.
func (m *Manager) Update(c config.Connection, revision int, restart bool, by string) (UpdateResult, error) {
	c.Trim()
	m.mu.Lock()
	i := m.cfg.Find(c.ID)
	if i < 0 {
		m.mu.Unlock()
		return UpdateResult{}, ErrNotFound
	}
	old := m.cfg.Connections[i]
	if revision > 0 && revision != old.Revision {
		m.mu.Unlock()
		return UpdateResult{Tunnel: old}, ErrConflict
	}
	c.ApplyDefaults()
	c.Revision = old.Revision + 1
	c.UpdatedAt = time.Now()
	c.UpdatedBy = by
	if c.Legacy == nil {
		c.Legacy = old.Legacy
	}
	if err := c.Validate(m.cfg.Connections); err != nil {
		m.mu.Unlock()
		return UpdateResult{Tunnel: old}, err
	}
	m.cfg.Connections[i] = c
	m.cfg.Sort()
	err := m.save(by, "update", diffSummary(old, c))
	m.mu.Unlock()
	if err != nil {
		return UpdateResult{}, err
	}
	res := UpdateResult{Tunnel: c}
	if m.engine.IsOn(c.ID) && tunnel.NeedsRestart(old, c) {
		if restart {
			m.engine.Start(c) // restarts with the new config
			res.Restarted = true
		} else {
			res.PendingRestart = true
		}
	}
	m.log(c.ID, describeBy(by, "Changed"))
	m.broadcast()
	return res, nil
}

// Patch applies a partial JSON object of changes to a tunnel.
func (m *Manager) Patch(idOrName string, changes map[string]any, revision int, restart bool, by string) (UpdateResult, error) {
	m.mu.Lock()
	i := m.cfg.Find(idOrName)
	if i < 0 {
		m.mu.Unlock()
		return UpdateResult{}, ErrNotFound
	}
	cur := m.cfg.Connections[i]
	// "folder" takes a folder name (created if new); "folderId" an ID.
	if v, ok := changes["folder"]; ok {
		id, err := m.resolveFolderLocked(v, by)
		if err != nil {
			m.mu.Unlock()
			return UpdateResult{}, err
		}
		changes = copyWith(changes, "folderId", id)
		delete(changes, "folder")
	} else if v, ok := changes["folderId"].(string); ok && v != "" && m.cfg.FolderName(v) == "" {
		m.mu.Unlock()
		return UpdateResult{}, ErrFolderNotFound
	}
	m.mu.Unlock()
	b, _ := json.Marshal(cur)
	var merged map[string]any
	_ = json.Unmarshal(b, &merged)
	for k, v := range changes {
		switch k {
		case "id", "revision", "updatedAt", "updatedBy", "legacy":
			continue
		}
		merged[k] = v
	}
	b, _ = json.Marshal(merged)
	var next config.Connection
	if err := json.Unmarshal(b, &next); err != nil {
		return UpdateResult{}, fmt.Errorf("invalid change: %w", err)
	}
	next.ID = cur.ID
	return m.Update(next, revision, restart, by)
}

func copyWith(m map[string]any, k string, v any) map[string]any {
	out := make(map[string]any, len(m)+1)
	for kk, vv := range m {
		out[kk] = vv
	}
	out[k] = v
	return out
}

// Remove deletes a tunnel (turning it off first) and returns the deleted
// record. It can be undone with Undo.
func (m *Manager) Remove(idOrName, by string) (config.Connection, error) {
	m.mu.Lock()
	i := m.cfg.Find(idOrName)
	if i < 0 {
		m.mu.Unlock()
		return config.Connection{}, ErrNotFound
	}
	c := m.cfg.Connections[i]
	m.mu.Unlock()
	m.engine.Stop(c.ID)
	m.mu.Lock()
	i = m.cfg.Find(c.ID)
	if i >= 0 {
		m.cfg.Connections = append(m.cfg.Connections[:i], m.cfg.Connections[i+1:]...)
	}
	m.deleted = append(m.deleted, c)
	if len(m.deleted) > 20 {
		m.deleted = m.deleted[1:]
	}
	err := m.save(by, "remove", c.Name)
	m.mu.Unlock()
	m.broadcast()
	return c, err
}

// Undo restores the most recently deleted tunnel.
func (m *Manager) Undo(by string) (config.Connection, error) {
	m.mu.Lock()
	if len(m.deleted) == 0 {
		m.mu.Unlock()
		return config.Connection{}, errors.New("nothing to undo")
	}
	c := m.deleted[len(m.deleted)-1]
	m.deleted = m.deleted[:len(m.deleted)-1]
	c.Name = m.cfg.UniqueName(c.Name)
	c.Revision++
	c.UpdatedAt = time.Now()
	c.UpdatedBy = by
	m.cfg.Connections = append(m.cfg.Connections, c)
	m.cfg.Sort()
	err := m.save(by, "undo-remove", c.Name)
	m.mu.Unlock()
	m.log(c.ID, describeBy(by, "Restored"))
	return c, err
}

// Duplicate copies a tunnel ("Name copy"), turned off.
func (m *Manager) Duplicate(idOrName, by string) (config.Connection, error) {
	m.mu.Lock()
	i := m.cfg.Find(idOrName)
	if i < 0 {
		m.mu.Unlock()
		return config.Connection{}, ErrNotFound
	}
	c := m.cfg.Connections[i]
	c.Name = m.cfg.UniqueName(c.Name + " copy")
	m.mu.Unlock()
	c.StartOnLaunch = false
	return m.Add(c, by)
}

// TurnOn starts a tunnel.
func (m *Manager) TurnOn(idOrName string) (config.Connection, error) {
	m.mu.Lock()
	i := m.cfg.Find(idOrName)
	if i < 0 {
		m.mu.Unlock()
		return config.Connection{}, ErrNotFound
	}
	c := m.cfg.Connections[i]
	m.mu.Unlock()
	m.engine.Start(c)
	return c, nil
}

// TurnOff stops a tunnel.
func (m *Manager) TurnOff(idOrName string) error {
	m.mu.Lock()
	i := m.cfg.Find(idOrName)
	if i < 0 {
		m.mu.Unlock()
		return ErrNotFound
	}
	id := m.cfg.Connections[i].ID
	m.mu.Unlock()
	m.engine.Stop(id)
	m.clearHealth(id)
	return nil
}

// Toggle flips a tunnel on or off.
func (m *Manager) Toggle(id string) error {
	if m.engine.IsOn(id) {
		return m.TurnOff(id)
	}
	_, err := m.TurnOn(id)
	return err
}

// TurnAllOff stops every tunnel.
func (m *Manager) TurnAllOff() {
	for _, id := range m.onIDs() {
		_ = m.TurnOff(id)
	}
}

// WaitSettled waits until a tunnel is connected or in a state that needs
// someone, up to timeout, and returns its status.
func (m *Manager) WaitSettled(id string, timeout time.Duration) tunnel.Status {
	ch, unsub := m.Subscribe()
	defer unsub()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		st := m.engine.Status(id)
		switch st.State {
		case tunnel.StateConnected, tunnel.StateDegraded, tunnel.StateNeedsYou, tunnel.StateProblem, tunnel.StateOff:
			return st
		case tunnel.StateReconnecting:
			if st.NextRetry != nil {
				return st
			}
		}
		select {
		case <-ch:
		case <-deadline.C:
			return m.engine.Status(id)
		}
	}
}

// TakeOverPort stops the tunnel using this tunnel's port and starts this one.
func (m *Manager) TakeOverPort(id string) error {
	st := m.engine.Status(id)
	if st.Problem == nil || st.Problem.Kind != tunnel.ProblemPortInUse || st.Problem.OwnerTunnelID == "" {
		return errors.New("this tunnel's port isn't used by another tunnel")
	}
	m.engine.Stop(st.Problem.OwnerTunnelID)
	m.engine.Kick(id)
	return nil
}

// UseFreePort switches a tunnel to the next free local port and restarts it.
func (m *Manager) UseFreePort(id string) (config.Connection, error) {
	v, err := m.Get(id)
	if err != nil {
		return config.Connection{}, err
	}
	p := nextFreePort(v.Config.LocalPort+1, v.Config.LocalBind)
	if p == 0 {
		return v.Config, errors.New("couldn't find a free port")
	}
	c := v.Config
	c.LocalPort = p
	res, err := m.Update(c, 0, true, config.ByUI)
	return res.Tunnel, err
}

// Retry retries a tunnel immediately.
func (m *Manager) Retry(id string) { m.engine.Kick(id) }

// AWSProfiles lists profiles from the AWS config file (names and regions
// only; no secrets).
func (m *Manager) AWSProfiles() []awsx.Profile { return awsx.Profiles() }

// AWSSignIn signs a profile in to AWS SSO (browser device flow), then retries
// every SSM tunnel using that profile. prompt receives the browser URL and
// code to show the user.
func (m *Manager) AWSSignIn(ctx context.Context, profile string, prompt func(awsx.SSOPrompt)) error {
	if err := awsx.SSOLogin(ctx, profile, prompt); err != nil {
		return err
	}
	if m.aws != nil {
		m.aws.Forget()
	}
	m.mu.Lock()
	var ids []string
	for _, c := range m.cfg.Connections {
		if c.IsSSM() && (c.AWSProfile == profile || (profile == "default" && c.AWSProfile == "")) {
			ids = append(ids, c.ID)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.engine.Kick(id)
	}
	return nil
}

// ProvidePassphrase checks and stores a key passphrase, then retries every
// tunnel waiting for it.
func (m *Manager) ProvidePassphrase(keyPath, passphrase string, remember bool) error {
	if err := auth.CheckPassphrase(keyPath, passphrase); err != nil {
		return err
	}
	if err := m.auth.Provide(secrets.PassphraseAccount(config.ExpandHome(keyPath)), passphrase, remember); err != nil {
		return fmt.Errorf("couldn't save to the keychain: %w", err)
	}
	m.retryWaiting()
	return nil
}

// ProvidePassword stores a password for a tunnel's server and retries.
func (m *Manager) ProvidePassword(id, password string, remember bool) error {
	v, err := m.Get(id)
	if err != nil {
		return err
	}
	c := v.Config
	if err := m.auth.Provide(secrets.PasswordAccount(c.SSHUser, c.SSHHost, c.SSHPort), password, remember); err != nil {
		return fmt.Errorf("couldn't save to the keychain: %w", err)
	}
	m.retryWaiting()
	return nil
}

// LoadKeychainKeys runs ssh-add --apple-load-keychain (macOS) and retries.
func (m *Manager) LoadKeychainKeys() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := platform.LoadAppleKeychainKeys(ctx); err != nil {
		return err
	}
	m.retryWaiting()
	return nil
}

// TrustHostKey trusts the identity a tunnel is waiting on.
func (m *Manager) TrustHostKey(id string) error {
	if err := m.engine.TrustHostKey(id); err != nil {
		return err
	}
	m.retryWaiting()
	return nil
}

func (m *Manager) retryWaiting() {
	for _, id := range m.onIDs() {
		st := m.engine.Status(id)
		if st.State != tunnel.StateConnected {
			m.engine.Kick(id)
		}
	}
}

// UpdateSettings replaces app settings.
func (m *Manager) UpdateSettings(s config.Settings, by string) error {
	m.mu.Lock()
	switch s.AssistantAccess {
	case config.AssistantFull, config.AssistantReadOnly, config.AssistantOff:
	default:
		s.AssistantAccess = config.AssistantFull
	}
	m.cfg.Settings = s
	err := m.save(by, "settings", "")
	m.mu.Unlock()
	m.broadcast()
	return err
}

// Settings returns app settings.
func (m *Manager) Settings() config.Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Settings
}

// MakePrivate rebinds the given tunnels (all LAN-exposed ones if ids is
// empty) to 127.0.0.1.
func (m *Manager) MakePrivate(ids []string, by string) (int, error) {
	m.mu.Lock()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var changed []config.Connection
	for _, c := range m.cfg.Connections {
		if c.IsLANExposed() && (len(ids) == 0 || want[c.ID]) {
			c.LocalBind = "127.0.0.1"
			changed = append(changed, c)
		}
	}
	m.mu.Unlock()
	for _, c := range changed {
		if _, err := m.Update(c, 0, true, by); err != nil {
			return 0, err
		}
	}
	return len(changed), nil
}

// ImportPreview describes what an import would do.
type ImportPreview struct {
	Tunnels  []config.Connection   `json:"tunnels"`
	Warnings []securepipes.Warning `json:"warnings"`
	Skipped  []string              `json:"skipped"`
	Existing int                   `json:"existing"`
}

// PreviewSecurePipes parses Secure Pipes' config without changing anything.
func (m *Manager) PreviewSecurePipes() (ImportPreview, error) {
	res, err := securepipes.ParseFile(securepipes.DefaultPlistPath())
	if err != nil {
		return ImportPreview{}, err
	}
	p := ImportPreview{Warnings: res.Warnings, Skipped: res.Skipped}
	m.mu.Lock()
	for _, c := range res.Connections {
		if m.cfg.FindID(c.ID) >= 0 {
			p.Existing++
			continue
		}
		p.Tunnels = append(p.Tunnels, c)
	}
	m.mu.Unlock()
	return p, nil
}

// ImportTunnels adds tunnels from an import preview. If makePrivate is set,
// LAN binds become 127.0.0.1. For Secure Pipes imports, host keys migrate.
func (m *Manager) ImportTunnels(conns []config.Connection, makePrivate, fromSecurePipes bool, by string) (int, error) {
	m.mu.Lock()
	n := 0
	for _, c := range conns {
		c.Trim()
		c.ApplyDefaults()
		if m.cfg.FindID(c.ID) >= 0 {
			continue
		}
		if makePrivate && c.IsLANExposed() {
			c.LocalBind = "127.0.0.1"
		}
		c.Name = m.cfg.UniqueName(c.Name)
		c.UpdatedBy = config.ByImport
		c.UpdatedAt = time.Now()
		if c.Revision == 0 {
			c.Revision = 1
		}
		if err := c.Validate(m.cfg.Connections); err != nil {
			continue
		}
		m.cfg.Connections = append(m.cfg.Connections, c)
		n++
	}
	if fromSecurePipes {
		m.cfg.Settings.SecurePipesImportDone = true
	}
	m.cfg.Sort()
	err := m.save(by, "import", fmt.Sprintf("%d tunnels", n))
	m.mu.Unlock()
	if fromSecurePipes {
		_, _ = securepipes.MigrateKnownHosts(securepipes.DefaultSupportDir(), conns, m.opts.KnownHostsPath)
	}
	m.broadcast()
	return n, err
}

// Test checks a tunnel spec end to end without binding the local port.
func (m *Manager) Test(c config.Connection, timeout time.Duration) error {
	c.ApplyDefaults()
	return m.engine.Test(c, timeout)
}

// --- helpers ---

func describeBy(by, verb string) string {
	switch by {
	case config.ByClaude:
		return verb + " by Claude"
	case config.ByImport:
		return verb + " by import"
	case config.ByCLI:
		return verb + " from the command line"
	}
	return verb
}

func diffSummary(a, b config.Connection) string {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	var am, bm map[string]any
	_ = json.Unmarshal(ab, &am)
	_ = json.Unmarshal(bb, &bm)
	var parts []string
	for k, v := range bm {
		switch k {
		case "revision", "updatedAt", "updatedBy":
			continue
		}
		if fmt.Sprint(am[k]) != fmt.Sprint(v) {
			parts = append(parts, fmt.Sprintf("%s: %v → %v", k, am[k], v))
		}
	}
	sort.Strings(parts)
	return b.Name + " (" + strings.Join(parts, ", ") + ")"
}

// portOwnerName names the process holding a port, recognising Secure Pipes
// (which runs /usr/bin/ssh children).
func portOwnerName(port int) string {
	info, err := platform.PortOwnerInfo(port)
	if err != nil || info.Name == "" {
		return ""
	}
	if info.Name == "ssh" && runtime.GOOS == "darwin" && securePipesRunning() {
		return "Secure Pipes"
	}
	if strings.HasPrefix(info.Name, "com.docker") || info.Name == "docker-proxy" || info.Name == "vpnkit-bridge" {
		return "Docker"
	}
	return info.Name
}

func securePipesRunning() bool {
	out, err := exec.CommandContext(context.Background(), "/usr/bin/pgrep", "-x", "Secure Pipes").Output() //nolint:gosec // fixed args
	return err == nil && len(strings.TrimSpace(string(out))) > 0
}

// SecurePipesRunning reports whether the old app is running (macOS).
func SecurePipesRunning() bool { return runtime.GOOS == "darwin" && securePipesRunning() }

func appendLog(dir, id, msg string) {
	if dir == "" {
		return
	}
	p := filepath.Join(dir, "logs")
	_ = os.MkdirAll(p, 0o700)
	f, err := os.OpenFile(filepath.Join(p, "pipewrench.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // fixed path
	if err != nil {
		return
	}
	defer f.Close()                                                          //nolint:errcheck // best effort
	fmt.Fprintf(f, "%s [%s] %s\n", time.Now().Format(time.RFC3339), id, msg) //nolint:errcheck,gosec // best effort
	rotate(filepath.Join(p, "pipewrench.log"))
}

func rotate(path string) {
	if st, err := os.Stat(path); err == nil && st.Size() > 5<<20 {
		_ = os.Rename(path, path+".1")
	}
}

func audit(dir, by, action, detail string) {
	if dir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "audit.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // fixed path
	if err != nil {
		return
	}
	defer f.Close() //nolint:errcheck // best effort
	b, _ := json.Marshal(map[string]string{"time": time.Now().Format(time.RFC3339), "by": by, "action": action, "detail": detail})
	fmt.Fprintln(f, string(b)) //nolint:errcheck // best effort
}

func snapshotHistory(dir, cfgPath string) error {
	b, err := os.ReadFile(cfgPath) //nolint:gosec // our config
	if err != nil {
		return nil //nolint:nilerr // nothing to snapshot yet
	}
	h := filepath.Join(dir, "history")
	if err := os.MkdirAll(h, 0o700); err != nil {
		return err
	}
	name := filepath.Join(h, time.Now().Format("20060102-150405.000000")+".json")
	if err := os.WriteFile(name, b, 0o600); err != nil { //nolint:gosec // app history dir
		return err
	}
	entries, _ := os.ReadDir(h)
	if len(entries) > 50 {
		for _, e := range entries[:len(entries)-50] {
			_ = os.Remove(filepath.Join(h, e.Name()))
		}
	}
	return nil
}

// Package config defines the PipeWrench tunnel model and persists it as JSON.
//
// Only the running app (internal/manager) writes the config file. Everything
// else (UI, tray, CLI, MCP) goes through the manager. Secrets are never stored
// here; see internal/secrets.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// CurrentVersion is the config file schema version.
const CurrentVersion = 1

// Defaults for new and imported tunnels.
const (
	DefaultSSHPort            = 22
	DefaultKeepAliveSec       = 15
	DefaultKeepAliveMaxMissed = 3
	DefaultLocalBind          = "127.0.0.1"
)

// Auth methods.
const (
	AuthAuto     = "auto"
	AuthAgent    = "agent"
	AuthKey      = "key"
	AuthPassword = "password"
)

// Sources recorded in Connection.UpdatedBy.
const (
	ByUI     = "ui"
	ByImport = "import"
	ByClaude = "claude"
	ByCLI    = "cli"
)

// Assistant access levels.
const (
	AssistantFull     = "full"
	AssistantReadOnly = "readOnly"
	AssistantOff      = "off"
)

// LegacyOptions holds Secure Pipes values kept only for round-trip fidelity.
// The engine ignores them: it always reconnects, always checks host keys
// (trust on first use), and never compresses.
type LegacyOptions struct {
	Compress          bool `json:"compress,omitempty"`
	StrictHostKeys    bool `json:"strictHostKeys,omitempty"`
	AutoReconnect     bool `json:"autoReconnect,omitempty"`
	ReconnectDelaySec int  `json:"reconnectDelaySec,omitempty"`
}

// Connection is one local port forward ("tunnel").
type Connection struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	SSHHost      string `json:"sshHost"`
	SSHPort      int    `json:"sshPort"`
	SSHUser      string `json:"sshUser"`
	AuthMethod   string `json:"authMethod"`
	IdentityFile string `json:"identityFile,omitempty"`
	LocalBind    string `json:"localBind"`
	LocalPort    int    `json:"localPort"`
	RemoteHost   string `json:"remoteHost"`
	RemotePort   int    `json:"remotePort"`

	// Transport is how the tunnel reaches the remote network: "" or "ssh"
	// (through an SSH server) or "ssm" (AWS Session Manager). For SSM, the
	// SSH fields are ignored and RemoteHost is as seen from the target.
	Transport  string `json:"transport,omitempty"`
	AWSProfile string `json:"awsProfile,omitempty"` // empty = default credential chain
	AWSRegion  string `json:"awsRegion,omitempty"`  // empty = the profile's region
	// SSMTarget is an instance ID (i-…, mi-…) or "tag:Key=Value", resolved to
	// one running instance on each connect.
	SSMTarget string `json:"ssmTarget,omitempty"`

	StartOnLaunch bool `json:"startOnLaunch"`
	ShowInMenu    bool `json:"showInMenu"`

	// FolderID is the Folder this tunnel is filed under; empty means none.
	// Folders only organise the list: they never affect the connection.
	FolderID string `json:"folderId,omitempty"`

	// Engine tuning. Not shown in the UI.
	KeepAliveSec       int `json:"keepAliveSec"`
	KeepAliveMaxMissed int `json:"keepAliveMaxMissed"`

	Legacy *LegacyOptions `json:"legacy,omitempty"`

	Revision  int       `json:"revision"`
	UpdatedAt time.Time `json:"updatedAt"`
	UpdatedBy string    `json:"updatedBy"`
}

// Settings are app-wide preferences.
type Settings struct {
	AssistantAccess string `json:"assistantAccess"`
	LaunchAtLogin   bool   `json:"launchAtLogin"`
	// LoginOfferShown records that the in-context "start at login" offer was shown.
	LoginOfferShown bool `json:"loginOfferShown,omitempty"`
	// SecurePipesImportDone records that the first-run Secure Pipes import ran
	// (or was declined), so it is not offered automatically again.
	SecurePipesImportDone bool `json:"securePipesImportDone,omitempty"`
	// AutoUpdate installs updates by itself; nil means on (the default).
	AutoUpdate *bool `json:"autoUpdate,omitempty"`
}

// AutoUpdateOn reports whether updates install by themselves.
func (s Settings) AutoUpdateOn() bool { return s.AutoUpdate == nil || *s.AutoUpdate }

// Folder groups tunnels in the window and the tray menu.
type Folder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MaxFolderName is the longest folder name allowed, in characters.
const MaxFolderName = 60

// File is the on-disk config document.
type File struct {
	Version     int          `json:"version"`
	Settings    Settings     `json:"settings"`
	Folders     []Folder     `json:"folders,omitempty"`
	Connections []Connection `json:"connections"`
	// Desired records which tunnels the user left on, so tunnels with
	// StartOnLaunch come back after a restart. Keyed by connection ID.
	Desired map[string]bool `json:"desired,omitempty"`
}

// New returns an empty config with defaults.
func New() *File {
	return &File{
		Version:  CurrentVersion,
		Settings: Settings{AssistantAccess: AssistantFull},
		Desired:  map[string]bool{},
	}
}

// NewConnection returns a connection pre-filled with defaults and a fresh ID.
func NewConnection() Connection {
	return Connection{
		ID:                 uuid.NewString(),
		SSHPort:            DefaultSSHPort,
		AuthMethod:         AuthAuto,
		LocalBind:          DefaultLocalBind,
		RemoteHost:         "localhost",
		ShowInMenu:         true,
		KeepAliveSec:       DefaultKeepAliveSec,
		KeepAliveMaxMissed: DefaultKeepAliveMaxMissed,
	}
}

// ApplyDefaults fills zero-valued fields with defaults. It does not touch
// booleans, because false is a meaningful value for them.
func (c *Connection) ApplyDefaults() {
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if c.SSHPort == 0 {
		c.SSHPort = DefaultSSHPort
	}
	if c.AuthMethod == "" {
		c.AuthMethod = AuthAuto
	}
	if c.LocalBind == "" {
		c.LocalBind = DefaultLocalBind
	}
	if c.RemoteHost == "" && !c.IsSSM() {
		c.RemoteHost = "localhost"
	}
	if c.Transport == TransportSSH {
		c.Transport = "" // canonical form: empty means SSH
	}
	if c.KeepAliveSec <= 0 {
		c.KeepAliveSec = DefaultKeepAliveSec
	}
	if c.KeepAliveMaxMissed <= 0 {
		c.KeepAliveMaxMissed = DefaultKeepAliveMaxMissed
	}
}

// Trim removes surrounding whitespace from all string fields.
func (c *Connection) Trim() {
	c.Name = strings.TrimSpace(c.Name)
	c.SSHHost = strings.TrimSpace(c.SSHHost)
	c.SSHUser = strings.TrimSpace(c.SSHUser)
	c.IdentityFile = strings.TrimSpace(c.IdentityFile)
	c.LocalBind = strings.TrimSpace(c.LocalBind)
	c.RemoteHost = strings.TrimSpace(c.RemoteHost)
	c.Transport = strings.ToLower(strings.TrimSpace(c.Transport))
	c.AWSProfile = strings.TrimSpace(c.AWSProfile)
	c.AWSRegion = strings.ToLower(strings.TrimSpace(c.AWSRegion))
	c.SSMTarget = strings.TrimSpace(c.SSMTarget)
}

// Transports.
const (
	TransportSSH = "ssh"
	TransportSSM = "ssm"
)

// IsSSM reports whether the tunnel goes through AWS Session Manager.
func (c *Connection) IsSSM() bool { return c.Transport == TransportSSM }

var (
	ssmInstanceRe = regexp.MustCompile(`^(i|mi)-[0-9a-f]{8,17}$`)
	ssmTagRe      = regexp.MustCompile(`^tag:[^=\s]+=.+$`)
	awsRegionRe   = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-\d$`)
)

// ValidSSMTarget reports whether t is an instance ID or a tag:Key=Value target.
func ValidSSMTarget(t string) bool { return ssmInstanceRe.MatchString(t) || ssmTagRe.MatchString(t) }

// ServerKey identifies the upstream a tunnel goes through. SSH tunnels sharing
// a ServerKey share one SSH connection. An SSM session carries exactly one
// remote host:port, so every SSM tunnel is its own upstream.
func (c *Connection) ServerKey() string {
	if c.IsSSM() {
		return fmt.Sprintf("ssm|%s|%s|%s|%s:%d", c.AWSProfile, c.AWSRegion, c.SSMTarget, strings.ToLower(c.RemoteHost), c.RemotePort)
	}
	return fmt.Sprintf("%s@%s:%d|%s|%s", c.SSHUser, strings.ToLower(c.SSHHost), c.SSHPort, c.AuthMethod, c.IdentityFile)
}

// ServerLabel is the human label for the upstream: the SSH server ("host" or
// "host:2222"), or for SSM the target ("i-0abc…", or the tag value).
func (c *Connection) ServerLabel() string {
	if c.IsSSM() {
		if _, v, ok := strings.Cut(strings.TrimPrefix(c.SSMTarget, "tag:"), "="); ok && strings.HasPrefix(c.SSMTarget, "tag:") {
			return v
		}
		return c.SSMTarget
	}
	if c.SSHPort == 0 || c.SSHPort == DefaultSSHPort {
		return c.SSHHost
	}
	return fmt.Sprintf("%s:%d", c.SSHHost, c.SSHPort)
}

// LocalAddress is what a client connects to ("localhost:3307").
func (c *Connection) LocalAddress() string {
	return fmt.Sprintf("localhost:%d", c.LocalPort)
}

// IsLANExposed reports whether the bind address accepts connections from
// other machines.
func (c *Connection) IsLANExposed() bool {
	return IsLANBind(c.LocalBind)
}

// IsLANBind reports whether a bind address is reachable from other machines.
func IsLANBind(bind string) bool {
	b := strings.TrimSpace(strings.ToLower(bind))
	switch b {
	case "", "localhost", "127.0.0.1", "::1", "[::1]":
		return false
	case "*", "0.0.0.0", "::", "[::]":
		return true
	}
	ip := net.ParseIP(strings.Trim(b, "[]"))
	if ip == nil {
		return true // unknown hostnames: assume exposed
	}
	return !ip.IsLoopback()
}

// FieldError is a validation error on one field.
type FieldError struct {
	Field string `json:"field"`
	Error string `json:"error"`
}

// ValidationError collects field errors.
type ValidationError struct {
	Fields []FieldError `json:"fields"`
}

func (v *ValidationError) Error() string {
	parts := make([]string, 0, len(v.Fields))
	for _, f := range v.Fields {
		parts = append(parts, f.Field+": "+f.Error)
	}
	return "invalid tunnel: " + strings.Join(parts, "; ")
}

// Validate checks a single connection. others are the other saved
// connections, used for the name uniqueness check.
func (c *Connection) Validate(others []Connection) error {
	var errs []FieldError
	add := func(f, e string) { errs = append(errs, FieldError{f, e}) }
	if c.Name == "" {
		add("name", "is required")
	}
	for _, o := range others {
		if o.ID != c.ID && strings.EqualFold(o.Name, c.Name) && c.Name != "" {
			add("name", fmt.Sprintf("another tunnel is already called %q", o.Name))
			break
		}
	}
	checkPort := func(field string, p int) {
		if p < 1 || p > 65535 {
			add(field, "must be between 1 and 65535")
		}
	}
	switch c.Transport {
	case "", TransportSSH:
		c.validateSSH(add, checkPort)
	case TransportSSM:
		c.validateSSM(add)
	default:
		add("transport", "must be ssh or ssm")
	}
	checkPort("localPort", c.LocalPort)
	checkPort("remotePort", c.RemotePort)
	if c.RemoteHost == "" {
		add("remoteHost", "is required")
	}
	if !validBind(c.LocalBind) {
		add("localBind", "must be an IP address, localhost, or *")
	}
	if len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	return nil
}

func (c *Connection) validateSSH(add func(f, e string), checkPort func(string, int)) {
	if c.SSHHost == "" {
		add("sshHost", "is required")
	} else if strings.ContainsAny(c.SSHHost, " \t/@") {
		add("sshHost", "must be a hostname or IP address")
	}
	if c.SSHUser == "" {
		add("sshUser", "is required")
	}
	checkPort("sshPort", c.SSHPort)
	switch c.AuthMethod {
	case AuthAuto, AuthAgent, AuthKey, AuthPassword:
	default:
		add("authMethod", "must be auto, agent, key or password")
	}
	if c.AuthMethod == AuthKey && c.IdentityFile == "" {
		add("identityFile", "is required when signing in with a specific key")
	}
}

func (c *Connection) validateSSM(add func(f, e string)) {
	switch {
	case c.SSMTarget == "":
		add("ssmTarget", "is required")
	case !ValidSSMTarget(c.SSMTarget):
		add("ssmTarget", "must be an instance ID (i-0123abcd…) or tag:Name=value")
	}
	if c.AWSRegion != "" && !awsRegionRe.MatchString(c.AWSRegion) {
		add("awsRegion", "must look like us-east-2")
	}
	if strings.ContainsAny(c.AWSProfile, " \t\n[]") {
		add("awsProfile", "must be a profile name from your AWS config")
	}
}

func validBind(b string) bool {
	switch strings.ToLower(b) {
	case "*", "localhost":
		return true
	}
	return net.ParseIP(strings.Trim(b, "[]")) != nil
}

// BindAddresses returns the concrete listen addresses for a bind value.
// "*" binds IPv4 and IPv6 wildcards; "localhost" binds both loopbacks.
func BindAddresses(bind string, port int) []string {
	p := fmt.Sprint(port)
	switch strings.ToLower(strings.TrimSpace(bind)) {
	case "*", "0.0.0.0":
		return []string{net.JoinHostPort("0.0.0.0", p), net.JoinHostPort("::", p)}
	case "localhost", "":
		return []string{net.JoinHostPort("127.0.0.1", p), net.JoinHostPort("::1", p)}
	}
	return []string{net.JoinHostPort(strings.Trim(bind, "[]"), p)}
}

// ExpandHome expands a leading ~ to the user's home directory.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[1:])
		}
	}
	return p
}

// FindID returns the index of a connection by ID only.
func (f *File) FindID(id string) int {
	for i, c := range f.Connections {
		if c.ID == id {
			return i
		}
	}
	return -1
}

// Find returns the index of a connection by ID or exact (case-insensitive) name.
func (f *File) Find(idOrName string) int {
	for i, c := range f.Connections {
		if c.ID == idOrName {
			return i
		}
	}
	for i, c := range f.Connections {
		if strings.EqualFold(c.Name, idOrName) {
			return i
		}
	}
	return -1
}

// Sort orders connections and folders by name (case-insensitive).
func (f *File) Sort() {
	sort.SliceStable(f.Connections, func(i, j int) bool {
		return strings.ToLower(f.Connections[i].Name) < strings.ToLower(f.Connections[j].Name)
	})
	sort.SliceStable(f.Folders, func(i, j int) bool {
		return strings.ToLower(f.Folders[i].Name) < strings.ToLower(f.Folders[j].Name)
	})
}

// FindFolder returns the index of a folder by ID or exact (case-insensitive)
// name, or -1.
func (f *File) FindFolder(idOrName string) int {
	for i, d := range f.Folders {
		if d.ID == idOrName {
			return i
		}
	}
	for i, d := range f.Folders {
		if strings.EqualFold(d.Name, idOrName) {
			return i
		}
	}
	return -1
}

// FolderName returns the name of the folder with this ID, or "".
func (f *File) FolderName(id string) string {
	if id == "" {
		return ""
	}
	for _, d := range f.Folders {
		if d.ID == id {
			return d.Name
		}
	}
	return ""
}

// ValidateFolderName trims a folder name and checks it is usable and not
// taken by another folder (selfID is the folder being renamed, if any).
func (f *File) ValidateFolderName(name, selfID string) (string, error) {
	name = NormalizeFolderName(name)
	switch {
	case name == "":
		return "", errors.New("a folder needs a name")
	case len([]rune(name)) > MaxFolderName:
		return "", fmt.Errorf("folder names can be up to %d characters", MaxFolderName)
	}
	for _, d := range f.Folders {
		if d.ID != selfID && strings.EqualFold(d.Name, name) {
			return "", fmt.Errorf("there's already a folder called %q", d.Name)
		}
	}
	return name, nil
}

// NormalizeFolderName trims a folder name and collapses inner whitespace
// (including newlines, which would break the tray menu).
func NormalizeFolderName(name string) string { return strings.Join(strings.Fields(name), " ") }

// DropMissingFolders clears folder IDs that don't match a folder.
func (f *File) DropMissingFolders() {
	for i := range f.Connections {
		if id := f.Connections[i].FolderID; id != "" && f.FolderName(id) == "" {
			f.Connections[i].FolderID = ""
		}
	}
}

// UniqueName returns base, or "base 2", "base 3"... if taken.
func (f *File) UniqueName(base string) string {
	taken := map[string]bool{}
	for _, c := range f.Connections {
		taken[strings.ToLower(c.Name)] = true
	}
	if !taken[strings.ToLower(base)] {
		return base
	}
	for i := 2; ; i++ {
		n := fmt.Sprintf("%s %d", base, i)
		if !taken[strings.ToLower(n)] {
			return n
		}
	}
}

// Clone returns a deep copy.
func (f *File) Clone() *File {
	b, _ := json.Marshal(f)
	out := New()
	_ = json.Unmarshal(b, out)
	if out.Desired == nil {
		out.Desired = map[string]bool{}
	}
	return out
}

// ErrNotFound is returned when a config file does not exist.
var ErrNotFound = errors.New("config file not found")

// Load reads a config file. It returns ErrNotFound if it doesn't exist.
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path) //nolint:gosec // app config path
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	f := New()
	if err := json.Unmarshal(b, f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if f.Desired == nil {
		f.Desired = map[string]bool{}
	}
	if f.Settings.AssistantAccess == "" {
		f.Settings.AssistantAccess = AssistantFull
	}
	for i := range f.Connections {
		f.Connections[i].ApplyDefaults()
	}
	f.DropMissingFolders()
	return f, nil
}

// Save writes the config atomically (temp file + rename) with 0600
// permissions, keeping the previous version as path+".bak".
func Save(path string, f *File) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f.Version = CurrentVersion
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) //nolint:errcheck // best effort cleanup; no-op after rename
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close() //nolint:errcheck,gosec // already failing
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close() //nolint:errcheck,gosec // already failing
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close() //nolint:errcheck,gosec // already failing
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		if old, err := os.ReadFile(path); err == nil { //nolint:gosec // app config path
			_ = os.WriteFile(path+".bak", old, 0o600) //nolint:gosec // app config path
		}
	}
	return os.Rename(tmpName, path)
}

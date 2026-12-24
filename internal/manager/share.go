package manager

import (
	"fmt"
	"strings"

	"github.com/dk253/pipewrench/internal/awsx"
	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/importer/sshconfig"
	"github.com/dk253/pipewrench/internal/share"
)

// ExportTunnels writes the chosen tunnels (IDs or names) as a .pipewrench
// file. It reads only config.json: never the keychain.
func (m *Manager) ExportTunnels(idsOrNames []string, includeUsers bool) ([]byte, error) {
	m.mu.Lock()
	var conns []config.Connection
	for _, k := range idsOrNames {
		i := m.cfg.Find(k)
		if i < 0 {
			m.mu.Unlock()
			return nil, fmt.Errorf("no tunnel named %q", k)
		}
		conns = append(conns, m.cfg.Connections[i])
	}
	m.mu.Unlock()
	return share.Export(conns, share.ExportOptions{IncludeUsers: includeUsers, App: Version})
}

// FilePreview describes what importing a .pipewrench file would do.
type FilePreview struct {
	ImportPreview
	// NeedsUser: some SSH tunnels have no sign-in name; ask for one.
	NeedsUser   bool   `json:"needsUser"`
	DefaultUser string `json:"defaultUser"`
	// MissingProfiles are AWS profile names in the file that this computer
	// doesn't have.
	MissingProfiles []string `json:"missingProfiles"`
	// Clashes explain local ports already used by the importer's tunnels.
	Clashes []string `json:"clashes"`
}

// FileImport is the importer's choices for a .pipewrench file.
type FileImport struct {
	IDs         []string          `json:"ids"` // empty means all new tunnels
	User        string            `json:"user"`
	Profiles    map[string]string `json:"profiles"`
	MakePrivate bool              `json:"makePrivate"`
}

// PreviewFile parses a .pipewrench file without changing anything.
func (m *Manager) PreviewFile(data []byte) (FilePreview, error) {
	f, err := share.Parse(data)
	if err != nil {
		return FilePreview{}, err
	}
	p := FilePreview{NeedsUser: share.NeedsUser(f), DefaultUser: sshconfig.CurrentUser()}
	have := map[string]bool{"": true} // "" = default credentials
	for _, pr := range awsx.Profiles() {
		have[pr.Name] = true
	}
	for _, name := range share.Profiles(f) {
		if !have[name] {
			p.MissingProfiles = append(p.MissingProfiles, name)
		}
	}
	conns := share.ToConnections(f, share.ImportOptions{User: p.DefaultUser})
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range conns {
		if m.cfg.FindID(c.ID) >= 0 {
			p.Existing++
			continue
		}
		if err := c.Validate(m.cfg.Connections); err != nil {
			p.Skipped = append(p.Skipped, fmt.Sprintf("%s: %v", c.Name, err))
			continue
		}
		for _, o := range m.cfg.Connections {
			if o.LocalPort == c.LocalPort {
				p.Clashes = append(p.Clashes, fmt.Sprintf("%d is also used by your %s. Only one can be on at a time.", c.LocalPort, o.Name))
				break
			}
		}
		p.Tunnels = append(p.Tunnels, c)
	}
	return p, nil
}

// ImportFile adds tunnels from a .pipewrench file. They arrive off.
func (m *Manager) ImportFile(data []byte, o FileImport, by string) (int, error) {
	f, err := share.Parse(data)
	if err != nil {
		return 0, err
	}
	user := strings.TrimSpace(o.User)
	if user == "" {
		user = sshconfig.CurrentUser()
	}
	conns := share.ToConnections(f, share.ImportOptions{User: user, Profiles: o.Profiles})
	if len(o.IDs) > 0 {
		want := map[string]bool{}
		for _, id := range o.IDs {
			want[id] = true
		}
		kept := conns[:0]
		for _, c := range conns {
			if want[c.ID] {
				kept = append(kept, c)
			}
		}
		conns = kept
	}
	return m.ImportTunnels(conns, o.MakePrivate, false, by)
}

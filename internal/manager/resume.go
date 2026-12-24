package manager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// ResumeMaxAge bounds how old a resume file may be (UPDATE-PLAN U3).
const ResumeMaxAge = 10 * time.Minute

type resumeFile struct {
	Written time.Time `json:"written"`
	IDs     []string  `json:"ids"`
	Version string    `json:"from"`
}

func (m *Manager) resumePath() string { return filepath.Join(m.opts.DataDir, "resume.json") }

// WriteResume records which tunnels are on, so the next start (after an
// update restart) turns exactly those back on. "On means on."
func (m *Manager) WriteResume() error {
	b, err := json.Marshal(resumeFile{Written: time.Now(), IDs: m.onIDs(), Version: Version})
	if err != nil {
		return err
	}
	return os.WriteFile(m.resumePath(), b, 0o600)
}

// ClearResume removes a resume file (an update that didn't go ahead).
func (m *Manager) ClearResume() { _ = os.Remove(m.resumePath()) }

// takeResume reads and deletes the resume file, returning the IDs to turn on
// and the version that wrote it. Stale or broken files are ignored.
func (m *Manager) takeResume() ([]string, string) {
	b, err := os.ReadFile(m.resumePath())
	if err != nil {
		return nil, ""
	}
	_ = os.Remove(m.resumePath())
	var r resumeFile
	if json.Unmarshal(b, &r) != nil {
		return nil, ""
	}
	if age := time.Since(r.Written); age < 0 || age > ResumeMaxAge {
		return nil, ""
	}
	return r.IDs, r.Version
}

// ActiveConnections counts clients connected through any tunnel right now.
func (m *Manager) ActiveConnections() int {
	n := 0
	for _, id := range m.onIDs() {
		n += m.engine.Status(id).ActiveConns
	}
	return n
}

// UpdatedFrom returns the version this process replaced in an update
// restart, or "" for a normal start.
func (m *Manager) UpdatedFrom() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updatedFrom
}

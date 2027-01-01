package manager

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/dk253/pipewrench/internal/config"
)

// ErrFolderNotFound means no folder matched.
var ErrFolderNotFound = errors.New("no folder with that id or name")

// Folders returns the folders, sorted by name.
func (m *Manager) Folders() []config.Folder {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]config.Folder(nil), m.cfg.Folders...)
}

// CreateFolder adds an empty folder.
func (m *Manager) CreateFolder(name, by string) (config.Folder, error) {
	m.mu.Lock()
	d, err := m.createFolderLocked(name, by)
	m.mu.Unlock()
	if err != nil {
		return d, err
	}
	m.broadcast()
	return d, nil
}

func (m *Manager) createFolderLocked(name, by string) (config.Folder, error) {
	name, err := m.cfg.ValidateFolderName(name, "")
	if err != nil {
		return config.Folder{}, err
	}
	d := config.Folder{ID: uuid.NewString(), Name: name}
	m.cfg.Folders = append(m.cfg.Folders, d)
	m.cfg.Sort()
	if err := m.save(by, "folder-create", name); err != nil {
		return d, err
	}
	return d, nil
}

// RenameFolder renames a folder. Its tunnels are unaffected.
func (m *Manager) RenameFolder(idOrName, name, by string) (config.Folder, error) {
	m.mu.Lock()
	i := m.cfg.FindFolder(idOrName)
	if i < 0 {
		m.mu.Unlock()
		return config.Folder{}, ErrFolderNotFound
	}
	d := m.cfg.Folders[i]
	name, err := m.cfg.ValidateFolderName(name, d.ID)
	if err != nil {
		m.mu.Unlock()
		return d, err
	}
	old := d.Name
	d.Name = name
	m.cfg.Folders[i] = d
	m.cfg.Sort()
	err = m.save(by, "folder-rename", old+" → "+name)
	m.mu.Unlock()
	m.broadcast()
	return d, err
}

// DeleteFolder removes a folder. Its tunnels are kept and move out of the
// folder; their IDs are returned so the caller can offer Undo.
func (m *Manager) DeleteFolder(idOrName, by string) ([]string, error) {
	m.mu.Lock()
	i := m.cfg.FindFolder(idOrName)
	if i < 0 {
		m.mu.Unlock()
		return nil, ErrFolderNotFound
	}
	d := m.cfg.Folders[i]
	m.cfg.Folders = append(m.cfg.Folders[:i], m.cfg.Folders[i+1:]...)
	moved := []string{}
	for j := range m.cfg.Connections {
		if m.cfg.Connections[j].FolderID == d.ID {
			m.cfg.Connections[j].FolderID = ""
			moved = append(moved, m.cfg.Connections[j].ID)
		}
	}
	err := m.save(by, "folder-delete", fmt.Sprintf("%s (%d tunnels moved out)", d.Name, len(moved)))
	m.mu.Unlock()
	m.broadcast()
	return moved, err
}

// MoveToFolder files tunnels under a folder (ID or name; "" for none). It's
// organisation only: tunnels stay on, and their revision doesn't change, so
// an edit in progress elsewhere doesn't conflict.
func (m *Manager) MoveToFolder(idsOrNames []string, folder, by string) (int, error) {
	m.mu.Lock()
	folderID, label := "", "no folder"
	if folder != "" {
		fi := m.cfg.FindFolder(folder)
		if fi < 0 {
			m.mu.Unlock()
			return 0, ErrFolderNotFound
		}
		folderID, label = m.cfg.Folders[fi].ID, m.cfg.Folders[fi].Name
	}
	// Resolve every tunnel before changing any, so a bad ID changes nothing.
	idx := make([]int, 0, len(idsOrNames))
	for _, idOrName := range idsOrNames {
		i := m.cfg.Find(idOrName)
		if i < 0 {
			m.mu.Unlock()
			return 0, fmt.Errorf("%w: %s", ErrNotFound, idOrName)
		}
		idx = append(idx, i)
	}
	var moved []string
	var names []string
	for _, i := range idx {
		if m.cfg.Connections[i].FolderID == folderID {
			continue
		}
		m.cfg.Connections[i].FolderID = folderID
		moved = append(moved, m.cfg.Connections[i].ID)
		names = append(names, m.cfg.Connections[i].Name)
	}
	if len(moved) == 0 {
		m.mu.Unlock()
		return 0, nil
	}
	err := m.save(by, "folder-move", fmt.Sprintf("%s → %s", strings.Join(names, ", "), label))
	m.mu.Unlock()
	msg := "Moved out of its folder"
	if folderID != "" {
		msg = fmt.Sprintf("Moved to “%s”", label)
	}
	for _, id := range moved {
		m.log(id, describeBy(by, msg))
	}
	return len(moved), err
}

// resolveFolderLocked turns a "folder" (name) change from Patch into a folder
// ID, creating the folder if it doesn't exist yet. Caller holds m.mu.
func (m *Manager) resolveFolderLocked(v any, by string) (string, error) {
	name, ok := v.(string)
	if !ok {
		return "", errors.New("folder must be a folder name (or empty for none)")
	}
	name = config.NormalizeFolderName(name)
	if name == "" {
		return "", nil
	}
	if i := m.cfg.FindFolder(name); i >= 0 {
		return m.cfg.Folders[i].ID, nil
	}
	d, err := m.createFolderLocked(name, by)
	return d.ID, err
}

// EnsureFolder returns the folder with this name, creating it if needed.
func (m *Manager) EnsureFolder(name, by string) (config.Folder, error) {
	m.mu.Lock()
	if i := m.cfg.FindFolder(config.NormalizeFolderName(name)); i >= 0 {
		d := m.cfg.Folders[i]
		m.mu.Unlock()
		return d, nil
	}
	d, err := m.createFolderLocked(name, by)
	m.mu.Unlock()
	if err == nil {
		m.broadcast()
	}
	return d, err
}

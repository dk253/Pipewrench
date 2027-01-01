package manager

import (
	"errors"
	"testing"

	"github.com/dk253/pipewrench/internal/config"
)

func folderOf(t *testing.T, m *Manager, name string) string {
	t.Helper()
	v, err := m.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	return v.Folder
}

func TestFolderLifecycle(t *testing.T) {
	m := newTestManager(t)
	a := addSSH(t, m, "Staging MySQL", "ubuntu", 3307)
	b := addSSH(t, m, "Staging Redis", "ubuntu", 6380)
	addSSH(t, m, "Personal", "someone", 3399)

	d, err := m.CreateFolder("  Staging  ", config.ByUI)
	if err != nil || d.Name != "Staging" {
		t.Fatalf("create: %v %+v", err, d)
	}
	if _, err := m.CreateFolder("staging", config.ByUI); err == nil {
		t.Fatal("duplicate name (different case) was allowed")
	}
	if _, err := m.CreateFolder("   ", config.ByUI); err == nil {
		t.Fatal("blank name was allowed")
	}

	n, err := m.MoveToFolder([]string{a.ID, b.Name}, d.ID, config.ByUI)
	if err != nil || n != 2 {
		t.Fatalf("move: %d %v", n, err)
	}
	if got := folderOf(t, m, "Staging MySQL"); got != "Staging" {
		t.Fatalf("folder = %q", got)
	}
	// Moving is organisation only: the revision doesn't change.
	if v, _ := m.Get(a.ID); v.Config.Revision != a.Revision {
		t.Fatalf("revision bumped by move: %d → %d", a.Revision, v.Config.Revision)
	}

	if _, err := m.RenameFolder(d.ID, "Staging env", config.ByUI); err != nil {
		t.Fatal(err)
	}
	if got := folderOf(t, m, "Staging Redis"); got != "Staging env" {
		t.Fatalf("after rename folder = %q", got)
	}

	moved, err := m.DeleteFolder("staging ENV", config.ByUI)
	if err != nil || len(moved) != 2 {
		t.Fatalf("delete: %v %v", moved, err)
	}
	if got := folderOf(t, m, "Staging MySQL"); got != "" {
		t.Fatalf("tunnel still in deleted folder %q", got)
	}
	if len(m.Snapshot().Tunnels) != 3 {
		t.Fatal("deleting a folder deleted tunnels")
	}
	if _, err := m.MoveToFolder([]string{a.ID}, "nope", config.ByUI); !errors.Is(err, ErrFolderNotFound) {
		t.Fatalf("move to missing folder: %v", err)
	}
}

func TestFolderPersistsAndSurvivesEdits(t *testing.T) {
	m := newTestManager(t)
	a := addSSH(t, m, "Staging MySQL", "ubuntu", 3307)
	d, _ := m.CreateFolder("Staging", config.ByUI)
	if _, err := m.MoveToFolder([]string{a.ID}, d.ID, config.ByUI); err != nil {
		t.Fatal(err)
	}

	// A UI save carries folderId along with the rest of the form.
	v, _ := m.Get(a.ID)
	c := v.Config
	c.LocalPort = 3308
	if _, err := m.Update(c, c.Revision, false, config.ByUI); err != nil {
		t.Fatal(err)
	}
	if got := folderOf(t, m, a.ID); got != "Staging" {
		t.Fatalf("edit lost folder: %q", got)
	}

	// Duplicates stay in the same folder.
	dup, err := m.Duplicate(a.ID, config.ByUI)
	if err != nil {
		t.Fatal(err)
	}
	if got := folderOf(t, m, dup.ID); got != "Staging" {
		t.Fatalf("duplicate folder = %q", got)
	}

	// Reload from disk.
	cfg, err := config.Load(m.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Folders) != 1 || cfg.FolderName(cfg.Connections[cfg.Find(a.ID)].FolderID) != "Staging" {
		t.Fatalf("not persisted: %+v", cfg.Folders)
	}
}

func TestPatchFolderByName(t *testing.T) {
	m := newTestManager(t)
	a := addSSH(t, m, "Staging MySQL", "ubuntu", 3307)

	// Claude files a tunnel by folder name; the folder is created.
	if _, err := m.Patch(a.Name, map[string]any{"folder": "Globex"}, 0, false, config.ByClaude); err != nil {
		t.Fatal(err)
	}
	if got := folderOf(t, m, a.ID); got != "Globex" {
		t.Fatalf("folder = %q", got)
	}
	// Existing folder, matched case-insensitively: no second folder.
	if _, err := m.Patch(a.Name, map[string]any{"folder": "globex"}, 0, false, config.ByClaude); err != nil {
		t.Fatal(err)
	}
	if n := len(m.Folders()); n != 1 {
		t.Fatalf("%d folders", n)
	}
	// Empty name takes it out.
	if _, err := m.Patch(a.Name, map[string]any{"folder": ""}, 0, false, config.ByClaude); err != nil {
		t.Fatal(err)
	}
	if got := folderOf(t, m, a.ID); got != "" {
		t.Fatalf("folder = %q", got)
	}
	if _, err := m.Patch(a.Name, map[string]any{"folderId": "missing"}, 0, false, config.ByClaude); !errors.Is(err, ErrFolderNotFound) {
		t.Fatalf("unknown folderId: %v", err)
	}
}

func TestUndoDeleteIntoRemovedFolder(t *testing.T) {
	m := newTestManager(t)
	a := addSSH(t, m, "Staging MySQL", "ubuntu", 3307)
	d, _ := m.CreateFolder("Staging", config.ByUI)
	_, _ = m.MoveToFolder([]string{a.ID}, d.ID, config.ByUI)
	if _, err := m.Remove(a.ID, config.ByUI); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DeleteFolder(d.ID, config.ByUI); err != nil {
		t.Fatal(err)
	}
	c, err := m.Undo(config.ByUI)
	if err != nil {
		t.Fatal(err)
	}
	if got := folderOf(t, m, c.ID); got != "" {
		t.Fatalf("restored into a folder that no longer exists: %q", got)
	}
}

func TestMoveWithUnknownTunnelChangesNothing(t *testing.T) {
	m := newTestManager(t)
	a := addSSH(t, m, "Staging MySQL", "ubuntu", 3307)
	d, _ := m.CreateFolder("Staging", config.ByUI)
	if _, err := m.MoveToFolder([]string{a.ID, "missing"}, d.ID, config.ByUI); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if got := folderOf(t, m, a.ID); got != "" {
		t.Fatalf("partially moved into %q", got)
	}
	// Names are normalised, so spacing doesn't create a near-duplicate.
	if _, err := m.EnsureFolder("  Staging  ", config.ByUI); err != nil {
		t.Fatal(err)
	}
	if n := len(m.Folders()); n != 1 {
		t.Fatalf("%d folders", n)
	}
}

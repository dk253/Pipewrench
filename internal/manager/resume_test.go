package manager

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestResumeAfterUpdate(t *testing.T) {
	m := newTestManager(t)
	a := addSSH(t, m, "A", "u", 47311)
	b := addSSH(t, m, "B", "u", 47312)
	if _, err := m.TurnOn(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.WriteResume(); err != nil {
		t.Fatal(err)
	}
	m.TurnAllOff()

	// A "new process" on the same data dir picks up the file once.
	Version = "9.9.9"
	t.Cleanup(func() { Version = "0.0.0-dev" })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Run(ctx)
	if !m.engine.IsOn(a.ID) || m.engine.IsOn(b.ID) {
		t.Fatalf("resume turned on the wrong tunnels: A=%v B=%v", m.engine.IsOn(a.ID), m.engine.IsOn(b.ID))
	}
	if m.UpdatedFrom() == "" {
		t.Fatal("UpdatedFrom not set")
	}
	if _, err := os.Stat(m.resumePath()); !os.IsNotExist(err) {
		t.Fatal("resume file not deleted")
	}
}

func TestResumeIgnoresStaleFiles(t *testing.T) {
	m := newTestManager(t)
	a := addSSH(t, m, "A", "u", 47313)
	b, _ := json.Marshal(resumeFile{Written: time.Now().Add(-ResumeMaxAge - time.Minute), IDs: []string{a.ID}})
	if err := os.WriteFile(m.resumePath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if ids, _ := m.takeResume(); len(ids) != 0 {
		t.Fatal("stale resume file used")
	}
	if _, err := os.Stat(m.resumePath()); !os.IsNotExist(err) {
		t.Fatal("stale resume file not deleted")
	}
	_ = os.WriteFile(m.resumePath(), []byte("junk"), 0o600)
	if ids, _ := m.takeResume(); len(ids) != 0 {
		t.Fatal("junk resume file used")
	}
}

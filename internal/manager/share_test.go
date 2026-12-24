package manager

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/share"
)

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "aws-config")) // no profiles
	m, err := New(Options{
		ConfigPath:     filepath.Join(dir, "config.json"),
		KnownHostsPath: filepath.Join(dir, "known_hosts"),
		UserKnownHosts: filepath.Join(dir, "user_known_hosts"),
		Headless:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)
	return m
}

func addSSH(t *testing.T, m *Manager, name, user string, port int) config.Connection {
	t.Helper()
	c := config.NewConnection()
	c.Name, c.SSHHost, c.SSHUser, c.RemotePort, c.LocalPort = name, "db.example.com", user, 3306, port
	c.IdentityFile = "/Users/someone/.ssh/id_ed25519"
	saved, err := m.Add(c, config.ByCLI)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

// Export from one person's PipeWrench, import into a colleague's.
func TestExportImportBetweenColleagues(t *testing.T) {
	a := newTestManager(t)
	addSSH(t, a, "Staging MySQL", "ubuntu", 3307)
	addSSH(t, a, "Personal", "someone", 3399)
	ssm := config.NewConnection()
	ssm.Name, ssm.Transport, ssm.SSMTarget, ssm.AWSProfile = "Dev DB (AWS)", config.TransportSSM, "tag:Name=runner", "team-dev"
	ssm.RemoteHost, ssm.RemotePort, ssm.LocalPort = "db.internal.example", 3306, 47306
	if _, err := a.Add(ssm, config.ByCLI); err != nil {
		t.Fatal(err)
	}

	data, err := a.ExportTunnels([]string{"Staging MySQL", "Dev DB (AWS)"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Personal") || strings.Contains(string(data), "/Users/") || strings.Contains(string(data), "ubuntu") {
		t.Fatalf("export leaked unselected or personal data:\n%s", data)
	}

	b := newTestManager(t)
	clash := addSSH(t, b, "My old DB", "me", 47306)
	p, err := b.PreviewFile(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Tunnels) != 2 || !p.NeedsUser {
		t.Fatalf("preview = %+v", p)
	}
	if len(p.MissingProfiles) != 1 || p.MissingProfiles[0] != "team-dev" {
		t.Errorf("missing profiles = %v", p.MissingProfiles)
	}
	if len(p.Clashes) != 1 || !strings.Contains(p.Clashes[0], clash.Name) {
		t.Errorf("clashes = %v", p.Clashes)
	}

	n, err := b.ImportFile(data, FileImport{User: "alex", Profiles: map[string]string{"team-dev": ""}, MakePrivate: true}, config.ByUI)
	if err != nil || n != 2 {
		t.Fatalf("imported %d, err %v", n, err)
	}
	snap := b.Snapshot()
	var got []config.Connection
	for _, v := range snap.Tunnels {
		if v.Config.ID != clash.ID {
			got = append(got, v.Config)
			if v.On {
				t.Errorf("%s arrived on", v.Config.Name)
			}
		}
	}
	for _, c := range got {
		if c.StartOnLaunch || c.IdentityFile != "" {
			t.Errorf("%s carried personal settings: %+v", c.Name, c)
		}
		switch c.Name {
		case "Staging MySQL":
			if c.SSHUser != "alex" {
				t.Errorf("user = %q", c.SSHUser)
			}
		case "Dev DB (AWS)":
			if c.AWSProfile != "" {
				t.Errorf("profile = %q, want default", c.AWSProfile)
			}
		default:
			t.Errorf("unexpected tunnel %q", c.Name)
		}
	}

	// Importing the same file again adds nothing (SHARE-PLAN S5).
	p, _ = b.PreviewFile(data)
	if p.Existing != 2 || len(p.Tunnels) != 0 {
		t.Errorf("re-import preview = %+v", p)
	}
	if n, _ := b.ImportFile(data, FileImport{}, config.ByUI); n != 0 {
		t.Errorf("re-import added %d", n)
	}
}

func TestImportFileSubsetAndLAN(t *testing.T) {
	a := newTestManager(t)
	one := addSSH(t, a, "One", "ubuntu", 4001)
	addSSH(t, a, "Two", "ubuntu", 4002)
	if _, err := a.Patch("Two", map[string]any{"localBind": "0.0.0.0"}, 0, false, config.ByCLI); err != nil {
		t.Fatal(err)
	}
	data, err := a.ExportTunnels([]string{one.ID, "Two"}, true)
	if err != nil {
		t.Fatal(err)
	}
	b := newTestManager(t)
	if n, err := b.ImportFile(data, FileImport{IDs: []string{one.ID}}, config.ByUI); err != nil || n != 1 {
		t.Fatalf("subset import: %d %v", n, err)
	}
	if n, _ := b.ImportFile(data, FileImport{MakePrivate: true}, config.ByUI); n != 1 {
		t.Fatalf("second import added %d, want 1 (Two)", n)
	}
	v, err := b.Get("Two")
	if err != nil {
		t.Fatal(err)
	}
	if v.Config.LocalBind != "127.0.0.1" {
		t.Errorf("LAN bind not made private: %q", v.Config.LocalBind)
	}
}

func TestExportUnknownName(t *testing.T) {
	m := newTestManager(t)
	if _, err := m.ExportTunnels([]string{"nope"}, true); err == nil {
		t.Error("expected an error")
	}
	if _, err := m.PreviewFile([]byte(`{"format":"x"}`)); !errors.Is(err, share.ErrNotPipeWrench) {
		t.Errorf("err = %v", err)
	}
}

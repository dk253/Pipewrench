package securepipes

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"howett.net/plist"

	"github.com/dk253/pipewrench/internal/config"
)

func loadFixture(t *testing.T) *Result {
	t.Helper()
	res, err := ParseFile(filepath.Join("testdata", "sample-connections.plist"))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func byName(t *testing.T, res *Result, name string) config.Connection {
	t.Helper()
	for _, c := range res.Connections {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("tunnel %q not found in %+v", name, res.Connections)
	return config.Connection{}
}

func hasWarning(res *Result, tunnel, substr string) bool {
	for _, w := range res.Warnings {
		if w.Tunnel == tunnel && strings.Contains(w.Message, substr) {
			return true
		}
	}
	return false
}

func TestParseFixtureMapping(t *testing.T) {
	res := loadFixture(t)
	if len(res.Connections) != 3 {
		t.Fatalf("want 3 connections, got %d (skipped %v)", len(res.Connections), res.Skipped)
	}
	// Sorted by name.
	wantOrder := []string{"Example MySQL", "Example Postgres", "Example RabbitMQ (port clash)"}
	for i, n := range wantOrder {
		if res.Connections[i].Name != n {
			t.Errorf("order[%d] = %q, want %q", i, res.Connections[i].Name, n)
		}
	}

	my := byName(t, res, "Example MySQL")
	checks := []struct {
		name      string
		got, want any
	}{
		{"ID", my.ID, "11111111-1111-1111-1111-111111111111"},
		{"SSHHost", my.SSHHost, "db.example.com"},
		{"SSHPort", my.SSHPort, 22},
		{"SSHUser", my.SSHUser, "root"},
		{"AuthMethod", my.AuthMethod, config.AuthAuto},
		{"IdentityFile", my.IdentityFile, "/Users/example/.ssh/id_rsa"},
		{"LocalBind", my.LocalBind, "*"},
		{"LocalPort", my.LocalPort, 3307},
		{"RemoteHost", my.RemoteHost, "localhost"},
		{"RemotePort", my.RemotePort, 3306},
		{"StartOnLaunch", my.StartOnLaunch, false},
		{"ShowInMenu", my.ShowInMenu, true},
		{"KeepAliveSec", my.KeepAliveSec, config.DefaultKeepAliveSec},
		{"KeepAliveMaxMissed", my.KeepAliveMaxMissed, config.DefaultKeepAliveMaxMissed},
		{"Legacy.AutoReconnect", my.Legacy.AutoReconnect, true},
		{"Legacy.StrictHostKeys", my.Legacy.StrictHostKeys, true},
		{"Legacy.Compress", my.Legacy.Compress, false},
		{"Legacy.ReconnectDelaySec", my.Legacy.ReconnectDelaySec, 30},
		{"UpdatedBy", my.UpdatedBy, config.ByImport},
		{"Revision", my.Revision, 1},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("MySQL %s = %v, want %v", c.name, c.got, c.want)
		}
	}

	pg := byName(t, res, "Example Postgres")
	if pg.SSHPort != 2222 {
		t.Errorf("Postgres SSHPort = %d, want 2222", pg.SSHPort)
	}
	if pg.IdentityFile != "" {
		t.Errorf("useCustomIdentity=false must not import identity file, got %q", pg.IdentityFile)
	}
	if pg.LocalBind != "localhost" || pg.IsLANExposed() {
		t.Errorf("Postgres bind = %q (exposed=%v)", pg.LocalBind, pg.IsLANExposed())
	}
	if !pg.StartOnLaunch {
		t.Error("Postgres startOnLaunch integer 1 should be true")
	}
	if !pg.Legacy.Compress || pg.Legacy.StrictHostKeys || pg.Legacy.AutoReconnect {
		t.Errorf("Postgres legacy = %+v", *pg.Legacy)
	}

	mq := byName(t, res, "Example RabbitMQ (port clash)")
	if mq.ShowInMenu {
		t.Error("includeInMenu integer 0 should be false")
	}
}

func TestParseFixtureWarnings(t *testing.T) {
	res := loadFixture(t)
	if !hasWarning(res, "Example MySQL", "Bonjour") {
		t.Error("expected Bonjour warning for MySQL")
	}
	if !hasWarning(res, "Example MySQL", "everyone on your network") {
		t.Error("expected LAN exposure warning for MySQL")
	}
	if !hasWarning(res, "Example Postgres", "Compression") {
		t.Error("expected compression warning for Postgres")
	}
	if hasWarning(res, "Example Postgres", "network") {
		t.Error("localhost bind should not warn about LAN exposure")
	}
	if !hasWarning(res, "", "2 tunnels are open to everyone") {
		t.Errorf("expected aggregate LAN warning, got %+v", res.Warnings)
	}
	if !hasWarning(res, "", "share port 3307") {
		t.Errorf("expected port clash warning, got %+v", res.Warnings)
	}
	// Blank-space fields (" ") must not trigger proxy/script warnings.
	if hasWarning(res, "Example MySQL", "proxy") || hasWarning(res, "Example MySQL", "script") {
		t.Error("blank proxy/script fields should not warn")
	}
}

func TestParseBinaryAndSkips(t *testing.T) {
	doc := map[string]any{
		"Local Forwards": map[string]any{
			"children": map[string]any{
				"Good": map[string]any{
					"type": 1,
					"config": map[string]any{
						"UUID": "AAAA0000-0000-0000-0000-000000000001", "name": "Good",
						"sshServer": "host.example.com", "sshPort": "22", "sshUsername": "alex",
						"localBindAddress": "127.0.0.1", "localBindPort": "8080",
						"remoteHost": " ", "remotePort": "80",
						"useCustomIdentity": "YES", "sshIdentityFile": "~/.ssh/id_ed25519",
						"useHTTPProxy": true, "httpProxyHost": "proxy",
						"includeInMenu": uint64(1),
					},
				},
				"Remote": map[string]any{"type": 2, "config": map[string]any{"name": "Remote"}},
				"Broken": map[string]any{
					"type":   1,
					"config": map[string]any{"name": "Broken", "sshServer": "x", "localBindPort": "abc"},
				},
			},
		},
		"Remote Forwards": map[string]any{"children": map[string]any{}},
	}
	b, err := plist.Marshal(doc, plist.BinaryFormat)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Connections) != 1 || res.Connections[0].Name != "Good" {
		t.Fatalf("connections = %+v", res.Connections)
	}
	g := res.Connections[0]
	if g.RemoteHost != "localhost" {
		t.Errorf("blank remote host should default to localhost, got %q", g.RemoteHost)
	}
	if g.IdentityFile != "~/.ssh/id_ed25519" {
		t.Errorf("identity = %q", g.IdentityFile)
	}
	if !g.ShowInMenu {
		t.Error("ShowInMenu")
	}
	if !hasWarning(res, "Good", "web proxy") {
		t.Error("expected proxy warning")
	}
	if len(res.Skipped) != 3 {
		t.Errorf("skipped = %v, want Remote Forwards + Remote + Broken", res.Skipped)
	}
}

func TestParseGarbage(t *testing.T) {
	if _, err := Parse([]byte("not a plist")); err == nil {
		t.Error("expected error")
	}
}

func TestMigrateKnownHosts(t *testing.T) {
	support := t.TempDir()
	dest := filepath.Join(t.TempDir(), "sub", "known_hosts")

	conns := []config.Connection{
		{ID: "1D431B03-6EB0-4E7A-A75E-166FBC646288", SSHHost: "db.example.com", SSHPort: 22},
		{ID: "385A3BB3-6247-4786-8464-08A0437A9A43", SSHHost: "mq.example.com", SSHPort: 2222},
		{ID: "FFFFFFFF-0000-0000-0000-000000000000", SSHHost: "nofile.example.com", SSHPort: 22},
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(support, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Lowercase file name and lowercase host entries, like the real files.
	write("1d431b03-6eb0-4e7a-a75e-166fbc646288.known_hosts",
		"1d431b03-6eb0-4e7a-a75e-166fbc646288,203.0.113.10 ecdsa-sha2-nistp256 AAAAE2VjZHNh\n")
	write("385A3BB3-6247-4786-8464-08A0437A9A43.known_hosts",
		"# comment\n|1|hashed|entry ssh-ed25519 AAAAhashed\n385a3bb3-6247-4786-8464-08a0437a9a43 ssh-ed25519 AAAAC3NzaC1\nunrelated ssh-ed25519 AAAAother\n")

	before := snapshot(t, support)
	n, err := MigrateKnownHosts(support, conns, dest)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("added = %d, want 2", n)
	}
	got, _ := os.ReadFile(dest)
	want := "db.example.com,203.0.113.10 ecdsa-sha2-nistp256 AAAAE2VjZHNh\n[mq.example.com]:2222 ssh-ed25519 AAAAC3NzaC1\n"
	if string(got) != want {
		t.Errorf("known_hosts =\n%s\nwant\n%s", got, want)
	}
	// Windows has no Unix permission bits; the data dir ACL protects it there.
	if st, _ := os.Stat(dest); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("perm = %v", st.Mode().Perm())
	}

	// Second run adds nothing.
	n, err = MigrateKnownHosts(support, conns, dest)
	if err != nil || n != 0 {
		t.Fatalf("second run added %d, err %v", n, err)
	}
	if after := snapshot(t, support); after != before {
		t.Error("support dir was modified")
	}
}

func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var sb strings.Builder
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		sb.WriteString(e.Name() + "\n" + string(b))
	}
	return sb.String()
}

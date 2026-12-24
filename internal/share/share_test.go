package share

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dk253/pipewrench/internal/config"
)

func sshConn() config.Connection {
	c := config.NewConnection()
	c.Name = "Staging MySQL"
	c.SSHHost, c.SSHUser = "db.example.com", "deploy"
	c.IdentityFile = "/Users/someone/.ssh/id_ed25519"
	c.RemotePort, c.LocalPort = 3306, 3307
	c.StartOnLaunch = true
	c.Revision = 7
	c.UpdatedBy = config.ByUI
	c.Legacy = &config.LegacyOptions{}
	return c
}

func ssmConn() config.Connection {
	c := config.NewConnection()
	c.Name = "Dev DB (AWS)"
	c.Transport = config.TransportSSM
	c.SSMTarget, c.AWSProfile, c.AWSRegion = "tag:Name=runner", "team-dev", "us-east-2"
	c.RemoteHost, c.RemotePort, c.LocalPort = "db.internal.example", 3306, 47306
	c.ApplyDefaults()
	return c
}

func TestRoundTrip(t *testing.T) {
	in := []config.Connection{sshConn(), ssmConn()}
	b, err := Export(in, ExportOptions{IncludeUsers: true, App: "1.2.3", Now: time.Unix(1700000000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if f.App != "1.2.3" || len(f.Tunnels) != 2 {
		t.Fatalf("file = %+v", f)
	}
	out := ToConnections(f, ImportOptions{})
	for i, c := range out {
		w := in[i]
		if c.ID != w.ID || c.Name != w.Name || c.RemoteHost != w.RemoteHost || c.RemotePort != w.RemotePort ||
			c.LocalPort != w.LocalPort || c.LocalBind != w.LocalBind || c.Transport != w.Transport ||
			c.SSHHost != w.SSHHost || c.SSHUser != w.SSHUser || c.SSMTarget != w.SSMTarget ||
			c.AWSProfile != w.AWSProfile || c.AWSRegion != w.AWSRegion {
			t.Errorf("tunnel %d:\n got %+v\nwant %+v", i, c, w)
		}
		if err := c.Validate(nil); err != nil {
			t.Errorf("tunnel %d invalid after import: %v", i, err)
		}
	}
}

// Only the allow-listed fields reach the file (SHARE-PLAN S1).
func TestExportAllowList(t *testing.T) {
	b, err := Export([]config.Connection{sshConn()}, ExportOptions{IncludeUsers: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"identityFile", "/Users/", "startOnLaunch", "revision", "updatedBy", "updatedAt", "legacy", "keepAlive", "authMethod", "showInMenu"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("export contains %q:\n%s", bad, b)
		}
	}
	b, _ = Export([]config.Connection{sshConn()}, ExportOptions{IncludeUsers: false})
	if strings.Contains(string(b), "deploy") {
		t.Errorf("username exported with IncludeUsers=false:\n%s", b)
	}
}

func TestImportForcesSafeDefaults(t *testing.T) {
	raw := `{"format":"pipewrench-tunnels","version":1,"tunnels":[
	  {"id":"../../etc","name":"x\u0007\u202eevil","sshHost":"h.example.com","remotePort":1,"localPort":2,
	   "startOnLaunch":true,"identityFile":"/etc/shadow","unknown":1}]}`
	f, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	c := ToConnections(f, ImportOptions{User: "alex"})[0]
	if c.StartOnLaunch || c.IdentityFile != "" {
		t.Errorf("unsafe fields carried over: %+v", c)
	}
	if c.ID == "../../etc" || c.ID == "" {
		t.Errorf("bad id kept: %q", c.ID)
	}
	if c.Name != "xevil" {
		t.Errorf("name not cleaned: %q", c.Name)
	}
	if c.SSHUser != "alex" {
		t.Errorf("user not filled: %q", c.SSHUser)
	}
}

func TestProfileMapping(t *testing.T) {
	b, _ := Export([]config.Connection{ssmConn(), ssmConn()}, ExportOptions{})
	f, _ := Parse(b)
	if got := Profiles(f); len(got) != 1 || got[0] != "team-dev" {
		t.Errorf("Profiles = %v", got)
	}
	out := ToConnections(f, ImportOptions{Profiles: map[string]string{"team-dev": "mine"}})
	if out[0].AWSProfile != "mine" || out[1].AWSProfile != "mine" {
		t.Errorf("profile not mapped: %q %q", out[0].AWSProfile, out[1].AWSProfile)
	}
	if NeedsUser(f) {
		t.Error("SSM-only file shouldn't need a username")
	}
}

func TestNeedsUser(t *testing.T) {
	b, _ := Export([]config.Connection{sshConn()}, ExportOptions{IncludeUsers: false})
	f, _ := Parse(b)
	if !NeedsUser(f) {
		t.Error("expected NeedsUser")
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]struct {
		data string
		want error
	}{
		"not json":     {"hello", ErrNotPipeWrench},
		"other json":   {`{"connections":[]}`, ErrNotPipeWrench},
		"newer":        {`{"format":"pipewrench-tunnels","version":2,"tunnels":[]}`, ErrTooNew},
		"version zero": {`{"format":"pipewrench-tunnels","tunnels":[]}`, ErrNotPipeWrench},
		"too big":      {strings.Repeat(" ", MaxFileBytes+1), ErrTooBig},
	}
	for name, tc := range cases {
		if _, err := Parse([]byte(tc.data)); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	many := File{Format: Format, Version: 1, Tunnels: make([]Tunnel, MaxTunnels+1)}
	b, _ := json.Marshal(many)
	if _, err := Parse(b); err == nil {
		t.Error("too many tunnels accepted")
	}
	// A UTF-8 BOM (Windows Notepad) is fine.
	if _, err := Parse([]byte("\xef\xbb\xbf" + `{"format":"pipewrench-tunnels","version":1,"tunnels":[]}`)); err != nil {
		t.Errorf("BOM: %v", err)
	}
}

func TestExportRefusesEmpty(t *testing.T) {
	if _, err := Export(nil, ExportOptions{}); err == nil {
		t.Error("empty export accepted")
	}
}

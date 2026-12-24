package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A config written before SSM support existed must load and save unchanged
// (apart from key order), with no transport fields appearing.
func TestOldConfigRoundTrip(t *testing.T) {
	old := `{"version":1,"settings":{"assistantAccess":"full","launchAtLogin":false,"securePipesImportDone":true},
"connections":[{"id":"a1","name":"Staging DB","sshHost":"bastion.example.com","sshPort":22,"sshUser":"me","authMethod":"auto",
"localBind":"127.0.0.1","localPort":3307,"remoteHost":"localhost","remotePort":3306,"startOnLaunch":false,"showInMenu":true,
"keepAliveSec":15,"keepAliveMaxMissed":3,"revision":2,"updatedAt":"2026-12-01T10:00:00Z","updatedBy":"ui"}]}`
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	c := f.Connections[0]
	if c.IsSSM() || c.Transport != "" {
		t.Fatalf("old tunnel loaded as transport %q", c.Transport)
	}
	if err := c.Validate(nil); err != nil {
		t.Fatalf("old tunnel no longer validates: %v", err)
	}
	if err := Save(p, f); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	var a, b any
	_ = json.Unmarshal([]byte(old), &a)
	_ = json.Unmarshal(got, &b)
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Errorf("round trip changed the file:\nwant %s\ngot  %s", ja, jb)
	}
	for _, k := range []string{"transport", "awsProfile", "awsRegion", "ssmTarget"} {
		if strings.Contains(string(got), `"`+k+`"`) {
			t.Errorf("saved file gained %q", k)
		}
	}
}

func ssm() Connection {
	c := NewConnection()
	c.Name = "Dev DB"
	c.Transport = TransportSSM
	c.SSMTarget = "i-0123456789abcdef0"
	c.SSHHost, c.SSHUser = "", ""
	c.RemoteHost = "db.internal.example"
	c.RemotePort = 3306
	c.LocalPort = 47306
	return c
}

func fieldErrs(err error) map[string]bool {
	out := map[string]bool{}
	var ve *ValidationError
	if errors.As(err, &ve) {
		for _, f := range ve.Fields {
			out[f.Field] = true
		}
	}
	return out
}

func TestValidateSSM(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Connection)
		bad  string // field expected to fail, "" = valid
	}{
		{"instance id", func(*Connection) {}, ""},
		{"hybrid id", func(c *Connection) { c.SSMTarget = "mi-0123456789abcdef0" }, ""},
		{"tag target", func(c *Connection) { c.SSMTarget = "tag:Name=my-runner" }, ""},
		{"other tag key", func(c *Connection) { c.SSMTarget = "tag:env=dev runner" }, ""},
		{"no ssh fields needed", func(c *Connection) { c.AuthMethod = "nonsense" }, ""},
		{"region ok", func(c *Connection) { c.AWSRegion = "us-gov-west-1" }, ""},
		{"profile ok", func(c *Connection) { c.AWSProfile = "dev-admin" }, ""},
		{"missing target", func(c *Connection) { c.SSMTarget = "" }, "ssmTarget"},
		{"bad target", func(c *Connection) { c.SSMTarget = "my-runner" }, "ssmTarget"},
		{"short id", func(c *Connection) { c.SSMTarget = "i-123" }, "ssmTarget"},
		{"empty tag value", func(c *Connection) { c.SSMTarget = "tag:Name=" }, "ssmTarget"},
		{"bad region", func(c *Connection) { c.AWSRegion = "Ohio" }, "awsRegion"},
		{"bad profile", func(c *Connection) { c.AWSProfile = "my profile" }, "awsProfile"},
		{"remote host required", func(c *Connection) { c.RemoteHost = "" }, "remoteHost"},
		{"bad transport", func(c *Connection) { c.Transport = "telnet" }, "transport"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := ssm()
			tc.mut(&c)
			errs := fieldErrs(c.Validate(nil))
			if tc.bad == "" && len(errs) > 0 {
				t.Fatalf("unexpected errors %v", errs)
			}
			if tc.bad != "" && !errs[tc.bad] {
				t.Fatalf("want error on %s, got %v", tc.bad, errs)
			}
		})
	}
}

func TestSSMDefaultsAndKeys(t *testing.T) {
	c := ssm()
	c.RemoteHost = ""
	c.ApplyDefaults()
	if c.RemoteHost != "" {
		t.Errorf("ApplyDefaults set RemoteHost=%q for SSM; it must stay empty", c.RemoteHost)
	}
	a, b := ssm(), ssm()
	b.RemotePort = 3307
	if a.ServerKey() == b.ServerKey() {
		t.Error("SSM tunnels to different remote ports must not share an upstream")
	}
	s := NewConnection()
	s.SSHHost, s.SSHUser = "bastion.example.com", "me"
	if strings.HasPrefix(s.ServerKey(), "ssm|") {
		t.Error("SSH key looks like SSM")
	}
	tag := ssm()
	tag.SSMTarget = "tag:Name=my-runner"
	if tag.ServerLabel() != "my-runner" {
		t.Errorf("label = %q", tag.ServerLabel())
	}
	if a.ServerLabel() != "i-0123456789abcdef0" {
		t.Errorf("label = %q", a.ServerLabel())
	}
	ssh := NewConnection()
	ssh.Transport = TransportSSH
	ssh.ApplyDefaults()
	if ssh.Transport != "" {
		t.Errorf("explicit ssh transport should normalise to empty, got %q", ssh.Transport)
	}
}

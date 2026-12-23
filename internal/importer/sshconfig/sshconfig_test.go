package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const sampleConfig = `
Host *
  ServerAliveInterval 30

Host staging
  HostName staging.example.com
  User root
  IdentityFile ~/.ssh/id_staging
  LocalForward 3307 localhost:3306
  LocalForward 0.0.0.0:15673 localhost:15672

Host bastion-behind
  HostName 192.0.2.9
  Port 2222
  User alex
  ProxyJump bastion
  LocalForward [::1]:6380 [::1]:6379

Host plain
  User ops

Host *.internal !secret.internal
  User wildcard
`

func TestLoadHosts(t *testing.T) {
	hosts, err := LoadHosts(writeConfig(t, sampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 3 {
		t.Fatalf("hosts = %+v", hosts)
	}
	want := []Host{
		{Alias: "staging", HostName: "staging.example.com", User: "root", Port: 22, IdentityFile: "~/.ssh/id_staging"},
		{Alias: "bastion-behind", HostName: "192.0.2.9", User: "alex", Port: 2222, UsesJump: true},
		{Alias: "plain", HostName: "plain", User: "ops", Port: 22},
	}
	for i, w := range want {
		if hosts[i] != w {
			t.Errorf("host[%d] = %+v, want %+v", i, hosts[i], w)
		}
	}
}

func TestLoadHostsMissing(t *testing.T) {
	hosts, err := LoadHosts(filepath.Join(t.TempDir(), "nope"))
	if err != nil || hosts != nil {
		t.Fatalf("missing file: %v %v", hosts, err)
	}
}

func TestLocalForwards(t *testing.T) {
	conns, err := LocalForwards(writeConfig(t, sampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	if len(conns) != 3 {
		t.Fatalf("conns = %+v", conns)
	}
	c := conns[0]
	if c.Name != "staging MySQL" || c.SSHHost != "staging.example.com" || c.SSHUser != "root" ||
		c.LocalBind != "127.0.0.1" || c.LocalPort != 3307 || c.RemoteHost != "localhost" || c.RemotePort != 3306 ||
		c.IdentityFile != "~/.ssh/id_staging" || c.UpdatedBy != "import" {
		t.Errorf("first forward = %+v", c)
	}
	if conns[1].Name != "staging RabbitMQ Admin" || conns[1].LocalBind != "0.0.0.0" || conns[1].LocalPort != 15673 {
		t.Errorf("second forward = %+v", conns[1])
	}
	v6 := conns[2]
	if v6.LocalBind != "::1" || v6.LocalPort != 6380 || v6.RemoteHost != "::1" || v6.RemotePort != 6379 || v6.SSHPort != 2222 {
		t.Errorf("ipv6 forward = %+v", v6)
	}
	for _, c := range conns {
		if err := c.Validate(nil); err != nil {
			t.Errorf("%s invalid: %v", c.Name, err)
		}
	}
}

func TestIncludeAbsolute(t *testing.T) {
	dir := t.TempDir()
	inc := filepath.Join(dir, "extra.conf")
	if err := os.WriteFile(inc, []byte("Host extra\n  HostName extra.example.com\n  User x\n  LocalForward 8081 localhost:8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := writeConfig(t, "Include "+inc+"\n\nHost main\n  User y\n")
	hosts, err := LoadHosts(p)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, h := range hosts {
		names = append(names, h.Alias)
	}
	if strings.Join(names, ",") != "extra,main" && strings.Join(names, ",") != "main,extra" {
		t.Fatalf("aliases = %v", names)
	}
	for _, h := range hosts {
		if h.Alias == "extra" && h.HostName != "extra.example.com" {
			t.Errorf("extra resolved = %+v", h)
		}
	}
	conns, err := LocalForwards(p)
	if err != nil || len(conns) != 1 || conns[0].Name != "extra HTTP" {
		t.Fatalf("include forwards = %+v, %v", conns, err)
	}
}

func TestPresetAndDefaultName(t *testing.T) {
	cases := map[string]struct {
		host string
		port int
	}{
		"db MySQL":      {"db.example.com", 3306},
		"10.0.0.4 8081": {"10.0.0.4", 8081},
		"::1 Redis":     {"[::1]", 6379},
		"box Postgres":  {"box", 5432},
	}
	for want, in := range cases {
		if got := DefaultName(in.host, in.port); got != want {
			t.Errorf("DefaultName(%q,%d) = %q, want %q", in.host, in.port, got, want)
		}
	}
	if PresetName(27017) != "MongoDB" || PresetName(1) != "" {
		t.Error("PresetName")
	}
}

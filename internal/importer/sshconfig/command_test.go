package sshconfig

import (
	"strings"
	"testing"
)

func TestParseSSHCommand(t *testing.T) {
	type fwd struct {
		bind  string
		lport int
		rhost string
		rport int
	}
	cases := []struct {
		name     string
		cmd      string
		host     string
		user     string
		port     int
		identity string
		fwds     []fwd
		names    []string
		noteHas  string
	}{
		{
			name: "basic", cmd: "ssh -L 3307:localhost:3306 root@db.example.com",
			host: "db.example.com", user: "root", port: 22,
			fwds: []fwd{{"127.0.0.1", 3307, "localhost", 3306}}, names: []string{"db MySQL"},
		},
		{
			name: "no ssh prefix, attached -L, -p, -i", cmd: "-L5433:127.0.0.1:5432 -p 2222 -i ~/.ssh/key alex@192.0.2.44",
			host: "192.0.2.44", user: "alex", port: 2222, identity: "~/.ssh/key",
			fwds: []fwd{{"127.0.0.1", 5433, "127.0.0.1", 5432}}, names: []string{"192.0.2.44 Postgres"},
		},
		{
			name: "cluster -NfL, bind, multiple -L", cmd: "ssh -NfL 0.0.0.0:15673:localhost:15672 -L 5672:localhost:5672 ubuntu@mq.example.com",
			host: "mq.example.com", user: "ubuntu", port: 22,
			fwds:  []fwd{{"0.0.0.0", 15673, "localhost", 15672}, {"127.0.0.1", 5672, "localhost", 5672}},
			names: []string{"mq RabbitMQ Admin", "mq RabbitMQ"},
		},
		{
			name: "ipv6 bind and remote", cmd: "ssh -L [::1]:6380:[::1]:6379 -l ops cache.example.com",
			host: "cache.example.com", user: "ops", port: 22,
			fwds: []fwd{{"::1", 6380, "::1", 6379}},
		},
		{
			name: "-o options and quotes", cmd: `ssh -o Port=2200 -o "User=deploy" -o 'IdentityFile=/k/my key' -L 8080:web:80 app.example.com`,
			host: "app.example.com", user: "deploy", port: 2200, identity: "/k/my key",
			fwds: []fwd{{"127.0.0.1", 8080, "web", 80}},
		},
		{
			name: "ssh:// url", cmd: "ssh -L 9201:localhost:9200 ssh://elastic@search.example.com:2022",
			host: "search.example.com", user: "elastic", port: 2022,
			fwds: []fwd{{"127.0.0.1", 9201, "localhost", 9200}}, names: []string{"search Elasticsearch"},
		},
		{
			name: "compression and jump notes, line continuation, prompt", cmd: "$ ssh -C -J bastion \\\n  -L 3000:localhost:3000 me@grafana.example.com",
			host: "grafana.example.com", user: "me", port: 22,
			fwds: []fwd{{"127.0.0.1", 3000, "localhost", 3000}}, noteHas: "Jump hosts",
		},
		{
			name: "remote command ignored", cmd: "ssh -L 1:a:2 u@h sleep 60",
			host: "h", user: "u", port: 22, fwds: []fwd{{"127.0.0.1", 1, "a", 2}}, noteHas: "remote command",
		},
		{
			name: "shell operators stop parsing", cmd: "ssh -L 1:a:2 u@h && rm -rf /",
			host: "h", user: "u", port: 22, fwds: []fwd{{"127.0.0.1", 1, "a", 2}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conns, notes, err := ParseSSHCommand(tc.cmd)
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if len(conns) != len(tc.fwds) {
				t.Fatalf("got %d tunnels, want %d: %+v", len(conns), len(tc.fwds), conns)
			}
			for i, c := range conns {
				f := tc.fwds[i]
				if c.SSHHost != tc.host || c.SSHUser != tc.user || c.SSHPort != tc.port || c.IdentityFile != tc.identity {
					t.Errorf("server = %s@%s:%d id=%q", c.SSHUser, c.SSHHost, c.SSHPort, c.IdentityFile)
				}
				if c.LocalBind != f.bind || c.LocalPort != f.lport || c.RemoteHost != f.rhost || c.RemotePort != f.rport {
					t.Errorf("forward[%d] = %s:%d -> %s:%d, want %+v", i, c.LocalBind, c.LocalPort, c.RemoteHost, c.RemotePort, f)
				}
				if tc.names != nil && c.Name != tc.names[i] {
					t.Errorf("name[%d] = %q, want %q", i, c.Name, tc.names[i])
				}
				if err := c.Validate(nil); err != nil {
					t.Errorf("invalid: %v", err)
				}
			}
			if tc.noteHas != "" && !strings.Contains(strings.Join(notes, "\n"), tc.noteHas) {
				t.Errorf("notes %v missing %q", notes, tc.noteHas)
			}
		})
	}
}

func TestParseSSHCommandErrors(t *testing.T) {
	bad := map[string]string{
		"empty":           "",
		"just ssh":        "ssh",
		"no destination":  "ssh -L 1:a:2",
		"no forward":      "ssh user@host",
		"bad local port":  "ssh -L 99999:a:2 u@h",
		"bad remote port": "ssh -L 1:a:x u@h",
		"too few parts":   "ssh -L 1:2 u@h",
		"too many parts":  "ssh -L a:1:b:2:3 u@h",
		"missing value":   "ssh u@h -L",
		"unclosed quote":  `ssh -L "1:a:2 u@h`,
		"bad -p":          "ssh -p abc -L 1:a:2 u@h",
		"unbalanced v6":   "ssh -L [::1:1:a:2 u@h",
		"empty rhost":     "ssh -L 1::2 u@h",
	}
	for name, cmd := range bad {
		t.Run(name, func(t *testing.T) {
			if conns, _, err := ParseSSHCommand(cmd); err == nil {
				t.Errorf("expected error, got %+v", conns)
			}
		})
	}
}

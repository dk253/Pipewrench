// Package mcp is PipeWrench's MCP server (stdio). It's a thin translator
// from MCP tools to the control API of the running app: it holds no state,
// never touches config.json, and never handles secrets.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dk253/pipewrench/internal/control"
	"github.com/dk253/pipewrench/internal/manager"
)

const fieldDocs = `Tunnel fields: name (string, unique), transport ("ssh" default, or "ssm" for AWS Session Manager). ` +
	`For ssm: ssmTarget (instance ID like i-0123abcd or "tag:Name=value"), awsProfile (optional, from ~/.aws/config), ` +
	`awsRegion (optional, defaults to the profile's region), remoteHost (REQUIRED: host as seen FROM the target instance, e.g. ` +
	`a private RDS or ElastiCache endpoint), remotePort, localPort; the ssh* and auth fields are ignored. AWS credentials are never ` +
	`passed through these tools: if a tunnel waits for AWS sign-in, tell the user to sign in from PipeWrench. ` +
	`For ssh: sshHost (SSH server hostname or IP), sshPort (default 22), sshUser, ` +
	`authMethod ("auto" default: ssh-agent, then key files, then a saved password; or "agent", "key", "password"), ` +
	`identityFile (path to a private key, e.g. ~/.ssh/id_ed25519; optional), localBind (default "127.0.0.1"; "*" or a LAN IP ` +
	`exposes the port to the network and requires allowLanExposure), localPort (port on this computer; defaults to remotePort), ` +
	`remoteHost (host as seen FROM the SSH server, default "localhost"), remotePort (service port on that host, e.g. 3306 MySQL, ` +
	`5432 Postgres, 6379 Redis, 27017 MongoDB, 5672 RabbitMQ, 15672 RabbitMQ admin), startOnLaunch (turn on when PipeWrench starts), ` +
	`showInMenu (default true), folder (name of a folder to file it under in the app, e.g. "Staging"; created if new; "" for none). Passwords and key passphrases can NEVER be set through these tools: the user enters them in PipeWrench.`

// Options for the MCP server.
type Options struct {
	// AppPath is the PipeWrench app/executable to launch if it isn't running.
	AppPath string
}

type idArgs struct {
	ID string `json:"id" jsonschema:"the tunnel's id or exact name"`
}

type specArgs struct {
	Name               string `json:"name,omitempty" jsonschema:"unique tunnel name, e.g. Staging Postgres"`
	Transport          string `json:"transport,omitempty" jsonschema:"ssh (default: through an SSH server) or ssm (AWS Session Manager)"`
	SSHHost            string `json:"sshHost,omitempty" jsonschema:"SSH server hostname or IP (required for ssh)"`
	SSHPort            int    `json:"sshPort,omitempty" jsonschema:"SSH server port (default 22)"`
	SSHUser            string `json:"sshUser,omitempty" jsonschema:"SSH username (required for ssh)"`
	AuthMethod         string `json:"authMethod,omitempty" jsonschema:"auto (default), agent, key or password"`
	IdentityFile       string `json:"identityFile,omitempty" jsonschema:"private key path, e.g. ~/.ssh/id_ed25519"`
	LocalBind          string `json:"localBind,omitempty" jsonschema:"local address to listen on (default 127.0.0.1)"`
	LocalPort          int    `json:"localPort,omitempty" jsonschema:"port on this computer (defaults to remotePort)"`
	RemoteHost         string `json:"remoteHost,omitempty" jsonschema:"host as seen from the SSH server (default localhost) or, for ssm, from the target instance (required for ssm)"`
	RemotePort         int    `json:"remotePort" jsonschema:"service port on remoteHost"`
	SSMTarget          string `json:"ssmTarget,omitempty" jsonschema:"ssm only: instance ID (i-0123abcd...) or tag:Name=value (one running instance)"`
	AWSProfile         string `json:"awsProfile,omitempty" jsonschema:"ssm only: AWS profile from ~/.aws/config (empty = default credentials)"`
	AWSRegion          string `json:"awsRegion,omitempty" jsonschema:"ssm only: AWS region, e.g. us-east-2 (empty = the profile's region)"`
	StartOnLaunch      bool   `json:"startOnLaunch,omitempty" jsonschema:"turn on automatically when PipeWrench starts"`
	ShowInMenu         *bool  `json:"showInMenu,omitempty" jsonschema:"show in the menu bar menu (default true)"`
	KeepAliveSec       int    `json:"keepAliveSec,omitempty" jsonschema:"seconds between keepalive checks (default 15)"`
	KeepAliveMaxMissed int    `json:"keepAliveMaxMissed,omitempty" jsonschema:"missed keepalives before reconnecting (default 3)"`
	Folder             string `json:"folder,omitempty" jsonschema:"folder name to file the tunnel under in the app (created if new)"`
}

type addArgs struct {
	specArgs
	AllowLanExposure bool `json:"allowLanExposure,omitempty" jsonschema:"set true ONLY if the user explicitly asked to expose the port to their network"`
	Start            bool `json:"start,omitempty" jsonschema:"turn the tunnel on after creating it"`
}

type updateArgs struct {
	ID               string         `json:"id" jsonschema:"the tunnel's id or exact name"`
	Changes          map[string]any `json:"changes" jsonschema:"fields to change, e.g. {\"localPort\": 3310}"`
	Revision         int            `json:"revision,omitempty" jsonschema:"the revision you last read; if it changed since, the update fails with a conflict"`
	Restart          bool           `json:"restart,omitempty" jsonschema:"if the tunnel is on, restart it now to apply the change (drops open connections). Otherwise the change applies next time it's turned on."`
	AllowLanExposure bool           `json:"allowLanExposure,omitempty" jsonschema:"required to set localBind to * or a LAN address; only if the user asked"`
}

type testArgs struct {
	ID     string    `json:"id,omitempty" jsonschema:"test a saved tunnel by id or name"`
	Tunnel *specArgs `json:"tunnel,omitempty" jsonschema:"or test an unsaved tunnel spec"`
}

type noArgs struct{}

// Run serves MCP over stdio until the client disconnects.
func Run(ctx context.Context, opts Options) error {
	s := sdk.NewServer(&sdk.Implementation{Name: "pipewrench", Title: "PipeWrench", Version: manager.Version}, &sdk.ServerOptions{
		Instructions: "PipeWrench manages SSH and AWS Session Manager tunnels (local port forwards) in the user's running PipeWrench app. " +
			"Changes apply live and the user sees them. Tunnels that need a passphrase, password or a new server's identity " +
			"approval wait for the user to act in the app; tell the user to check PipeWrench. " + fieldDocs,
	})
	c := &caller{opts: opts}

	sdk.AddTool(s, &sdk.Tool{
		Name: "list_tunnels", Description: "List every tunnel with its config and live state (on/off, connected, reconnecting, needsYou, problem, degraded), and the local address to connect to.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	},
		func(_ context.Context, _ *sdk.CallToolRequest, _ noArgs) (*sdk.CallToolResult, any, error) {
			return c.call("list", nil)
		})
	sdk.AddTool(s, &sdk.Tool{
		Name: "get_tunnel", Description: "Get one tunnel's config, live state and recent activity log. Use this to explain why a tunnel isn't green.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	},
		func(_ context.Context, _ *sdk.CallToolRequest, in idArgs) (*sdk.CallToolResult, any, error) {
			return c.call("get", map[string]any{"id": in.ID})
		})
	sdk.AddTool(s, &sdk.Tool{Name: "add_tunnel", Description: "Create a tunnel. " + fieldDocs},
		func(_ context.Context, _ *sdk.CallToolRequest, in addArgs) (*sdk.CallToolResult, any, error) {
			res, out, err := c.call("add", map[string]any{"tunnel": in.specArgs, "allowLanExposure": in.AllowLanExposure})
			if err != nil || res.IsError || !in.Start {
				return res, out, err
			}
			var added struct {
				Tunnel control.TunnelInfo `json:"tunnel"`
			}
			if b, ok := out.(json.RawMessage); ok {
				_ = json.Unmarshal(b, &added)
			}
			if added.Tunnel.ID == "" {
				return res, out, nil
			}
			return c.call("start", map[string]any{"id": added.Tunnel.ID})
		})
	sdk.AddTool(s, &sdk.Tool{Name: "update_tunnel", Description: "Change some fields of a tunnel. " + fieldDocs},
		func(_ context.Context, _ *sdk.CallToolRequest, in updateArgs) (*sdk.CallToolResult, any, error) {
			return c.call("update", in)
		})
	sdk.AddTool(s, &sdk.Tool{
		Name: "remove_tunnel", Description: "Delete a tunnel (turning it off first). Returns the full deleted record so it can be re-created; the user can also press Undo in the app.",
		Annotations: &sdk.ToolAnnotations{DestructiveHint: ptr(true)},
	},
		func(_ context.Context, _ *sdk.CallToolRequest, in idArgs) (*sdk.CallToolResult, any, error) {
			return c.call("remove", map[string]any{"id": in.ID})
		})
	sdk.AddTool(s, &sdk.Tool{Name: "start_tunnel", Description: "Turn a tunnel on. Waits up to 10s and returns the resulting state. Once on, PipeWrench keeps it connected (retrying forever) until it's turned off."},
		func(_ context.Context, _ *sdk.CallToolRequest, in idArgs) (*sdk.CallToolResult, any, error) {
			return c.call("start", map[string]any{"id": in.ID})
		})
	sdk.AddTool(s, &sdk.Tool{Name: "stop_tunnel", Description: "Turn a tunnel off."},
		func(_ context.Context, _ *sdk.CallToolRequest, in idArgs) (*sdk.CallToolResult, any, error) {
			return c.call("stop", map[string]any{"id": in.ID})
		})
	sdk.AddTool(s, &sdk.Tool{
		Name: "test_tunnel", Description: "Check a saved tunnel or an unsaved spec end to end (SSH or AWS sign-in, connect, reach the remote service) without opening the local port. ok with confirmed:false means the path works but the service didn't send anything first (normal for Redis/HTTP); that isn't a failure.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	},
		func(_ context.Context, _ *sdk.CallToolRequest, in testArgs) (*sdk.CallToolResult, any, error) {
			p := map[string]any{}
			if in.ID != "" {
				p["id"] = in.ID
			}
			if in.Tunnel != nil {
				p["tunnel"] = in.Tunnel
			}
			return c.call("test", p)
		})
	return s.Run(ctx, &sdk.StdioTransport{})
}

func ptr[T any](v T) *T { return &v }

type caller struct {
	opts   Options
	client *control.Client
}

func (c *caller) connect() error {
	if c.client != nil {
		return nil
	}
	cl, err := control.Connect(control.ClientClaude)
	if err == nil {
		c.client = cl
		return nil
	}
	if lerr := launchApp(c.opts.AppPath); lerr != nil {
		return fmt.Errorf("PipeWrench isn't running and couldn't be started: %w", lerr)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		if cl, err = control.Connect(control.ClientClaude); err == nil {
			c.client = cl
			return nil
		}
	}
	return errors.New("PipeWrench isn't running; ask the user to open it")
}

func (c *caller) call(method string, params any) (*sdk.CallToolResult, any, error) {
	if err := c.connect(); err != nil {
		return errResult(err.Error()), nil, nil
	}
	var raw json.RawMessage
	err := c.client.Call(method, params, &raw)
	if err != nil {
		var rpcErr *control.Error
		if errors.As(err, &rpcErr) {
			msg := rpcErr.Message
			if rpcErr.Data != nil {
				b, _ := json.Marshal(rpcErr.Data)
				msg += "\n" + string(b)
			}
			return errResult(msg), nil, nil
		}
		// Connection dropped (app restarted?): reconnect once.
		c.client = nil
		if err2 := c.connect(); err2 != nil {
			return errResult(err.Error()), nil, nil //nolint:nilerr // tool errors go in the result
		}
		if err = c.client.Call(method, params, &raw); err != nil {
			return errResult(err.Error()), nil, nil
		}
	}
	pretty, _ := json.MarshalIndent(raw, "", "  ")
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(pretty)}}}, raw, nil
}

func errResult(msg string) *sdk.CallToolResult {
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: msg}}}
}

// launchApp starts the PipeWrench GUI in the background.
// The launched app must outlive this request, so it is not tied to a ctx.
//
//nolint:contextcheck // detached on purpose
func launchApp(appPath string) error {
	if appPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		appPath = exe
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if bundle := bundlePath(appPath); bundle != "" {
			cmd = exec.CommandContext(context.Background(), "/usr/bin/open", "-g", "-a", bundle, "--args", "--background") //nolint:gosec // our own app bundle
		} else {
			cmd = exec.CommandContext(context.Background(), appPath, "--background") //nolint:gosec // our own executable
		}
	default:
		cmd = exec.CommandContext(context.Background(), appPath, "--background") //nolint:gosec // our own executable
	}
	return cmd.Start()
}

// bundlePath returns the .app containing exe, if any.
func bundlePath(exe string) string {
	for p := exe; p != "/" && p != "."; {
		if len(p) > 4 && p[len(p)-4:] == ".app" {
			return p
		}
		next := parent(p)
		if next == p {
			break
		}
		p = next
	}
	return ""
}

func parent(p string) string {
	for i := len(p) - 1; i > 0; i-- {
		if p[i] == '/' {
			return p[:i]
		}
	}
	return p
}

// Package control is PipeWrench's local control API: newline-delimited
// JSON-RPC 2.0 over a unix socket (macOS/Linux) or a named pipe (Windows)
// that only the current OS user can open.
//
// The running app serves it; `pipewrench ctl` and `pipewrench mcp` are
// clients. Binding the endpoint doubles as the single-instance lock.
//
// Guardrails live here (not in the clients), so every caller gets them:
// Claude's access level, no secrets in or out, and explicit intent for LAN
// exposure.
package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/manager"
	"github.com/dk253/pipewrench/internal/tunnel"
)

// Client identities.
const (
	ClientClaude = "claude"
	ClientCLI    = "cli"
)

// Request is a JSON-RPC request.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Client  string          `json:"client"`
}

// Error is a JSON-RPC error.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Response is a JSON-RPC response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Error codes.
const (
	CodeInvalid    = -32602
	CodeNotFound   = 404
	CodeConflict   = 409
	CodeForbidden  = 403
	CodeValidation = 422
	CodeInternal   = -32603
)

// TunnelInfo is what the API returns for a tunnel. It never contains secrets.
type TunnelInfo struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	SSHHost            string         `json:"sshHost"`
	SSHPort            int            `json:"sshPort"`
	SSHUser            string         `json:"sshUser"`
	AuthMethod         string         `json:"authMethod"`
	IdentityFile       string         `json:"identityFile,omitempty"`
	LocalBind          string         `json:"localBind"`
	LocalPort          int            `json:"localPort"`
	RemoteHost         string         `json:"remoteHost"`
	RemotePort         int            `json:"remotePort"`
	Transport          string         `json:"transport"`
	Folder             string         `json:"folder,omitempty"`
	AWSProfile         string         `json:"awsProfile,omitempty"`
	AWSRegion          string         `json:"awsRegion,omitempty"`
	SSMTarget          string         `json:"ssmTarget,omitempty"`
	StartOnLaunch      bool           `json:"startOnLaunch"`
	ShowInMenu         bool           `json:"showInMenu"`
	KeepAliveSec       int            `json:"keepAliveSec"`
	KeepAliveMaxMissed int            `json:"keepAliveMaxMissed"`
	Revision           int            `json:"revision"`
	UpdatedAt          time.Time      `json:"updatedAt"`
	UpdatedBy          string         `json:"updatedBy"`
	On                 bool           `json:"on"`
	State              tunnel.State   `json:"state"`
	Message            string         `json:"message"`
	Since              time.Time      `json:"since"`
	NextRetry          *time.Time     `json:"nextRetry,omitempty"`
	ActiveConns        int            `json:"activeConns"`
	LANExposed         bool           `json:"lanExposed"`
	ConnectTo          string         `json:"connectTo"`
	Waiting            string         `json:"waitingFor,omitempty"`
	HostKeyFingerprint string         `json:"hostKeyFingerprint,omitempty"`
	OldFingerprint     string         `json:"previousHostKeyFingerprint,omitempty"`
	Activity           []ActivityLine `json:"activity,omitempty"`
}

// ActivityLine is one log line.
type ActivityLine struct {
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}

func toInfo(v manager.TunnelView) TunnelInfo {
	c := v.Config
	ti := TunnelInfo{
		ID: c.ID, Name: c.Name, SSHHost: c.SSHHost, SSHPort: c.SSHPort, SSHUser: c.SSHUser,
		AuthMethod: c.AuthMethod, IdentityFile: c.IdentityFile, LocalBind: c.LocalBind, LocalPort: c.LocalPort,
		RemoteHost: c.RemoteHost, RemotePort: c.RemotePort, StartOnLaunch: c.StartOnLaunch, ShowInMenu: c.ShowInMenu,
		Transport: transportName(c), Folder: v.Folder, AWSProfile: c.AWSProfile, AWSRegion: c.AWSRegion, SSMTarget: c.SSMTarget,
		KeepAliveSec: c.KeepAliveSec, KeepAliveMaxMissed: c.KeepAliveMaxMissed,
		Revision: c.Revision, UpdatedAt: c.UpdatedAt, UpdatedBy: c.UpdatedBy,
		On: v.On, State: v.Status.State, Message: v.Status.Message, Since: v.Status.Since,
		NextRetry: v.Status.NextRetry, ActiveConns: v.Status.ActiveConns, LANExposed: v.LANExposed,
		ConnectTo: c.LocalAddress(),
	}
	if v.Status.State == tunnel.StateNeedsYou || v.Status.State == tunnel.StateProblem {
		ti.Waiting = "The user must act in the PipeWrench app: " + v.Status.Message
	}
	if hk := v.Status.HostKey; hk != nil {
		ti.HostKeyFingerprint = hk.Fingerprint
		ti.OldFingerprint = hk.OldFingerprint
	}
	return ti
}

func transportName(c config.Connection) string {
	if c.IsSSM() {
		return config.TransportSSM
	}
	return config.TransportSSH
}

// Server serves the control API.
type Server struct {
	M *manager.Manager
	// OnShow is called when a client asks the app to open its window.
	OnShow func()
	ln     net.Listener
	wg     sync.WaitGroup
}

// ErrAlreadyRunning means another PipeWrench instance holds the endpoint.
var ErrAlreadyRunning = errors.New("PipeWrench is already running")

// Listen binds the control endpoint. It returns ErrAlreadyRunning if a live
// instance answers on it.
func (s *Server) Listen() error {
	if c, err := Dial(); err == nil {
		c.Close() //nolint:errcheck,gosec // probe
		return ErrAlreadyRunning
	}
	ln, err := listen()
	if err != nil {
		return err
	}
	s.ln = ln
	return nil
}

// Serve accepts connections until ctx is cancelled.
func (s *Server) Serve(ctx context.Context) {
	go func() {
		<-ctx.Done()
		s.ln.Close() //nolint:errcheck,gosec // shutdown
	}()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			s.wg.Wait()
			cleanup()
			return
		}
		if !peerAllowed(c) {
			c.Close() //nolint:errcheck,gosec // reject
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(ctx, c)
		}()
	}
}

func (s *Server) handleConn(ctx context.Context, c net.Conn) {
	defer c.Close() //nolint:errcheck // done
	r := bufio.NewReader(c)
	enc := json.NewEncoder(c)
	for ctx.Err() == nil {
		line, err := r.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var req Request
			resp := Response{JSONRPC: "2.0"}
			if jerr := json.Unmarshal(line, &req); jerr != nil {
				resp.Error = &Error{Code: CodeInvalid, Message: "invalid request"}
			} else {
				resp.ID = req.ID
				res, herr := s.dispatch(req)
				if herr != nil {
					resp.Error = toRPCError(herr)
				} else {
					b, _ := json.Marshal(res)
					resp.Result = b
				}
			}
			if err := enc.Encode(resp); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func toRPCError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	var ve *config.ValidationError
	if errors.As(err, &ve) {
		return &Error{Code: CodeValidation, Message: ve.Error(), Data: ve.Fields}
	}
	switch {
	case errors.Is(err, manager.ErrNotFound):
		return &Error{Code: CodeNotFound, Message: err.Error()}
	case errors.Is(err, manager.ErrConflict):
		return &Error{Code: CodeConflict, Message: err.Error()}
	}
	return &Error{Code: CodeInternal, Message: err.Error()}
}

var readOnlyMethods = map[string]bool{"ping": true, "list": true, "get": true, "test": true}

func forbidden(msg string) error { return &Error{Code: CodeForbidden, Message: msg} }

// TunnelSpec is the writable subset of a tunnel used by add/test.
type TunnelSpec struct {
	Name               string `json:"name"`
	SSHHost            string `json:"sshHost"`
	SSHPort            int    `json:"sshPort"`
	SSHUser            string `json:"sshUser"`
	AuthMethod         string `json:"authMethod"`
	IdentityFile       string `json:"identityFile"`
	LocalBind          string `json:"localBind"`
	LocalPort          int    `json:"localPort"`
	RemoteHost         string `json:"remoteHost"`
	RemotePort         int    `json:"remotePort"`
	Transport          string `json:"transport"`
	AWSProfile         string `json:"awsProfile"`
	AWSRegion          string `json:"awsRegion"`
	SSMTarget          string `json:"ssmTarget"`
	StartOnLaunch      bool   `json:"startOnLaunch"`
	ShowInMenu         *bool  `json:"showInMenu"`
	KeepAliveSec       int    `json:"keepAliveSec"`
	KeepAliveMaxMissed int    `json:"keepAliveMaxMissed"`
	// Folder is a folder name; it's created if it doesn't exist.
	Folder string `json:"folder"`
}

func (t TunnelSpec) toConnection() config.Connection {
	c := config.NewConnection()
	c.Name, c.SSHHost, c.SSHPort, c.SSHUser = t.Name, t.SSHHost, t.SSHPort, t.SSHUser
	if t.SSHPort == 0 {
		c.SSHPort = config.DefaultSSHPort
	}
	if t.AuthMethod != "" {
		c.AuthMethod = t.AuthMethod
	}
	c.IdentityFile = t.IdentityFile
	if t.LocalBind != "" {
		c.LocalBind = t.LocalBind
	}
	c.LocalPort = t.LocalPort
	if t.RemoteHost != "" {
		c.RemoteHost = t.RemoteHost
	}
	c.RemotePort = t.RemotePort
	c.Transport, c.AWSProfile, c.AWSRegion, c.SSMTarget = t.Transport, t.AWSProfile, t.AWSRegion, t.SSMTarget
	if c.IsSSM() {
		// No "localhost" default: as seen from the target, it's rarely meant.
		c.RemoteHost = t.RemoteHost
		c.SSHHost, c.SSHUser = "", ""
	}
	if c.LocalPort == 0 {
		c.LocalPort = c.RemotePort
	}
	c.StartOnLaunch = t.StartOnLaunch
	if t.ShowInMenu != nil {
		c.ShowInMenu = *t.ShowInMenu
	}
	if t.KeepAliveSec > 0 {
		c.KeepAliveSec = t.KeepAliveSec
	}
	if t.KeepAliveMaxMissed > 0 {
		c.KeepAliveMaxMissed = t.KeepAliveMaxMissed
	}
	switch {
	case c.Name != "":
	case c.IsSSM() && c.SSMTarget != "":
		c.Name = fmt.Sprintf("%s %d", c.ServerLabel(), c.RemotePort)
	case c.SSHHost != "":
		c.Name = fmt.Sprintf("%s %d", strings.Split(c.SSHHost, ".")[0], c.RemotePort)
	}
	return c
}

func lanGuard(bind string, allow bool) error {
	if config.IsLANBind(bind) && !allow {
		return &Error{Code: CodeForbidden, Message: fmt.Sprintf(
			"localBind %q would let anyone on the user's network connect to this port. "+
				"Use 127.0.0.1 (recommended), or pass allowLanExposure: true if the user explicitly asked for network access.", bind)}
	}
	return nil
}

func (s *Server) dispatch(req Request) (any, error) {
	client := req.Client
	if client != ClientClaude {
		client = ClientCLI
	}
	if client == ClientClaude {
		s.M.TouchClaude()
		switch s.M.Settings().AssistantAccess {
		case config.AssistantOff:
			return nil, forbidden("The user has turned off Claude's access to PipeWrench (Settings → Claude).")
		case config.AssistantReadOnly:
			if !readOnlyMethods[req.Method] {
				return nil, forbidden("The user allows Claude to look at tunnels but not change them (Settings → Claude).")
			}
		}
	}
	by := config.ByCLI
	if client == ClientClaude {
		by = config.ByClaude
	}
	var p struct {
		ID               string              `json:"id"`
		Revision         int                 `json:"revision"`
		Restart          bool                `json:"restart"`
		AllowLanExposure bool                `json:"allowLanExposure"`
		Changes          map[string]any      `json:"changes"`
		Tunnel           *TunnelSpec         `json:"tunnel"`
		Wait             *bool               `json:"wait"`
		Names            []string            `json:"names"`
		IncludeUsers     bool                `json:"includeUsers"`
		Data             string              `json:"data"`
		Import           *manager.FileImport `json:"import"`
		Raw              json.RawMessage     `json:"-"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &Error{Code: CodeInvalid, Message: "invalid params: " + err.Error()}
		}
	}
	switch req.Method {
	case "ping":
		return map[string]string{"app": "PipeWrench", "version": manager.Version}, nil
	case "show":
		if s.OnShow != nil {
			s.OnShow()
		}
		return map[string]bool{"ok": true}, nil
	case "list":
		snap := s.M.Snapshot()
		out := make([]TunnelInfo, 0, len(snap.Tunnels))
		for _, v := range snap.Tunnels {
			out = append(out, toInfo(v))
		}
		return out, nil
	case "export":
		if len(p.Names) == 0 {
			return nil, &Error{Code: CodeInvalid, Message: "name at least one tunnel to export"}
		}
		b, err := s.M.ExportTunnels(p.Names, p.IncludeUsers)
		if err != nil {
			return nil, err
		}
		return map[string]string{"data": string(b)}, nil
	case "importPreview":
		return s.M.PreviewFile([]byte(p.Data))
	case "import":
		var o manager.FileImport
		if p.Import != nil {
			o = *p.Import
		}
		n, err := s.M.ImportFile([]byte(p.Data), o, by)
		if err != nil {
			return nil, err
		}
		return map[string]int{"imported": n}, nil
	case "get":
		v, err := s.M.Get(p.ID)
		if err != nil {
			return nil, err
		}
		ti := toInfo(v)
		for _, a := range s.M.Activity(v.Config.ID) {
			ti.Activity = append(ti.Activity, ActivityLine{Time: a.Time, Message: a.Message})
		}
		return ti, nil
	case "add":
		if p.Tunnel == nil {
			return nil, &Error{Code: CodeInvalid, Message: "missing tunnel"}
		}
		c := p.Tunnel.toConnection()
		if err := lanGuard(c.LocalBind, p.AllowLanExposure); err != nil {
			return nil, err
		}
		if name := strings.TrimSpace(p.Tunnel.Folder); name != "" {
			d, err := s.M.EnsureFolder(name, by)
			if err != nil {
				return nil, &Error{Code: CodeValidation, Message: err.Error()}
			}
			c.FolderID = d.ID
		}
		saved, err := s.M.Add(c, by)
		if err != nil {
			return nil, err
		}
		v, _ := s.M.Get(saved.ID)
		res := map[string]any{"tunnel": toInfo(v)}
		if len(v.SharesPortWith) > 0 {
			res["warnings"] = []string{fmt.Sprintf("Local port %d is also used by %s; only one can be on at a time.", saved.LocalPort, strings.Join(v.SharesPortWith, ", "))}
		}
		return res, nil
	case "update":
		if p.ID == "" || len(p.Changes) == 0 {
			return nil, &Error{Code: CodeInvalid, Message: "need id and changes"}
		}
		for _, forbiddenField := range []string{"password", "passphrase", "secret"} {
			if _, ok := p.Changes[forbiddenField]; ok {
				return nil, forbidden("Secrets can't be set through this API. The user enters them in the PipeWrench app.")
			}
		}
		if b, ok := p.Changes["localBind"].(string); ok {
			if err := lanGuard(b, p.AllowLanExposure); err != nil {
				return nil, err
			}
		}
		res, err := s.M.Patch(p.ID, p.Changes, p.Revision, p.Restart, by)
		if err != nil {
			var e *Error
			if errors.Is(err, manager.ErrConflict) {
				v, _ := s.M.Get(p.ID)
				return nil, &Error{Code: CodeConflict, Message: err.Error(), Data: toInfo(v)}
			}
			if errors.As(err, &e) {
				return nil, e
			}
			return nil, err
		}
		v, _ := s.M.Get(res.Tunnel.ID)
		return map[string]any{"tunnel": toInfo(v), "pendingRestart": res.PendingRestart, "restarted": res.Restarted}, nil
	case "remove":
		c, err := s.M.Remove(p.ID, by)
		if err != nil {
			return nil, err
		}
		return map[string]any{"deleted": toInfo(manager.TunnelView{Config: c, Status: tunnel.Status{State: tunnel.StateOff}})}, nil
	case "undo":
		c, err := s.M.Undo(by)
		if err != nil {
			return nil, err
		}
		v, _ := s.M.Get(c.ID)
		return toInfo(v), nil
	case "start":
		c, err := s.M.TurnOn(p.ID)
		if err != nil {
			return nil, err
		}
		if p.Wait == nil || *p.Wait {
			s.M.WaitSettled(c.ID, 10*time.Second)
		}
		v, _ := s.M.Get(c.ID)
		return toInfo(v), nil
	case "stop":
		if err := s.M.TurnOff(p.ID); err != nil {
			return nil, err
		}
		v, _ := s.M.Get(p.ID)
		return toInfo(v), nil
	case "test":
		var c config.Connection
		switch {
		case p.Tunnel != nil:
			c = p.Tunnel.toConnection()
		case p.ID != "":
			v, err := s.M.Get(p.ID)
			if err != nil {
				return nil, err
			}
			c = v.Config
		default:
			return nil, &Error{Code: CodeInvalid, Message: "need id or tunnel"}
		}
		if err := s.M.Test(c, 15*time.Second); err != nil {
			var ue *tunnel.UnconfirmedError
			if errors.As(err, &ue) {
				// The path works, but the service didn't speak first.
				return map[string]any{"ok": true, "confirmed": false, "message": ue.Error()}, nil
			}
			// A failed test is a successful call: the result reports it.
			return map[string]any{"ok": false, "error": err.Error()}, nil //nolint:nilerr // reported in result
		}
		msg := fmt.Sprintf("Signed in to %s and reached %s:%d", c.ServerLabel(), c.RemoteHost, c.RemotePort)
		if c.IsSSM() {
			msg = fmt.Sprintf("Connected through AWS to %s and reached %s:%d", c.ServerLabel(), c.RemoteHost, c.RemotePort)
		}
		return map[string]any{"ok": true, "confirmed": true, "message": msg}, nil
	}
	return nil, &Error{Code: -32601, Message: "unknown method " + req.Method}
}

// --- client ---

// Client is a control API client.
type Client struct {
	conn   net.Conn
	r      *bufio.Reader
	id     int64
	Client string
	mu     sync.Mutex
}

// Connect dials the running app.
func Connect(client string) (*Client, error) {
	c, err := Dial()
	if err != nil {
		return nil, err
	}
	return &Client{conn: c, r: bufio.NewReader(c), Client: client}, nil
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Call invokes a method; result may be nil.
func (c *Client) Call(method string, params any, result any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.id++
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = b
	}
	req := Request{JSONRPC: "2.0", ID: c.id, Method: method, Params: raw, Client: c.Client}
	b, _ := json.Marshal(req)
	_ = c.conn.SetDeadline(time.Now().Add(60 * time.Second))
	if _, err := c.conn.Write(append(b, '\n')); err != nil {
		return err
	}
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return err
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if result != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, result)
	}
	return nil
}

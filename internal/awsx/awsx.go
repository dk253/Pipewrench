// Package awsx connects PipeWrench to AWS: credentials (via the AWS SDK's
// standard chain, never stored by PipeWrench), target lookup, and Session
// Manager port-forwarding sessions. It implements tunnel.SSMProvider.
package awsx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/ssmproto"
	"github.com/dk253/pipewrench/internal/tunnel"
)

// PortForwardDocument is the AWS-managed document for forwarding to a host
// reachable from the target.
const PortForwardDocument = "AWS-StartPortForwardingSessionToRemoteHost"

// SSMAPI is the subset of the SSM client used here (fakeable in tests).
type SSMAPI interface {
	StartSession(ctx context.Context, in *ssm.StartSessionInput, opts ...func(*ssm.Options)) (*ssm.StartSessionOutput, error)
	TerminateSession(ctx context.Context, in *ssm.TerminateSessionInput, opts ...func(*ssm.Options)) (*ssm.TerminateSessionOutput, error)
	ResumeSession(ctx context.Context, in *ssm.ResumeSessionInput, opts ...func(*ssm.Options)) (*ssm.ResumeSessionOutput, error)
}

// EC2API is the subset of the EC2 client used for tag targets.
type EC2API interface {
	DescribeInstances(ctx context.Context, in *ec2.DescribeInstancesInput, opts ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error)
}

// Provider implements tunnel.SSMProvider.
type Provider struct {
	// Log writes to a tunnel's activity log. Never passed secrets.
	Log func(tunnelID, msg string)

	// Hooks for tests; nil means the real AWS SDK.
	LoadConfig func(ctx context.Context, profile, region string) (aws.Config, error)
	NewSSM     func(aws.Config) SSMAPI
	NewEC2     func(aws.Config) EC2API
	Dial       func(ctx context.Context, opts ssmproto.Options, st ssmproto.Start, target string) (*ssmproto.Session, error)
	// TrustedStreamHosts are extra websocket hosts to accept (tests only).
	TrustedStreamHosts []string

	mu      sync.Mutex
	configs map[string]aws.Config // by profile|region
	targets map[string]cachedTarget
}

type cachedTarget struct {
	id  string
	exp time.Time
}

var _ tunnel.SSMProvider = (*Provider)(nil)

// New returns a Provider using the real AWS SDK.
func New(log func(tunnelID, msg string)) *Provider {
	return &Provider{Log: log}
}

// Forget drops cached AWS configs (after the user signs in, so the new SSO
// token is read).
func (p *Provider) Forget() {
	p.mu.Lock()
	p.configs = nil
	p.mu.Unlock()
}

// awsConfig loads (and caches) the SDK config for a profile/region, and
// retrieves credentials eagerly so sign-in problems are classified first.
func (p *Provider) awsConfig(ctx context.Context, profile, region string) (aws.Config, error) {
	k := profile + "|" + region
	p.mu.Lock()
	cfg, ok := p.configs[k]
	p.mu.Unlock()
	if !ok {
		load := p.LoadConfig
		if load == nil {
			load = loadSDKConfig
		}
		var err error
		cfg, err = load(ctx, profile, region)
		if err != nil {
			return aws.Config{}, classifyCredErr(ctx, err, profile)
		}
		if cfg.Region == "" {
			return aws.Config{}, &tunnel.SSMError{
				Kind: tunnel.SSMNoRegion, Profile: profile,
				Message: "Choose an AWS region for this tunnel (the profile doesn't set one)",
			}
		}
	}
	if cfg.Credentials == nil {
		return aws.Config{}, &tunnel.SSMError{Kind: tunnel.SSMNeedSignIn, Profile: profile, Message: noSignIn(profile)}
	}
	if _, err := cfg.Credentials.Retrieve(ctx); err != nil {
		p.mu.Lock()
		delete(p.configs, k) // re-read files next time (the user may sign in or edit config)
		p.mu.Unlock()
		return aws.Config{}, classifyCredErr(ctx, err, profile)
	}
	if !ok {
		p.mu.Lock()
		if p.configs == nil {
			p.configs = map[string]aws.Config{}
		}
		p.configs[k] = cfg
		p.mu.Unlock()
	}
	return cfg, nil
}

func loadSDKConfig(ctx context.Context, profile, region string) (aws.Config, error) {
	FixGUIPath()
	var opts []func(*awsconfig.LoadOptions) error
	if profile != "" {
		opts = append(opts, awsconfig.WithSharedConfigProfile(profile))
	}
	if region != "" {
		opts = append(opts, awsconfig.WithRegion(region))
	}
	return awsconfig.LoadDefaultConfig(ctx, opts...)
}

func (p *Provider) ssmClient(cfg aws.Config) SSMAPI {
	if p.NewSSM != nil {
		return p.NewSSM(cfg)
	}
	return ssm.NewFromConfig(cfg)
}

func (p *Provider) ec2Client(cfg aws.Config) EC2API {
	if p.NewEC2 != nil {
		return p.NewEC2(cfg)
	}
	return ec2.NewFromConfig(cfg)
}

// resolveTarget turns "tag:Key=Value" into one running instance ID (cached
// 60s so many tunnels waking at once don't each call EC2).
func (p *Provider) resolveTarget(ctx context.Context, cfg aws.Config, c config.Connection) (string, error) {
	t := c.SSMTarget
	if !strings.HasPrefix(t, "tag:") {
		return t, nil
	}
	ck := c.AWSProfile + "|" + cfg.Region + "|" + t
	p.mu.Lock()
	if ct, ok := p.targets[ck]; ok && time.Now().Before(ct.exp) {
		p.mu.Unlock()
		return ct.id, nil
	}
	p.mu.Unlock()
	key, val, _ := strings.Cut(strings.TrimPrefix(t, "tag:"), "=")
	out, err := p.ec2Client(cfg).DescribeInstances(ctx, &ec2.DescribeInstancesInput{
		Filters: []ec2types.Filter{
			{Name: aws.String("tag:" + key), Values: []string{val}},
			{Name: aws.String("instance-state-name"), Values: []string{"running"}},
		},
	})
	if err != nil {
		return "", classifyAPIErr(ctx, err, c, "ec2:DescribeInstances")
	}
	var ids []string
	for _, r := range out.Reservations {
		for _, in := range r.Instances {
			ids = append(ids, aws.ToString(in.InstanceId))
		}
	}
	switch len(ids) {
	case 0:
		return "", &tunnel.SSMError{Kind: tunnel.SSMUnreachable, Message: fmt.Sprintf("No running instance named %s", val)}
	case 1:
	default:
		return "", &tunnel.SSMError{
			Kind:    tunnel.SSMAmbiguous,
			Message: fmt.Sprintf("%d running instances are named %s; use an instance ID instead", len(ids), val),
		}
	}
	p.mu.Lock()
	if p.targets == nil {
		p.targets = map[string]cachedTarget{}
	}
	p.targets[ck] = cachedTarget{ids[0], time.Now().Add(60 * time.Second)}
	p.mu.Unlock()
	return ids[0], nil
}

func (p *Provider) forgetTarget(c config.Connection, region string) {
	p.mu.Lock()
	delete(p.targets, c.AWSProfile+"|"+region+"|"+c.SSMTarget)
	p.mu.Unlock()
}

// Open implements tunnel.SSMProvider.
func (p *Provider) Open(ctx context.Context, c config.Connection) (tunnel.SSMSession, error) {
	cfg, err := p.awsConfig(ctx, c.AWSProfile, c.AWSRegion)
	if err != nil {
		return nil, err
	}
	target, err := p.resolveTarget(ctx, cfg, c)
	if err != nil {
		return nil, err
	}
	client := p.ssmClient(cfg)
	out, err := client.StartSession(ctx, &ssm.StartSessionInput{
		Target:       aws.String(target),
		DocumentName: aws.String(PortForwardDocument),
		Parameters: map[string][]string{
			"host":       {c.RemoteHost},
			"portNumber": {fmt.Sprint(c.RemotePort)},
		},
	})
	if err != nil {
		p.forgetTarget(c, cfg.Region) // the instance may have been replaced
		return nil, classifyAPIErr(ctx, err, c, "ssm:StartSession")
	}
	st := ssmproto.Start{
		SessionID:  aws.ToString(out.SessionId),
		StreamURL:  aws.ToString(out.StreamUrl),
		TokenValue: aws.ToString(out.TokenValue),
	}
	dial := p.Dial
	if dial == nil {
		dial = ssmproto.Dial
	}
	logf := func(format string, args ...any) {
		if p.Log != nil {
			p.Log(c.ID, redact(fmt.Sprintf(format, args...), st))
		}
	}
	opts := ssmproto.Options{
		AWS: cfg, Region: cfg.Region, Logf: logf, TrustedStreamHosts: p.TrustedStreamHosts,
		SSMEndpoint: aws.ToString(cfg.BaseEndpoint),
		// When the websocket drops (Wi-Fi blip), resume the same session
		// with a fresh token instead of starting over, like the plugin does.
		Resume: func(ctx context.Context) (string, string, error) {
			out, err := client.ResumeSession(ctx, &ssm.ResumeSessionInput{SessionId: aws.String(st.SessionID)})
			if err != nil {
				return "", "", err
			}
			return aws.ToString(out.TokenValue), aws.ToString(out.StreamUrl), nil
		},
	}
	sess, err := dial(ctx, opts, st, target)
	if err != nil {
		terminate(client, st.SessionID) //nolint:contextcheck // must run even when ctx is cancelled
		var kmsErr interface{ KMSDenied() bool }
		if errors.As(err, &kmsErr) && kmsErr.KMSDenied() {
			return nil, &tunnel.SSMError{
				Kind: tunnel.SSMDenied, Err: err,
				Message: "AWS won't let you decrypt this session (needs kms:GenerateDataKey)",
			}
		}
		return nil, &tunnel.SSMError{
			Kind: tunnel.SSMUnreachable, Err: errors.New(redact(err.Error(), st)),
			Message: fmt.Sprintf("Couldn't open the AWS session to %s", c.ServerLabel()),
		}
	}
	return &session{s: sess, client: client, id: st.SessionID, target: target}, nil
}

// session adapts ssmproto.Session to tunnel.SSMSession.
type session struct {
	s      *ssmproto.Session
	client SSMAPI
	id     string
	target string
	once   sync.Once
}

func (s *session) OpenStream(ctx context.Context) (net.Conn, error) {
	c, err := s.s.OpenStream(ctx)
	if errors.Is(err, ssmproto.ErrBusy) {
		return nil, fmt.Errorf("%w", tunnel.ErrSSMBusy)
	}
	return c, err
}

func (s *session) Multiplexed() bool     { return s.s.Multiplexed() }
func (s *session) Done() <-chan struct{} { return s.s.Done() }
func (s *session) Err() error            { return s.s.Err() }
func (s *session) Target() string {
	if v := s.s.AgentVersion(); v != "" {
		return s.target + " (SSM Agent " + v + ")"
	}
	return s.target
}

func (s *session) Close() error {
	var err error
	s.once.Do(func() {
		terminate(s.client, s.id)
		err = s.s.Close()
	})
	return err
}

// terminate ends a session at AWS, best effort, bounded to 3s.
func terminate(client SSMAPI, id string) {
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = client.TerminateSession(ctx, &ssm.TerminateSessionInput{SessionId: aws.String(id)})
}

// redact removes session secrets from text bound for logs.
func redact(s string, st ssmproto.Start) string {
	for _, secret := range []string{st.TokenValue, st.StreamURL} {
		if len(secret) > 8 {
			s = strings.ReplaceAll(s, secret, "[redacted]")
		}
	}
	return s
}

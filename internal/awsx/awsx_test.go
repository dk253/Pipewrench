package awsx

import (
	"bufio"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/ssooidc"
	"github.com/aws/smithy-go"

	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/ssmproto"
	"github.com/dk253/pipewrench/internal/tunnel"
)

func kind(t *testing.T, err error) tunnel.SSMErrorKind {
	t.Helper()
	var se *tunnel.SSMError
	if !errors.As(err, &se) {
		t.Fatalf("not an SSMError: %v", err)
	}
	return se.Kind
}

func ssmConn() config.Connection {
	c := config.NewConnection()
	c.Transport = config.TransportSSM
	c.SSMTarget = "tag:Name=runner"
	c.AWSProfile = "dev"
	c.RemoteHost = "db.internal.example"
	c.RemotePort = 3306
	return c
}

func TestClassifyCredErr(t *testing.T) {
	cases := []struct {
		err  error
		want tunnel.SSMErrorKind
		text string
	}{
		{awsconfig.SharedConfigProfileNotExistError{Profile: "dev"}, tunnel.SSMNoProfile, "no AWS profile named dev"},
		{&ssocreds.InvalidTokenError{}, tunnel.SSMNeedSignIn, "Sign in to AWS"},
		{errors.New("refresh cached SSO token failed, the SSO session has expired"), tunnel.SSMNeedSignIn, "Sign in to AWS"},
		{errors.New("assume role with MFA enabled, but AssumeRoleTokenProvider session option not set"), tunnel.SSMNeedMFA, "MFA"},
		{errors.New("failed to refresh cached credentials, no EC2 IMDS role found"), tunnel.SSMNeedSignIn, "No AWS sign-in"},
		{errors.New("error in credential_process: exit status 1"), tunnel.SSMNeedSignIn, "credential_process"},
		{errors.New("dial tcp: lookup sts.amazonaws.com: no such host"), tunnel.SSMUnreachable, "online"},
	}
	for _, tc := range cases {
		err := classifyCredErr(context.Background(), tc.err, "dev")
		if k := kind(t, err); k != tc.want {
			t.Errorf("%v → %s, want %s", tc.err, k, tc.want)
		}
		if !strings.Contains(err.Error(), tc.text) {
			t.Errorf("%v → %q, want it to mention %q", tc.err, err, tc.text)
		}
	}
}

func apiErr(code string) error { return &smithy.GenericAPIError{Code: code, Message: "x"} }

func TestClassifyAPIErr(t *testing.T) {
	c := ssmConn()
	cases := map[string]tunnel.SSMErrorKind{
		"AccessDeniedException":      tunnel.SSMDenied,
		"UnauthorizedOperation":      tunnel.SSMDenied,
		"ExpiredTokenException":      tunnel.SSMNeedSignIn,
		"TargetNotConnected":         tunnel.SSMUnreachable,
		"InvalidInstanceID.NotFound": tunnel.SSMUnreachable,
		"ThrottlingException":        tunnel.SSMUnreachable,
	}
	for code, want := range cases {
		if k := kind(t, classifyAPIErr(context.Background(), apiErr(code), c, "ssm:StartSession")); k != want {
			t.Errorf("%s → %s, want %s", code, k, want)
		}
	}
	if err := classifyAPIErr(context.Background(), apiErr("AccessDeniedException"), c, "ssm:StartSession"); !strings.Contains(err.Error(), "ssm:StartSession") {
		t.Errorf("denied message should name the IAM action: %v", err)
	}
}

func TestParseProfiles(t *testing.T) {
	in := `
[default]
region = us-west-2
[profile dev]
sso_session = corp
region = us-east-2
[sso-session corp]
sso_start_url = https://example.awsapps.com/start
[profile ci]
credential_process = /usr/local/bin/thing
# comment
[services x]
`
	got := parseProfiles(bufio.NewScanner(strings.NewReader(in)))
	if len(got) != 3 {
		t.Fatalf("got %+v", got)
	}
	want := []Profile{{"ci", "", false}, {"default", "us-west-2", false}, {"dev", "us-east-2", true}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("profile %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

type fakeEC2 struct {
	ids   []string
	calls int
}

func (f *fakeEC2) DescribeInstances(_ context.Context, in *ec2.DescribeInstancesInput, _ ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error) {
	f.calls++
	var ins []ec2types.Instance
	for _, id := range f.ids {
		ins = append(ins, ec2types.Instance{InstanceId: aws.String(id)})
	}
	return &ec2.DescribeInstancesOutput{Reservations: []ec2types.Reservation{{Instances: ins}}}, nil
}

func TestResolveTarget(t *testing.T) {
	cfg := aws.Config{Region: "us-east-2"}
	c := ssmConn()

	f := &fakeEC2{}
	p := &Provider{NewEC2: func(aws.Config) EC2API { return f }}
	if _, err := p.resolveTarget(context.Background(), cfg, c); kind(t, err) != tunnel.SSMUnreachable {
		t.Errorf("0 matches should be unreachable, got %v", err)
	}

	f.ids = []string{"i-0aaaaaaaaaaaaaaaa", "i-0bbbbbbbbbbbbbbbb"}
	if _, err := p.resolveTarget(context.Background(), cfg, c); kind(t, err) != tunnel.SSMAmbiguous {
		t.Errorf("2 matches should be ambiguous, got %v", err)
	}

	f.ids = []string{"i-0aaaaaaaaaaaaaaaa"}
	id, err := p.resolveTarget(context.Background(), cfg, c)
	if err != nil || id != "i-0aaaaaaaaaaaaaaaa" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	calls := f.calls
	if _, err := p.resolveTarget(context.Background(), cfg, c); err != nil || f.calls != calls {
		t.Errorf("second lookup within 60s should be cached (calls %d → %d)", calls, f.calls)
	}

	c.SSMTarget = "i-0123456789abcdef0"
	if id, _ := p.resolveTarget(context.Background(), cfg, c); id != c.SSMTarget {
		t.Errorf("instance ID passthrough: %q", id)
	}
}

func TestRedact(t *testing.T) {
	st := ssmproto.Start{TokenValue: "SECRET-TOKEN-123456", StreamURL: "wss://ssmmessages.example/v1/data-channel/abc?role=publish_subscribe"}
	got := redact("token SECRET-TOKEN-123456 url "+st.StreamURL, st)
	if strings.Contains(got, "SECRET") || strings.Contains(got, "wss://") {
		t.Errorf("not redacted: %s", got)
	}
}

// The token cache we write must be readable by the AWS SDK (and so by the CLI).
func TestSSOCacheReadableBySDK(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if err := writeSSOCache("corp", ssoCacheEntry{
		StartURL: "https://example.awsapps.com/start", Region: "us-east-1",
		AccessToken: "tok-abc", ExpiresAt: exp, ClientID: "cid", ClientSecret: "cs", RefreshToken: "rt",
	}); err != nil {
		t.Fatal(err)
	}
	path, err := ssocreds.StandardCachedTokenFilepath("corp")
	if err != nil {
		t.Fatal(err)
	}
	tp := ssocreds.NewSSOTokenProvider(ssooidc.New(ssooidc.Options{Region: "us-east-1"}), path)
	tok, err := tp.RetrieveBearerToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tok.Value != "tok-abc" {
		t.Errorf("token = %q", tok.Value)
	}
}

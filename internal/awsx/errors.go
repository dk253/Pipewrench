package awsx

import (
	"context"
	"errors"
	"fmt"
	"strings"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	"github.com/aws/smithy-go"

	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/tunnel"
)

func profileName(p string) string {
	if p == "" {
		return "default"
	}
	return p
}

func noSignIn(profile string) string {
	return fmt.Sprintf("No AWS sign-in for profile %s", profileName(profile))
}

// classifyCredErr maps credential/config loading failures (SSM-PLAN §4.4).
func classifyCredErr(ctx context.Context, err error, profile string) error {
	var notExist awsconfig.SharedConfigProfileNotExistError
	var badToken *ssocreds.InvalidTokenError
	msg := strings.ToLower(err.Error())
	se := &tunnel.SSMError{Kind: tunnel.SSMNeedSignIn, Profile: profile, Err: err}
	switch {
	case errors.As(err, &notExist):
		se.Kind = tunnel.SSMNoProfile
		se.Message = fmt.Sprintf("There's no AWS profile named %s in your AWS config", profileName(profile))
	case errors.As(err, &badToken),
		strings.Contains(msg, "sso session has expired"),
		strings.Contains(msg, "token has expired"),
		strings.Contains(msg, "refresh cached sso token"),
		strings.Contains(msg, "cached sso token"),
		strings.Contains(msg, "the sso session"):
		se.Message = fmt.Sprintf("Sign in to AWS for profile %s", profileName(profile))
	case strings.Contains(msg, "mfa"):
		se.Kind = tunnel.SSMNeedMFA
		se.Message = fmt.Sprintf("Profile %s needs an MFA code; sign in on the command line first", profileName(profile))
	case strings.Contains(msg, "credential_process"):
		se.Message = fmt.Sprintf("Couldn't get AWS credentials for profile %s (its credential_process failed)", profileName(profile))
	case isNetwork(msg):
		return &tunnel.SSMError{Kind: tunnel.SSMUnreachable, Err: err, Message: "Can't reach AWS — are you online?"}
	default:
		se.Message = noSignIn(profile)
	}
	if se.Kind == tunnel.SSMNeedSignIn {
		se.SSO = IsSSOProfile(ctx, profile)
	}
	return se
}

// classifyAPIErr maps SSM/EC2 API failures.
func classifyAPIErr(ctx context.Context, err error, c config.Connection, action string) error {
	label := c.ServerLabel()
	var ae smithy.APIError
	if errors.As(err, &ae) {
		switch ae.ErrorCode() {
		case "AccessDeniedException", "AccessDenied", "UnauthorizedOperation":
			return &tunnel.SSMError{
				Kind: tunnel.SSMDenied, Err: err,
				Message: fmt.Sprintf("AWS won't let you start a session on %s (needs %s)", label, action),
			}
		case "ExpiredTokenException", "UnrecognizedClientException", "InvalidClientTokenId", "AuthFailure", "RequestExpired":
			return &tunnel.SSMError{
				Kind: tunnel.SSMNeedSignIn, Profile: c.AWSProfile, Err: err, SSO: IsSSOProfile(ctx, c.AWSProfile),
				Message: fmt.Sprintf("Sign in to AWS for profile %s", profileName(c.AWSProfile)),
			}
		case "TargetNotConnected", "InvalidTarget", "InvalidInstanceId", "InvalidInstanceID.NotFound", "InvalidInstanceID.Malformed":
			return &tunnel.SSMError{
				Kind: tunnel.SSMUnreachable, Err: err,
				Message: fmt.Sprintf("%s isn't reachable through AWS right now", label),
			}
		case "InvalidDocument", "InvalidParameters":
			return &tunnel.SSMError{
				Kind: tunnel.SSMUnreachable, Err: err,
				Message: fmt.Sprintf("AWS rejected the session settings for %s (%s)", label, ae.ErrorMessage()),
			}
		}
	}
	if isNetwork(strings.ToLower(err.Error())) {
		return &tunnel.SSMError{Kind: tunnel.SSMUnreachable, Err: err, Message: "Can't reach AWS — are you online?"}
	}
	return &tunnel.SSMError{Kind: tunnel.SSMUnreachable, Err: err, Message: fmt.Sprintf("Couldn't start an AWS session on %s", label)}
}

func isNetwork(msg string) bool {
	for _, s := range []string{"no such host", "dial tcp", "i/o timeout", "connection refused", "network is unreachable", "tls handshake timeout"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

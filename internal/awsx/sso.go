package awsx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	"github.com/aws/aws-sdk-go-v2/service/ssooidc"
	oidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"
)

// SSOPrompt is shown to the user while they approve the sign-in in their
// browser.
type SSOPrompt struct {
	URL      string `json:"url"`      // opens with the code filled in
	UserCode string `json:"userCode"` // to check against the browser page
}

// ErrNotSSO means the profile doesn't sign in with AWS IAM Identity Center.
var ErrNotSSO = errors.New("this profile doesn't use AWS SSO sign-in")

// SSOLogin signs a profile in with AWS IAM Identity Center using the device
// flow, the same as `aws sso login`, and writes the token to the standard
// cache (~/.aws/sso/cache) that the AWS CLI and SDKs read. prompt is called
// once with the browser URL and code; SSOLogin returns when the user has
// approved (or ctx ends). PipeWrench never stores the token anywhere else.
func SSOLogin(ctx context.Context, profile string, prompt func(SSOPrompt)) error {
	if profile == "" {
		profile = "default"
	}
	sc, err := awsconfig.LoadSharedConfigProfile(ctx, profile)
	if err != nil {
		return fmt.Errorf("can't read AWS profile %s: %w", profile, err)
	}
	startURL, region, cacheKey := sc.SSOStartURL, sc.SSORegion, sc.SSOStartURL
	var scopes []string
	if sc.SSOSession != nil {
		startURL, region, cacheKey = sc.SSOSession.SSOStartURL, sc.SSOSession.SSORegion, sc.SSOSession.Name
		scopes = []string{"sso:account:access"}
	}
	if startURL == "" || region == "" {
		return ErrNotSSO
	}
	oidc := ssooidc.New(ssooidc.Options{Region: region})
	reg, err := oidc.RegisterClient(ctx, &ssooidc.RegisterClientInput{
		ClientName: aws.String("PipeWrench"),
		ClientType: aws.String("public"),
		Scopes:     scopes,
	})
	if err != nil {
		return fmt.Errorf("couldn't start AWS sign-in: %w", err)
	}
	dev, err := oidc.StartDeviceAuthorization(ctx, &ssooidc.StartDeviceAuthorizationInput{
		ClientId: reg.ClientId, ClientSecret: reg.ClientSecret, StartUrl: aws.String(startURL),
	})
	if err != nil {
		return fmt.Errorf("couldn't start AWS sign-in: %w", err)
	}
	prompt(SSOPrompt{URL: aws.ToString(dev.VerificationUriComplete), UserCode: aws.ToString(dev.UserCode)})

	interval := time.Duration(dev.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	deadline := time.Now().Add(time.Duration(dev.ExpiresIn) * time.Second)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
		if time.Now().After(deadline) {
			return errors.New("the sign-in request expired; try again")
		}
		tok, err := oidc.CreateToken(ctx, &ssooidc.CreateTokenInput{
			ClientId: reg.ClientId, ClientSecret: reg.ClientSecret,
			DeviceCode: dev.DeviceCode, GrantType: aws.String("urn:ietf:params:oauth:grant-type:device_code"),
		})
		var pending *oidctypes.AuthorizationPendingException
		var slow *oidctypes.SlowDownException
		switch {
		case errors.As(err, &pending):
			continue
		case errors.As(err, &slow):
			interval += 5 * time.Second
			continue
		case err != nil:
			return fmt.Errorf("AWS sign-in didn't complete: %w", err)
		}
		return writeSSOCache(cacheKey, ssoCacheEntry{
			StartURL:              startURL,
			Region:                region,
			AccessToken:           aws.ToString(tok.AccessToken),
			ExpiresAt:             time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).UTC().Format(time.RFC3339),
			ClientID:              aws.ToString(reg.ClientId),
			ClientSecret:          aws.ToString(reg.ClientSecret),
			RegistrationExpiresAt: time.Unix(reg.ClientSecretExpiresAt, 0).UTC().Format(time.RFC3339),
			RefreshToken:          aws.ToString(tok.RefreshToken),
		})
	}
}

// ssoCacheEntry is the AWS CLI v2 token cache format.
type ssoCacheEntry struct {
	StartURL              string `json:"startUrl"`
	Region                string `json:"region"`
	AccessToken           string `json:"accessToken"`
	ExpiresAt             string `json:"expiresAt"`
	ClientID              string `json:"clientId,omitempty"`
	ClientSecret          string `json:"clientSecret,omitempty"`
	RegistrationExpiresAt string `json:"registrationExpiresAt,omitempty"`
	RefreshToken          string `json:"refreshToken,omitempty"`
}

func writeSSOCache(key string, e ssoCacheEntry) error {
	path, err := ssocreds.StandardCachedTokenFilepath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Writing the token is the point: this is the standard AWS SSO cache
	// file (0600) that the AWS CLI and SDKs read. It's never logged.
	b, err := json.MarshalIndent(e, "", "  ") //nolint:gosec // G117: see above
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// IsSSOProfile reports whether a profile signs in with AWS SSO.
func IsSSOProfile(ctx context.Context, profile string) bool {
	if profile == "" {
		profile = "default"
	}
	sc, err := awsconfig.LoadSharedConfigProfile(ctx, profile)
	if err != nil {
		return false
	}
	return sc.SSOStartURL != "" || (sc.SSOSession != nil && sc.SSOSession.SSOStartURL != "")
}

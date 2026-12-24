// Command signupdate writes <asset>.sig for each asset (release CI only).
// The private key comes from the UPDATE_SIGNING_KEY environment variable
// (base64 ed25519 seed or private key); it is never printed.
//
//	signupdate VERSION ASSET...
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dk253/pipewrench/internal/update"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "signupdate:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: signupdate VERSION ASSET")
	}
	priv, err := key(os.Getenv("UPDATE_SIGNING_KEY"))
	if err != nil {
		return err
	}
	pub, _ := priv.Public().(ed25519.PublicKey)
	if base64.StdEncoding.EncodeToString(pub) != update.PublicKey {
		return fmt.Errorf("UPDATE_SIGNING_KEY doesn't match the public key built into the app")
	}
	version := args[0]
	for _, path := range args[1:] {
		data, err := os.ReadFile(path) //nolint:gosec // CI-provided path
		if err != nil {
			return err
		}
		asset := filepath.Base(path)
		sig := update.Sign(priv, version, asset, data)
		if err := update.Verify(pub, version, asset, data, sig); err != nil {
			return err
		}
		if err := os.WriteFile(path+".sig", []byte(sig+"\n"), 0o644); err != nil { //nolint:gosec // public signature
			return err
		}
		fmt.Printf("signed %s %s\n", asset, version)
	}
	return nil
}

func key(s string) (ed25519.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	switch {
	case s == "":
		return nil, fmt.Errorf("UPDATE_SIGNING_KEY is not set")
	case err != nil:
		return nil, fmt.Errorf("UPDATE_SIGNING_KEY isn't base64")
	case len(b) == ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case len(b) == ed25519.PrivateKeySize:
		return ed25519.PrivateKey(b), nil
	}
	return nil, fmt.Errorf("UPDATE_SIGNING_KEY has the wrong length")
}

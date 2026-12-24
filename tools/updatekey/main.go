// Command updatekey makes the update signing key (run once, by the owner).
//
// It stores the private key in the Keychain (account "update-signing-key")
// and sends it to the GitHub secret UPDATE_SIGNING_KEY over stdin, so it is
// never written to disk or put on a command line. It prints only the public
// key, which goes into internal/update.PublicKey.
//
//	go run ./tools/updatekey            # new key (refuses if one exists)
//	go run ./tools/updatekey -restore   # re-send the Keychain copy to GitHub
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"flag"
	"fmt"
	"os"
	"os/exec"

	"github.com/dk253/pipewrench/internal/secrets"
	"github.com/dk253/pipewrench/internal/update"
)

const account = "update-signing-key"

func main() {
	restore := flag.Bool("restore", false, "re-send the Keychain key to GitHub")
	flag.Parse()
	if err := run(*restore); err != nil {
		fmt.Fprintln(os.Stderr, "updatekey:", err)
		os.Exit(1)
	}
}

func run(restore bool) error {
	seed, err := secrets.Get(account)
	switch {
	case restore && (err != nil || seed == ""):
		return fmt.Errorf("no key in the Keychain")
	case !restore && err == nil && seed != "":
		return fmt.Errorf("a key already exists in the Keychain; use -restore")
	case !restore:
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		seed = base64.StdEncoding.EncodeToString(priv.Seed())
		if err := secrets.Set(account, seed); err != nil {
			return fmt.Errorf("saving to the Keychain: %w", err)
		}
	}
	raw, err := base64.StdEncoding.DecodeString(seed)
	if err != nil || len(raw) != ed25519.SeedSize {
		return fmt.Errorf("the Keychain key is damaged")
	}
	pub, _ := ed25519.NewKeyFromSeed(raw).Public().(ed25519.PublicKey)
	cmd := exec.CommandContext(context.Background(), "gh", "secret", "set", "UPDATE_SIGNING_KEY", "--repo", update.Repo)
	cmd.Stdin = bytes.NewBufferString(seed)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gh secret set: %w", err)
	}
	fmt.Println(base64.StdEncoding.EncodeToString(pub))
	return nil
}

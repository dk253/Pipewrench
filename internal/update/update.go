// Package update keeps PipeWrench up to date from GitHub Releases
// (docs/UPDATE-PLAN.md). Every update is checked against an ed25519
// signature made in CI; the public key is compiled in.
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Repo is where releases come from.
const Repo = "dk253/Pipewrench"

// PublicKey verifies update signatures (base64 ed25519). The private key
// lives only in the GitHub Actions secret UPDATE_SIGNING_KEY (and the owner's
// Keychain as a backup).
const PublicKey = "KS5PS5RULgPI9PBtxLD8BgdZcVLNTaX49jeSqgPJDoY="

// Asset names (also used by the download page; don't rename).
const (
	AssetMac         = "PipeWrench-macOS.zip"
	AssetWinSetup    = "PipeWrench-Windows-Setup.exe"
	AssetWinPortable = "PipeWrench-Windows-Portable.exe"
)

// MaxAssetBytes caps downloads.
const MaxAssetBytes = 300 << 20

// Release is a newer version that can be installed.
type Release struct {
	Version  string `json:"version"`
	Notes    string `json:"notes"`
	URL      string `json:"url"` // the release page
	Asset    string `json:"asset"`
	AssetURL string `json:"-"`
	SigURL   string `json:"-"`
	Size     int64  `json:"size"`
}

// Statement is what CI signs: binding the bytes to a version and asset
// name stops an old signed build being served as a new one (UPDATE-PLAN U2).
func Statement(version, asset string, sum [32]byte) []byte {
	return []byte(fmt.Sprintf("pipewrench-update v1\nversion %s\nasset %s\nsha256 %s\n",
		strings.TrimPrefix(version, "v"), asset, hex.EncodeToString(sum[:])))
}

// Sign signs a statement (CI only).
func Sign(priv ed25519.PrivateKey, version, asset string, data []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, Statement(version, asset, sha256.Sum256(data))))
}

// ErrBadSignature means the download isn't a genuine PipeWrench update.
var ErrBadSignature = errors.New("the update's signature doesn't match; not installing it")

// Verify checks data against a base64 signature for version/asset.
func Verify(pub ed25519.PublicKey, version, asset string, data []byte, sig string) error {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return ErrBadSignature
	}
	if !ed25519.Verify(pub, Statement(version, asset, sha256.Sum256(data)), raw) {
		return ErrBadSignature
	}
	return nil
}

func publicKey() ed25519.PublicKey {
	b, err := base64.StdEncoding.DecodeString(PublicKey)
	if err != nil {
		return nil
	}
	return b
}

// Newer reports whether version a is newer than b ("1.2.3", "v1.2.3").
// Anything unparsable is never newer.
func Newer(a, b string) bool {
	pa, oka := parse(a)
	pb, okb := parse(b)
	if !oka || !okb {
		return false
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parse(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// AssetFor picks the asset this copy installs from, or "" if it can only be
// told about updates (the portable Windows exe).
func AssetFor(goos string, portable bool) string {
	switch goos {
	case "darwin":
		return AssetMac
	case "windows":
		if portable {
			return ""
		}
		return AssetWinSetup
	}
	return ""
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	Draft   bool   `json:"draft"`
	Pre     bool   `json:"prerelease"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// Checker asks GitHub for the latest release, politely (ETag).
type Checker struct {
	Current  string
	Asset    string // from AssetFor; "" = notify only
	Client   *http.Client
	Endpoint string // tests; default GitHub API

	mu   sync.Mutex
	etag string
	last *Release
}

// Check returns a newer release, or nil if there isn't one.
func (c *Checker) Check(ctx context.Context) (*Release, error) {
	url := c.Endpoint
	if url == "" {
		url = "https://api.github.com/repos/" + Repo + "/releases/latest"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PipeWrench/"+c.Current)
	c.mu.Lock()
	if c.etag != "" {
		req.Header.Set("If-None-Match", c.etag)
	}
	c.mu.Unlock()
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only
	switch resp.StatusCode {
	case http.StatusNotModified:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.last, nil
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("checking for updates: GitHub said %s", resp.Status)
	}
	var gr ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&gr); err != nil {
		return nil, fmt.Errorf("checking for updates: %w", err)
	}
	rel := c.pick(gr)
	c.mu.Lock()
	c.etag, c.last = resp.Header.Get("ETag"), rel
	c.mu.Unlock()
	return rel, nil
}

func (c *Checker) pick(gr ghRelease) *Release {
	if gr.Draft || gr.Pre || !Newer(gr.TagName, c.Current) {
		return nil
	}
	rel := &Release{Version: strings.TrimPrefix(gr.TagName, "v"), Notes: gr.Body, URL: gr.HTMLURL, Asset: c.Asset}
	if c.Asset == "" {
		return rel
	}
	for _, a := range gr.Assets {
		switch a.Name {
		case c.Asset:
			rel.AssetURL, rel.Size = a.URL, a.Size
		case c.Asset + ".sig":
			rel.SigURL = a.URL
		}
	}
	if rel.AssetURL == "" || rel.SigURL == "" {
		rel.Asset = "" // unsigned or incomplete release: tell, don't install (U11)
	}
	return rel
}

func (c *Checker) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

// Download fetches and verifies rel's asset into dir, returning its path.
func (c *Checker) Download(ctx context.Context, rel *Release, dir string) (string, error) {
	return c.download(ctx, rel, dir, publicKey())
}

func (c *Checker) download(ctx context.Context, rel *Release, dir string, pub ed25519.PublicKey) (string, error) {
	if rel == nil || rel.Asset == "" {
		return "", errors.New("this update can't be installed automatically")
	}
	if rel.Size > MaxAssetBytes {
		return "", errors.New("the update is unexpectedly large; not downloading it")
	}
	sig, err := c.fetch(ctx, rel.SigURL, 4096)
	if err != nil {
		return "", err
	}
	data, err := c.fetch(ctx, rel.AssetURL, MaxAssetBytes)
	if err != nil {
		return "", err
	}
	if err := Verify(pub, rel.Version, rel.Asset, data, string(sig)); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, rel.Asset)
	tmp := path + ".part"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", err
	}
	return path, os.Rename(tmp, path)
}

func (c *Checker) fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "PipeWrench/"+c.Current)
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("downloading the update: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("the update is unexpectedly large; not downloading it")
	}
	return b, nil
}

// GOOS is runtime.GOOS (a variable for tests).
var GOOS = runtime.GOOS

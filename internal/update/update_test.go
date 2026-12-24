package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func keys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func TestEmbeddedPublicKey(t *testing.T) {
	if len(publicKey()) != ed25519.PublicKeySize {
		t.Fatalf("PublicKey isn't a valid ed25519 key")
	}
}

func TestSignVerify(t *testing.T) {
	pub, priv := keys(t)
	data := []byte("app bytes")
	sig := Sign(priv, "1.2.0", AssetMac, data)
	if err := Verify(pub, "v1.2.0", AssetMac, data, sig+"\n"); err != nil {
		t.Fatalf("good signature rejected: %v", err)
	}
	other, _ := keys(t)
	cases := map[string]error{
		"tampered":      Verify(pub, "1.2.0", AssetMac, []byte("app bytez"), sig),
		"wrong version": Verify(pub, "1.3.0", AssetMac, data, sig),
		"wrong asset":   Verify(pub, "1.2.0", AssetWinSetup, data, sig),
		"wrong key":     Verify(other, "1.2.0", AssetMac, data, sig),
		"junk sig":      Verify(pub, "1.2.0", AssetMac, data, "!!!"),
		"no key":        Verify(nil, "1.2.0", AssetMac, data, sig),
	}
	for name, err := range cases {
		if !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: got %v, want ErrBadSignature", name, err)
		}
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"1.1.1", "1.1.0", true},
		{"v2.0.0", "1.9.9", true},
		{"1.10.0", "1.9.0", true},
		{"1.1.0", "1.1.0", false},
		{"1.0.9", "1.1.0", false},
		{"1.2", "1.1.0", false},
		{"x.y.z", "1.0.0", false},
		{"1.2.0", "0.0.0-dev", false},
		{"1.2.0-rc1", "1.1.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

func TestAssetFor(t *testing.T) {
	if AssetFor("darwin", false) != AssetMac || AssetFor("windows", false) != AssetWinSetup ||
		AssetFor("windows", true) != "" || AssetFor("linux", false) != "" {
		t.Fatal("wrong asset choice")
	}
}

type fakeGH struct {
	rel      ghRelease
	asset    []byte
	sig      string
	hits     int
	notModOK bool
}

func (f *fakeGH) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			f.hits++
			if !strings.HasPrefix(r.Header.Get("User-Agent"), "PipeWrench/") {
				t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
			}
			if r.Header.Get("If-None-Match") == `"e1"` {
				f.notModOK = true
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"e1"`)
			_ = json.NewEncoder(w).Encode(f.rel)
		case "/asset":
			_, _ = w.Write(f.asset)
		case "/sig":
			_, _ = w.Write([]byte(f.sig))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func release(base, tag string, withSig bool) ghRelease {
	gr := ghRelease{TagName: tag, HTMLURL: base + "/page"}
	gr.Assets = append(gr.Assets, struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	}{AssetMac, base + "/asset", 9})
	if withSig {
		gr.Assets = append(gr.Assets, struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
		}{AssetMac + ".sig", base + "/sig", 88})
	}
	return gr
}

func TestCheckAndDownload(t *testing.T) {
	pub, priv := keys(t)
	f := &fakeGH{asset: []byte("app bytes")}
	srv := f.server(t)
	f.rel = release(srv.URL, "v1.2.0", true)
	f.sig = Sign(priv, "1.2.0", AssetMac, f.asset)

	c := &Checker{Current: "1.1.0", Asset: AssetMac, Endpoint: srv.URL + "/latest"}
	ctx := context.Background()
	rel, err := c.Check(ctx)
	if err != nil || rel == nil || rel.Version != "1.2.0" || rel.Asset != AssetMac {
		t.Fatalf("Check: %+v %v", rel, err)
	}
	// Second check uses the ETag and still reports the release.
	rel2, err := c.Check(ctx)
	if err != nil || !f.notModOK || rel2 == nil || rel2.Version != "1.2.0" {
		t.Fatalf("ETag check: %+v %v notMod=%v", rel2, err, f.notModOK)
	}

	dir := t.TempDir()
	path, err := c.download(ctx, rel, dir, pub)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, f.asset) {
		t.Fatal("downloaded bytes differ")
	}

	// A signature for another version is refused, and nothing is left behind.
	f.sig = Sign(priv, "1.1.5", AssetMac, f.asset)
	dir2 := t.TempDir()
	if _, err := c.download(ctx, rel, dir2, pub); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("replayed signature accepted: %v", err)
	}
	if ents, _ := os.ReadDir(dir2); len(ents) != 0 {
		t.Fatal("unverified download written to disk")
	}
}

func TestCheckSkipsUnsignedOldAndDrafts(t *testing.T) {
	f := &fakeGH{}
	srv := f.server(t)
	ctx := context.Background()

	f.rel = release(srv.URL, "v1.2.0", false)
	c := &Checker{Current: "1.1.0", Asset: AssetMac, Endpoint: srv.URL + "/latest"}
	rel, err := c.Check(ctx)
	if err != nil || rel == nil || rel.Asset != "" {
		t.Fatalf("unsigned release should be notify-only: %+v %v", rel, err)
	}
	if _, err := c.Download(ctx, rel, t.TempDir()); err == nil {
		t.Fatal("downloaded an unsigned release")
	}

	for _, gr := range []ghRelease{release(srv.URL, "v1.1.0", true), release(srv.URL, "v1.0.0", true)} {
		f.rel = gr
		c := &Checker{Current: "1.1.0", Asset: AssetMac, Endpoint: srv.URL + "/latest"}
		if rel, _ := c.Check(ctx); rel != nil {
			t.Fatalf("%s offered as an update", gr.TagName)
		}
	}
	f.rel = release(srv.URL, "v9.0.0", true)
	f.rel.Draft = true
	c = &Checker{Current: "1.1.0", Asset: AssetMac, Endpoint: srv.URL + "/latest"}
	if rel, _ := c.Check(ctx); rel != nil {
		t.Fatal("draft offered as an update")
	}
	// Portable copies only get told.
	f.rel = release(srv.URL, "v1.2.0", true)
	c = &Checker{Current: "1.1.0", Asset: "", Endpoint: srv.URL + "/latest"}
	if rel, _ := c.Check(ctx); rel == nil || rel.Asset != "" {
		t.Fatalf("portable: %+v", rel)
	}
}

func TestEligible(t *testing.T) {
	old := GOOS
	t.Cleanup(func() { GOOS = old })
	none := func(string) string { return "" }
	if runtime.GOOS != "windows" { // macOS paths don't survive Windows filepath
		eligibleDarwin(t, none)
	}
	GOOS = "windows"
	lad := filepath.Join("C:", "Users", "u", "AppData", "Local")
	inst := filepath.Join(lad, "Programs", "PipeWrench", "PipeWrench.exe")
	if ok, why := Eligible("1.2.0", inst, none, "", lad); !ok {
		t.Fatalf("installed windows copy not eligible: %s", why)
	}
	if ok, _ := Eligible("1.2.0", filepath.Join("C:", "Downloads", "PipeWrench.exe"), none, "", lad); ok {
		t.Fatal("portable copy eligible")
	}
}

type entry struct {
	name, body string
	mode       os.FileMode
}

func makeZip(t *testing.T, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(e.body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "u.zip")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func plist(v string) string {
	return "<plist><dict><key>CFBundleShortVersionString</key>\n\t<string>" + v + "</string></dict></plist>"
}

func goodBundle(v string) []entry {
	return []entry{
		{"PipeWrench.app/", "", os.ModeDir | 0o755},
		{"PipeWrench.app/Contents/Info.plist", plist(v), 0o644},
		{"PipeWrench.app/Contents/MacOS/PipeWrench", "new", 0o755},
		{"PipeWrench.app/Contents/MacOS/._PipeWrench", "xattrs", 0o644},
		{"__MACOSX/PipeWrench.app/._Contents", "xattrs", 0o644},
		{"PipeWrench.app/Contents/Frameworks/A.framework/A", "../Versions/A/A", os.ModeSymlink | 0o777},
	}
}

func TestStageAndSwapMac(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS bundle swap")
	}
	old := VerifyCodeSignature
	t.Cleanup(func() { VerifyCodeSignature = old })
	noAppleDouble := func(app string) error {
		// ditto's AppleDouble entries must not land in the bundle.
		return filepath.WalkDir(app, func(p string, _ os.DirEntry, err error) error {
			if err == nil && strings.HasPrefix(filepath.Base(p), "._") {
				t.Errorf("AppleDouble file extracted: %s", p)
			}
			return err
		})
	}
	VerifyCodeSignature = noAppleDouble
	apps := t.TempDir()
	app := filepath.Join(apps, "PipeWrench.app")
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(app, "Contents", "MacOS", "PipeWrench"), []byte("old"), 0o755)

	if _, err := StageMac(makeZip(t, goodBundle("1.1.0")), app, "1.2.0"); err == nil {
		t.Fatal("staged a bundle with the wrong version")
	}
	VerifyCodeSignature = func(string) error { return errors.New("bad seal") }
	if _, err := StageMac(makeZip(t, goodBundle("1.2.0")), app, "1.2.0"); err == nil {
		t.Fatal("staged a bundle with a bad code signature")
	}
	VerifyCodeSignature = noAppleDouble
	staged, err := StageMac(makeZip(t, goodBundle("1.2.0")), app, "1.2.0")
	if err != nil {
		t.Fatalf("StageMac: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(staged, "Contents", "MacOS", "PipeWrench")); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Fatalf("executable bit lost: %v", err)
	}
	if err := SwapMac(app, staged); err != nil {
		t.Fatalf("SwapMac: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(app, "Contents", "MacOS", "PipeWrench")); string(b) != "new" {
		t.Fatalf("app not replaced: %q", b)
	}
	if _, err := os.Stat(filepath.Join(apps, ".PipeWrench-old")); err != nil {
		t.Fatal("old copy not kept")
	}
	CleanupMac(app)
	ents, _ := os.ReadDir(apps)
	if len(ents) != 1 {
		t.Fatalf("leftovers after cleanup: %v", ents)
	}
}

func TestUnzipRejectsEscapes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	for name, e := range map[string]entry{
		"dotdot":        {"../evil", "x", 0o644},
		"nested":        {"PipeWrench.app/../../evil", "x", 0o644},
		"abs link":      {"PipeWrench.app/l", "/etc/passwd", os.ModeSymlink | 0o777},
		"escaping link": {"PipeWrench.app/l", "../../../etc", os.ModeSymlink | 0o777},
	} {
		dest := t.TempDir()
		if err := unzip(makeZip(t, []entry{e}), dest); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWindowsHelperScript(t *testing.T) {
	// Paths arrive as parameters; the script must not depend on interpolation.
	for _, want := range []string{
		"param([int]$AppPid, [string]$Setup, [string]$Exe)", "Wait-Process -Id $AppPid",
		"-ArgumentList '/S' -Wait", "if ($Exe) { Start-Process -FilePath $Exe -ArgumentList '--background' }",
	} {
		if !strings.Contains(WindowsHelper, want) {
			t.Errorf("helper missing %q", want)
		}
	}
}

func eligibleDarwin(t *testing.T, none func(string) string) {
	t.Helper()
	GOOS = "darwin"
	home := "/Users/u"
	exe := "/Applications/PipeWrench.app/Contents/MacOS/PipeWrench"
	if ok, why := Eligible("1.2.0", exe, none, home, ""); !ok {
		t.Fatalf("installed copy not eligible: %s", why)
	}
	if ok, _ := Eligible("1.2.0", home+"/Applications/PipeWrench.app/Contents/MacOS/PipeWrench", none, home, ""); !ok {
		t.Fatal("~/Applications not eligible")
	}
	for name, c := range map[string]struct {
		v, exe string
		env    map[string]string
	}{
		"dev":      {"0.0.0-dev", exe, nil},
		"bin":      {"1.2.0", "/src/bin/PipeWrench.app/Contents/MacOS/PipeWrench", nil},
		"no app":   {"1.2.0", "/usr/local/bin/PipeWrench", nil},
		"data dir": {"1.2.0", exe, map[string]string{"PIPEWRENCH_DATA_DIR": "/tmp/x"}},
		"opt out":  {"1.2.0", exe, map[string]string{"PIPEWRENCH_NO_UPDATE": "1"}},
	} {
		env := func(k string) string { return c.env[k] }
		if ok, _ := Eligible(c.v, c.exe, env, home, ""); ok {
			t.Errorf("%s: eligible", name)
		}
	}
}

package update

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Eligible reports whether this copy may install updates by itself, and if
// not, why (UPDATE-PLAN U5). exe is os.Executable().
func Eligible(version, exe string, env func(string) string, home, localAppData string) (bool, string) {
	switch {
	case version == "" || strings.HasPrefix(version, "0.0.0"):
		return false, "development build"
	case env("PIPEWRENCH_NO_UPDATE") != "":
		return false, "PIPEWRENCH_NO_UPDATE is set"
	case env("PIPEWRENCH_DATA_DIR") != "":
		return false, "custom data folder (test copy)"
	}
	switch GOOS {
	case "darwin":
		app := BundlePath(exe)
		if app == "" {
			return false, "not running from an app bundle"
		}
		dir := filepath.Dir(app)
		if dir != "/Applications" && dir != filepath.Join(home, "Applications") {
			return false, "not installed in Applications"
		}
		return true, ""
	case "windows":
		want := filepath.Join(localAppData, "Programs", "PipeWrench")
		if !strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Clean(want)) {
			return false, "portable copy"
		}
		return true, ""
	}
	return false, "updates aren't supported on this system"
}

// BundlePath returns the .app containing exe, or "".
func BundlePath(exe string) string {
	// …/PipeWrench.app/Contents/MacOS/PipeWrench
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	app := filepath.Dir(contents)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(app, ".app") {
		return ""
	}
	return app
}

// StageMac unzips an update next to app (same volume, so the swap is a
// rename) and checks it's a PipeWrench bundle of the expected version.
// It returns the staged .app path.
func StageMac(zipPath, app, version string) (string, error) {
	stage := filepath.Join(filepath.Dir(app), ".PipeWrench-update")
	if err := os.RemoveAll(stage); err != nil {
		return "", err
	}
	if err := os.MkdirAll(stage, 0o755); err != nil { //nolint:gosec // app bundles need 0755
		return "", fmt.Errorf("can't write next to %s: %w", app, err)
	}
	if err := unzip(zipPath, stage); err != nil {
		_ = os.RemoveAll(stage)
		return "", err
	}
	staged := filepath.Join(stage, "PipeWrench.app")
	if err := checkBundle(staged, version); err != nil {
		_ = os.RemoveAll(stage)
		return "", err
	}
	if err := VerifyCodeSignature(staged); err != nil {
		_ = os.RemoveAll(stage)
		return "", err
	}
	return staged, nil
}

// VerifyCodeSignature checks the staged bundle's code seal, so a damaged
// bundle never replaces a working one. A variable for tests.
var VerifyCodeSignature = func(app string) error {
	out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", app).CombinedOutput() //nolint:gosec,noctx // our staging dir
	if err != nil {
		return fmt.Errorf("the update's code signature is invalid: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

var plistVersionRe = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)

func checkBundle(app, version string) error {
	fi, err := os.Stat(filepath.Join(app, "Contents", "MacOS", "PipeWrench"))
	if err != nil || !fi.Mode().IsRegular() {
		return errors.New("the update isn't a PipeWrench app")
	}
	plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")) //nolint:gosec // our own staging dir
	if err != nil {
		return errors.New("the update isn't a PipeWrench app")
	}
	m := plistVersionRe.FindSubmatch(plist)
	if m == nil || string(bytes.TrimSpace(m[1])) != strings.TrimPrefix(version, "v") {
		return fmt.Errorf("the update says it's version %s, expected %s", firstOr(m), version)
	}
	return nil
}

func firstOr(m [][]byte) string {
	if len(m) < 2 {
		return "unknown"
	}
	return string(m[1])
}

// SwapMac replaces app with staged. The old bundle is kept as
// .PipeWrench-old until CleanupMac runs from the new version (U13).
func SwapMac(app, staged string) error {
	old := filepath.Join(filepath.Dir(app), ".PipeWrench-old")
	_ = os.RemoveAll(old)
	if err := os.Rename(app, old); err != nil {
		return fmt.Errorf("can't replace %s: %w", app, err)
	}
	if err := os.Rename(staged, app); err != nil {
		_ = os.Rename(old, app) // put it back
		return fmt.Errorf("can't install the update: %w", err)
	}
	_ = os.RemoveAll(filepath.Dir(staged))
	return nil
}

// CleanupMac removes the previous version kept by SwapMac.
func CleanupMac(app string) {
	dir := filepath.Dir(app)
	_ = os.RemoveAll(filepath.Join(dir, ".PipeWrench-old"))
	_ = os.RemoveAll(filepath.Join(dir, ".PipeWrench-update"))
}

// unzip extracts into dest, refusing entries (or symlinks) that escape it.
func unzip(zipPath, dest string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("the update download is damaged: %w", err)
	}
	defer r.Close() //nolint:errcheck // read-only
	root := filepath.Clean(dest) + string(os.PathSeparator)
	var total int64
	for _, f := range r.File {
		// ditto stores extended attributes as AppleDouble "._x" entries;
		// written out as files they break the app's code seal.
		if base := path.Base(f.Name); strings.HasPrefix(base, "._") || strings.HasPrefix(f.Name, "__MACOSX/") {
			continue
		}
		target := filepath.Join(dest, filepath.FromSlash(f.Name)) //nolint:gosec // checked below
		if !strings.HasPrefix(target, root) {
			return fmt.Errorf("the update contains an unsafe path: %s", f.Name)
		}
		mode := f.Mode()
		switch {
		case f.FileInfo().IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil { //nolint:gosec // app bundles need 0755
				return err
			}
		case mode&os.ModeSymlink != 0:
			rc, err := f.Open()
			if err != nil {
				return err
			}
			link, err := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if err != nil {
				return err
			}
			resolved := filepath.Join(filepath.Dir(target), string(link))
			if filepath.IsAbs(string(link)) || !strings.HasPrefix(resolved, root) {
				return fmt.Errorf("the update contains an unsafe link: %s", f.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil { //nolint:gosec // app bundles need 0755
				return err
			}
			if err := os.Symlink(string(link), target); err != nil {
				return err
			}
		default:
			total += int64(f.UncompressedSize64) //nolint:gosec // capped below
			if total > 2*MaxAssetBytes {
				return errors.New("the update is unexpectedly large")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil { //nolint:gosec // app bundles need 0755
				return err
			}
			perm := os.FileMode(0o644)
			if mode&0o111 != 0 {
				perm = 0o755
			}
			if err := writeEntry(f, target, perm); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeEntry(f *zip.File, target string, perm os.FileMode) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()                                                          //nolint:errcheck // read-only
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm) //nolint:gosec // inside dest
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(rc, 2*MaxAssetBytes)); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// RelaunchMac waits for pid to exit, then opens app in the background
// (U8). Arguments are passed separately, never interpolated. PipeWrench's
// own environment settings (test copies) are carried across, since open(1)
// doesn't inherit the environment.
func RelaunchMac(pid int, app string) error {
	args := []string{
		"-c", `pid=$1; shift; while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done; exec /usr/bin/open "$@"`,
		"pipewrench-relaunch", fmt.Sprint(pid), "-a", app,
	}
	for _, k := range []string{"PIPEWRENCH_DATA_DIR", "PIPEWRENCH_SOCKET", "PIPEWRENCH_UPDATE_TEST_URL"} {
		if v, ok := os.LookupEnv(k); ok {
			args = append(args, "--env", k+"="+v)
		}
	}
	args = append(args, "--args", "--background")
	cmd := exec.Command("/bin/sh", args...) //nolint:gosec,noctx // fixed script; args passed separately; must outlive us
	return startDetached(cmd)
}

// WindowsHelper is the PowerShell that installs a downloaded Setup.exe once
// PipeWrench has exited, then starts it again (U7). Paths are passed as
// arguments, not interpolated into the script.
const WindowsHelper = `param([int]$AppPid, [string]$Setup, [string]$Exe)
try { Wait-Process -Id $AppPid -Timeout 60 -ErrorAction SilentlyContinue } catch {}
$p = Start-Process -FilePath $Setup -ArgumentList '/S' -Wait -PassThru
Remove-Item -LiteralPath $Setup -Force -ErrorAction SilentlyContinue
if ($Exe) { Start-Process -FilePath $Exe -ArgumentList '--background' }
exit $p.ExitCode
`

// InstallWindows writes the helper next to setup and starts it hidden. An
// empty exe installs without starting PipeWrench again (install at quit).
func InstallWindows(pid int, setup, exe string) error {
	script := filepath.Join(filepath.Dir(setup), "pipewrench-update.ps1")
	if err := os.WriteFile(script, []byte(WindowsHelper), 0o600); err != nil {
		return err
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", //nolint:gosec,noctx // fixed script; must outlive us "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-WindowStyle", "Hidden", "-File", script,
		"-AppPid", fmt.Sprint(pid), "-Setup", setup, "-Exe", exe)
	return startDetached(cmd)
}

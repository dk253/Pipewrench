package ui

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dk253/pipewrench/internal/manager"
	"github.com/dk253/pipewrench/internal/update"
)

// UpdateStatus is what Settings shows about updates.
type UpdateStatus struct {
	Current string `json:"current"`
	// State: idle, checking, upToDate, downloading, ready, available, error.
	State     string `json:"state"`
	Version   string `json:"version,omitempty"` // the newer version, if any
	Message   string `json:"message,omitempty"`
	URL       string `json:"url,omitempty"` // release page (for manual download)
	Auto      bool   `json:"auto"`
	CanUpdate bool   `json:"canUpdate"` // this copy can install by itself
	Why       string `json:"why,omitempty"`
}

// Timings (UPDATE-PLAN U4, U9). Variables for tests.
var (
	firstCheck   = 2 * time.Minute
	checkEvery   = 6 * time.Hour
	quietTick    = time.Minute
	showRestart  = 24 * time.Hour
	cleanupAfter = 60 * time.Second
)

type updater struct {
	s        *Shell
	checker  *update.Checker
	eligible bool
	why      string
	disabled bool // dev build, test copy or opted out: never check
	exe, app string
	cacheDir string

	mu         sync.Mutex
	status     UpdateStatus
	rel        *update.Release
	file       string // verified download
	staged     string // macOS: unpacked bundle next to the app
	readySince time.Time
	busy       bool
	quiet      int
	installed  bool

	wake chan struct{}
}

func newUpdater(s *Shell) *updater {
	exe, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	home, _ := os.UserHomeDir()
	ok, why := update.Eligible(manager.Version, exe, os.Getenv, home, os.Getenv("LOCALAPPDATA"))
	u := &updater{s: s, eligible: ok, why: why, exe: exe, app: update.BundlePath(exe), wake: make(chan struct{}, 1)}
	u.status = UpdateStatus{Current: manager.Version, State: "idle", CanUpdate: ok, Why: why}
	switch why {
	case "development build", "PIPEWRENCH_NO_UPDATE is set", "custom data folder (test copy)":
		u.disabled = true
	}
	asset := ""
	if ok {
		asset = update.AssetFor(update.GOOS, false)
	}
	u.checker = &update.Checker{Current: manager.Version, Asset: asset}
	// Local end-to-end test hook: a fake release server on this machine, a
	// copy in any folder, short timings. Signatures are still required.
	if t := os.Getenv("PIPEWRENCH_UPDATE_TEST_URL"); strings.HasPrefix(t, "http://127.0.0.1:") && u.app != "" {
		u.eligible, u.why, u.disabled = true, "", false
		u.checker.Endpoint, u.checker.Asset = t, update.AssetFor(update.GOOS, false)
		u.status.CanUpdate, u.status.Why = true, ""
		firstCheck, quietTick, cleanupAfter = 3*time.Second, 3*time.Second, 5*time.Second
	}
	if d, err := os.UserCacheDir(); err == nil {
		u.cacheDir = filepath.Join(d, "PipeWrench", "updates")
	}
	return u
}

func (u *updater) auto() bool { return u.s.m.Settings().AutoUpdateOn() }

// Status reports the current update state.
func (u *updater) Status() UpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := u.status
	st.Auto = u.auto()
	return st
}

func (u *updater) set(f func(*UpdateStatus)) {
	u.mu.Lock()
	f(&u.status)
	u.mu.Unlock()
	u.s.rebuildMenu(true)
	u.s.app.Event.Emit("pw:update")
}

// run is the background loop: periodic checks while automatic updates are
// on, and the quiet-moment install.
func (u *updater) run(ctx context.Context) {
	if u.disabled {
		return
	}
	if from := u.s.m.UpdatedFrom(); from != "" {
		u.s.sendNotification(manager.Notification{
			Title: "Updated to " + manager.Version + ".",
			Body:  "Your tunnels are back on.",
		})
	}
	if u.app != "" && u.eligible {
		go func() {
			select {
			case <-ctx.Done():
			case <-time.After(cleanupAfter):
				u.mu.Lock()
				if !u.busy && u.staged == "" {
					update.CleanupMac(u.app)
				}
				u.mu.Unlock()
			}
		}()
	}
	next := time.NewTimer(firstCheck)
	defer next.Stop()
	tick := time.NewTicker(quietTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-next.C:
			if u.auto() {
				u.check(ctx)
			}
			jitter := time.Duration(rand.Int64N(int64(checkEvery / 6))) //nolint:gosec // jitter only
			next.Reset(checkEvery + jitter)
		case <-u.wake:
			u.check(ctx)
		case <-tick.C:
			u.maybeInstall()
		}
	}
}

// CheckNow asks for a check (Settings button). It downloads too, so
// Restart to Update is ready straight after.
func (u *updater) CheckNow() {
	if u.disabled {
		u.set(func(st *UpdateStatus) { st.State, st.Message = "error", "Updates are off for this copy ("+u.why+")." })
		return
	}
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

func (u *updater) check(ctx context.Context) {
	u.mu.Lock()
	if u.busy || u.installed {
		u.mu.Unlock()
		return
	}
	u.busy = true
	u.mu.Unlock()
	defer func() { u.mu.Lock(); u.busy = false; u.mu.Unlock() }()

	u.set(func(st *UpdateStatus) { st.State, st.Message = "checking", "" })
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	rel, err := u.checker.Check(cctx)
	cancel()
	if err != nil {
		u.set(func(st *UpdateStatus) {
			st.State, st.Message = "error", "Couldn't check for updates. PipeWrench will try again later."
		})
		return
	}
	if rel == nil {
		u.set(func(st *UpdateStatus) { st.State, st.Version, st.Message = "upToDate", "", "" })
		return
	}
	u.mu.Lock()
	already := u.rel != nil && u.rel.Version == rel.Version && u.file != ""
	u.mu.Unlock()
	if already {
		u.set(func(st *UpdateStatus) { st.State, st.Message = "ready", "" })
		return
	}
	if rel.Asset == "" {
		msg := "Download it from the release page."
		if u.why != "" && !u.eligible {
			msg = "This copy can't update itself (" + u.why + "). Download it from the release page."
		}
		u.set(func(st *UpdateStatus) {
			st.State, st.Version, st.URL, st.Message = "available", rel.Version, rel.URL, msg
		})
		return
	}
	u.set(func(st *UpdateStatus) {
		st.State, st.Version, st.URL, st.Message = "downloading", rel.Version, rel.URL, ""
	})
	dctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	path, err := u.checker.Download(dctx, rel, u.cacheDir)
	cancel()
	if err != nil {
		u.set(func(st *UpdateStatus) { st.State, st.Message = "error", sentenceCase(err.Error())+"." })
		return
	}
	staged := ""
	if u.app != "" {
		staged, err = update.StageMac(path, u.app, rel.Version)
		_ = os.Remove(path)
		if err != nil {
			u.set(func(st *UpdateStatus) {
				st.State, st.Message = "available", sentenceCase(err.Error())+". Download it from the release page."
			})
			return
		}
	}
	u.mu.Lock()
	u.rel, u.file, u.staged, u.readySince, u.quiet = rel, path, staged, time.Now(), 0
	u.mu.Unlock()
	u.set(func(st *UpdateStatus) { st.State, st.Message = "ready", "" })
}

// readyVersion returns the version waiting to install, and whether the tray
// should offer Restart to Update.
func (u *updater) readyVersion() (string, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.rel == nil || u.file == "" || u.installed {
		return "", false
	}
	return u.rel.Version, !u.auto() || time.Since(u.readySince) > showRestart
}

// maybeInstall restarts into the update at a quiet moment: the window is
// closed and nothing has been connected through any tunnel for a minute.
func (u *updater) maybeInstall() {
	if v, _ := u.readyVersion(); v == "" || !u.auto() {
		return
	}
	if u.s.windowShown.Load() || u.s.m.ActiveConnections() > 0 {
		u.mu.Lock()
		u.quiet = 0
		u.mu.Unlock()
		return
	}
	u.mu.Lock()
	u.quiet++
	q := u.quiet
	u.mu.Unlock()
	if q >= 2 {
		u.Install(true)
	}
}

// Install swaps in the update. With restart, PipeWrench comes back with the
// same tunnels on; without (at quit), it just exits. It returns false if
// nothing was installed, and the caller carries on as before.
func (u *updater) Install(restart bool) bool {
	u.mu.Lock()
	if u.rel == nil || u.file == "" || u.installed || u.busy {
		u.mu.Unlock()
		return false
	}
	file, staged, version := u.file, u.staged, u.rel.Version
	u.busy = true
	u.mu.Unlock()
	fail := func(err error) bool {
		u.s.m.ClearResume()
		u.mu.Lock()
		u.busy, u.rel, u.file, u.staged = false, nil, "", ""
		u.mu.Unlock()
		u.set(func(st *UpdateStatus) {
			st.State, st.Message = "error", "Couldn't install "+version+": "+err.Error()+"."
		})
		return false
	}
	if restart {
		if err := u.s.m.WriteResume(); err != nil {
			return fail(err)
		}
	}
	pid := os.Getpid()
	var err error
	switch {
	case u.app != "":
		if err = update.SwapMac(u.app, staged); err == nil && restart {
			err = update.RelaunchMac(pid, u.app)
		}
	default:
		exe := ""
		if restart {
			exe = u.exe
		}
		err = update.InstallWindows(pid, file, exe)
	}
	if err != nil {
		return fail(err)
	}
	u.mu.Lock()
	u.installed, u.busy = true, false
	u.mu.Unlock()
	if restart {
		u.s.m.Shutdown()
		u.s.app.Quit()
	}
	return true
}

// atQuit installs a waiting update as PipeWrench exits (automatic mode).
func (u *updater) atQuit() {
	if u.auto() {
		u.Install(false)
	}
}

func sentenceCase(s string) string {
	if s == "" {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

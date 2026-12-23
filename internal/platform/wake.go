package platform

import (
	"context"
	"time"
)

// wakeDetector notices system sleep by comparing wall-clock time with Go's
// monotonic clock, which stops while the machine sleeps (on darwin).
type wakeDetector struct {
	tick      time.Duration
	lastWall  time.Time // monotonic reading stripped
	lastMono  time.Time // includes monotonic reading
	threshold time.Duration
}

func newWakeDetector(tick time.Duration, now time.Time) *wakeDetector {
	th := 2 * tick
	if th < 10*time.Second {
		th = 10 * time.Second
	}
	return &wakeDetector{tick: tick, lastWall: now.Round(0), lastMono: now, threshold: th}
}

// observe records a sample. It returns how long the machine slept, or 0.
func (w *wakeDetector) observe(now time.Time) time.Duration {
	wall := now.Round(0).Sub(w.lastWall)
	mono := now.Sub(w.lastMono)
	w.lastWall, w.lastMono = now.Round(0), now
	if gap := wall - mono; gap > w.threshold {
		return gap
	}
	return 0
}

// WatchWake calls onWake after the system wakes from sleep. It blocks until
// ctx is done; run it in a goroutine.
func WatchWake(ctx context.Context, tick time.Duration, onWake func(slept time.Duration)) {
	if tick <= 0 {
		tick = 5 * time.Second
	}
	d := newWakeDetector(tick, time.Now())
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if slept := d.observe(time.Now()); slept > 0 {
				onWake(slept)
			}
		}
	}
}

package platform

import (
	"testing"
	"time"
)

// fakeNow builds a time whose wall and monotonic readings advance separately.
// time.Time can't be constructed with an arbitrary monotonic reading, so we
// simulate by using a real monotonic base and shifting only the wall clock
// via a stripped copy plus the detector's internal fields.
func TestWakeDetector(t *testing.T) {
	base := time.Now()
	d := newWakeDetector(5*time.Second, base)

	// Normal tick: wall and monotonic advance together.
	n1 := base.Add(5 * time.Second)
	if got := d.observe(n1); got != 0 {
		t.Fatalf("normal tick reported sleep %v", got)
	}

	// Sleep: monotonic advanced 5s, but wall advanced 5m. Simulate by
	// rewinding the stored wall reading by the slept duration.
	d.lastWall = d.lastWall.Add(-5 * time.Minute)
	n2 := n1.Add(5 * time.Second)
	got := d.observe(n2)
	if got < 4*time.Minute {
		t.Fatalf("expected ~5m sleep, got %v", got)
	}

	// Small jitter (NTP nudge of 3s) is ignored.
	d.lastWall = d.lastWall.Add(-3 * time.Second)
	if got := d.observe(n2.Add(5 * time.Second)); got != 0 {
		t.Fatalf("jitter reported as sleep: %v", got)
	}
}

func TestWakeThreshold(t *testing.T) {
	if d := newWakeDetector(time.Second, time.Now()); d.threshold != 10*time.Second {
		t.Fatalf("threshold %v", d.threshold)
	}
	if d := newWakeDetector(30*time.Second, time.Now()); d.threshold != time.Minute {
		t.Fatalf("threshold %v", d.threshold)
	}
}

package platform

import (
	"context"
	"net"
	"sort"
	"strings"
	"time"
)

// ifaceSample is the subset of interface state we fingerprint.
type ifaceSample struct {
	Name     string
	Up       bool
	Loopback bool
	Addrs    []string
}

// fingerprint returns a stable string for a set of interfaces. Loopback
// interfaces and IPv6 link-local addresses are ignored, since they churn
// without meaning the network changed.
func fingerprint(samples []ifaceSample) string {
	var parts []string
	for _, s := range samples {
		if s.Loopback {
			continue
		}
		var addrs []string
		for _, a := range s.Addrs {
			ip, _, err := net.ParseCIDR(a)
			if err != nil {
				ip = net.ParseIP(a)
			}
			if ip != nil && ip.IsLinkLocalUnicast() {
				continue
			}
			addrs = append(addrs, a)
		}
		if len(addrs) == 0 && !s.Up {
			continue
		}
		sort.Strings(addrs)
		up := "down"
		if s.Up {
			up = "up"
		}
		parts = append(parts, s.Name+"/"+up+"/"+strings.Join(addrs, ","))
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

func sampleInterfaces() []ifaceSample {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	out := make([]ifaceSample, 0, len(ifs))
	for _, i := range ifs {
		s := ifaceSample{Name: i.Name, Up: i.Flags&net.FlagUp != 0, Loopback: i.Flags&net.FlagLoopback != 0}
		if addrs, err := i.Addrs(); err == nil {
			for _, a := range addrs {
				s.Addrs = append(s.Addrs, a.String())
			}
		}
		out = append(out, s)
	}
	return out
}

// WatchNetwork polls network interfaces and calls onChange when addresses or
// link state change (Wi-Fi switch, VPN up/down). It doesn't fire for the
// first sample. It blocks until ctx is done; run it in a goroutine.
func WatchNetwork(ctx context.Context, interval time.Duration, onChange func()) {
	if interval <= 0 {
		interval = 3 * time.Second
	}
	last := fingerprint(sampleInterfaces())
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if fp := fingerprint(sampleInterfaces()); fp != last {
				last = fp
				onChange()
			}
		}
	}
}

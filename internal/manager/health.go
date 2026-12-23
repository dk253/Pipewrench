package manager

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/tunnel"
)

// healthLoop raises notifications sparingly: "lost" only after 60s of not
// connecting (once per outage, per server), "back online" only if "lost" was
// sent, and needs-you / problem states once each.
func (m *Manager) healthLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.checkHealth()
		}
	}
}

func (m *Manager) clearHealth(id string) {
	m.mu.Lock()
	delete(m.health, id)
	m.mu.Unlock()
}

func (m *Manager) checkHealth() {
	snap := m.Snapshot()
	lostServers := map[string][]string{}
	backServers := map[string][]string{}
	var singles []Notification

	m.mu.Lock()
	for _, v := range snap.Tunnels {
		if !v.On {
			delete(m.health, v.Config.ID)
			continue
		}
		h := m.health[v.Config.ID]
		if h == nil {
			h = &healthTrack{serverKey: v.ServerKey}
			m.health[v.Config.ID] = h
		}
		st := v.Status
		switch st.State {
		case tunnel.StateConnected, tunnel.StateDegraded:
			if h.lostSent {
				backServers[v.Server] = append(backServers[v.Server], v.Config.Name)
			}
			h.downSince, h.lostSent, h.needSent = time.Time{}, false, ""
		case tunnel.StateReconnecting, tunnel.StateConnecting:
			if h.downSince.IsZero() {
				h.downSince = time.Now()
			}
			if !h.lostSent && time.Since(h.downSince) > 60*time.Second && h.lastState != tunnel.StateOff {
				h.lostSent = true
				lostServers[v.Server] = append(lostServers[v.Server], v.Config.Name)
			}
		case tunnel.StateNeedsYou, tunnel.StateProblem:
			if h.needSent != st.Message {
				h.needSent = st.Message
				title := v.Config.Name + " needs you"
				if st.State == tunnel.StateProblem {
					title = v.Config.Name + " can't start"
				}
				singles = append(singles, Notification{Title: title, Body: st.Message, TunnelID: v.Config.ID})
			}
		}
		h.lastState = st.State
	}
	m.mu.Unlock()

	for server, names := range lostServers {
		m.notify(Notification{Title: lostTitle(names, server), Body: "PipeWrench will keep trying.", TunnelID: firstID(snap, names[0])})
	}
	for server, names := range backServers {
		m.notify(Notification{Title: "Back online", Body: fmt.Sprintf("%s reconnected to %s", joinNames(names), server), TunnelID: firstID(snap, names[0])})
	}
	for _, n := range singles {
		m.notify(n)
	}
}

func lostTitle(names []string, server string) string {
	if len(names) == 1 {
		return fmt.Sprintf("%s lost connection to %s", names[0], server)
	}
	return fmt.Sprintf("%d tunnels lost connection to %s", len(names), server)
}

func joinNames(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return fmt.Sprintf("%d tunnels", len(names))
}

func firstID(s Snapshot, name string) string {
	for _, v := range s.Tunnels {
		if v.Config.Name == name {
			return v.Config.ID
		}
	}
	return ""
}

// nextFreePort finds a free local port starting at from.
func nextFreePort(from int, bind string) int {
	for p := from; p < from+200 && p <= 65535; p++ {
		ok := true
		for _, a := range config.BindAddresses(bind, p) {
			d := net.Dialer{Timeout: 100 * time.Millisecond}
			c, err := d.DialContext(context.Background(), "tcp", a)
			if err == nil {
				c.Close() //nolint:errcheck,gosec // probe
				ok = false
				break
			}
			var lc net.ListenConfig
			ln, err := lc.Listen(context.Background(), "tcp", a)
			if err != nil {
				h, _, _ := net.SplitHostPort(a)
				if ip := net.ParseIP(h); ip != nil && ip.To4() == nil {
					continue // IPv6 unavailable
				}
				ok = false
				break
			}
			ln.Close() //nolint:errcheck,gosec // probe
		}
		if ok {
			return p
		}
	}
	return 0
}

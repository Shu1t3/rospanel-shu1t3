package nodeagent

import (
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
	"github.com/Shu1t3/rospanel-shu1t3/scripts"
)

// Keep systemctl, journalctl and /proc entirely out of buildSyncRequest.
// Only the monitor publishes snapshots. A command invalidates even a probe
// that started before the command and has not returned yet.
type torMonitor struct {
	latest   atomic.Pointer[torSample]
	revision atomic.Uint64
	refresh  chan struct{}
}

type torSample struct {
	state    string
	details  nodeapi.TorDetails
	revision uint64
}

func (s *torSample) interval() time.Duration {
	switch {
	case s.state == "installing" || s.details.Diagnosing || s.details.LockPID > 0:
		return 3 * time.Second
	case s.state == "absent" || s.state == "external" || s.state == "unsupported":
		return time.Minute
	default:
		return 15 * time.Second
	}
}

func (m *torMonitor) read(ack string) (string, *nodeapi.TorDetails, string) {
	s := m.latest.Load()
	if s == nil {
		return "", nil, ack
	}
	if s.revision != m.revision.Load() {
		// Don't acknowledge a command with its pre-command state. Keep the
		// capabilities so that the master can still match the pending request.
		d := s.details
		d.BridgeActivity = nil
		d.Diagnostics, d.Bootstrap, d.VerifiedAt = nil, nil, 0
		return "installing", &d, ""
	}
	return s.state, &s.details, ack
}

func (a *Agent) refreshTor() {
	a.torMonitor.revision.Add(1)
	select {
	case a.torMonitor.refresh <- struct{}{}:
	default:
	}
}

func (a *Agent) startTorMonitor(ctx context.Context) {
	m := &a.torMonitor
	m.refresh = make(chan struct{}, 1)
	sample := func() *torSample {
		rev := m.revision.Load()
		state, details := nodeapi.ReadTorStatus(&a.tor)
		s := &torSample{state: state, details: details, revision: rev}
		m.latest.Store(s)
		return s
	}
	// Report capabilities on the first poll, including after an agent restart.
	first := sample()
	go func() {
		timer := time.NewTimer(first.interval())
		defer timer.Stop()
		prev := first
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			case <-m.refresh:
			}
			next := sample()
			if next.revision != prev.revision || next.state != prev.state || next.details.Diagnosing != prev.details.Diagnosing ||
				bridgeChanged(prev.details.BridgeActivity, next.details.BridgeActivity) {
				a.interruptWait()
			}
			prev = next
			timer.Reset(next.interval())
		}
	}()
}

// Wake an idle poll on a state change, not each new stream on the same hop.
func bridgeChanged(a, b *torinstaller.BridgeActivity) bool {
	if a == nil || b == nil {
		return a != b
	}
	return a.Available != b.Available || a.Active != b.Active || a.SwitchedAt != b.SwitchedAt ||
		!slices.Equal(a.InUse, b.InUse) || !slices.Equal(a.Failures, b.Failures)
}

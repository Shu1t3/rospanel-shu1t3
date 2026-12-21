package nodeagent

import (
	"testing"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
	"github.com/Shu1t3/rospanel-shu1t3/scripts"
)

func TestTorMonitorRefresh(t *testing.T) {
	a := &Agent{}
	m := &a.torMonitor
	m.refresh = make(chan struct{}, 1)
	s := &torSample{state: "ready", details: nodeapi.TorDetails{BridgeActivity: &torinstaller.BridgeActivity{Available: true}, VerifiedAt: time.Now().Unix(), WebTunnelSupported: true}}
	m.latest.Store(s)
	a.refreshTor()
	a.refreshTor()
	if len(m.refresh) != 1 {
		t.Fatal("requests were not coalesced")
	}
	state, d, ack := m.read("command")
	if state == "ready" || ack != "" || d.VerifiedAt != 0 || d.BridgeActivity != nil || !d.WebTunnelSupported || s.details.VerifiedAt == 0 {
		t.Fatal("stale snapshot used or mutated")
	}
	m.latest.Store(&torSample{state: "running", revision: m.revision.Load()})
	if state, _, ack := m.read("command"); state != "running" || ack != "command" {
		t.Fatal("fresh state not acknowledged")
	}
}

func TestTorMonitorIntervals(t *testing.T) {
	for _, tc := range []struct {
		s    torSample
		want time.Duration
	}{
		{torSample{state: "absent"}, time.Minute},
		{torSample{state: "external"}, time.Minute},
		{torSample{state: "ready"}, 15 * time.Second},
		{torSample{state: "installing"}, 3 * time.Second},
		{torSample{state: "running", details: nodeapi.TorDetails{Diagnosing: true}}, 3 * time.Second},
	} {
		if tc.s.interval() != tc.want {
			t.Error(tc.s.state)
		}
	}
}

func TestBridgePollWake(t *testing.T) {
	a := torinstaller.BridgeActivity{Available: true, Active: 1, LastUsedAt: 1}
	b := a
	b.LastUsedAt++
	if bridgeChanged(&a, &b) {
		t.Fatal("unneeded poll")
	}
	b.InUse = []int{1}
	if !bridgeChanged(&a, &b) {
		t.Fatal("missed active stream")
	}
}

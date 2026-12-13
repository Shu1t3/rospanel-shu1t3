package core

import (
	"testing"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
)

func TestTorCommandScopeAndExpiry(t *testing.T) {
	var f torFleet
	for _, state := range []string{"external", "unsupported", "installing", "bogus", ""} {
		f.report(7, state, "", nil)
		if _, wake := f.status(7, true, ""); wake || f.command(7, true).ID != "" {
			t.Fatalf("accepted command for %q", state)
		}
	}
	f.report(7, "absent", "", nil)
	if _, wake := f.status(7, true, ""); !wake || f.command(8, true).ID != "" {
		t.Fatal("incorrect target")
	}
	n := f.nodes[7]
	n.deadline = time.Now().Add(-time.Second)
	f.nodes[7] = n
	if got, _ := f.status(7, false, ""); got.State != "failed" || f.command(7, true).ID != "" {
		t.Fatal("expired command delivered")
	}
	n.seen = time.Now().Add(-time.Hour)
	f.nodes[7] = n
	if got, wake := f.status(7, true, ""); got.State != "offline" || wake {
		t.Fatal("scheduled on offline node")
	}
}

func TestTorWebTunnelLifetime(t *testing.T) {
	var f torFleet
	details := &nodeapi.TorDetails{WebTunnelSupported: true, Mode: "webtunnel"}
	f.report(7, "ready", "", details)
	if status, wake := f.status(7, true, "one"); status.State != "pending" || !wake {
		t.Fatal("command not queued")
	}
	first := f.command(7, true)
	if first.Bridges != "one" || first.ID == "" || f.command(8, true).Bridges != "" {
		t.Fatal("wrong delivery")
	}
	f.expire(7, first.ID)
	if f.command(7, true).ID != "" || f.nodes[7].request.Bridges != "" {
		t.Fatal("retained or delivered expired credentials")
	}
	if status, _ := f.status(7, false, ""); status.State != "failed" {
		t.Fatal("expiry not reported")
	}
	_, _ = f.status(7, true, "two")
	f.expire(7, first.ID)
	f.report(7, "ready", first.ID, details)
	if next := f.command(7, true); next.ID == first.ID || next.Bridges != "two" {
		t.Fatal("stale expiration or acknowledgement dropped new command")
	}
	f.report(7, "ready", "", nil)
	if f.command(7, true).ID != "" || f.nodes[7].request.Bridges != "" {
		t.Fatal("downgrade retained credentials")
	}
	_, _ = f.status(7, true, "three")
	if f.command(7, true).ID != "" {
		t.Fatal("queued for old agent")
	}
}

func TestTorRejectUntrustedDetails(t *testing.T) {
	var f torFleet
	progress := 101
	f.report(1, "ready", "", &nodeapi.TorDetails{Mode: "untrusted", Bootstrap: &progress})
	status, _ := f.status(1, false, "")
	if status.Bootstrap != nil || status.Mode != "" {
		t.Fatal("untrusted details reflected")
	}
}

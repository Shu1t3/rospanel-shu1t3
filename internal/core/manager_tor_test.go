package core

import (
	"testing"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
	"github.com/Shu1t3/rospanel-shu1t3/scripts"
)

func TestTorCommandScopeAndExpiry(t *testing.T) {
	var f torFleet
	for _, state := range []string{"external", "unsupported", "installing", "bogus", ""} {
		f.report(7, state, "", nil)
		if _, wake := f.status(7, true, nodeapi.TorCommand{}); wake || f.command(7, true).ID != "" {
			t.Fatalf("accepted command for %q", state)
		}
	}
	f.report(7, "absent", "", nil)
	if _, wake := f.status(7, true, nodeapi.TorCommand{}); !wake || f.command(8, true).ID != "" {
		t.Fatal("incorrect target")
	}
	n := f.nodes[7]
	n.deadline = time.Now().Add(-time.Second)
	f.nodes[7] = n
	if got, _ := f.status(7, false, nodeapi.TorCommand{}); got.State != "failed" || f.command(7, true).ID != "" {
		t.Fatal("expired command delivered")
	}
	n.seen = time.Now().Add(-time.Hour)
	f.nodes[7] = n
	if got, wake := f.status(7, true, nodeapi.TorCommand{}); got.State != "offline" || wake {
		t.Fatal("scheduled on offline node")
	}
}

func TestTorWebTunnelLifetime(t *testing.T) {
	var f torFleet
	details := &nodeapi.TorDetails{WebTunnelSupported: true, Mode: "webtunnel"}
	f.report(7, "ready", "", details)
	if status, wake := f.status(7, true, nodeapi.TorCommand{Bridges: "one"}); status.State != "pending" || !wake {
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
	if status, _ := f.status(7, false, nodeapi.TorCommand{}); status.State != "failed" {
		t.Fatal("expiry not reported")
	}
	_, _ = f.status(7, true, nodeapi.TorCommand{Bridges: "two"})
	f.expire(7, first.ID)
	f.report(7, "ready", first.ID, details)
	if next := f.command(7, true); next.ID == first.ID || next.Bridges != "two" {
		t.Fatal("stale expiration or acknowledgement dropped new command")
	}
	f.report(7, "ready", "", nil)
	if f.command(7, true).ID != "" || f.nodes[7].request.Bridges != "" {
		t.Fatal("downgrade retained credentials")
	}
	_, _ = f.status(7, true, nodeapi.TorCommand{Bridges: "three"})
	if f.command(7, true).ID != "" {
		t.Fatal("queued for old agent")
	}
}

func TestTorRejectUntrustedDetails(t *testing.T) {
	var f torFleet
	progress := 101
	f.report(1, "ready", "", &nodeapi.TorDetails{Mode: "untrusted", Bootstrap: &progress})
	status, _ := f.status(1, false, nodeapi.TorCommand{})
	if status.Bootstrap != nil || status.Mode != "" {
		t.Fatal("untrusted details reflected")
	}
}

func TestTorMaintenanceRequiresCapability(t *testing.T) {
	var f torFleet
	details := &nodeapi.TorDetails{WebTunnelSupported: true, Mode: "webtunnel"}
	f.report(7, "running", "", details)
	for _, cmd := range []nodeapi.TorCommand{{Diagnose: true}, {ReplaceOnly: true, Bridges: "private"}} {
		if _, wake := f.status(7, true, cmd); wake || f.command(7, true).ID != "" {
			t.Fatal("old agent received maintenance")
		}
	}
	details.DiagnosticsSupported = true
	details.LockPID, details.LockPaused = 123, true
	f.report(7, "running", "", details)
	if s, wake := f.status(7, true, nodeapi.TorCommand{ReplaceOnly: true, Bridges: "private"}); wake || s.LockPID != 123 || !s.LockPaused {
		t.Fatal("ignored suspended installer")
	}
	if _, wake := f.status(7, true, nodeapi.TorCommand{Diagnose: true}); !wake {
		t.Fatal("lock prevented read-only check")
	}
	details.DiagnosticsSupported = false
	f.report(7, "running", "", details)
	if f.command(7, true).ID != "" {
		t.Fatal("maintenance survived downgrade")
	}
}

func TestTorDiagnosticReport(t *testing.T) {
	var f torFleet
	info := torinstaller.Diagnostics{CheckedAt: time.Now().Unix(), Exit: "ok", ExitIP: "8.8.8.8", LatencyMS: 42, AppArmor: "mountinfo", Bridges: []torinstaller.BridgeCheck{{State: "tls_timeout"}}}
	details := &nodeapi.TorDetails{DiagnosticsSupported: true, Diagnostics: &info}
	f.report(7, "ready", "", details)
	if s, _ := f.status(7, false, nodeapi.TorCommand{}); s.Diagnostics == nil || s.Diagnostics.ExitIP != info.ExitIP {
		t.Fatal("dropped valid report")
	}
	for _, bad := range []func(*torinstaller.Diagnostics){
		func(d *torinstaller.Diagnostics) { d.ExitIP = "127.0.0.1" },
		func(d *torinstaller.Diagnostics) { d.AppArmor = "journal secret" },
		func(d *torinstaller.Diagnostics) {
			d.Bridges = []torinstaller.BridgeCheck{{State: "https://bridge.invalid/private"}}
		},
		func(d *torinstaller.Diagnostics) { d.Bridges = make([]torinstaller.BridgeCheck, 17) },
	} {
		raw := info
		bad(&raw)
		details.Diagnostics = &raw
		f.report(7, "ready", "", details)
		if s, _ := f.status(7, false, nodeapi.TorCommand{}); s.Diagnostics != nil {
			t.Fatal("forwarded untrusted result")
		}
	}
}

func TestTorFleetStaleExit(t *testing.T) {
	var f torFleet
	expired := time.Now().Add(-torinstaller.VerificationTTL - time.Second).Unix()
	progress := 100
	for _, details := range []*nodeapi.TorDetails{
		{VerifiedAt: expired, Bootstrap: &progress},
		{DiagnosticsSupported: true, Diagnostics: &torinstaller.Diagnostics{CheckedAt: expired, Exit: "ok", ExitIP: "8.8.8.8", AppArmor: "clear"}, Bootstrap: &progress},
	} {
		f.report(7, "ready", "", details)
		if s, _ := f.status(7, false, nodeapi.TorCommand{}); s.State != "running" || s.Diagnostics != nil || s.Bootstrap != nil || s.VerifiedAt != 0 {
			t.Fatalf("stale: %+v", s)
		}
	}
	f.report(7, "ready", "", nil)
	if s, _ := f.status(7, false, nodeapi.TorCommand{}); s.State != "ready" {
		t.Fatal("legacy agent status lost")
	}
}

func TestTorBridgeActivityValidation(t *testing.T) {
	var f torFleet
	now := time.Now().Unix()
	a := &torinstaller.BridgeActivity{Available: true, Active: 2, LastUsedAt: now, InUse: []int{1, 2}, Failures: []torinstaller.BridgeFailure{{Bridge: 1, At: now, Reason: "failed"}}}
	d := &nodeapi.TorDetails{Mode: "webtunnel", SampledAt: now, BridgeActivity: a}
	f.report(7, "running", "", d)
	a.InUse[0] = 17
	a.Failures[0].Reason = "private"
	read := func() *torinstaller.BridgeActivity {
		s, _ := f.status(7, false, nodeapi.TorCommand{})
		return s.BridgeActivity
	}
	if b := read(); b == nil || b.InUse[0] != 1 || b.Failures[0].Reason != "failed" {
		t.Fatal("mutable snapshot")
	}
	for _, bad := range []torinstaller.BridgeActivity{
		{Active: 17, LastUsedAt: now}, {InUse: a.InUse}, {InUse: []int{1, 1}}, {Failures: a.Failures}, {Failures: make([]torinstaller.BridgeFailure, 21)}, {SwitchedAt: now}, {Active: 1, LastUsedAt: now + 600},
	} {
		bad.Available = true
		if checkedActivity(&bad) != nil {
			t.Fatal("invalid agent data")
		}
	}
	d.BridgeActivity = &torinstaller.BridgeActivity{Available: true}
	d.SampledAt -= 180
	f.report(7, "running", "", d)
	if read() != nil {
		t.Fatal("stale agent data")
	}
	d.Mode, d.SampledAt = "direct", now
	f.report(7, "running", "", d)
	if read() != nil {
		t.Fatal("direct mode")
	}
}

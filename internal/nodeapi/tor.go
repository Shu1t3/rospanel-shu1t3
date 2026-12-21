package nodeapi

import (
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/scripts"
)

// ReadTorStatus builds the same passive snapshot for a master and an agent.
func ReadTorStatus(i *torinstaller.Installer) (string, TorDetails) {
	s := i.Snapshot()
	d := TorDetails{SampledAt: time.Now().Unix()}
	if s.State == "unsupported" || s.State == "external" {
		return s.State, d
	}
	d.WebTunnelSupported, d.DiagnosticsSupported = true, true
	d.BridgeActivity = s.BridgeActivity
	d.Mode, d.VerifiedAt = s.Mode, s.VerifiedAt
	d.Diagnosing, d.Diagnostics = s.Diagnosing, s.Result
	d.LockPID, d.LockPaused = torinstaller.LockInfo()
	if s.Progress >= 0 {
		d.Bootstrap = &s.Progress
	}
	if d.Diagnostics != nil && d.Diagnostics.Bootstrap != nil && s.State != "ready" {
		d.Bootstrap = d.Diagnostics.Bootstrap
	}
	return s.State, d
}

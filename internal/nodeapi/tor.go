package nodeapi

import "github.com/Shu1t3/rospanel-shu1t3/scripts"

// ReadTorDetails builds the same passive snapshot for a master and an agent.
func ReadTorDetails(i *torinstaller.Installer, state string) TorDetails {
	if state == "unsupported" || state == "external" {
		return TorDetails{}
	}
	mode, progress := i.Details()
	d := TorDetails{Mode: mode, WebTunnelSupported: true, DiagnosticsSupported: true}
	d.Diagnosing, d.Diagnostics = i.DiagnosticStatus()
	d.LockPID, d.LockPaused = torinstaller.LockInfo()
	if progress >= 0 {
		d.Bootstrap = &progress
	}
	if d.Diagnostics != nil && d.Diagnostics.Bootstrap != nil && state != "ready" {
		d.Bootstrap = d.Diagnostics.Bootstrap
	}
	return d
}

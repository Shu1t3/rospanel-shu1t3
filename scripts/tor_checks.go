package torinstaller

import (
	"context"
	"time"
)

// StartDiagnostics runs only on explicit administrator request. A status poll
// must never contact bridge hosts or the Tor check service.
func (i *Installer) StartDiagnostics(ctx context.Context, done ...func()) {
	if hostStatus() != "managed" {
		return
	}
	i.startDiagnostics(ctx, Diagnose, servicePID, done...)
}

func (i *Installer) startDiagnostics(ctx context.Context, run func(context.Context) Diagnostics, probe func() string, done ...func()) {
	i.mu.Lock()
	if i.diagnosing || i.state == "installing" {
		i.mu.Unlock()
		return
	}
	i.diagnosing, i.result = true, nil
	if i.state == "ready" {
		i.state = "running"
	}
	i.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		before := probe()
		result := run(ctx)
		pid := probe()
		i.mu.Lock()
		i.diagnosing = false
		if ctx.Err() == nil && pid == before {
			result.CheckedAt = time.Now().Unix()
			i.result = &result
			i.pid, i.checked = pid, time.Now()
			switch {
			case pid == "" || pid == "0":
				i.state = "stopped"
			case result.Exit == "ok":
				i.state = "ready"
				i.verified = i.checked
			default:
				i.state = "running"
			}
		}
		i.mu.Unlock()
		for _, fn := range done {
			if fn != nil {
				fn()
			}
		}
	}()
}

// DiagnosticStatus returns an immutable snapshot. Do not retain observed exit IPs indefinitely.
func (i *Installer) DiagnosticStatus() (bool, *Diagnostics) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.diagnosticStatusLocked()
}

func (i *Installer) diagnosticStatusLocked() (bool, *Diagnostics) {
	if i.result != nil && time.Since(time.Unix(i.result.CheckedAt, 0)) >= VerificationTTL {
		i.result = nil
	}
	return i.diagnosing, i.result
}

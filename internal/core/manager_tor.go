package core

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
	"github.com/Shu1t3/rospanel-shu1t3/scripts"
	"github.com/google/uuid"
)

// Tor installation is a one-shot operator command, never part of a node's
// desired Xray config. A disconnected machine must not install packages later.
type torFleet struct {
	local torinstaller.Installer
	mu    sync.Mutex
	nodes map[int64]torNode
}

type TorStatus struct {
	State string `json:"state"`
	nodeapi.TorDetails
}

type torNode struct {
	status   TorStatus
	seen     time.Time
	request  nodeapi.TorCommand
	deadline time.Time
	sent     bool
}

func (f *torFleet) forget(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.nodes, id)
}

func (f *torFleet) report(id int64, state, ack string, details *nodeapi.TorDetails) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch state {
	case "unsupported", "absent", "external", "stopped", "running", "ready", "installing", "failed":
	default: // Older agents do not advertise installation support.
		delete(f.nodes, id)
		return
	}
	if f.nodes == nil {
		f.nodes = make(map[int64]torNode)
	}
	n := f.nodes[id]
	n.status = TorStatus{State: state}
	if details != nil {
		if details.SampledAt > 0 && details.SampledAt <= time.Now().Add(5*time.Minute).Unix() {
			n.status.SampledAt = details.SampledAt
		}
		if state == "ready" && details.VerifiedAt > 0 {
			n.status.VerifiedAt = details.VerifiedAt
		}
		if details.DiagnosticsSupported && state != "unsupported" && state != "external" {
			n.status.DiagnosticsSupported = true
			n.status.Diagnosing = details.Diagnosing
			n.status.Diagnostics = checkedDiagnostics(details.Diagnostics)
			if details.LockPID > 0 && details.LockPID <= 1<<22 {
				n.status.LockPID, n.status.LockPaused = details.LockPID, details.LockPaused
			}
		}
		n.status.WebTunnelSupported = details.WebTunnelSupported && state != "unsupported" && state != "external"
		if details.Mode == "direct" || details.Mode == "webtunnel" {
			n.status.Mode = details.Mode
		}
		if details.Mode == "webtunnel" && (state == "running" || state == "ready" || state == "failed") {
			n.status.BridgeActivity = checkedActivity(details.BridgeActivity)
		}
		if b := details.Bootstrap; b != nil && *b >= 0 && *b <= 100 {
			n.status.Bootstrap = b
		}
	}
	if ack == n.request.ID || state == "unsupported" || state == "external" ||
		((n.request.Diagnose || n.request.ReplaceOnly) && !n.status.DiagnosticsSupported) ||
		(n.request.Bridges != "" && !n.status.WebTunnelSupported) {
		n.request = nodeapi.TorCommand{}
	}
	n.seen = time.Now()
	f.nodes[id] = n
}

// TorClient returns the current state, optionally requesting install + start.
// The installer has its own time limit and outlives the short HTTP request.
func (m *Manager) TorClient(id int64, start bool, cmd nodeapi.TorCommand) (TorStatus, error) {
	if id == model.LocalNodeID {
		local := &m.tor.local

		if start {
			ctx := context.Background()
			switch {
			case cmd.Diagnose:
				local.StartDiagnostics(ctx)
			case cmd.ReplaceOnly:
				local.ReplaceBridges(ctx, cmd.Bridges)
			default:
				local.StartWithBridges(ctx, cmd.Bridges)
			}
		}
		state, details := nodeapi.ReadTorStatus(local)
		return TorStatus{State: state, TorDetails: details}, nil
	}
	node, err := m.store.GetNode(id)
	if err != nil {
		return TorStatus{}, err
	}
	if node == nil {
		return TorStatus{}, invalidCode("err.serverNotFound", "сервер не найден")
	}
	if !node.Enabled {
		return TorStatus{State: "offline"}, nil
	}
	status, wake := m.tor.status(id, start, cmd)
	if wake {
		m.nodes.wakeOne(id)
	}
	return status, nil
}

func (f *torFleet) status(id int64, start bool, cmd nodeapi.TorCommand) (TorStatus, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.nodes[id]
	if !ok {
		return TorStatus{State: "unknown"}, false
	}
	if time.Since(n.seen) >= time.Duration(model.NodeOnlineWindow)*time.Second {
		return TorStatus{State: "offline"}, false
	}
	status := n.status
	if time.Since(time.Unix(status.SampledAt, 0)) > 2*time.Minute || n.request.ID != "" {
		status.BridgeActivity = nil
	}
	if status.Diagnostics != nil && time.Since(time.Unix(status.Diagnostics.CheckedAt, 0)) >= torinstaller.VerificationTTL {
		status.Diagnostics = nil
		if status.State == "ready" {
			status.State = "running"
			status.Bootstrap = nil
		}
	}
	if status.VerifiedAt != 0 && (time.Since(time.Unix(status.VerifiedAt, 0)) >= torinstaller.VerificationTTL || status.VerifiedAt > time.Now().Add(5*time.Minute).Unix()) {
		status.State = "running"
		status.VerifiedAt = 0
		status.Bootstrap = nil
	}
	if n.request.ID != "" {
		if time.Now().Before(n.deadline) {
			status.Bootstrap, status.Diagnostics, status.BridgeActivity = nil, nil, nil
			status.State = "pending"
			return status, false
		}
		if !start {
			status.State = "failed"
			return status, false
		}
	}
	if start {
		if status.Diagnosing || (status.LockPID > 0 && !cmd.Diagnose) {
			return status, false
		}
		if (cmd.Diagnose || cmd.ReplaceOnly) && (!status.DiagnosticsSupported || status.Mode == "" || (cmd.ReplaceOnly && status.Mode != "webtunnel")) {
			status.State = "unsupported"
			return status, false
		}
		switch status.State {
		case "absent", "stopped", "running", "failed", "ready":
			if cmd.Bridges != "" && !status.WebTunnelSupported {
				status.State = "unsupported"
				return status, false
			}
			const ttl = 90 * time.Second
			key := uuid.NewString()
			cmd.ID = key
			n.deadline, n.sent = time.Now().Add(ttl), false
			cmd.ExpiresAt = n.deadline.Unix()
			n.request = cmd
			f.nodes[id] = n
			if cmd.Bridges != "" {
				// Drop secret URLs even if this node never polls again.
				time.AfterFunc(ttl, func() { f.expire(id, key) })
			}
			status.Bootstrap, status.Diagnostics, status.BridgeActivity = nil, nil, nil
			status.State = "pending"
			return status, true
		}
	}
	return status, false
}

func (f *torFleet) expire(id int64, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := f.nodes[id]; n.request.ID == key {
		// Keep the expired ID for the failed status, never a deliverable
		// direct install even if the clock changes.
		n.request.Bridges = ""
		n.deadline = time.Time{}
		f.nodes[id] = n
	}
}

// A lost response is retried on the next regular poll with the same ID.
// Only the first delivery should shorten a poll.
func (f *torFleet) command(id int64, deliver bool) nodeapi.TorCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.nodes[id]
	if n.request.ID == "" || time.Now().After(n.deadline) || (!deliver && n.sent) {
		return nodeapi.TorCommand{}
	}
	if deliver {
		n.sent = true
		f.nodes[id] = n
	}
	return n.request
}

func (m *Manager) NodeTorInstall(id int64) nodeapi.TorCommand { return m.tor.command(id, true) }

// Agents are untrusted. Never pass through arbitrary strings or a bridge URL.
func checkedDiagnostics(raw *torinstaller.Diagnostics) *torinstaller.Diagnostics {
	if raw == nil || len(raw.Bridges) > 16 || raw.CheckedAt <= 0 || raw.CheckedAt > time.Now().Add(5*time.Minute).Unix() {
		return nil
	}
	d := *raw
	if d.LatencyMS < 0 || d.LatencyMS > 60000 {
		return nil
	}
	switch d.Exit {
	case "ok":
		if !torinstaller.IsPublicTorIP(d.ExitIP) {
			return nil
		}
	case "failed", "stopped":
		d.ExitIP = ""
	default:
		return nil
	}
	switch d.AppArmor {
	case "exec", "mountinfo", "denied", "clear", "unknown":
	default:
		return nil
	}
	if b := d.Bootstrap; b != nil && (*b < 0 || *b > 100) {
		return nil
	}
	for _, b := range d.Bridges {
		if b.LatencyMS < 0 || b.LatencyMS > 60000 {
			return nil
		}
		switch b.State {
		case "ok", "dns", "tcp", "tls", "blocked", "timeout", "dns_timeout", "tcp_timeout", "tls_timeout":
		default:
			return nil
		}
	}
	return &d
}

func (m *Manager) RunBridgeMonitor(ctx context.Context) {
	m.tor.local.RunBridgeMonitor(ctx)
}

// Accept only ordinals, bounded timestamps and fixed failure codes from agents.
func checkedActivity(a *torinstaller.BridgeActivity) *torinstaller.BridgeActivity {
	if a == nil {
		return nil
	}
	if !a.Available {
		return &torinstaller.BridgeActivity{}
	}
	limit := time.Now().Add(5 * time.Minute).Unix()
	if a.Active < 0 || a.Active > 16 ||
		a.LastUsedAt < 0 || a.LastUsedAt > limit || (a.Active == 0) != (a.LastUsedAt == 0) ||
		a.SwitchedAt < 0 || a.SwitchedAt > a.LastUsedAt ||
		len(a.InUse) > 16 || len(a.Failures) > torinstaller.MaxBridgeFailures {
		return nil
	}
	prev := 0
	for _, n := range a.InUse {
		if n <= prev || n > 16 {
			return nil
		}
		prev = n
	}
	for _, f := range a.Failures {
		if f.Bridge < 1 || f.Bridge > 16 || f.At <= 0 || f.At > limit || (f.Reason != "failed" && f.Reason != "disconnected") {
			return nil
		}
	}
	b := *a
	b.InUse = slices.Clone(a.InUse)
	b.Failures = slices.Clone(a.Failures)
	return &b
}

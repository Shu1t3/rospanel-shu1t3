package core

import (
	"context"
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
		n.status.WebTunnelSupported = details.WebTunnelSupported && state != "unsupported" && state != "external"
		if details.Mode == "direct" || details.Mode == "webtunnel" {
			n.status.Mode = details.Mode
		}
		if b := details.Bootstrap; b != nil && *b >= 0 && *b <= 100 {
			n.status.Bootstrap = b
		}
	}
	if ack == n.request.ID || state == "unsupported" || state == "external" ||
		(n.request.Bridges != "" && !n.status.WebTunnelSupported) {
		n.request = nodeapi.TorCommand{}
	}
	n.seen = time.Now()
	f.nodes[id] = n
}

// TorClient returns the current state, optionally requesting install + start.
// The installer has its own time limit and outlives the short HTTP request.
func (m *Manager) TorClient(id int64, start bool, bridges string) (TorStatus, error) {
	if id == model.LocalNodeID {
		var status TorStatus
		if start {
			status.State = m.tor.local.StartWithBridges(context.Background(), bridges)
		} else {
			status.State = m.tor.local.Status()
		}
		status.WebTunnelSupported = status.State != "unsupported" && status.State != "external"
		mode, bootstrap := m.tor.local.Details()
		status.Mode = mode
		if bootstrap >= 0 {
			status.Bootstrap = &bootstrap
		}
		return status, nil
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
	status, wake := m.tor.status(id, start, bridges)
	if wake {
		m.nodes.wakeOne(id)
	}
	return status, nil
}

func (f *torFleet) status(id int64, start bool, bridges string) (TorStatus, bool) {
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
	if n.request.ID != "" {
		if time.Now().Before(n.deadline) {
			status.Bootstrap = nil
			status.State = "pending"
			return status, false
		}
		if !start {
			status.State = "failed"
			return status, false
		}
	}
	if start {
		switch status.State {
		case "absent", "stopped", "running", "failed", "ready":
			if bridges != "" && !status.WebTunnelSupported {
				status.State = "unsupported"
				return status, false
			}
			const ttl = 90 * time.Second
			key := uuid.NewString()
			n.request = nodeapi.TorCommand{ID: key, Bridges: bridges}
			n.deadline, n.sent = time.Now().Add(ttl), false
			f.nodes[id] = n
			if bridges != "" {
				// Drop secret URLs even if this node never polls again.
				time.AfterFunc(ttl, func() { f.expire(id, key) })
			}
			status.Bootstrap = nil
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

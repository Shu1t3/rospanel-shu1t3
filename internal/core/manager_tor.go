package core

import (
	"context"
	"sync"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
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

type torNode struct {
	state    string
	seen     time.Time
	request  string
	deadline time.Time
	sent     bool
}

func (f *torFleet) forget(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.nodes, id)
}

func (f *torFleet) report(id int64, state, ack string) {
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
	if ack == n.request || state == "unsupported" || state == "external" {
		n.request = ""
	}
	n.state, n.seen = state, time.Now()
	f.nodes[id] = n
}

// TorClient returns the current state, optionally requesting install + start.
// The installer has its own time limit and outlives the short HTTP request.
func (m *Manager) TorClient(id int64, start bool) (string, error) {
	if id == model.LocalNodeID {
		if start {
			return m.tor.local.Start(context.Background()), nil
		}
		return m.tor.local.Status(), nil
	}
	node, err := m.store.GetNode(id)
	if err != nil {
		return "", err
	}
	if node == nil {
		return "", invalidCode("err.serverNotFound", "сервер не найден")
	}
	if !node.Enabled {
		return "offline", nil
	}
	state, wake := m.tor.status(id, start)
	if wake {
		m.nodes.wakeOne(id)
	}
	return state, nil
}

func (f *torFleet) status(id int64, start bool) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.nodes[id]
	if !ok {
		return "unknown", false
	}
	if time.Since(n.seen) >= time.Duration(model.NodeOnlineWindow)*time.Second {
		return "offline", false
	}
	if n.request != "" {
		if time.Now().Before(n.deadline) {
			return "pending", false
		}
		if !start {
			return "failed", false
		}
	}
	if start {
		switch n.state {
		case "absent", "stopped", "running", "failed", "ready":
			n.request, n.deadline, n.sent = uuid.NewString(), time.Now().Add(90*time.Second), false
			f.nodes[id] = n
			return "pending", true
		}
	}
	return n.state, false
}

// A lost response is retried on the next regular poll with the same ID.
// Only the first delivery should shorten a poll.
func (f *torFleet) command(id int64, deliver bool) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.nodes[id]
	if n.request == "" || time.Now().After(n.deadline) || (!deliver && n.sent) {
		return ""
	}
	if deliver {
		n.sent = true
		f.nodes[id] = n
	}
	return n.request
}

func (m *Manager) NodeTorInstall(id int64) string { return m.tor.command(id, true) }

package nodeagent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
	"github.com/google/uuid"
)

func TestTorCommandExpiryAndRestart(t *testing.T) {
	id := uuid.NewString()
	const bridge = "webtunnel 192.0.2.1:443 url=https://example.invalid/private"
	for name, resp := range map[string]nodeapi.SyncResponse{
		"direct":      {TorInstall: id},
		"WebTunnel":   {TorWebTunnel: &nodeapi.TorCommand{ID: id, Bridges: bridge}},
		"diagnostics": {TorMaintenance: &nodeapi.TorCommand{ID: id, Diagnose: true}},
		"replacement": {TorMaintenance: &nodeapi.TorCommand{ID: id, ReplaceOnly: true, Bridges: bridge}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			a := &Agent{dataDir: dir}
			resp.TorExpiresAt = time.Now().Unix()
			if _, ok := a.acceptTorCommand(&resp); ok || a.torAck != "" {
				t.Fatal("agent accepted expired command")
			}
			if _, err := os.Stat(filepath.Join(dir, torAckFile)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("expired command wrote state", err)
			}
			resp.TorExpiresAt = time.Now().Add(time.Minute).Unix()
			cmd, ok := a.acceptTorCommand(&resp)
			if !ok || cmd.ID != id || a.torAck != id {
				t.Fatal("valid command rejected")
			}
			if _, ok := a.acceptTorCommand(&resp); ok {
				t.Fatal("accepted duplicate")
			}
			b, err := os.ReadFile(filepath.Join(dir, torAckFile))
			if err != nil || string(b) != id {
				t.Fatal("acknowledgment contains more than the UUID", err)
			}
			restarted := &Agent{dataDir: dir, torAck: loadTorAck(dir)}
			if _, ok := restarted.acceptTorCommand(&resp); ok || restarted.torAck != id {
				t.Fatal("duplicate after restart")
			}
			// A master predating tor_expires_at also uses UUIDs and may deliver
			// another operator command after receiving this acknowledgment.
			next := uuid.NewString()
			if _, ok := restarted.acceptTorCommand(&nodeapi.SyncResponse{TorInstall: next}); !ok || loadTorAck(dir) != next {
				t.Fatal("legacy master command rejected")
			}
		})
	}
}

func TestTorCommandRejectsUnsafeDelivery(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{dataDir: dir}
	id := uuid.NewString()
	for _, resp := range []nodeapi.SyncResponse{
		{TorInstall: "https://private.invalid/token"},
		{TorMaintenance: &nodeapi.TorCommand{ID: id}},
		{TorMaintenance: &nodeapi.TorCommand{ID: id, Diagnose: true, Bridges: "private"}},
		{TorMaintenance: &nodeapi.TorCommand{ID: id, ReplaceOnly: true}},
		{TorWebTunnel: &nodeapi.TorCommand{ID: id}},
		{TorInstall: id, TorMaintenance: &nodeapi.TorCommand{ID: id, Diagnose: true}},
	} {
		if _, ok := a.acceptTorCommand(&resp); ok || a.torAck != "" {
			t.Fatal("malformed command accepted")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, torAckFile), []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", dir, filepath.Join(dir, "missing")} {
		bad := &Agent{dataDir: path}
		if _, ok := bad.acceptTorCommand(&nodeapi.SyncResponse{TorInstall: id}); ok || bad.torAck != "" {
			t.Fatal("command accepted without safe storage")
		}
	}
}

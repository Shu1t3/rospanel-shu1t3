package nodeagent

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
	"github.com/google/uuid"
)

const torAckFile = "tor-ack"

// Only the request UUID belongs on disk. A secret bridge or a command
// payload must never be restored and run after a restart.
func readTorAck(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("missing node data directory")
	}
	b, err := os.ReadFile(filepath.Join(dir, torAckFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if len(b) != 36 || uuid.Validate(string(b)) != nil {
		return "", fmt.Errorf("invalid %s", torAckFile)
	}
	return string(b), nil
}

func loadTorAck(dir string) string {
	id, err := readTorAck(dir)
	if err != nil {
		slog.Warn("node: cannot reload Tor acknowledgment", "err", err)
	}
	return id
}

func saveTorAck(dir, id string) error {
	f, err := os.CreateTemp(dir, ".tor-ack-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(id); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, torAckFile))
}

// The panel retries a single outstanding request until acknowledged. Record
// acceptance before side effects: a crash may require an operator retry with
// a new ID, but cannot repeat an install when the acknowledgment was lost.
func (a *Agent) acceptTorCommand(resp *nodeapi.SyncResponse) (nodeapi.TorCommand, bool) {
	var cmd nodeapi.TorCommand
	switch {
	case resp.TorMaintenance != nil:
		cmd = *resp.TorMaintenance
		if cmd.Diagnose == cmd.ReplaceOnly || cmd.ReplaceOnly != (cmd.Bridges != "") || resp.TorWebTunnel != nil || resp.TorInstall != "" {
			return cmd, false
		}
	case resp.TorWebTunnel != nil:
		cmd = *resp.TorWebTunnel
		if cmd.Bridges == "" || cmd.Diagnose || cmd.ReplaceOnly || resp.TorInstall != "" {
			return cmd, false
		}
	default:
		cmd.ID = resp.TorInstall
	}
	if cmd.ID == "" || cmd.ID == a.torAck || len(cmd.ID) != 36 || uuid.Validate(cmd.ID) != nil {
		return cmd, false
	}
	expired := func() bool { return resp.TorExpiresAt != 0 && time.Now().Unix() >= resp.TorExpiresAt }
	if expired() {
		return cmd, false
	}
	last, err := readTorAck(a.dataDir)
	if err != nil {
		slog.Warn("node: refusing Tor command without readable acknowledgment", "err", err)
		return cmd, false
	}
	if last == cmd.ID {
		a.torAck = last
		return cmd, false
	}
	if err := saveTorAck(a.dataDir, cmd.ID); err != nil {
		slog.Warn("node: refusing Tor command without durable acknowledgment", "err", err)
		return cmd, false
	}
	a.torAck = cmd.ID
	return cmd, !expired()
}

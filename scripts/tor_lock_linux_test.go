package torinstaller

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestTorLockStoppedBash(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("requires util-linux flock")
	}
	for _, mode := range []string{"legacy", "hint"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			path := filepath.Join(t.TempDir(), "tor.lock")
			cmd := exec.CommandContext(ctx, "bash", "-ec", `
				exec 9>>"$1"
				flock -n 9
				if [[ $2 == hint ]]; then printf '%s\n' "$BASHPID" >"$1"; fi
				kill -STOP "$BASHPID"
			`, "test-tor", path, mode)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				_ = cmd.Wait()
				if pid, paused := lockInfo(path); pid != 0 || paused {
					t.Fatal("stale lock retained")
				}
			}()
			for ctx.Err() == nil {
				time.Sleep(20 * time.Millisecond)
				if pid, paused := lockInfo(path); pid == cmd.Process.Pid && paused {
					return
				}
			}
			t.Fatal("did not find the suspended installer")
		})
	}
}

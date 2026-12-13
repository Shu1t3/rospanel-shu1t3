// Package torinstaller runs RosPanel's optional local Tor setup.
package torinstaller

import (
	"context"
	_ "embed"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed install-tor.sh
var script string

// ManualCommand works without a published script or access to the panel.
// A host running the Docker image may have no rospanel binary of its own.
func ManualCommand(state string) string {
	switch state {
	case "unsupported", "unknown", "offline":
		return "sudo bash -s <<'ROSPANEL_TOR'\n" + script + "ROSPANEL_TOR"
	default:
		return "sudo /usr/local/bin/rospanel tor install"
	}
}

// InstallCLI runs the same trusted script directly from a root terminal.
func InstallCLI() error {
	cmd := exec.Command("/bin/bash", "-s")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(script), os.Stdout, os.Stderr
	return cmd.Run()
}

// Installer belongs to one host. Its zero value is ready for use.
type Installer struct {
	mu      sync.Mutex
	state   string
	pid     string
	checked time.Time
}

// The default Debian unit's PID file may be unreadable inside the node sandbox.
func servicePID() string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "-p", "MainPID", "--value", "tor@default.service").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func hostStatus() string {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return "unsupported"
	}
	for _, path := range []string{"/run/systemd/system", "/usr/bin/systemd-run", "/usr/bin/apt-get", "/usr/bin/systemctl", "/bin/bash"} {
		if _, err := os.Stat(path); err != nil {
			return "unsupported"
		}
	}
	return configStatus("/etc/tor/torrc")
}

func configStatus(path string) string {
	stat, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "absent"
	}
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > 4096 {
		return "external"
	}
	cfg, err := os.ReadFile(path)
	// Compare with the exact here-document the installer writes.
	_, rest, _ := strings.Cut(script, "cat <<'TOR'\n")
	want, _, ok := strings.Cut(rest, "\nTOR\n")
	if err != nil || !ok || string(cfg) != want+"\n" {
		return "external"
	}
	return "managed"
}

// Status only inspects local state. A restart invalidates the last successful
// exit check. Never contact check.torproject.org on an ordinary agent sync.
func (i *Installer) Status() string {
	return i.status(hostStatus(), servicePID)
}

func (i *Installer) status(host string, probe func() string) string {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.state == "installing" {
		return i.state
	}
	if host != "managed" {
		if host == "absent" && i.state == "failed" {
			return "failed"
		}
		i.state, i.pid, i.checked = "", "", time.Time{}
		return host
	}
	if time.Since(i.checked) >= 15*time.Second {
		pid := probe()
		if pid != i.pid || i.state == "" || pid == "" {
			i.state = "running"
			if pid == "" || pid == "0" {
				i.state = "stopped"
			}
		}
		i.pid, i.checked = pid, time.Now()
	}
	return i.state
}

// Start schedules a single operator-requested installation or recheck. ctx
// should be the service lifetime, independent of the requesting HTTP client.
func (i *Installer) Start(ctx context.Context, onDone ...func()) string {
	return i.start(ctx, hostStatus(), install, servicePID, onDone...)
}

func (i *Installer) start(ctx context.Context, host string, run func(context.Context) error, probe func() string, onDone ...func()) string {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.state == "installing" {
		return i.state
	}
	if host == "unsupported" || host == "external" {
		return host
	}
	i.state = "installing"
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 11*time.Minute)
		defer cancel()
		err := run(ctx)
		pid := probe()
		state := "ready"
		if err != nil || pid == "" || pid == "0" {
			state = "failed"
			slog.Warn("Tor client setup failed", "err", err)
		}
		i.mu.Lock()
		i.state, i.pid, i.checked = state, pid, time.Now()
		i.mu.Unlock()
		for _, done := range onDone {
			if done != nil {
				done()
			}
		}
	}()
	return "installing"
}

// RosPanel's own service has ProtectSystem=strict. Use a named, time-limited
// transient unit so apt can write without changing the panel's sandbox.
// No user input, environment or shell arguments come from the API.
func install(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--unit=rospanel-install-tor.service",
		"--pipe", "--wait", "--collect", "--property=RuntimeMaxSec=600", "--setenv=DEBIAN_FRONTEND=noninteractive",
		"/bin/bash", "-s")
	cmd.Stdin = strings.NewReader(script)
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

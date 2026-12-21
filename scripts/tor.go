// Package torinstaller runs RosPanel's optional local Tor setup.
package torinstaller

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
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

// ManualWebTunnelCommand never contains credentials or bridge addresses.
func ManualWebTunnelCommand(state string) string {
	switch state {
	case "unsupported", "unknown", "offline":
		return "sudo bash -s -- --webtunnel-tty <<'ROSPANEL_TOR'\n" + script + "ROSPANEL_TOR"
	default:
		return "sudo /usr/local/bin/rospanel tor install --webtunnel"
	}
}

// RunCLI uses the controlling terminal when prompting. Piped bridge lists
// go only to stdin and are never expanded as shell source.
func RunCLI(params []string) error {
	args := []string{"-c", script, "rospanel-tor"}
	switch {
	case len(params) == 1 && params[0] == "watch-bridges":
		bridgeHelper()
		return nil
	case len(params) == 1 && params[0] == "check":
		args = append(args, "--check")
	case len(params) == 1 && params[0] == "install":
		// No arguments means preserve the current transport.
	case len(params) == 2 && params[0] == "install" && (params[1] == "--webtunnel" || params[1] == "--replace-bridges"):
		info, err := os.Stdin.Stat()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeCharDevice != 0 {
			args = append(args, params[1]+"-tty")
		} else {
			args = append(args, params[1])
		}
	default:
		return errors.New("usage: rospanel tor check | rospanel tor install [--webtunnel | --replace-bridges]")
	}
	cmd := exec.Command("/bin/bash", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// Installer belongs to one host. Its zero value is ready for use.
type Installer struct {
	bridges    bridgeMonitor
	mu         sync.Mutex
	state      string
	pid        string
	checked    time.Time
	verified   time.Time
	started    time.Time
	progressAt time.Time
	progress   int
	diagnosing bool
	result     *Diagnostics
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
	host, _, _ := hostConfig()
	return host
}

func hostConfig() (string, string, []byte) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return "unsupported", "", nil
	}
	for _, path := range []string{"/run/systemd/system", "/usr/bin/systemd-run", "/usr/bin/apt-get", "/usr/bin/systemctl", "/bin/bash"} {
		if _, err := os.Stat(path); err != nil {
			return "unsupported", "", nil
		}
	}
	return readConfig("/etc/tor/torrc")
}

func configStatus(path string) string {
	state, _ := inspectConfig(path)
	return state
}

func inspectConfig(path string) (string, string) {
	state, mode, _ := readConfig(path)
	return state, mode
}

// readConfig returns configuration bytes only for a managed WebTunnel profile.
func readConfig(path string) (string, string, []byte) {
	stat, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "absent", "", nil
	}
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > 34000 {
		return "external", "", nil
	}
	cfg, err := os.ReadFile(path)
	if err == nil && webTunnelConfig(string(cfg)) {
		return "managed", "webtunnel", cfg
	}
	// Compare with the exact here-document the installer writes.
	_, rest, _ := strings.Cut(script, "cat <<'TOR'\n")
	want, _, ok := strings.Cut(rest, "\nTOR\n")
	if err != nil || !ok || string(cfg) != want+"\n" {
		return "external", "", nil
	}
	return "managed", "direct", nil
}

// VerificationTTL bounds how long a successful exit check can indicate readiness.
const VerificationTTL = 10 * time.Minute

// Snapshot reads torrc once. Passive polling never contacts a bridge or exit service.
type Snapshot struct {
	BridgeActivity *BridgeActivity
	State, Mode    string
	Progress       int
	Diagnosing     bool
	Result         *Diagnostics
	VerifiedAt     int64
}

func (i *Installer) Snapshot() Snapshot {
	host, mode, cfg := hostConfig()
	i.mu.Lock()
	defer i.mu.Unlock()
	state := i.statusLocked(host, servicePID)
	busy, result := i.diagnosticStatusLocked()
	snap := Snapshot{State: state, Mode: mode, Progress: i.progressLocked(), Diagnosing: busy, Result: result}
	if state == "ready" {
		snap.VerifiedAt = i.verified.Unix()
	}
	if cfg != nil && (state == "running" || state == "ready" || state == "failed") {
		snap.BridgeActivity = i.bridges.snapshot(cfg)
	}
	return snap
}

func (i *Installer) status(host string, probe func() string) string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.statusLocked(host, probe)
}

func (i *Installer) statusLocked(host string, probe func() string) string {
	if i.state == "ready" && time.Since(i.verified) >= VerificationTTL {
		i.state = "running"
		i.result = nil
	}
	if i.state == "installing" {
		return i.state
	}
	if host != "managed" {
		if host == "absent" && i.state == "failed" {
			return "failed"
		}
		i.state, i.pid, i.checked, i.result = "", "", time.Time{}, nil
		return host
	}
	if time.Since(i.checked) >= 15*time.Second {
		pid := probe()
		if pid != i.pid || i.state == "" || pid == "" {
			i.result = nil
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
	return i.StartWithBridges(ctx, "", onDone...)
}

func (i *Installer) StartWithBridges(ctx context.Context, bridges string, onDone ...func()) string {
	return i.setup(ctx, bridges, false, onDone...)
}

// ReplaceBridges never upgrades packages or converts direct Tor to WebTunnel.
func (i *Installer) ReplaceBridges(ctx context.Context, bridges string, onDone ...func()) string {
	if bridges == "" {
		return "failed"
	}
	return i.setup(ctx, bridges, true, onDone...)
}

func (i *Installer) setup(ctx context.Context, bridges string, replace bool, onDone ...func()) string {
	if bridges != "" {
		canonical, err := ParseBridges(bridges)
		if err != nil {
			return "failed"
		}
		bridges = canonical
	}
	return i.start(ctx, hostStatus(), func(ctx context.Context) error { return install(ctx, bridges, replace) }, servicePID, onDone...)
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
	if i.diagnosing {
		return i.state
	}
	i.result = nil
	i.state = "installing"
	i.started = time.Now()
	i.progressAt = time.Time{}
	i.progress = -1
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
		if state == "ready" {
			i.verified = i.checked
		}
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
// Bridge data travels through stdin, separate from the fixed bash program.
func install(ctx context.Context, bridges string, replace bool) error {
	args := []string{"--unit=rospanel-install-tor.service",
		"--pipe", "--wait", "--collect", "--property=RuntimeMaxSec=600", "--setenv=DEBIAN_FRONTEND=noninteractive"}
	cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", append(args, installerArgs(bridges != "", replace)...)...)
	cmd.Stdin = io.MultiReader(strings.NewReader(script), strings.NewReader("\x00"), strings.NewReader(bridges))
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

// Passing the installer itself in argv lets systemd expand shell variables.
// Read exactly the trusted prefix from the pipe as code. The remaining bytes
// are consumed as data by read_bridges, never as part of the program.
func installerArgs(webTunnel, replace bool) []string {
	program := `IFS= read -r -d '' installer && exec /bin/bash -c "$installer" rospanel-tor`
	if replace {
		program += " --replace-bridges"
	} else if webTunnel {
		program += " --webtunnel"
	}
	return []string{"/bin/bash", "-c", program}
}

// progressLocked reports bootstrap only for the current setup attempt.
func (i *Installer) progressLocked() int {
	switch i.state {
	case "ready":
		return 100
	case "installing":
		if time.Since(i.progressAt) >= 3*time.Second {
			i.progress = bootstrap(i.started)
			i.progressAt = time.Now()
		}
		return i.progress
	case "failed":
		if !i.progressAt.IsZero() {
			return i.progress
		}
		return -1
	default:
		return -1
	}
}

func bootstrap(start time.Time) int {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	id, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "-p", "InvocationID", "--value", "tor@default.service").Output()
	invocation := strings.TrimSpace(string(id))
	if err != nil || len(invocation) != 32 {
		return -1
	}
	out, err := exec.CommandContext(ctx, "/usr/bin/journalctl", "--no-pager", "-b", "-o", "cat", "-n", "1", "--since=@"+strconv.FormatInt(start.Unix(), 10), "--grep=Bootstrapped [0-9]+%", "_SYSTEMD_INVOCATION_ID="+invocation).Output()
	if err != nil {
		return -1
	}
	return parseProgress(string(out))
}

func parseProgress(log string) int {
	_, rest, ok := strings.Cut(log, "Bootstrapped ")
	if !ok {
		return -1
	}
	value, _, ok := strings.Cut(rest, "%")
	n, err := strconv.Atoi(value)
	if !ok || err != nil || n < 0 || n > 100 {
		return -1
	}
	return n
}

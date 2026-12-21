package torinstaller

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestManagedConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "torrc")
	if got := configStatus(path); got != "absent" {
		t.Fatal(got)
	}
	cfg, err := exec.Command("/bin/bash", "-c", "source ./install-tor.sh; client_config").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, cfg, 0644); err != nil {
		t.Fatal(err)
	}
	if got := configStatus(path); got != "managed" {
		t.Fatal(got)
	}
	if err = os.WriteFile(path, append(cfg, []byte("ORPort 9999\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	if got := configStatus(path); got != "external" {
		t.Fatal(got)
	}
}

func TestInstaller(t *testing.T) {
	var i Installer
	var count atomic.Int32
	release, done := make(chan struct{}), make(chan struct{})
	run := func(ctx context.Context) error {
		count.Add(1)
		if _, ok := ctx.Deadline(); !ok {
			t.Error("unbounded install")
		}
		<-release
		return nil
	}
	pid := func() string { return "123" }
	ctx := t.Context()
	for _, host := range []string{"external", "unsupported"} {
		if got := i.start(ctx, host, run, pid); got != host {
			t.Fatal(got)
		}
	}
	if got := i.start(ctx, "absent", run, pid, func() { close(done) }); got != "installing" {
		t.Fatal(got)
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if got := i.start(ctx, "absent", run, pid); got != "installing" {
				t.Error(got)
			}
			if got := i.status("managed", nil); got != "installing" {
				t.Error(got)
			}
		})
	}
	wg.Wait()
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("missing completion")
	}
	if count.Load() != 1 {
		t.Fatal("duplicate install")
	}
	if got := i.status("managed", nil); got != "ready" {
		t.Fatal(got)
	}
	for _, tc := range []struct{ pid, want string }{{"123", "ready"}, {"456", "running"}, {"0", "stopped"}, {"789", "running"}} {
		i.checked = time.Time{}
		if got := i.status("managed", func() string { return tc.pid }); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}

func TestFailedInstall(t *testing.T) {
	var i Installer
	done := make(chan struct{})
	i.start(t.Context(), "absent", func(context.Context) error { return errors.New("apt") }, func() string { return "0" }, func() { close(done) })
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("missing completion")
	}
	if got := i.status("absent", nil); got != "failed" {
		t.Fatal(got)
	}
}

func TestManualCommand(t *testing.T) {
	if got := ManualCommand("failed"); got != "sudo /usr/local/bin/rospanel tor install" {
		t.Fatal(got)
	}
	for _, state := range []string{"offline", "unknown", "unsupported"} {
		// Capture the here-document exactly as a shell would hand it to sudo.
		c := exec.Command("bash", "-c", "sudo() { cat; }\n"+ManualCommand(state))
		b, err := c.Output()
		if err != nil || string(b) != script || !strings.Contains(string(b), "127.0.0.1:9050") {
			t.Fatalf("%s: wrong fallback script (%v)", state, err)
		}
	}
}

func TestTorDiagnosticLifetime(t *testing.T) {
	var i Installer
	pid := func() string { return "17" }
	if i.status("managed", pid) != "running" {
		t.Fatal("missing service")
	}
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	run := func(ctx context.Context) Diagnostics {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("unbounded check")
		}
		close(started)
		<-release
		return Diagnostics{Exit: "ok", ExitIP: "8.8.8.8", LatencyMS: 42}
	}
	i.startDiagnostics(t.Context(), run, pid, func() { close(done) })
	<-started
	i.startDiagnostics(t.Context(), run, pid)
	if busy, d := i.DiagnosticStatus(); !busy || d != nil {
		t.Fatal("missing in-progress state")
	}
	if state := i.start(t.Context(), "managed", func(context.Context) error { t.Error("concurrent install"); return nil }, pid); state != "running" {
		t.Fatal(state)
	}
	close(release)
	<-done
	if busy, d := i.DiagnosticStatus(); busy || d == nil || d.CheckedAt == 0 || d.LatencyMS != 42 || i.status("managed", pid) != "ready" {
		t.Fatal("missing result")
	}
	i.checked = time.Time{}
	i.status("managed", func() string { return "18" })
	if _, d := i.DiagnosticStatus(); d != nil {
		t.Fatal("old exit after restart")
	}
}

func TestTorExitVerificationExpiresDespiteFreshPID(t *testing.T) {
	for _, diagnosed := range []bool{false, true} {
		i := Installer{state: "ready", checked: time.Now(), pid: "17", verified: time.Now().Add(-VerificationTTL)}
		if diagnosed {
			i.result = &Diagnostics{CheckedAt: i.verified.Unix(), Exit: "ok"}
		}
		if got := i.status("managed", nil); got != "running" {
			t.Fatalf("expired ready state: %s", got)
		}
		if _, result := i.DiagnosticStatus(); result != nil {
			t.Fatal("expired exit retained")
		}
	}
}

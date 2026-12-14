package torinstaller

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const sampleBridge = "webtunnel [2001:db8::1]:443 0123456789ABCDEF0123456789ABCDEF01234567 url=https://example.com/secret ver=0.0.7"

func TestWebTunnelInput(t *testing.T) {
	second := strings.Replace(strings.TrimSuffix(sampleBridge, " ver=0.0.7"), "[2001:db8::1]", "192.0.2.1", 1)
	got, err := ParseBridges("  Bridge " + sampleBridge + "\r\n\n" + second + "\n")
	if err != nil || got != sampleBridge+"\n"+second {
		t.Fatal("normalization")
	}
	for _, bad := range []string{"", "Bridge", "\x00", sampleBridge + "\nORPort 80", sampleBridge + "\rLog notice stdout", sampleBridge + " extra", strings.Repeat(sampleBridge+"\n", 17), strings.Repeat(" ", 32769) + sampleBridge} {
		if _, err := ParseBridges(bad); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid input or secret in diagnostic")
		}
	}
	for from, replacements := range map[string][]string{
		"[2001:db8::1]:443": {"[zz::1]:80", "[::1%lo]:443", "256.0.0.0:443", "example.com:443", "192.0.2.1:0"},
		"example.com":       {"example.local", "example.internal", "home.arpa", "a.localhost", "example.com:65536", "example.com:0", "user@example.com", "127.0.0.1", "bad-.com"},
		"secret":            {"secret;id", "$(id)", "secret#fragment", "secret\\", "secret\x00", strings.Repeat("x", 2048)},
		"https":             {"http", "file"},
		"ver=0.0.7":         {"ver=x", "exec=/bin/sh"},
		"0123":              {"XYZ", ""},
	} {
		for _, to := range replacements {
			if _, err := ParseBridges(strings.Replace(sampleBridge, from, to, 1)); err == nil {
				t.Errorf("accepted invalid %s", from)
			}
		}
	}
	var i Installer
	if got := i.StartWithBridges(t.Context(), "bad"); got != "failed" {
		t.Fatal(got)
	}
}

func TestWebTunnelManaged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "torrc")
	for _, bin := range []string{"webtunnel-client", "lyrebird"} {
		cmd := exec.Command("bash", "-c", `source ./install-tor.sh; web_config "$1" "$2"`, "fixture", "/usr/bin/"+bin, "Bridge "+sampleBridge)
		cfg, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, cfg, 0600); err != nil {
			t.Fatal(err)
		}
		if state, mode := inspectConfig(path); state != "managed" || mode != "webtunnel" {
			t.Fatalf("status %s mode %s", state, mode)
		}
		for _, bad := range []string{string(cfg) + "ORPort 1\n", strings.Replace(string(cfg), bin, "other", 1), strings.Replace(string(cfg), "127.0.0.1", "0.0.0.0", 1)} {
			if webTunnelConfig(bad) {
				t.Fatal("external config recognized")
			}
		}
	}
}

func TestWebTunnelManualAndPipe(t *testing.T) {
	if !strings.Contains(script, "install_webtunnel_package()") {
		t.Fatal("package helper missing")
	}
	if ManualWebTunnelCommand("failed") != "sudo /usr/local/bin/rospanel tor install --webtunnel" {
		t.Fatal("missing CLI")
	}
	cmd := exec.Command("bash", "-c", `sudo() { [[ "$*" == "bash -s -- --webtunnel-tty" ]] && cat; }
`+ManualWebTunnelCommand("unsupported"))
	if out, err := cmd.Output(); err != nil || string(out) != script {
		t.Fatal("missing standalone installer")
	}
	// Exercise the exact program/data boundary without running privileged code.
	args := installerArgs(true, false)
	for _, raw := range []string{sampleBridge, strings.Repeat(sampleBridge+"\n", 16), "\nexit 87\n"} {
		probe := `[[ $1 == --webtunnel ]] || exit 1; cat; exit 0` + "\n"
		probe += strings.Repeat(" ", len(script)-len(probe))
		cmd = exec.Command(args[0], args[1:]...)
		cmd.Stdin = strings.NewReader(probe + "\x00" + raw)
		if out, err := cmd.Output(); err != nil || string(out) != raw {
			t.Fatalf("stdin boundary: %v", err)
		}
	}
}

func TestTorReplaceBridgesPipe(t *testing.T) {
	args := installerArgs(true, true)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin = strings.NewReader(`[[ $1 == --replace-bridges && $# == 1 ]] || exit 1; cat` + "\x00" + sampleBridge)
	if data, err := cmd.Output(); err != nil || string(data) != sampleBridge {
		t.Fatal("replacement must pass only the new list on stdin")
	}
	var i Installer
	if state := i.ReplaceBridges(t.Context(), ""); state != "failed" {
		t.Fatal("empty replacement")
	}
}

func TestTorProgress(t *testing.T) {
	for log, want := range map[string]int{"Bootstrapped 0% (starting)": 0, "Tor: Bootstrapped 75% (enough_dirinfo)": 75, "Bootstrapped 100% (done)": 100, "Bootstrap": -1, "Bootstrapped 101%": -1, "Bootstrapped 1": -1} {
		if got := parseProgress(log); got != want {
			t.Errorf("%q got %d", log, got)
		}
	}
	for _, args := range [][]string{nil, {"install", "--unknown"}, {"check", "--webtunnel"}, {"install", "--webtunnel", "bridge"}} {
		if err := RunCLI(args); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
			t.Fatal("unexpected CLI arguments accepted")
		}
	}
}

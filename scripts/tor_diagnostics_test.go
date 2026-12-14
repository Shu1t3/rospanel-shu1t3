package torinstaller

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

func TestVerifiedTorExit(t *testing.T) {
	for input, want := range map[string]string{
		`{"IP":"8.8.8.8","IsTor":true}`:                             "8.8.8.8",
		`{"IP":"2606:4700:4700::1111","IsTor":true}`:                "2606:4700:4700::1111",
		`{"IP":"8.8.8.8","IsTor":false}`:                            "",
		`{"IP":"8.8.8.8","IsTor":true}bad`:                          "",
		`{"IP":"127.0.0.1","IsTor":true}`:                           "",
		`{"IP":"bridge.example","IsTor":true}`:                      "",
		`{"IP":"8.8.8.8","IsTor":true}` + strings.Repeat(" ", 4096): "",
	} {
		if got := verifiedExit(strings.NewReader(input)); got != want {
			t.Errorf("exit %q, want %q", got, want)
		}
	}
}

func TestTorListener(t *testing.T) {
	line := `LISTEN 0 4096 127.0.0.1:9050 0.0.0.0:* users:(("tor",pid=1234,fd=5))`
	if !torListener(line+"\n", "1234") || torListener(line, "123") {
		t.Fatal("pid mismatch")
	}
	for _, bad := range []string{"", line + "\n" + line, strings.Replace(line, "127.0.0.1", "0.0.0.0", 1), line + ",pid=1235,fd=5"} {
		if torListener(bad, "1234") {
			t.Fatal("unexpected SOCKS listener accepted")
		}
	}
}

func TestTorBridgeRejectsNonpublic(t *testing.T) {
	dial := func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("unsafe dial")
		return nil, nil
	}
	public := netip.MustParseAddr("8.8.8.8")
	local := map[netip.Addr]bool{netip.MustParseAddr("1.1.1.1"): true}
	for _, addr := range []string{"1.1.1.1", "::1", "10.1.2.3", "::ffff:169.254.169.254", "127.0.0.1", "168.63.129.16", "100.64.1.1", "2001:db8::1", "fe80::1", "fc00::1", "64:ff9b::7f00:1", "2002:7f00:1::", "ff02::1"} {
		if got := probeTLS(t.Context(), "example.com", "443", []netip.Addr{public, netip.MustParseAddr(addr)}, local, dial); got != "blocked" {
			t.Fatal(got)
		}
	}
	for _, config := range []string{"", webTunnelHeader + "lyrebird\nBridge   \n", webTunnelHeader + "webtunnel-client\nBridge " + sampleBridge + "\nBridge\tbad\n"} {
		if got := checkBridges(t.Context(), config); len(got) > 0 {
			t.Fatal("probed unmanaged configuration")
		}
	}
}

func TestTorBridgeStages(t *testing.T) {
	ips := []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("1.1.1.1")}
	for _, want := range []string{"tcp", "tcp_timeout", "tls", "tls_timeout"} {
		t.Run(want, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			n := 0
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				if network != "tcp" || addr != ips[n].String()+":8443" {
					t.Fatal("did not pin address")
				}
				n++
				if n > 1 || want == "tcp" {
					return nil, errors.New("connection refused")
				}
				if want == "tcp_timeout" {
					return nil, os.ErrDeadlineExceeded
				}
				client, server := net.Pipe()
				t.Cleanup(func() { _ = server.Close() })
				if want == "tls" {
					_ = server.Close()
				}
				return client, nil
			}
			if got := probeTLS(ctx, "example.com", "8443", ips, nil, dial); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}

func TestTorAppArmorCategories(t *testing.T) {
	const prefix = `audit: apparmor="DENIED" profile="system_tor" `
	mount := prefix + `operation="open" name="/proc/123/mountinfo" denied_mask="r"`
	other := prefix + `operation="open" denied_mask="r"`
	exec := prefix + `operation="exec" name="/usr/bin/webtunnel-client" denied_mask="x"`
	for lines, want := range map[string]string{
		strings.Replace(exec, "system_tor", "other", 1):           "clear",
		prefix + `operation="exec" name="/other" denied_mask="x"`: "denied",
		mount: "mountinfo", other + "\n" + mount: "denied", mount + "\n" + other + "\n" + exec: "exec",
	} {
		if got := appArmorDenials(lines); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

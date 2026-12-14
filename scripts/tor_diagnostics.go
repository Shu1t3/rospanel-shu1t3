package torinstaller

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
)

// Diagnostics never contains bridge addresses, transport stderr or journal text.
// Bridges are identified only by their order in the managed configuration.
type Diagnostics struct {
	CheckedAt int64         `json:"checked_at"`
	Bridges   []BridgeCheck `json:"bridges,omitempty"`
	ExitIP    string        `json:"exit_ip,omitempty"`
	LatencyMS int           `json:"latency_ms,omitempty"`
	AppArmor  string        `json:"apparmor,omitempty"`
	Bootstrap *int          `json:"bootstrap,omitempty"`
	Exit      string        `json:"exit,omitempty"`
}

type BridgeCheck struct {
	State     string `json:"state"`
	LatencyMS int    `json:"latency_ms,omitempty"`
}

// Diagnose runs only on explicit request. A successful bridge check means TLS
// succeeded for that hostname, not that the bridge has built a Tor circuit.
func Diagnose(ctx context.Context) Diagnostics {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	var d Diagnostics
	var wg sync.WaitGroup
	wg.Go(func() { d.AppArmor = appArmorCheck(ctx) })
	wg.Go(func() {
		if n := bootstrap(time.Unix(0, 0)); n >= 0 {
			d.Bootstrap = &n
		}
	})
	if state, mode := inspectConfig("/etc/tor/torrc"); state == "managed" {
		wg.Go(func() { d.Exit, d.ExitIP, d.LatencyMS = checkExit(ctx) })
		if mode == "webtunnel" {
			if cfg, err := os.ReadFile("/etc/tor/torrc"); err == nil {
				d.Bridges = checkBridges(ctx, string(cfg))
			}
		}
	} else {
		d.Exit = "stopped"
	}
	wg.Wait()
	return d
}

func checkBridges(ctx context.Context, cfg string) []BridgeCheck {
	if !webTunnelConfig(cfg) {
		return nil
	}
	// The bridge address can be a placeholder. Use only the DNS hostname and
	// optional port of the HTTPS URL. Never submit the secret path.
	lines := strings.Split(cfg, "\nBridge ")[1:]
	results := make([]BridgeCheck, len(lines))
	local := make(map[netip.Addr]bool)
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		for i := range results {
			results[i].State = "blocked"
		}
		return results
	}
	for _, addr := range addrs {
		if network, ok := addr.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(network.IP); ok {
				local[ip.Unmap()] = true
			}
		}
	}
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, line := range lines {
		words := strings.Fields(line)
		if !validBridge(words) {
			return nil
		}
		fields := bridgeURL.FindStringSubmatch(words[3])
		host, port := fields[1], fields[4]
		if port == "" {
			port = "443"
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			probe, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			start := time.Now()
			ips, err := net.DefaultResolver.LookupNetIP(probe, "ip", host)
			state := "dns"
			if probe.Err() != nil || timedOut(err) {
				state = "dns_timeout"
			} else if err == nil && len(ips) > 0 {
				state = probeTLS(probe, host, port, ips, local, new(net.Dialer).DialContext)
			}
			results[i] = BridgeCheck{State: state, LatencyMS: max(1, int(time.Since(start).Milliseconds()))}
		})
	}
	wg.Wait()
	return results
}

// Also exclude special-use ranges, embedded IPv4 and transition addresses
// which may map a seemingly public IPv6 address to an internal destination.
var specialTorRanges = []netip.Prefix{
	netip.MustParsePrefix("168.63.129.16/32"), // Azure platform virtual address
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.Zone() != "" || model.IsPrivateEgress(ip) ||
		(ip.Is6() && ip.As16()[0]&0xe0 != 0x20) { // globally routed IPv6 2000::/3
		return false
	}
	for _, prefix := range specialTorRanges {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// IsPublicTorIP also validates exit addresses received from a remote agent.
func IsPublicTorIP(raw string) bool {
	ip, err := netip.ParseAddr(raw)
	return err == nil && publicAddress(ip)
}

func timedOut(err error) bool {
	var n net.Error
	return errors.As(err, &n) && n.Timeout()
}

func probeTLS(ctx context.Context, host, port string, ips []netip.Addr, local map[netip.Addr]bool,
	dial func(context.Context, string, string) (net.Conn, error),
) string {
	for _, ip := range ips {
		if !publicAddress(ip) || local[ip.Unmap()] {
			return "blocked"
		}
	}
	state := "tcp"
	for i, ip := range ips[:min(4, len(ips))] {
		// Pin the validated IP, preserving SNI and certificate verification.
		// Leave time for a second address if the first route is unreachable.
		attempt := ctx
		cancel := func() {}
		if i == 0 && len(ips) > 1 {
			attempt, cancel = context.WithTimeout(ctx, 4*time.Second)
		}
		conn, err := dial(attempt, "tcp", net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			t := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
			err = t.HandshakeContext(attempt)
			_ = conn.Close()
			if err == nil {
				cancel()
				return "ok"
			}
			if attempt.Err() != nil || timedOut(err) {
				state = "tls_timeout"
			} else if state != "tls_timeout" {
				state = "tls"
			}
		} else if state == "tcp" && (attempt.Err() != nil || timedOut(err)) {
			state = "tcp_timeout"
		}
		cancel()
		if ctx.Err() != nil {
			break
		}
	}
	return state
}

func torListener(output, pid string) bool {
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 0 {
		return false
	}
	line := strings.TrimSpace(output)
	fields := strings.Fields(line)
	return !strings.Contains(line, "\n") && len(fields) >= 6 && fields[3] == "127.0.0.1:9050" &&
		strings.Count(line, "pid=") == 1 && strings.Contains(line, "pid="+pid+",")
}

func checkExit(ctx context.Context) (state, ip string, ms int) {
	pid := servicePID()
	if pid == "" || pid == "0" {
		return "stopped", "", 0
	}
	args := []string{"-H", "-ltnp", "sport = :9050"}
	out, err := exec.CommandContext(ctx, "/usr/bin/ss", args...).Output()
	if err == nil && len(out) > 0 && !strings.Contains(string(out), "pid=") {
		// The service sandbox can hide the debian-tor process. Repeat only
		// the fixed listener query with host visibility, never a user command.
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(probe, "/usr/bin/systemd-run", "--quiet", "--pipe", "--wait", "--collect", "/usr/bin/ss")
		cmd.Args = append(cmd.Args, args...)
		out, err = cmd.Output()
	}
	if err != nil || !torListener(string(out), pid) {
		return "failed", "", 0
	}
	proxy := &url.URL{Scheme: "socks5h", Host: "127.0.0.1:9050"}
	client := http.Client{
		Transport:     &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true},
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://check.torproject.org/api/ip", nil)
	if err != nil {
		return "failed", "", 0
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return "failed", "", 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "failed", "", 0
	}
	ip = verifiedExit(resp.Body)
	ms = max(1, int(time.Since(start).Milliseconds()))
	if ip == "" || servicePID() != pid {
		return "failed", "", 0
	}
	return "ok", ip, ms
}

func verifiedExit(body io.Reader) string {
	var result struct {
		IsTor bool
		IP    string
	}
	b, err := io.ReadAll(io.LimitReader(body, 4097))
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &result) != nil || !result.IsTor || !IsPublicTorIP(result.IP) {
		return ""
	}
	return result.IP
}

func appArmorCheck(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	log, err := exec.CommandContext(ctx, "/usr/bin/journalctl", "--no-pager", "-k", "-b", "-o", "cat", "-n", "100",
		"--since=-1h", "--grep=apparmor=.*DENIED.*system_tor").Output()
	if err != nil {
		// journalctl --grep returns 1 for an empty match set.
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && len(exit.Stderr) == 0 && ctx.Err() == nil {
			return "clear"
		}
		return "unknown"
	}
	return appArmorDenials(string(log))
}

func appArmorDenials(log string) string {
	state := "clear"
	for line := range strings.SplitSeq(log, "\n") {
		if !strings.Contains(line, `apparmor="DENIED"`) || !strings.Contains(line, `profile="system_tor"`) {
			continue
		}
		switch {
		case (strings.Contains(line, `operation="exec"`) || strings.Contains(line, `denied_mask="x"`)) &&
			(strings.Contains(line, `name="/usr/bin/webtunnel-client"`) || strings.Contains(line, `name="/usr/bin/lyrebird"`)):
			return "exec"
		case strings.Contains(line, `/mountinfo"`):
			if state == "clear" {
				state = "mountinfo"
			}
		default:
			state = "denied"
		}
	}
	return state
}

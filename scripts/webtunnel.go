package torinstaller

import (
	"errors"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Keep the same input grammar in install-tor.sh, which also runs standalone.
// Accept only transported bridge lines, never arbitrary torrc directives.
var (
	fingerprint   = regexp.MustCompile(`^[0-9A-Fa-f]{40}$`)
	bridgeURL     = regexp.MustCompile(`^url=https://(([a-zA-Z0-9][a-zA-Z0-9-]*\.)+[a-zA-Z][a-zA-Z0-9-]*)(:([0-9]{1,5}))?/[a-zA-Z0-9._~+%/-]+$`)
	bridgeVersion = regexp.MustCompile(`^ver=[0-9]+\.[0-9]+\.[0-9]+$`)
	errBridges    = errors.New("invalid WebTunnel bridge list")
)

func validBridge(fields []string) bool {
	if (len(fields) != 4 && len(fields) != 5) || fields[0] != "webtunnel" || !fingerprint.MatchString(fields[2]) {
		return false
	}
	addr, err := netip.ParseAddrPort(fields[1])
	if err != nil || addr.Port() == 0 || addr.Addr().Zone() != "" {
		return false
	}
	m := bridgeURL.FindStringSubmatch(fields[3])
	if m == nil || len(m[1]) > 253 {
		return false
	}
	host := strings.ToLower(m[1])
	for _, suffix := range []string{".local", ".localhost", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) || host == suffix[1:] {
			return false
		}
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) > 63 || strings.HasSuffix(label, "-") {
			return false
		}
	}
	if m[4] != "" {
		port, err := strconv.ParseUint(m[4], 10, 16)
		if err != nil || port == 0 {
			return false
		}
	}
	return len(fields) == 4 || bridgeVersion.MatchString(fields[4])
}

// ParseBridges normalizes pasted bridge lines. Never include a URL in errors.
func ParseBridges(raw string) (string, error) {
	if len(raw) > 32768 || strings.IndexFunc(raw, func(r rune) bool {
		return r != '\r' && r != '\n' && r != '\t' && (r < 32 || r > 126)
	}) >= 0 {
		return "", errBridges
	}
	var lines []string
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if len(line) > 2048 || strings.ContainsRune(line, '\r') {
			return "", errBridges
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "Bridge" {
			fields = fields[1:]
		}
		if len(lines) >= 16 || !validBridge(fields) {
			return "", errBridges
		}
		lines = append(lines, strings.Join(fields, " "))
	}
	if len(lines) == 0 {
		return "", errBridges
	}
	return strings.Join(lines, "\n"), nil
}

const webTunnelHeader = "ClientOnly 1\nSocksPort 127.0.0.1:9050\nControlPort 0\nORPort 0\nUseBridges 1\nClientTransportPlugin webtunnel exec /usr/bin/"

// Recognize only the narrow, reproducible configuration installed by RosPanel,
// including the original manual recipe without the direct profile's comment.
func webTunnelConfig(cfg string) bool {
	body, ok := strings.CutPrefix(cfg, webTunnelHeader)
	if !ok || !strings.HasSuffix(body, "\n") {
		return false
	}
	client, body, ok := strings.Cut(body, "\n")
	if !ok || (client != "webtunnel-client" && client != "lyrebird") {
		return false
	}
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if len(lines) > 16 {
		return false
	}
	for i, line := range lines {
		var found bool
		lines[i], found = strings.CutPrefix(line, "Bridge ")
		if !found {
			return false
		}
	}
	raw := strings.Join(lines, "\n")
	normalized, err := ParseBridges(raw)
	return err == nil && normalized == raw
}

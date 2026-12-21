package xray

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
)

func torFixture() model.Inbound {
	in := model.Inbound{ID: 91, Name: "Tor", Enabled: true, Protocol: model.InbTor, Port: 19443,
		Opts: model.InboundOpts{Security: model.SecReality, Transport: model.TrTCP, RealityDest: "www.example.com", RealityShortID: "abcd", RealityPrivateKey: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}}
	in.Normalize()
	return in
}

func TestTorRouting(t *testing.T) {
	set := baseSettings()
	set.Routing.DirectDomains = []string{"domain:example.org"}
	in := torFixture()
	u := model.User{ID: 1, UUID: "11111111-1111-4111-8111-111111111111"}
	users := []model.User{u, {ID: 2, UUID: "22222222-2222-4222-8222-222222222222"}}
	access := map[int64]model.Access{2: {}}
	generate := func(custom ...model.Inbound) *Config {
		cfg, err := Generate(set, users, Options{Custom: custom, Access: access, PanelDest: "127.0.0.1:8080"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	off := in
	off.Enabled = false
	base := generate()
	if !reflect.DeepEqual(base, generate(off)) {
		t.Fatal("disabled Tor changed config")
	}
	second := in
	second.ID++
	second.Port++
	cfg := generate(in, second)
	if !reflect.DeepEqual(cfg, generate(in, second)) {
		t.Fatal("unstable Tor config")
	}
	if len(cfg.Outbounds) != len(base.Outbounds)+1 || !reflect.DeepEqual(cfg.Outbounds[:len(base.Outbounds)], base.Outbounds) {
		t.Fatal("ordinary outbounds changed")
	}
	out := cfg.Outbounds[len(base.Outbounds)]
	if out.Tag != "tor" || out.Protocol != "socks" || !reflect.DeepEqual(out.Settings, SocksOutboundSettings{Servers: []SocksServer{{Address: "127.0.0.1", Port: 9050}}}) {
		t.Fatalf("Tor outbound: %+v", out)
	}
	r := cfg.Routing.Rules
	tags := []string{in.Tag(), second.Tag()}
	want := []RouteRule{
		{Type: "field", RuleTag: "tor-tcp", InboundTag: tags, Network: "tcp", OutboundTag: "tor"},
		{Type: "field", RuleTag: "tor-deny", InboundTag: tags, OutboundTag: "block"},
	}
	if cfg.Routing.DomainStrategy != "IPIfNonMatch" || !reflect.DeepEqual(r[3:5], want) || !reflect.DeepEqual(r[:3], base.Routing.Rules[:3]) || !reflect.DeepEqual(r[5:], base.Routing.Rules[3:]) {
		t.Fatalf("unexpected routing: %+v", r)
	}
	listener := findInbound(cfg, in.Tag())
	clients := listener.Settings.(VLESSInboundSettings).Clients
	if listener.Protocol != "vless" || len(clients) != 1 || clients[0].ID == u.UUID || clients[0].ID != in.VLESSUUID(u.UUID) || clients[0].Email != model.UserEmail(u.ID) || clients[0].Flow != VisionFlow {
		t.Fatalf("credentials: %+v", clients)
	}
	live := UserInbounds(set, []model.Inbound{in}, users, 0, access)
	stub := findInbound(&Config{Inbounds: live}, in.Tag())
	if stub == nil || stub.Protocol != "vless" || !reflect.DeepEqual(stub.Settings.(VLESSInboundSettings).Clients, clients) {
		t.Fatal("live credentials differ")
	}
}

// Run a real VLESS/REALITY client and server with a loopback TLS target
// and a local SOCKS stand-in. No Tor network or public IP needed.
func TestTorRealXray(t *testing.T) {
	bin := os.Getenv("RP_XRAY_BIN")
	if bin == "" {
		t.Skip("set RP_XRAY_BIN")
	}
	dir := t.TempDir()
	set := baseSettings()
	set.CertPath, set.KeyPath, _ = selfSignedCert(t, dir)
	in := torFixture()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	in.Opts.RealityPrivateKey = base64.RawURLEncoding.EncodeToString(key.Bytes())
	udpIn := in
	udpIn.ID++
	udpIn.Port++
	user := model.User{ID: 1, UUID: "11111111-1111-4111-8111-111111111111"}
	cfg, err := Generate(set, []model.User{user}, Options{Custom: []model.Inbound{in, udpIn}, PanelDest: "127.0.0.1:8080"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSupervisor(bin, filepath.Join(dir, "main.json"), dir)
	defer s.Stop()
	if err := s.ValidateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	var directHits atomic.Int32
	origin := func(body string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body == "direct" {
				directHits.Add(1)
			}
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	direct, exit := origin("direct"), origin("socks")
	port := freePort(t, "tcp")
	normal, tor := freePort(t, "tcp"), freePort(t, "tcp")
	cfg.Outbounds[len(cfg.Outbounds)-1].Settings.(SocksOutboundSettings).Servers[0].Port = port
	donor := httptest.NewUnstartedServer(http.NotFoundHandler())
	donor.EnableHTTP2 = true
	donor.StartTLS()
	defer donor.Close()
	listener := findInbound(cfg, in.Tag())
	listener.Listen = "127.0.0.1"
	listener.Port = freePort(t, "tcp")
	listener.StreamSettings.RealitySettings.Dest = donor.Listener.Addr().String()
	cfg.Inbounds = []Inbound{*listener, {Tag: "normal", Listen: "127.0.0.1", Port: normal, Protocol: "http"}}
	udpPort := freePort(t, "udp")
	cfg.Inbounds = append(cfg.Inbounds, Inbound{Tag: udpIn.Tag(), Listen: "127.0.0.1", Port: udpPort, Protocol: "dokodemo-door",
		Settings: map[string]any{"address": "1.1.1.1", "port": 443, "network": "udp"}})
	dns, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dns.Close()
	cfg.DNS = &DNS{Servers: []string{"udp://" + dns.LocalAddr().String()}}
	cfg.API = nil
	cfg.Routing.Rules = cfg.Routing.Rules[1:]
	apply := func(s *Supervisor, c any) {
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.ApplyRaw(b); err != nil {
			t.Fatal(err)
		}
	}
	waitTCP := func(port int) {
		t.Helper()
		waitFor(t, fmt.Sprintf("Xray listener on %d", port), func() bool {
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 100*time.Millisecond)
			if err != nil {
				return false
			}
			conn.Close()
			return true
		})
	}
	// Redirect freedom to our local origin so even a leaked connection stays in the test.
	cfg.Outbounds[0].Settings = map[string]string{"redirect": direct[len("http://"):]}
	apply(s, cfg)
	waitTCP(listener.Port)
	link := fmt.Sprintf("vless://%s@127.0.0.1:%d?type=tcp&security=reality&sni=%s&pbk=%s&sid=%s&fp=chrome&flow=%s",
		in.VLESSUUID(user.UUID), listener.Port, in.Opts.RealitySNI(), base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), in.Opts.RealityShortID, VisionFlow)
	outbound, ok := linkOutbound(link, "entry", false)
	if !ok {
		t.Fatal("invalid Tor client link")
	}
	entryClient := NewSupervisor(bin, filepath.Join(dir, "client.json"), dir)
	defer entryClient.Stop()
	apply(entryClient, map[string]any{
		"inbounds":  []Inbound{{Listen: "127.0.0.1", Port: tor, Protocol: "http"}},
		"outbounds": []map[string]any{outbound},
	})
	waitTCP(tor)
	defer func() {
		if t.Failed() {
			t.Log(entryClient.LogTail(), s.LogTail())
		}
	}()
	check := func(p int, target, want string) {
		t.Helper()
		proxy, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", p))
		client := http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}, Timeout: 2 * time.Second}
		res, err := client.Get(target)
		if err != nil {
			if want == "" {
				return
			}
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if want == "" && res.StatusCode >= 400 {
			return
		}
		if string(b) != want {
			t.Fatalf("proxy %d got %d %q, want %q", p, res.StatusCode, b, want)
		}
	}
	waitFor(t, "UDP blocked by Tor catch-all", func() bool {
		if _, err := dns.WriteTo([]byte("probe"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: udpPort}); err != nil {
			t.Fatal(err)
		}
		return strings.Contains(strings.Join(s.LogTail(), "\n"), udpIn.Tag()+" -> block")
	})
	var upstream *Supervisor
	const target = "http://example.org/"
	for _, up := range []bool{true, false, true} {
		before := directHits.Load()
		if up {
			upstream = NewSupervisor(bin, filepath.Join(dir, "socks.json"), dir)
			defer upstream.Stop()
			apply(upstream, map[string]any{
				"inbounds":  []Inbound{{Listen: "127.0.0.1", Port: port, Protocol: "socks", Settings: SocksInboundSettings{Auth: "noauth"}}},
				"outbounds": []Outbound{{Protocol: "freedom", Settings: map[string]string{"redirect": exit[len("http://"):]}}},
			})
			waitTCP(port)
			check(tor, "http://never-resolve.invalid/", "socks")
			check(tor, target, "socks")
			check(tor, "http://[2606:4700:4700::1111]/", "socks")
			check(tor, direct, "")
		} else {
			upstream.Stop()
			// Use the same address as the ordinary input. A failed handshake
			// alone must not count as a successful fail-closed routing test.
			check(tor, "http://1.1.1.1/", "")
			waitFor(t, "outage request routed to unavailable SOCKS", func() bool {
				return strings.Contains(strings.Join(s.LogTail(), "\n"), "1.1.1.1:80 ["+in.Tag()+" -> tor]")
			})
		}
		if directHits.Load() != before {
			t.Fatal("Tor traffic reached direct origin")
		}
		check(normal, "http://1.1.1.1/", "direct")
	}

	if err := dns.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dns.ReadFrom(make([]byte, 512)); !os.IsTimeout(err) {
		t.Fatalf("unexpected DNS traffic: %v", err)
	}
}

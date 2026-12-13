package sub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
)

func TestTorSubscriptions(t *testing.T) {
	u := model.User{ID: 1, UUID: "11111111-1111-4111-8111-111111111111"}
	set := &model.Settings{Host: "node.example.org", VLESSEnabled: true, VLESSPort: 443, SNI: "node.example.org"}
	in := model.Inbound{ID: 8, Enabled: true, Protocol: model.InbTor, Name: "Germany - Tor", Port: 19443, Opts: model.InboundOpts{Transport: model.TrTCP, Security: model.SecReality, RealityDest: "www.example.com", RealityShortID: "abcd", RealityPublicKey: "pub"}}
	in.Normalize()
	srv := One(set)[0]
	normal := ShareLinks(u, srv)[0]
	srv.Custom = []model.Inbound{in}
	links := ShareLinks(u, srv)
	id := in.VLESSUUID(u.UUID)
	if len(links) != 2 || links[0] != normal || !strings.HasPrefix(links[1], "vless://"+id+"@node.example.org:19443") || !strings.Contains(links[1], "security=reality") {
		t.Fatalf("links: %v", links)
	}
	servers := []Server{srv}
	clash := ClashYAMLMulti(u, servers)
	if !strings.Contains(clash, "respect-rules: true") || !strings.Contains(clash, id) || strings.Contains(clash, "vless-tor") {
		t.Fatal(clash)
	}
	for _, line := range strings.Split(clash, "\n") {
		if strings.Contains(line, "type: url-test") && strings.Contains(line, "🧅") {
			t.Fatal(line)
		}
	}
	sb := SingBoxJSONMulti(u, servers)
	var cfg struct {
		Outbounds []struct {
			Type, UUID, Detour string
			Outbounds          []string
		}
		DNS struct{ Servers []struct{ Detour string } }
	}
	if err := json.Unmarshal([]byte(sb), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Outbounds[0].Outbounds) != 3 || len(cfg.Outbounds[1].Outbounds) != 1 || cfg.Outbounds[3].UUID != id || cfg.Outbounds[3].Type != "vless" || cfg.DNS.Servers[0].Detour != SubTitle(u, set) {
		t.Fatal(sb)
	}
	srv.Access = model.Access{Tokens: map[string]bool{model.BuiltinToken(0, model.LaneVLESS): true}}
	if got := ShareLinks(u, srv); len(got) != 1 || got[0] != normal {
		t.Fatalf("restricted access: %v", got)
	}
}

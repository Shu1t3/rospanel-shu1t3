package nodeagent

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Shu1t3/rospanel-shu1t3/internal/awg"
	"github.com/Shu1t3/rospanel-shu1t3/internal/hostfw"
	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
	"github.com/Shu1t3/rospanel-shu1t3/internal/xray"
)

func TestNodeFirewallSpec(t *testing.T) {
	data, err := json.Marshal(xray.Config{Inbounds: []xray.Inbound{
		{Tag: xray.TagHysteria, Protocol: "hysteria", Port: 9443},
		{Tag: "custom", Protocol: "vless", Port: 8443},
		{Tag: "local", Protocol: "vless", Listen: "127.0.0.1", Port: 8080},
	}})
	if err != nil {
		t.Fatal(err)
	}
	meta := nodeapi.NodeMeta{HysteriaEnabled: true, AWG: &nodeapi.AWGState{Port: 40123}, Mieru: &nodeapi.MieruState{Port: 19001, Transport: model.MieruUDP}, MTProto: &nodeapi.MTProtoState{Port: 19002}, TurnRelays: []nodeapi.TurnRelay{{Port: 12345}}}
	got := nodeFirewallSpec(data, meta, 443)
	want := []hostfw.Port{hostfw.UDP(9443), hostfw.TCP(8443), hostfw.TCP(80), hostfw.TCP(443), hostfw.UDP(40123), hostfw.UDP(19001), hostfw.TCP(19002), hostfw.UDP(12345)}
	if !slices.Equal(got.Ports, want) || !slices.Equal(got.Forward, []string{awg.Iface}) {
		t.Fatalf("firewall: %+v", got)
	}
	got = nodeFirewallSpec(data, nodeapi.NodeMeta{}, 0)
	if !slices.Equal(got.Ports, []hostfw.Port{hostfw.TCP(8443), hostfw.TCP(80)}) || len(got.Forward) != 0 {
		t.Fatalf("disabled: %+v", got)
	}
}

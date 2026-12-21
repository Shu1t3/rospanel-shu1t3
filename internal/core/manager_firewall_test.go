package core

import (
	"slices"
	"testing"

	"github.com/Shu1t3/rospanel-shu1t3/internal/awg"
	"github.com/Shu1t3/rospanel-shu1t3/internal/hostfw"
	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
	"github.com/Shu1t3/rospanel-shu1t3/internal/xray"
)

func TestMasterFirewallSpec(t *testing.T) {
	set := &model.Settings{VLESSPort: 443, HysteriaEnabled: true, AWGPort: 40123, MieruEnabled: true, MieruPort: 19001,
		// The panel intentionally normalizes old UDP preferences to TCP.
		MieruTransport: model.MieruUDP, MTProtoEnabled: true, MTProtoPort: 19002}
	cfg := &xray.Config{Inbounds: []xray.Inbound{
		{Tag: xray.TagHysteria, Protocol: "hysteria", Port: 9443},
		{Tag: "custom", Protocol: "hysteria", Port: 11443},
		{Tag: "local", Protocol: "vless", Listen: "127.0.0.1", Port: 8080},
	}}
	got := masterFirewallSpec(set, cfg, true, []int{12345})
	want := []hostfw.Port{hostfw.UDP(9443), hostfw.UDP(11443), hostfw.TCP(80), hostfw.TCP(443), hostfw.UDP(40123), hostfw.TCP(19001), hostfw.TCP(19002), hostfw.UDP(12345)}
	if !slices.Equal(got.Ports, want) || !slices.Equal(got.Forward, []string{awg.Iface}) {
		t.Fatalf("firewall: %+v", got)
	}
	set.HysteriaEnabled, set.MieruEnabled, set.MTProtoEnabled = false, false, false
	got = masterFirewallSpec(set, cfg, false, nil)
	if !slices.Equal(got.Ports, []hostfw.Port{hostfw.UDP(11443), hostfw.TCP(80), hostfw.TCP(443)}) || len(got.Forward) != 0 {
		t.Fatalf("disabled: %+v", got)
	}
}

func TestMieruHostPortTransport(t *testing.T) {
	for _, tc := range []struct{ transport, want string }{
		{model.MieruTCP, "19001/tcp"}, {model.MieruUDP, "19001/udp"},
	} {
		ports := MieruHostPort(19001, tc.transport)
		if len(ports) != 1 || ports[0].String() != tc.want {
			t.Errorf("%s: got %v, want %s", tc.transport, ports, tc.want)
		}
	}
	if ports := MieruHostPort(0, model.MieruTCP); len(ports) != 0 {
		t.Errorf("disabled listener: %v", ports)
	}
}

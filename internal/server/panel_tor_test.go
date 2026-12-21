package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/core"
	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
	"github.com/Shu1t3/rospanel-shu1t3/scripts"
)

func checkTorExpiry(t *testing.T, out *nodeapi.SyncResponse) {
	t.Helper()
	if out.TorInstall == "" && out.TorWebTunnel == nil && out.TorMaintenance == nil {
		if out.TorExpiresAt != 0 {
			t.Fatal("Tor deadline without a command")
		}
		return
	}
	now := time.Now().Unix()
	if out.TorExpiresAt <= now || out.TorExpiresAt > now+90 {
		t.Fatalf("Tor command expiry %d outside delivery window", out.TorExpiresAt)
	}
}

func TestPanelTorInstall(t *testing.T) {
	h, m, st := nodeAPITestServer(t)
	panel := h.(*Router).panelMux()
	admin := signIn(t, st, "admin", model.RoleAdmin, false)
	operator := signIn(t, st, "support", model.RoleOperator, false)
	node, err := m.CreateNode("test", "test.example.com")
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/servers/%d/tor", node.ID)
	if got := call(panel, "GET", "/api/servers/0/tor", admin); got != 200 {
		t.Fatalf("local status: %d", got)
	}
	if got := call(panel, "POST", "/api/servers/999/tor", admin); got != 400 {
		t.Fatalf("nonexistent server: %d", got)
	}
	if got := call(panel, "POST", path, nil); got != 401 {
		t.Fatalf("anonymous: %d", got)
	}
	if got := call(panel, "POST", path, operator); got != 403 {
		t.Fatalf("operator: %d", got)
	}
	check := func(method, want string) {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.AddCookie(admin)
		w := httptest.NewRecorder()
		panel.ServeHTTP(w, r)
		var status struct {
			State   string
			Install string `json:"install_command"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.State != want || status.Install == "" {
			t.Fatalf("%s want %s, got %d %s", method, want, w.Code, w.Body)
		}
	}
	check("GET", "unknown")
	settings, _ := st.GetSettings()
	base := "/" + settings.NodeAPIPath + "/" + nodeapi.PathPrefix
	join := postJSON(t, h, base+"/join", "", nodeapi.JoinRequest{JoinToken: node.RawJoinToken, NodeVersion: "2.10.0"})
	var jr nodeapi.JoinResponse
	if err := json.Unmarshal(join.Body.Bytes(), &jr); err != nil {
		t.Fatal(err)
	}
	syncNode := func(state, ack string) string {
		t.Helper()
		resp := postJSON(t, h, base+"/sync", jr.Token, nodeapi.SyncRequest{ConfigHash: "first", TorState: state, TorAck: ack})
		var out nodeapi.SyncResponse
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &out) != nil {
			t.Fatalf("sync: %d %s", resp.Code, resp.Body)
		}
		checkTorExpiry(t, &out)
		return out.TorInstall
	}
	if syncNode("absent", "") != "" {
		t.Fatal("spontaneous install")
	}
	check("GET", "absent")
	wake := m.NodeWakeChan(node.ID)
	check("POST", "pending")
	select {
	case <-wake:
	default:
		t.Fatal("node not woken")
	}
	if !m.NodeHasFreshWork(node.ID) {
		t.Fatal("missing install")
	}
	id := syncNode("absent", "")
	if id == "" || m.NodeHasFreshWork(node.ID) {
		t.Fatal("missing delivery or busy polling")
	}
	check("POST", "pending")
	if syncNode("absent", "") != id {
		t.Fatal("duplicate install")
	}
	if syncNode("installing", id) != "" {
		t.Fatal("replayed after ack")
	}
	check("GET", "installing")
	syncNode("ready", id)
	check("GET", "ready")
	syncNode("stopped", id)
	check("POST", "pending")
	if err := m.SetNodeEnabled(node.ID, false); err != nil {
		t.Fatal(err)
	}
	if syncNode("absent", "") != "" {
		t.Fatal("revoked node received install")
	}
	check("GET", "offline")
}

func TestPanelTorWebTunnel(t *testing.T) {
	h, m, st := nodeAPITestServer(t)
	panel := h.(*Router).panelMux()
	admin := signIn(t, st, "admin", model.RoleAdmin, false)
	node, err := m.CreateNode("test", "test.example.com")
	if err != nil {
		t.Fatal(err)
	}
	settings, _ := st.GetSettings()
	base := "/" + settings.NodeAPIPath + "/" + nodeapi.PathPrefix
	join := postJSON(t, h, base+"/join", "", nodeapi.JoinRequest{JoinToken: node.RawJoinToken, NodeVersion: "5.13.0"})
	var jr nodeapi.JoinResponse
	if err := json.Unmarshal(join.Body.Bytes(), &jr); err != nil {
		t.Fatal(err)
	}

	const bridge = "webtunnel [2001:db8::1]:443 1234567890ABCDEF1234567890ABCDEF12345678 url=https://example.com/hidden-path ver=0.0.7"
	const body = `{"bridges":"Bridge ` + bridge + `"}`
	check := func(method, payload string, code int, state string, supported bool) {
		t.Helper()
		r := httptest.NewRequest(method, fmt.Sprintf("/api/servers/%d/tor", node.ID), strings.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(admin)
		w := httptest.NewRecorder()
		panel.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "hidden-path") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unsafe response or unexpected HTTP status %d, want %d", w.Code, code)
		}
		if code != 200 {
			return
		}
		var status struct {
			core.TorStatus
			Manual string `json:"webtunnel_command"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || status.State != state ||
			status.WebTunnelSupported != supported || status.Manual == "" {
			t.Fatalf("incorrect response: %s (%v), %v", status.State, status.WebTunnelSupported, err)
		}
		if state == "running" && (status.BridgeActivity == nil || status.BridgeActivity.Active != 2 || len(status.BridgeActivity.Failures) != 1 || status.BridgeActivity.SwitchedAt != 123) {
			t.Fatal("missing bridge activity")
		}
		if state == "pending" && status.BridgeActivity != nil {
			t.Fatal("pending bridge activity")
		}
		if state == "installing" && (status.Mode != "webtunnel" || status.Bootstrap == nil || *status.Bootstrap != 42) {
			t.Fatal("missing progress")
		}
	}
	syncNode := func(state, ack string, details *nodeapi.TorDetails) nodeapi.SyncResponse {
		t.Helper()
		resp := postJSON(t, h, base+"/sync", jr.Token, nodeapi.SyncRequest{ConfigHash: "first", TorState: state, TorAck: ack, TorDetails: details})
		var out nodeapi.SyncResponse
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &out) != nil || out.TorInstall != "" {
			t.Fatal("sync failed or legacy install requested")
		}
		checkTorExpiry(t, &out)
		return out
	}
	syncNode("absent", "", nil)
	check("POST", body, 200, "unsupported", false)
	progress := 42
	details := &nodeapi.TorDetails{WebTunnelSupported: true}
	if syncNode("absent", "", details).TorWebTunnel != nil {
		t.Fatal("command survived legacy rejection")
	}
	for _, bad := range []string{
		`{}`, `null`, body + `{}`, `{"diagnose":false}`, `{"diagnose":"true"}`, `{"replace_only":true}`,
		`{"diagnose":true,"bridges":"` + bridge + `"}`, `{"replace_only":false,"bridges":"` + bridge + `"}`, `{"bridges":""}`, `{"mode":"webtunnel"}`, `{"bridges":"` + bridge + `\nControlPort 9051"}`,
		`{"bridges":"` + bridge + `","command":"ignored"}`,
		`{"bridges":"` + strings.Repeat("x", 65536) + `"}`,
	} {
		check("POST", bad, 400, "", false)
	}
	if m.NodeHasFreshWork(node.ID) {
		t.Fatal("invalid command woke agent")
	}
	check("POST", body, 200, "pending", true)
	check("GET", "", 200, "pending", true)
	cmd := syncNode("absent", "", details).TorWebTunnel
	if cmd == nil || cmd.ID == "" || cmd.Bridges != bridge {
		t.Fatal("missing or noncanonical bridges")
	}
	if retry := syncNode("absent", "", details).TorWebTunnel; retry == nil || *retry != *cmd {
		t.Fatal("lost response was not retried")
	}
	details.Bootstrap, details.Mode = &progress, "webtunnel"
	if syncNode("installing", cmd.ID, details).TorWebTunnel != nil {
		t.Fatal("replayed after acknowledgement")
	}
	check("GET", "", 200, "installing", true)
	details.DiagnosticsSupported = true
	details.SampledAt = time.Now().Unix()
	details.BridgeActivity = &torinstaller.BridgeActivity{Available: true, Active: 2, LastUsedAt: 124, SwitchedAt: 123, Failures: []torinstaller.BridgeFailure{{Bridge: 1, Reason: "failed", At: 122}}}
	syncNode("running", cmd.ID, details)
	check("GET", "", 200, "running", true)
	check("POST", `{"diagnose":true}`, 200, "pending", true)
	resp := syncNode("running", cmd.ID, details)
	diag := resp.TorMaintenance
	if diag == nil || !diag.Diagnose || diag.ID == "" || diag.Bridges != "" || resp.TorWebTunnel != nil {
		t.Fatal("diagnosis reached an installer")
	}
	details.Diagnosing = true
	if syncNode("running", diag.ID, details).TorMaintenance != nil {
		t.Fatal("diagnosis replayed")
	}
	details.Diagnosing = false
	syncNode("running", diag.ID, details)
	check("POST", `{"replace_only":true,"bridges":"`+bridge+`"}`, 200, "pending", true)
	resp = syncNode("running", diag.ID, details)
	replacement := resp.TorMaintenance
	if replacement == nil || !replacement.ReplaceOnly || replacement.Diagnose || replacement.Bridges != bridge || resp.TorWebTunnel != nil {
		t.Fatal("incorrect replacement delivery")
	}
	if syncNode("installing", replacement.ID, details).TorMaintenance != nil {
		t.Fatal("replacement replayed")
	}
}

package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
	"github.com/Shu1t3/rospanel-shu1t3/internal/nodeapi"
)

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

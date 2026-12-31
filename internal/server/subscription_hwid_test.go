package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Shu1t3/rospanel-shu1t3/internal/core"
	"github.com/Shu1t3/rospanel-shu1t3/internal/extsub"
	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
	"github.com/Shu1t3/rospanel-shu1t3/internal/store"
)

// hwidUser creates a user with the given device cap and turns device binding on.
func hwidUser(t *testing.T, mgr *core.Manager, st *store.Store, capacity int, require bool) model.User {
	t.Helper()
	u, err := mgr.CreateUser(t.Context(), "hwid-user", 0, 0)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := mgr.SetUserLimits(t.Context(), u.ID, 0, 0, capacity); err != nil {
		t.Fatalf("set limits: %v", err)
	}
	if err := mgr.SetUserHWIDLimit(t.Context(), u.ID, capacity); err != nil {
		t.Fatalf("set hwid limit: %v", err)
	}
	set, err := st.GetSettings()
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	set.HWIDEnabled, set.HWIDRequire = true, require
	if err := st.SetHWIDSettings(set); err != nil {
		t.Fatalf("save hwid settings: %v", err)
	}
	fresh, err := st.GetUser(u.ID)
	if err != nil {
		t.Fatalf("reload user: %v", err)
	}
	return *fresh
}

// fetchSub asks for the machine payload the way a client does, with the device
// headers Happ and v2RayTun send.
func fetchSub(h http.Handler, token, hwid string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/sub/"+token, nil)
	req.Header.Set("User-Agent", "Happ/1.0")
	if hwid != "" {
		req.Header.Set(model.HeaderHWID, hwid)
		req.Header.Set(model.HeaderDeviceOS, "android")
		req.Header.Set(model.HeaderDeviceModel, "Pixel 9")
	}
	req.RemoteAddr = testClientIP + ":40000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSubscriptionBindsDevicesUpToTheCap(t *testing.T) {
	t.Parallel()
	h, mgr, st := nodeAPITestServer(t)
	u := hwidUser(t, mgr, st, 2, false)

	for _, hwid := range []string{"dev-a", "dev-b"} {
		if rec := fetchSub(h, u.SubToken, hwid); rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d, want 200", hwid, rec.Code)
		}
	}
	// A repeat fetch from a bound device must keep working with the roster full.
	if rec := fetchSub(h, u.SubToken, "dev-a"); rec.Code != http.StatusOK {
		t.Errorf("bound device refused on refetch: status %d", rec.Code)
	}

	rec := fetchSub(h, u.SubToken, "dev-c")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("third device: status %d, want 403", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "2") {
		t.Errorf("refusal body doesn't say how many devices are bound: %q", rec.Body.String())
	}
	devices, err := st.ListDevices(u.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(devices) != 2 {
		t.Errorf("%d devices bound, want 2", len(devices))
	}
	if devices[0].Model == "" || devices[0].OS == "" {
		t.Errorf("device headers not recorded: %+v", devices[0])
	}
}

// A client that sends no id gets no subscription: that is the default, because a cap
// a user can dodge by switching to a quieter client is not a cap. Turning the switch
// off serves them again, counted by address as before.
func TestSubscriptionRefusesClientsWithoutHWID(t *testing.T) {
	t.Parallel()
	h, mgr, st := nodeAPITestServer(t)
	u := hwidUser(t, mgr, st, 1, true)

	if rec := fetchSub(h, u.SubToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("client with no id: status %d, want 403", rec.Code)
	}

	set, _ := st.GetSettings()
	set.HWIDRequire = false
	if err := st.SetHWIDSettings(set); err != nil {
		t.Fatalf("save: %v", err)
	}
	if rec := fetchSub(h, u.SubToken, ""); rec.Code != http.StatusOK {
		t.Errorf("with the requirement off: status %d, want 200", rec.Code)
	}
}

// The cap only applies once the operator turns the feature on; until then nothing
// is bound at all, so upgrading the panel changes nothing for anyone.
func TestSubscriptionIgnoresDevicesWhenDisabled(t *testing.T) {
	t.Parallel()
	h, mgr, st := nodeAPITestServer(t)
	u := hwidUser(t, mgr, st, 1, false)
	set, _ := st.GetSettings()
	set.HWIDEnabled = false
	if err := st.SetHWIDSettings(set); err != nil {
		t.Fatalf("save: %v", err)
	}

	for _, hwid := range []string{"dev-a", "dev-b", "dev-c"} {
		if rec := fetchSub(h, u.SubToken, hwid); rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d, want 200", hwid, rec.Code)
		}
	}
	if n, _ := st.CountDevices(u.ID); n != 0 {
		t.Errorf("%d devices bound while the feature is off", n)
	}
}

// The page lists the devices and the button releases one — the self-service that
// keeps a full roster from becoming a support ticket.
func TestSubscriptionPageListsAndUnbindsDevices(t *testing.T) {
	t.Parallel()
	h, mgr, st := nodeAPITestServer(t)
	u := hwidUser(t, mgr, st, 2, false)
	if rec := fetchSub(h, u.SubToken, "dev-a"); rec.Code != http.StatusOK {
		t.Fatalf("bind: status %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/sub/"+u.SubToken, nil)
	req.Header.Set("Accept", "text/html")
	req.RemoteAddr = testClientIP + ":40000"
	page := httptest.NewRecorder()
	h.ServeHTTP(page, req)
	if page.Code != http.StatusOK {
		t.Fatalf("page: status %d", page.Code)
	}
	if !strings.Contains(page.Body.String(), "Pixel 9") {
		t.Error("the page doesn't list the bound device")
	}
	// The unbind target lives in a <script>, where html/template escapes the slashes
	// — match on the row and the handler instead of the raw path.
	if !strings.Contains(page.Body.String(), `data-hwid="dev-a"`) {
		t.Error("the device row carries no id to unbind")
	}
	if !strings.Contains(page.Body.String(), "unbindDevice(") {
		t.Error("the page has no unbind button")
	}

	body, _ := json.Marshal(map[string]string{"hwid": "dev-a"})
	unbind := httptest.NewRequest(http.MethodPost, "/sub/"+u.SubToken+"/devices/unbind", strings.NewReader(string(body)))
	unbind.Header.Set("Content-Type", "application/json")
	unbind.Header.Set("X-RosPanel-Sub", "1") // what the page itself sends
	unbind.RemoteAddr = testClientIP + ":40000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, unbind)
	if rec.Code != http.StatusOK {
		t.Fatalf("unbind: status %d, body %s", rec.Code, rec.Body.String())
	}
	if n, _ := st.CountDevices(u.ID); n != 0 {
		t.Errorf("%d devices left after unbinding the only one", n)
	}
}

// The token in a subscription URL authenticates the account, not the asker: a link
// that leaked is enough for another site to fire these actions from the user's
// browser. They are refused unless the request proves it came from the page.
func TestSubscriptionActionsRefuseACrossSiteRequest(t *testing.T) {
	t.Parallel()
	h, mgr, st := nodeAPITestServer(t)
	u := hwidUser(t, mgr, st, 2, false)
	if rec := fetchSub(h, u.SubToken, "dev-a"); rec.Code != http.StatusOK {
		t.Fatalf("bind: status %d", rec.Code)
	}

	post := func(headers map[string]string) int {
		body, _ := json.Marshal(map[string]string{"hwid": "dev-a"})
		r := httptest.NewRequest(http.MethodPost, "/sub/"+u.SubToken+"/devices/unbind", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = testClientIP + ":40000"
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code
	}

	// Somebody else's page, as a browser labels it.
	if code := post(map[string]string{"Sec-Fetch-Site": "cross-site"}); code == http.StatusOK {
		t.Error("a cross-site POST released the device")
	}
	if n, _ := st.CountDevices(u.ID); n != 1 {
		t.Fatalf("the device was released by a cross-site request (%d left)", n)
	}
	// A request with no origin label and no header of ours: not the page either.
	if code := post(nil); code == http.StatusOK {
		t.Error("an unlabelled POST released the device")
	}
	// The page itself, both ways a browser can say so.
	if code := post(map[string]string{"Sec-Fetch-Site": "same-origin"}); code != http.StatusOK {
		t.Errorf("the page's own request was refused: %d", code)
	}
	if n, _ := st.CountDevices(u.ID); n != 0 {
		t.Errorf("%d devices left after the page unbound the only one", n)
	}
}

func TestSubscriptionAcceptsExtSubHeaders(t *testing.T) {
	h, mgr, st := nodeAPITestServer(t)
	u := hwidUser(t, mgr, st, 1, true) // HWIDRequire is ON

	subURL := "https://panel.example.com/sub/" + u.SubToken

	// A request without client identity headers must be refused with 403.
	bareReq := httptest.NewRequest(http.MethodGet, "/sub/"+u.SubToken, nil)
	bareReq.RemoteAddr = testClientIP + ":40000"
	bareRec := httptest.NewRecorder()
	h.ServeHTTP(bareRec, bareReq)
	if bareRec.Code != http.StatusForbidden {
		t.Fatalf("bare request: status %d, want 403", bareRec.Code)
	}

	// A request with extsub.Headers must succeed with 200 OK.
	headers := extsub.Headers(subURL, model.ExtIdentity{})
	req := httptest.NewRequest(http.MethodGet, "/sub/"+u.SubToken, nil)
	req.RemoteAddr = testClientIP + ":40000"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("extsub headers: status %d, want 200", rec.Code)
	}

	// Verify device binding record.
	devices, err := st.ListDevices(u.ID)
	if err != nil {
		t.Fatalf("list devices: %v", err)
	}
	if len(devices) != 1 {
		t.Fatalf("expected 1 bound device, got %d", len(devices))
	}
	if devices[0].App != extsub.DefaultUserAgent() {
		t.Errorf("device App = %q, want %q", devices[0].App, extsub.DefaultUserAgent())
	}
	if devices[0].Model != extsub.DefaultDeviceModel {
		t.Errorf("device Model = %q, want %q", devices[0].Model, extsub.DefaultDeviceModel)
	}

	// Repeated fetch with the same URL must reuse the same device and NOT exceed capacity 1.
	repeatReq := httptest.NewRequest(http.MethodGet, "/sub/"+u.SubToken, nil)
	repeatReq.RemoteAddr = testClientIP + ":40000"
	for k, v := range headers {
		repeatReq.Header.Set(k, v)
	}
	repeatRec := httptest.NewRecorder()
	h.ServeHTTP(repeatRec, repeatReq)
	if repeatRec.Code != http.StatusOK {
		t.Fatalf("repeated fetch with same headers: status %d, want 200", repeatRec.Code)
	}
	devicesAfter, err := st.ListDevices(u.ID)
	if err != nil {
		t.Fatalf("list devices after repeat: %v", err)
	}
	if len(devicesAfter) != 1 {
		t.Fatalf("device count changed on repeat fetch: expected 1, got %d", len(devicesAfter))
	}
}

func TestGhostlaneImportWithBrowserAcceptEnforcesHWID(t *testing.T) {
	t.Parallel()
	h, mgr, st := nodeAPITestServer(t)
	u := hwidUser(t, mgr, st, 1, true)
	set, err := st.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	set.SubBase64 = false
	if err := st.SetSubSettings(set); err != nil {
		t.Fatal(err)
	}
	fetch := func(id string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/sub/"+u.SubToken, nil)
		req.RemoteAddr = testClientIP + ":40000"
		req.Header.Set("Accept", "text/html,*/*")
		req.Header.Set("User-Agent", "Ghostlane/1.0.564 (olcbox)")
		if id != "" {
			req.Header.Set(model.HeaderHWID, id)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%q: status %d, want %d", id, rec.Code, want)
		}
		link := "vless://" + u.UUID + "@"
		if want == http.StatusOK {
			if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") || !strings.Contains(rec.Body.String(), link) {
				t.Fatalf("%q: missing subscription links", id)
			}
		} else if strings.Contains(rec.Body.String(), u.UUID) {
			t.Fatalf("%q: credentials exposed on refusal", id)
		}
	}
	fetch("", http.StatusForbidden)
	fetch("first", http.StatusOK)
	fetch("second", http.StatusForbidden)
	fetch("first", http.StatusOK)
	devices, err := st.ListDevices(u.ID)
	if err != nil || len(devices) != 1 || devices[0].HWID != "first" {
		t.Fatalf("bound devices: %+v %v", devices, err)
	}
}

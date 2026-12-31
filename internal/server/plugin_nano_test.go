package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/i18n"
	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
	"github.com/Shu1t3/rospanel-shu1t3/internal/payments"
	"github.com/Shu1t3/rospanel-shu1t3/internal/plugin"
)

const nanoAccount = "nano_1111111111111111111111111111111111111111111111111111hifc8npp"

type nanoRPC struct {
	state, amount string
}

func (n *nanoRPC) Fetch(_ context.Context, _ []string, req plugin.FetchRequest) (*plugin.FetchResponse, error) {
	var p struct{ Action, Threshold string }
	if err := json.Unmarshal([]byte(req.Body), &p); err != nil {
		return nil, err
	}
	hash := strings.Repeat("A", 64)
	r := &plugin.FetchResponse{Status: 200}
	switch p.Action {
	case "validate_account_number":
		r.Body = `{"valid":"1"}`
	case "receivable":
		switch n.state {
		case "offline":
			return nil, fmt.Errorf("RPC offline")
		case "paid":
			n.amount = p.Threshold
			r.Body = fmt.Sprintf(`{"blocks":{"%s":{"amount":"%s"}}}`, hash, n.amount)
		default:
			r.Body = `{"blocks":""}`
		}
	case "account_history":
		r.Body = `{"history":""}`
	case "blocks_info":
		r.Body = fmt.Sprintf(`{"blocks":{"%s":{"amount":"%s","confirmed":"true","subtype":"send","local_timestamp":"%d","contents":{"link_as_account":"%s"}}}}`,
			hash, n.amount, time.Now().Add(-12*time.Minute).Unix(), nanoAccount)
	default:
		return nil, fmt.Errorf("unexpected RPC %q", p.Action)
	}
	return r, nil
}

// Registers the provider globally. Exercise the actual example with a fake RPC
// through the panel's stale-order sweep, including a failed final lookup.
func TestNanoPollAfter24Hours(t *testing.T) {
	rt, st := rolesTestRouter(t)
	if err := st.SetTLS("vpn.example.com", "vpn.example.com", "self", "", ""); err != nil {
		t.Fatal(err)
	}
	rpc := &nanoRPC{}
	host := plugin.New(plugin.Deps{Store: st, DataDir: rt.dataDir, PanelVersion: "5.18.0", Fetch: rpc,
		Logger: slog.New(slog.DiscardHandler), PublicURL: rt.mgr.PaymentWebhookURL})
	rt.SetPlugins(host)
	rt.mgr.SetPluginHooks(host)
	payments.SetExtra(host.PaymentDescriptors)
	t.Cleanup(func() {
		payments.SetExtra(func() []payments.Descriptor { return nil })
		_ = host.Close(context.Background())
	})
	files := map[string]string{}
	for _, name := range []string{"plugin.json", "main.js"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "examples", "plugins", "nano", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(b)
	}
	files["main.js"] += `
export function ageInvoice({id, created}) {
  const inv = panel.kv.get("inv/" + id);
  inv.expires -= inv.created - created;
  inv.created = created;
  panel.kv.set("inv/" + id, inv);
}`
	ctx := t.Context()
	raw := pluginZip(t, files)
	pkg, err := host.Inspect(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.Install(ctx, raw, plugin.Consent{SHA256: pkg.SHA256, Perms: pkg.Manifest.Permissions, Net: pkg.Manifest.Net}); err != nil {
		t.Fatal(err)
	}
	if _, err := host.SetConfig(ctx, "nano", map[string]string{"account": nanoAccount, "rub_per_xno": "80", "node": "rainstorm", "lifetime": "1440"}); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Enable(ctx, "nano"); err != nil {
		t.Fatal(err)
	}
	if err := rt.mgr.SavePaymentProvider("plugin.nano", true, nil); err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser("buyer", "uuid-buyer", "pw", "tok-buyer", 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	plan := &model.TariffPlan{Slug: "m1", Name: "Month", PriceRub: 150, PeriodDays: 30, Enabled: true}
	if err := st.SaveTariffPlan(plan); err != nil {
		t.Fatal(err)
	}
	order, err := rt.mgr.StartPlanPayment(ctx, i18n.RU, u.ID, plan.ID, "plugin.nano", 1)
	if err != nil {
		t.Fatal(err)
	}
	age := func(grace time.Duration) {
		t.Helper()
		created := time.Now().Add(-24*time.Hour - grace)
		if err := st.ExecForTest(`UPDATE payment_orders SET created_at=? WHERE id=?`, created.Unix(), order.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := host.Call(ctx, "nano", "ageInvoice", map[string]any{"id": order.ProviderID, "created": created.UnixMilli()}, 5*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	poll := func(state, want string) {
		t.Helper()
		rpc.state = state
		rt.mgr.PollPendingPayments()
		got, err := st.GetPaymentOrder(order.ID)
		if err != nil || got == nil || got.Status != want {
			t.Fatalf("RPC %s, want %s, order %+v, error %v", state, want, got, err)
		}
	}
	age(time.Minute)
	poll("empty", "pending")
	age(11 * time.Minute)
	for i := 0; i < 12 && !host.Stopped("nano"); i++ {
		poll("offline", "pending")
	}
	if !host.Stopped("nano") {
		t.Fatal("expected the plugin breaker to pause Nano after consecutive RPC failures")
	}
	poll("offline", "pending")
	if _, err := host.Enable(ctx, "nano"); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Unix()
	poll("paid", "paid")
	finish := time.Now().Unix()
	poll("paid", "paid")
	got, err := st.GetUser(u.ID)
	if err != nil || got == nil || got.PlanID != plan.ID || got.ExpireAt < start+30*86400 || got.ExpireAt > finish+30*86400 {
		t.Fatalf("want exactly one plan period, got %+v, error %v", got, err)
	}
}

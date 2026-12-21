package store

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shu1t3/rospanel-shu1t3/internal/extsub"
	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
)

func TestImportLegacyHapp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { st.Close() }()
	if err := st.ImportLegacyHapp(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='legacy_happ_imports'").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	const source = "https://provider.invalid/sub"
	const link = "vless://first@node.invalid:443#First"
	live, err := st.CreateExtSubscription("live", source, model.ExtIdentity{HWID: "unchanged"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO happ_subscriptions(id,name,url,last_fetch_at,last_success_at,created_at) VALUES
 (1,'legacy',?,60,50,20),(2,'bad','not a URL',0,0,0),(3,'second',?,0,0,0)`, source, source); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO happ_nodes(subscription_id,identity_key,uri,enabled,last_seen_at) VALUES
 (1,'a',?,1,50),(1,'b','vless://first@node.invalid:443#Changed',0,20),
 (1,'c','trojan://second@node.invalid:443#Second',1,40),(1,'d','bogus',1,2)`, link); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := st.ImportLegacyHapp(); err != nil {
			t.Fatal(err)
		}
	}
	subs, err := st.ExtSubscriptions()
	if err != nil || len(subs) != 3 {
		t.Fatal(len(subs), err)
	}
	if subs[0].ID != live || !subs[0].Enabled || subs[0].Identity.HWID != "unchanged" {
		t.Fatal("modified existing source")
	}
	if subs[2].Name != "second" || subs[2].Enabled {
		t.Fatal("wrong duplicate source handling")
	}
	sub := subs[1]
	want := model.ExtIdentity{HWID: "rospanel-happ-ee1a5b52c2a556affffcdcc9278405dc", DeviceOS: "RosPanel", OSVersion: "1.0", DeviceModel: "Happ Subscription", UserAgent: "RosPanel-Happ/1.0"}
	if sub.Source != source || sub.Name != "legacy" || sub.Identity != want || sub.Enabled || len(sub.Relays) > 0 || !sub.Routing.IsZero() || sub.ServerCount != 2 || sub.LastFetchAt != 60 || sub.LastOKAt != 50 || sub.CreatedAt != 20 {
		t.Fatalf("imported subscription: %+v", sub)
	}
	servers, err := st.ExtServers()
	if err != nil || len(servers) != 2 {
		t.Fatal(len(servers), err)
	}
	ep, _ := extsub.Parse(link)
	if servers[0].Enabled || servers[0].Key != ep.Key() || servers[0].Link != link || servers[0].SeenAt != 50 || !servers[1].Enabled {
		t.Fatalf("imported servers: %+v", servers)
	}
	if got, err := st.EnabledExtServers(); err != nil || len(got) != 0 {
		t.Fatal("published legacy servers", err)
	}
	var rawSource, rawLink string
	if err := st.db.QueryRow("SELECT source,link FROM ext_subscriptions s JOIN ext_servers e ON e.sub_id=s.id WHERE s.id=?", sub.ID).Scan(&rawSource, &rawLink); err != nil || !strings.HasPrefix(rawSource, "enc:v1:") || !strings.HasPrefix(rawLink, "enc:v1:") {
		t.Fatal("unencrypted records", err)
	}
	if err := st.DeleteExtSubscription(sub.ID); err != nil {
		t.Fatal(err)
	}
	st.Close()
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st = reopened
	if err := st.ImportLegacyHapp(); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ExtSubscriptions(); err != nil || len(got) != 2 {
		t.Fatal("recreated deleted source", err)
	}
	if err := st.db.QueryRow("SELECT count(*) FROM happ_nodes WHERE subscription_id=1").Scan(&count); err != nil || count != 4 {
		t.Fatal("lost originals", count, err)
	}
}

func TestImportLegacyHappRollback(t *testing.T) {
	st := extStore(t)
	if _, err := st.db.Exec(`INSERT INTO happ_subscriptions(id,url) VALUES(1,'https://provider.invalid/sub');
 INSERT INTO happ_nodes(subscription_id,identity_key,uri) VALUES(1,'a','vless://first@node.invalid:443');
 CREATE TRIGGER interrupt_import BEFORE INSERT ON ext_servers BEGIN SELECT RAISE(ABORT,'stopped'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportLegacyHapp(); err == nil {
		t.Fatal("expected import failure")
	}
	if got, err := st.ExtSubscriptions(); err != nil || len(got) != 0 {
		t.Fatal("partial import", err)
	}
	if _, err := st.db.Exec("DROP TRIGGER interrupt_import"); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportLegacyHapp(); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ExtServers(); err != nil || len(got) != 1 {
		t.Fatal("failed to retry", err)
	}
}

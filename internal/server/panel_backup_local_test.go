package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shu1t3/rospanel-shu1t3/internal/backup"
	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
	"github.com/Shu1t3/rospanel-shu1t3/internal/store"
)

func TestLocalBackupStatusAndTrialRestore(t *testing.T) {
	rt, st := rolesTestRouter(t)
	h := rt.panelMux()
	owner := signIn(t, st, "owner", model.RoleOwner, false)
	admin := signIn(t, st, "admin", model.RoleAdmin, false)
	for _, route := range rt.routes {
		if strings.Contains(route, "/api/migration/") {
			t.Fatal(route)
		}
	}
	call := func(cookie *http.Cookie, method, path string, want int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/backup/"+path, nil)
		r.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s: %d want %d: %s", path, rec.Code, want, rec.Body.String())
		}
		if out != nil {
			if err := json.NewDecoder(rec.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}
	call(admin, "GET", "status", 403, nil)
	call(admin, "POST", "trial-restore", 403, nil)
	var status backup.BackupStatusView
	call(owner, "GET", "status", 200, &status)
	if status.TotalLocalBackups != 0 || status.LastBackupAt != nil || status.RPOSeconds != -1 {
		t.Fatal(status)
	}
	call(owner, "POST", "trial-restore", 404, nil)
	// A closed database makes the archive independent of the router's live WAL.
	db, err := store.Open(filepath.Join(rt.dataDir, "rospanel.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	path, err := backup.WriteLocal(rt.dataDir, backup.Manifest{}, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	call(owner, "GET", "status", 200, &status)
	if status.TotalLocalBackups != 1 || status.LastBackupAt == nil || status.RPOSeconds < 3599 {
		t.Fatal(status)
	}
	var report backup.TrialRestoreReport
	call(owner, "POST", "trial-restore", 200, &report)
	if !report.Valid {
		t.Fatalf("trial failed: %+v", report)
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	call(owner, "POST", "trial-restore", 200, &report)
	if report.Valid || report.Error == "" {
		t.Fatalf("broken archive: %+v", report)
	}
}

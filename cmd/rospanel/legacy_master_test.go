package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyMasterStartup(t *testing.T) {
	const completed = `{"role":"master","phase":"completed","fenced":false,"id":"old"}`
	for _, tc := range []struct {
		name, state, marker string
		candidate, allow    bool
	}{
		{"clean", "", "", false, true},
		{"old unit without state", "", "", true, false},
		{"candidate configuration only", "", "candidate.json", false, false},
		{"promoted", completed, "candidate.json", true, true},
		{"ordinary unit after promotion", completed, "candidate.json", false, true},
		{"incomplete write", completed, "migration_state.json.tmp", false, false},
		{"invalid JSON", "{", "", false, false},
		{"missing fence", `{"role":"master","phase":"completed"}`, "", false, false},
		{"fenced", `{"role":"master","phase":"completed","fenced":true}`, "", true, false},
		{"idle", `{"role":"master","phase":"idle","fenced":false}`, "", false, true},
		{"candidate idle", `{"role":"master","phase":"idle","fenced":false}`, "", true, false},
		{"rolled back", `{"role":"master","phase":"rolled_back","fenced":false}`, "", false, true},
		{"switching", `{"role":"master","phase":"switching","fenced":false}`, "", false, false},
		{"standby", `{"role":"standby","phase":"completed","fenced":false}`, "", false, false},
		{"candidate", `{"role":"candidate","phase":"candidate_ready","fenced":false}`, "", true, false},
		{"decommissioned", `{"role":"decommissioned","phase":"completed","fenced":false}`, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.state != "" {
				if err := os.WriteFile(filepath.Join(dir, "migration_state.json"), []byte(tc.state), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.marker != "" {
				if err := os.WriteFile(filepath.Join(dir, tc.marker), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := checkMasterStartup(dir, tc.candidate); (err == nil) != tc.allow {
				t.Fatalf("allow=%v, got %v", tc.allow, err)
			}
		})
	}
}

func TestLegacyMasterInstall(t *testing.T) {
	dir := t.TempDir()
	unit := filepath.Join(dir, "rospanel.service")
	defaultDir := t.TempDir()
	if keep, err := checkMasterInstall(unit, defaultDir, ""); err != nil || keep {
		t.Fatalf("first install: %v, %v", keep, err)
	}
	if err := os.WriteFile(unit, []byte("[Service]\nEnvironment=ROSPANEL_DATA="+dir+"\nExecStart=/usr/local/bin/rospanel candidate\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := checkMasterInstall(unit, defaultDir, ""); err == nil {
		t.Fatal("unconfirmed promotion")
	}
	if err := os.WriteFile(filepath.Join(dir, "migration_state.json"), []byte(`{"role":"master","phase":"completed","fenced":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if keep, err := checkMasterInstall(unit, defaultDir, ""); err != nil || !keep {
		t.Fatalf("promoted: %v, %v", keep, err)
	}
	if _, err := checkMasterInstall(unit, defaultDir, defaultDir); err == nil {
		t.Fatal("allowed conflicting data directories")
	}
}

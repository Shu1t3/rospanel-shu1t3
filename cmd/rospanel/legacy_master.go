package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Older installations stored the writer role outside SQLite. Check it before
// opening the DB, applying a restore, or starting any background jobs. Leave
// both files intact so that a rollback can still read the old state.
func checkMasterStartup(dataDir string, legacyCandidate bool) error {
	path := filepath.Join(dataDir, "migration_state.json")
	for _, name := range []string{"migration_state.json.tmp", "candidate.json"} {
		_, err := os.Lstat(filepath.Join(dataDir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if name == "migration_state.json.tmp" {
			return fmt.Errorf("unfinished migration state write in %s", dataDir)
		}
		legacyCandidate = true
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !legacyCandidate {
		// A dangling symlink is not evidence that no migration took place.
		if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
	}
	if err != nil {
		return err
	}
	var state struct {
		Role   string `json:"role"`
		Phase  string `json:"phase"`
		Fenced *bool  `json:"fenced"`
	}
	if json.Unmarshal(b, &state) != nil || state.Role != "master" || state.Fenced == nil || *state.Fenced {
		return fmt.Errorf("cannot confirm an unfenced master in %s", path)
	}
	if state.Phase == "completed" || (!legacyCandidate && (state.Phase == "idle" || state.Phase == "rolled_back")) {
		return nil
	}
	return fmt.Errorf("unresolved migration in %s", path)
}

// An old promoted master's unit can point to /var/lib/rospanel-candidate.
// Reinstalling a standard unit there would silently start a fresh master in
// /var/lib/rospanel instead. Preserve the unit and its data directory.
func checkMasterInstall(unitPath, dataDir, explicitDir string) (bool, error) {
	b, err := os.ReadFile(unitPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	unit := string(b)
	candidate := strings.Contains(unit, "RosPanel master migration candidate") || strings.Contains(unit, "ExecStart=/usr/local/bin/rospanel candidate")
	for line := range strings.SplitSeq(unit, "\n") {
		if dir, ok := strings.CutPrefix(line, "Environment=ROSPANEL_DATA="); ok && filepath.IsAbs(dir) {
			if err := checkMasterStartup(dir, candidate); err != nil {
				return false, err
			}
			if !candidate {
				break
			}
			if explicitDir != "" && explicitDir != dir {
				return false, fmt.Errorf("ROSPANEL_DATA conflicts with %s", unitPath)
			}
			return true, nil
		}
	}
	if candidate {
		return false, fmt.Errorf("missing candidate data directory in %s", unitPath)
	}
	return false, checkMasterStartup(dataDir, false)
}

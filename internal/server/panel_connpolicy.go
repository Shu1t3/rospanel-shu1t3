package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/Shu1t3/rospanel-shu1t3/internal/model"
)

// The source policy: where clients may connect from, and who it has refused. Owner
// and admin only — it can cut off paying users, and the block list names the
// addresses it cut.

func (rt *Router) getConnPolicy(w http.ResponseWriter, _ *http.Request) {
	blocked, err := rt.mgr.BlockedIPs(200)
	if err != nil {
		writeManagerErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"policy":  rt.mgr.ConnPolicy(),
		"blocked": blocked,
		// Whether this machine can actually drop anything. Without nftables the
		// policy still records every refusal, and the panel says so rather than
		// letting an operator believe a rule is being enforced.
		"can_enforce": rt.mgr.CanBlockIPs(),
	})
}

func (rt *Router) saveConnPolicy(w http.ResponseWriter, r *http.Request) {
	var req model.ConnPolicy
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := rt.mgr.SaveConnPolicy(req); err != nil {
		writeManagerErr(w, err)
		return
	}
	auditDetails(r, map[string]any{
		"mode": req.Mode, "countries": len(req.Countries), "enforce": req.Enforce,
	})
	writeOK(w)
}

// unblockIP lifts one block by hand — the operator overruling the policy for an
// address it refused.
func (rt *Router) unblockIP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IP string `json:"ip"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ip := strings.TrimSpace(req.IP)
	gone, err := rt.mgr.UnblockIP(ip)
	if err != nil {
		writeManagerErr(w, err)
		return
	}
	if !gone {
		writeErrCode(w, http.StatusNotFound, "err.blockNotFound", "этот адрес не заблокирован")
		return
	}
	auditTarget(r, ip)
	writeOK(w)
}

// getTrustedNets returns the networks no automatic ban may touch.
func (rt *Router) getTrustedNets(w http.ResponseWriter, _ *http.Request) {
	sources, err := rt.mgr.Store().NodeAddresses()
	if err != nil {
		writeManagerErr(w, err)
		return
	}
	alsoTrusted := []string{}
	for _, src := range sources {
		if !src.Trusted && rt.mgr.Trusted(src.IP) {
			alsoTrusted = append(alsoTrusted, src.IP)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nets": rt.mgr.TrustedNets(), "node_ips": rt.mgr.TrustedNodeIPs(),
		"node_sources": sources, "also_trusted": alsoTrusted,
	})
}

func (rt *Router) saveSyncTrust(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID    int64  `json:"id"`
		IP    string `json:"ip"`
		Trust bool   `json:"trust"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := rt.mgr.SetSyncTrust(req.ID, req.IP, req.Trust); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErrCode(w, http.StatusConflict, "err.syncAddressChanged", "адрес синхронизации больше не активен — проверьте список")
			return
		}
		writeManagerErr(w, err)
		return
	}
	auditDetails(r, map[string]any{"node_id": req.ID, "ip": req.IP, "trust": req.Trust})
	writeOK(w)
}

// saveTrustedNets replaces the list, lifting any automatic ban already inside it.
// Owner and admin only, like the policy: a trusted network is one the panel's own
// defences stop answering for.
func (rt *Router) saveTrustedNets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Nets []string `json:"nets"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := rt.mgr.SaveTrustedNets(req.Nets); err != nil {
		writeManagerErr(w, err)
		return
	}
	auditDetails(r, map[string]any{"nets": rt.mgr.TrustedNets()})
	writeOK(w)
}

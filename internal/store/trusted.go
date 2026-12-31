package store

import (
	"database/sql"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
)

// TrustedNets returns the stored list of networks the panel never bans on its own
// (migration 0080), as it was normalized on save. A blank or unreadable column is
// the empty list: trusting nobody is how every ban behaved before the list existed.
func (s *Store) TrustedNets() ([]string, error) {
	var raw string
	if err := s.db.QueryRow(`SELECT trusted_nets FROM settings WHERE id = 1`).Scan(&raw); err != nil {
		return nil, err
	}
	out := []string{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
			return []string{}, nil
		}
	}
	return out, nil
}

// SetTrustedNets stores the list. Callers normalize first.
func (s *Store) SetTrustedNets(nets []string) error {
	if nets == nil {
		nets = []string{}
	}
	b, err := json.Marshal(nets)
	if err != nil {
		return err
	}
	return s.setSetting("trusted_nets", string(b))
}

// NodeAddress distinguishes a configured IP from an observed network exit.
// A sync can come through a shared gateway, so it requires explicit approval.
type NodeAddress struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	IP      string `json:"ip"`
	Sync    bool   `json:"sync"`
	Trusted bool   `json:"trusted"`
}

func (s *Store) NodeAddresses() ([]NodeAddress, error) {
	rows, err := s.rdb.Query(`SELECT id, name, host, CASE WHEN token_hash != '' THEN seen_ip ELSE '' END, trusted_sync_ips
		FROM nodes WHERE enabled = 1 AND deleted_at = 0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NodeAddress{}
	for rows.Next() {
		var id int64
		var name, host, seen, approved string
		if err := rows.Scan(&id, &name, &host, &seen, &approved); err != nil {
			return nil, err
		}
		var configured string
		if a, err := netip.ParseAddr(host); err == nil && a.Zone() == "" && a.Unmap().IsGlobalUnicast() {
			configured = a.Unmap().String()
		}
		for _, ip := range strings.Fields(seen) {
			a, err := netip.ParseAddr(ip)
			if err != nil || a.Zone() != "" || !a.Unmap().IsGlobalUnicast() {
				continue
			}
			// A server manager can edit the host without security permissions.
			// Only a matching authenticated observation can activate its exemption.
			addr := a.Unmap().String()
			match := addr == configured
			out = append(out, NodeAddress{ID: id, Name: name, IP: addr, Sync: !match,
				Trusted: match || slices.Contains(strings.Fields(approved), addr)})
		}
	}
	return out, rows.Err()
}

// SetSyncTrust rejects a stale settings page rather than pinning a previous IP.
func (s *Store) SetSyncTrust(id int64, ip string, trust bool) error {
	return s.withTx(func(tx *sql.Tx) error {
		var seen, approved string
		if err := tx.QueryRow(`SELECT seen_ip, trusted_sync_ips FROM nodes WHERE
			id=? AND enabled=1 AND deleted_at=0 AND token_hash!=''`, id).Scan(&seen, &approved); err != nil {
			return err
		}
		if !slices.Contains(strings.Fields(seen), ip) {
			return sql.ErrNoRows
		}
		ips := slices.DeleteFunc(strings.Fields(approved), func(f string) bool { return f == ip })
		if trust {
			ips = append(ips, ip)
		}
		_, err := tx.Exec(`UPDATE nodes SET trusted_sync_ips=? WHERE id=?`, strings.Join(ips, " "), id)
		return err
	})
}

package store

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"

	"github.com/Shu1t3/rospanel-shu1t3/internal/extsub"
)

// ImportLegacyHapp copies the sources from migration 0069 without fetching them.
// A URL isn't an identity: two subscriptions may have different device IDs,
// enabled servers or grants. Never merge into a live subscription. Keep the
// original rows for rollback and retain the mapping even after operator deletion.
func (s *Store) ImportLegacyHapp() error {
	var anySources bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM happ_subscriptions)").Scan(&anySources); err != nil || !anySources {
		return err
	}
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS legacy_happ_imports (
		happ_id INTEGER PRIMARY KEY, ext_id INTEGER
	)`); err != nil {
		return err
	}

	// Use one transaction per source, including its completion marker. The
	// single writer also serializes retries after a partial upgrade.
	var id int64
	for {
		err := s.withTx(func(tx *sql.Tx) error {
			var source string
			err := tx.QueryRow(`SELECT id, url FROM happ_subscriptions h
				WHERE h.id > ? AND NOT EXISTS (SELECT 1 FROM legacy_happ_imports i WHERE i.happ_id = h.id)
				ORDER BY h.id LIMIT 1`, id).Scan(&id, &source)
			if err != nil {
				return err
			}
			target, err := copyLegacyHapp(tx, id, source)
			if err != nil {
				return err
			}
			_, err = tx.Exec("INSERT INTO legacy_happ_imports(happ_id,ext_id) VALUES(?,?)", id, target)
			return err
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("legacy Happ subscription %d: %w", id, err)
		}
	}
}

func copyLegacyHapp(tx *sql.Tx, id int64, source string) (sql.NullInt64, error) {
	var target sql.NullInt64
	// ValidateSource can resolve DNS or fetch a key table. Only check the
	// shape here; normal netguard checks apply on the first operator sync.
	u, err := url.ParseRequestURI(source)
	if err != nil || (u.Scheme != "https" || u.Hostname() == "" || u.User != nil) && !extsub.IsHappLink(source) {
		// Unusable inputs remain in the original table with a NULL mapping.
		return target, nil
	}
	encrypted := encField(source)
	if encrypted == source {
		return target, errors.New("source encryption unavailable")
	}
	sum := sha256.Sum256([]byte("rospanel-happ:" + source))
	err = tx.QueryRow(`INSERT INTO ext_subscriptions
		(name, source, enabled, hwid, device_os, os_version, device_model, user_agent, created_at, last_fetch_at, last_ok_at)
		SELECT name, ?, 0, ?, 'RosPanel', '1.0', 'Happ Subscription', 'RosPanel-Happ/1.0', created_at, last_fetch_at, last_success_at
		FROM happ_subscriptions WHERE id=? RETURNING id`, encrypted, fmt.Sprintf("rospanel-happ-%x", sum[:16]), id).Scan(&target)
	if err != nil {
		return target, err
	}
	rows, err := tx.Query("SELECT uri,enabled,last_seen_at FROM happ_nodes WHERE subscription_id=? ORDER BY id", id)
	if err != nil {
		return target, err
	}
	defer rows.Close()
	for rows.Next() {
		var uri string
		var enabled int
		var seenAt int64
		if err := rows.Scan(&uri, &enabled, &seenAt); err != nil {
			return target, err
		}
		ep, ok := extsub.Parse(uri)
		if !ok {
			continue
		}
		link := encField(ep.Link)
		if link == ep.Link {
			return target, errors.New("link encryption unavailable")
		}
		// As in ParseAll, the first link wins. A disabled duplicate takes
		// precedence so an operator's exclusion cannot be silently reversed.
		if _, err := tx.Exec(`INSERT INTO ext_servers (sub_id,key,name,protocol,host,port,link,enabled,seen_at)
			VALUES (?,?,?,?,?,?,?,?,?)
			ON CONFLICT(sub_id,key) DO UPDATE SET enabled=min(enabled,excluded.enabled)`,
			target, ep.Key(), ep.Name, ep.Protocol, ep.Host, ep.Port, link, enabled == 1, seenAt); err != nil {
			return target, err
		}
	}
	if err := rows.Err(); err != nil {
		return target, err
	}
	_, err = tx.Exec(`UPDATE ext_subscriptions SET server_count=(SELECT count(*) FROM ext_servers WHERE sub_id=?) WHERE id=?`, target, target)
	return target, err
}

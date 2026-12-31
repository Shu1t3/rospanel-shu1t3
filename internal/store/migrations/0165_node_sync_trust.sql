-- Exact, operator-approved sync addresses of the current installation only.
ALTER TABLE nodes ADD COLUMN trusted_sync_ips TEXT NOT NULL DEFAULT '';

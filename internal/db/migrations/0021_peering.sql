-- Members decide for themselves whether the peering matrix names them.
ALTER TABLE members ADD COLUMN in_matrix INTEGER NOT NULL DEFAULT 1 CHECK (in_matrix IN (0,1));

-- Which two addresses exchange BGP packets. A session has no direction here:
-- the lower id comes first, so each one is a single row whoever was sampled.
-- The address family is that of the addresses.
CREATE TABLE bgp_sessions (
  vlan_id INTEGER NOT NULL, low_id INTEGER NOT NULL, high_id INTEGER NOT NULL,
  first_seen TEXT NOT NULL, last_seen TEXT NOT NULL, samples INTEGER NOT NULL CHECK (samples > 0), agent TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (low_id, high_id), CHECK (low_id < high_id),
  FOREIGN KEY (low_id, vlan_id) REFERENCES ip_addresses(id, vlan_id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (high_id, vlan_id) REFERENCES ip_addresses(id, vlan_id) ON DELETE CASCADE ON UPDATE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX bgp_sessions_high ON bgp_sessions(high_id);
CREATE INDEX bgp_sessions_vlan ON bgp_sessions(vlan_id, last_seen);

-- What was seen of an address says nothing about its next holder. held_since is
-- when the present one got it, because reports can arrive hours late.
ALTER TABLE ip_addresses ADD COLUMN held_since TEXT;
CREATE TRIGGER bgp_sessions_readdressed AFTER UPDATE OF ipv4_id, ipv6_id, port_id ON port_vlans
WHEN OLD.ipv4_id IS NOT NEW.ipv4_id OR OLD.ipv6_id IS NOT NEW.ipv6_id OR OLD.port_id <> NEW.port_id
BEGIN
  DELETE FROM bgp_sessions WHERE (low_id = OLD.ipv4_id OR high_id = OLD.ipv4_id) AND (OLD.ipv4_id IS NOT NEW.ipv4_id OR OLD.port_id <> NEW.port_id);
  DELETE FROM bgp_sessions WHERE (low_id = OLD.ipv6_id OR high_id = OLD.ipv6_id) AND (OLD.ipv6_id IS NOT NEW.ipv6_id OR OLD.port_id <> NEW.port_id);
  UPDATE ip_addresses SET held_since = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id = NEW.ipv4_id AND (OLD.ipv4_id IS NOT NEW.ipv4_id OR OLD.port_id <> NEW.port_id) OR id = NEW.ipv6_id AND (OLD.ipv6_id IS NOT NEW.ipv6_id OR OLD.port_id <> NEW.port_id);
END;
CREATE TRIGGER bgp_sessions_attached AFTER INSERT ON port_vlans WHEN NEW.ipv4_id IS NOT NULL OR NEW.ipv6_id IS NOT NULL
BEGIN
  UPDATE ip_addresses SET held_since = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id IN (NEW.ipv4_id, NEW.ipv6_id);
END;
CREATE TRIGGER bgp_sessions_detached AFTER DELETE ON port_vlans
BEGIN
  DELETE FROM bgp_sessions WHERE low_id IN (OLD.ipv4_id, OLD.ipv6_id) OR high_id IN (OLD.ipv4_id, OLD.ipv6_id);
END;
CREATE TRIGGER bgp_sessions_new_holder AFTER UPDATE OF member_id ON ports WHEN OLD.member_id <> NEW.member_id
BEGIN
  DELETE FROM bgp_sessions WHERE low_id IN (SELECT ipv4_id FROM port_vlans WHERE port_id = NEW.id UNION ALL SELECT ipv6_id FROM port_vlans WHERE port_id = NEW.id)
    OR high_id IN (SELECT ipv4_id FROM port_vlans WHERE port_id = NEW.id UNION ALL SELECT ipv6_id FROM port_vlans WHERE port_id = NEW.id);
  UPDATE ip_addresses SET held_since = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id IN (SELECT ipv4_id FROM port_vlans WHERE port_id = NEW.id UNION ALL SELECT ipv6_id FROM port_vlans WHERE port_id = NEW.id);
END;

-- Who reports sessions, so that a silent collector is noticed. source is the
-- address the reports come from.
CREATE TABLE bgp_collectors (
  source TEXT PRIMARY KEY, username TEXT NOT NULL, first_call_at TEXT NOT NULL, last_call_at TEXT NOT NULL, last_accepted_at TEXT,
  calls INTEGER NOT NULL DEFAULT 0, accepted INTEGER NOT NULL DEFAULT 0, ignored INTEGER NOT NULL DEFAULT 0,
  last_ignored TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(last_ignored)), last_unknown TEXT NOT NULL DEFAULT ''
) STRICT, WITHOUT ROWID;

-- What a member notes about another one. The other one never sees it.
CREATE TABLE peering_partners (
  member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, partner_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  mark TEXT NOT NULL DEFAULT 'auto' CHECK (mark IN ('auto','peered','declined','avoid')), notes TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL, updated_by TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (member_id, partner_id), CHECK (member_id <> partner_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX peering_partners_partner ON peering_partners(partner_id);

-- What happened between the two, newest last. A request is stored
-- together with its mail, whose outcome is copied here. 'imported' sums up older records.
CREATE TABLE peering_history (
  id INTEGER PRIMARY KEY, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, partner_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('request','contacted','mark','notes','imported')), at TEXT NOT NULL,
  username TEXT NOT NULL DEFAULT '', by_staff INTEGER NOT NULL DEFAULT 0 CHECK (by_staff IN (0,1)),
  mark TEXT, requests INTEGER NOT NULL DEFAULT 0,
  outcome TEXT CHECK (outcome IN ('sending','sent','copy_failed','failed')), recipient TEXT, reply_to TEXT, copies TEXT, subject TEXT, body TEXT,
  CHECK ((kind = 'request') = (outcome IS NOT NULL AND recipient IS NOT NULL AND subject IS NOT NULL AND body IS NOT NULL)), CHECK (member_id <> partner_id)
) STRICT;
CREATE INDEX peering_history_pair ON peering_history(member_id, partner_id, at);
CREATE INDEX peering_history_partner ON peering_history(partner_id);

-- A member's own wording of the request. Without a row the built-in one applies.
CREATE TABLE peering_templates (
  member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, language TEXT NOT NULL CHECK (language IN ('en','zh')),
  subject TEXT NOT NULL, body TEXT NOT NULL, updated_at TEXT NOT NULL, updated_by TEXT NOT NULL DEFAULT '',
  by_staff INTEGER NOT NULL DEFAULT 0 CHECK (by_staff IN (0,1)), version INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (member_id, language)
) STRICT, WITHOUT ROWID;

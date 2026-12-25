-- People and members ---------------------------------------------------------
CREATE TABLE members (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL, short_name TEXT NOT NULL UNIQUE COLLATE NOCASE, display_name TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('full','associate','internal','probono')),
  status TEXT NOT NULL DEFAULT 'normal' CHECK (status IN ('normal','not_connected','suspended')),
  asn INTEGER CHECK (asn BETWEEN 1 AND 4294967295),
  as_set_v4 TEXT, as_set_v6 TEXT, irr_source_id INTEGER,
  max_prefixes_v4 INTEGER CHECK (max_prefixes_v4 >= 0), max_prefixes_v6 INTEGER CHECK (max_prefixes_v6 >= 0),
  peering_policy TEXT NOT NULL DEFAULT 'open', peering_email TEXT, website TEXT,
  noc_email TEXT, noc_phone TEXT, noc_phone_24h TEXT, noc_hours TEXT, noc_url TEXT,
  joined_on TEXT, left_on TEXT,
  is_reseller INTEGER NOT NULL DEFAULT 0 CHECK (is_reseller IN (0,1)),
  reseller_id INTEGER REFERENCES members(id) ON DELETE RESTRICT,
  in_manrs INTEGER NOT NULL DEFAULT 0, in_peeringdb INTEGER NOT NULL DEFAULT 0, allow_peeringdb_login INTEGER NOT NULL DEFAULT 1,
  company TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(company)), billing TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(billing)),
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')), updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
  CHECK (reseller_id IS NULL OR (reseller_id <> id AND is_reseller = 0))
) STRICT;
CREATE INDEX members_asn ON members(asn);
CREATE TABLE tags (id INTEGER PRIMARY KEY, slug TEXT NOT NULL UNIQUE COLLATE NOCASE, label TEXT NOT NULL, description TEXT, internal INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE TABLE member_tags (member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE, PRIMARY KEY (member_id, tag_id)) STRICT, WITHOUT ROWID;
CREATE TABLE users (
  id INTEGER PRIMARY KEY, username TEXT NOT NULL UNIQUE COLLATE NOCASE, name TEXT NOT NULL DEFAULT '', email TEXT NOT NULL, phone TEXT,
  password_hash TEXT NOT NULL DEFAULT '', disabled INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0,1)), peeringdb_id INTEGER UNIQUE,
  default_member_id INTEGER REFERENCES members(id) ON DELETE SET NULL,
  prefs TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(prefs)),
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')), updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
) STRICT;
CREATE TABLE memberships (
  id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('viewer','manager','operator')), source TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual','peeringdb')),
  last_login_at TEXT, last_login_ip TEXT, UNIQUE (user_id, member_id)
) STRICT;
CREATE INDEX memberships_member ON memberships(member_id);
CREATE TABLE totp (user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, secret_enc TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 0, last_step INTEGER NOT NULL DEFAULT 0, failures INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE TABLE recovery_codes (user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, digest TEXT NOT NULL, used_at TEXT, PRIMARY KEY (user_id, digest)) STRICT, WITHOUT ROWID;
-- member_id lives on the session, so switching member affects one browser only.
CREATE TABLE sessions (
  digest TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, member_id INTEGER REFERENCES members(id) ON DELETE CASCADE,
  actor_id INTEGER REFERENCES users(id) ON DELETE CASCADE, second_factor INTEGER NOT NULL DEFAULT 0, remember INTEGER NOT NULL DEFAULT 0,
  ip TEXT NOT NULL, user_agent TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, seen_at TEXT NOT NULL, expires_at TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX sessions_user ON sessions(user_id);
CREATE TABLE api_keys (
  id INTEGER PRIMARY KEY, membership_id INTEGER NOT NULL REFERENCES memberships(id) ON DELETE CASCADE, identifier TEXT UNIQUE, digest TEXT NOT NULL UNIQUE,
  description TEXT NOT NULL, allowed_networks TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_networks)),
  expires_at TEXT NOT NULL, last_used_at TEXT, last_used_ip TEXT, created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
) STRICT;
CREATE TABLE password_resets (digest TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, expires_at TEXT NOT NULL) STRICT, WITHOUT ROWID;
-- Keyed by the submitted name so unknown users lock exactly like real ones.
CREATE TABLE login_throttle (username TEXT PRIMARY KEY COLLATE NOCASE, failures INTEGER NOT NULL, last_failure_at TEXT NOT NULL, blocked_until TEXT) STRICT, WITHOUT ROWID;
CREATE TABLE login_events (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, member_id INTEGER REFERENCES members(id) ON DELETE SET NULL, method TEXT NOT NULL, ip TEXT NOT NULL, at TEXT NOT NULL) STRICT;
CREATE INDEX login_events_user ON login_events(user_id, at);
CREATE TABLE audit_log (
  id INTEGER PRIMARY KEY, at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')), actor_id INTEGER REFERENCES users(id) ON DELETE SET NULL, on_behalf_of INTEGER REFERENCES users(id) ON DELETE SET NULL,
  action TEXT NOT NULL, entity TEXT NOT NULL, entity_id INTEGER, member_id INTEGER, summary TEXT NOT NULL, changes TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(changes))
) STRICT;
CREATE INDEX audit_entity ON audit_log(entity, entity_id);
CREATE INDEX audit_member ON audit_log(member_id, at);
CREATE TABLE contacts (id INTEGER PRIMARY KEY, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, name TEXT NOT NULL, position TEXT, email TEXT, phone TEXT, mobile TEXT, notes TEXT) STRICT;
CREATE TABLE contact_groups (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, kind TEXT NOT NULL DEFAULT 'role', description TEXT, active INTEGER NOT NULL DEFAULT 1, max_per_member INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE TABLE contact_group_members (contact_id INTEGER NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, group_id INTEGER NOT NULL REFERENCES contact_groups(id) ON DELETE CASCADE, PRIMARY KEY (contact_id, group_id)) STRICT, WITHOUT ROWID;
CREATE TABLE member_notes (id INTEGER PRIMARY KEY, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, author_id INTEGER REFERENCES users(id) ON DELETE SET NULL, title TEXT NOT NULL, body TEXT NOT NULL, internal INTEGER NOT NULL DEFAULT 1, pinned INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL) STRICT;

-- Network --------------------------------------------------------------------
CREATE TABLE infrastructures (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, short_name TEXT NOT NULL UNIQUE, is_primary INTEGER NOT NULL DEFAULT 0 CHECK (is_primary IN (0,1)), country TEXT, peeringdb_id INTEGER, ixf_id INTEGER, hide_from_ixf INTEGER NOT NULL DEFAULT 0, notes TEXT) STRICT;
CREATE UNIQUE INDEX one_primary_infrastructure ON infrastructures(is_primary) WHERE is_primary = 1;
CREATE TABLE facilities (id INTEGER PRIMARY KEY, name TEXT NOT NULL, short_name TEXT NOT NULL UNIQUE, tag TEXT NOT NULL, address TEXT, city TEXT, country TEXT, noc_phone TEXT, noc_email TEXT, office_phone TEXT, office_email TEXT, peeringdb_id INTEGER, notes TEXT) STRICT;
CREATE TABLE racks (id INTEGER PRIMARY KEY, facility_id INTEGER NOT NULL REFERENCES facilities(id) ON DELETE RESTRICT, name TEXT NOT NULL, colo_reference TEXT, height INTEGER, kind TEXT, u_from TEXT CHECK (u_from IN ('top','bottom')), notes TEXT, UNIQUE (facility_id, name)) STRICT;
-- lag_prefix keeps trailing spaces: some platforms need "Port-channel 1".
CREATE TABLE vendors (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE, short_name TEXT, lag_prefix TEXT) STRICT;
CREATE TABLE switches (
  id INTEGER PRIMARY KEY, infrastructure_id INTEGER NOT NULL REFERENCES infrastructures(id) ON DELETE RESTRICT, rack_id INTEGER NOT NULL REFERENCES racks(id) ON DELETE RESTRICT, vendor_id INTEGER NOT NULL REFERENCES vendors(id) ON DELETE RESTRICT,
  name TEXT NOT NULL UNIQUE, hostname TEXT NOT NULL, mgmt_ipv4 TEXT, mgmt_ipv6 TEXT, mgmt_mac TEXT, snmp_community_enc TEXT, model TEXT, serial TEXT, os TEXT, os_version TEXT, os_date TEXT,
  active INTEGER NOT NULL DEFAULT 1, poll INTEGER NOT NULL DEFAULT 1, last_polled_at TEXT, last_poll_error TEXT, supports_mau INTEGER, uptime_ticks INTEGER, engine_time INTEGER, engine_boots INTEGER,
  asn INTEGER CHECK (asn BETWEEN 1 AND 4294967295), loopback_ip TEXT UNIQUE, loopback_name TEXT, notes TEXT
) STRICT;
CREATE TABLE switch_ports (
  id INTEGER PRIMARY KEY, switch_id INTEGER NOT NULL REFERENCES switches(id) ON DELETE CASCADE,
  role TEXT NOT NULL DEFAULT 'unset' CHECK (role IN ('unset','peering','monitor','core','other','management','fanout','reseller')),
  name TEXT NOT NULL, if_name TEXT, if_alias TEXT, if_index INTEGER, active INTEGER NOT NULL DEFAULT 1, speed_mbps INTEGER, mtu INTEGER, mac TEXT, admin_state INTEGER, oper_state INTEGER, last_change_at TEXT, last_polled_at TEXT, lag_if_index INTEGER,
  mau TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(mau))
) STRICT;
CREATE UNIQUE INDEX switch_ports_ifindex ON switch_ports(switch_id, if_index) WHERE if_index IS NOT NULL;
CREATE TABLE vlans (
  id INTEGER PRIMARY KEY, infrastructure_id INTEGER NOT NULL REFERENCES infrastructures(id) ON DELETE RESTRICT, name TEXT NOT NULL, tag INTEGER NOT NULL CHECK (tag BETWEEN 1 AND 4094), config_name TEXT NOT NULL,
  private INTEGER NOT NULL DEFAULT 0 CHECK (private IN (0,1)), in_matrix INTEGER NOT NULL DEFAULT 0, in_peering_tool INTEGER NOT NULL DEFAULT 0, export_ixf INTEGER NOT NULL DEFAULT 1, notes TEXT,
  UNIQUE (infrastructure_id, config_name), CHECK (private = 0 OR export_ixf = 0)
) STRICT;
CREATE TABLE subnets (vlan_id INTEGER NOT NULL REFERENCES vlans(id) ON DELETE CASCADE, family INTEGER NOT NULL CHECK (family IN (4,6)), prefix TEXT NOT NULL, PRIMARY KEY (vlan_id, family)) STRICT, WITHOUT ROWID;
-- sort_key is the 16-byte form, so ordering and range checks are numeric.
CREATE TABLE ip_addresses (id INTEGER PRIMARY KEY, vlan_id INTEGER NOT NULL REFERENCES vlans(id) ON DELETE RESTRICT, family INTEGER NOT NULL CHECK (family IN (4,6)), address TEXT NOT NULL, sort_key BLOB NOT NULL CHECK (length(sort_key) = 16), reserved_for TEXT, UNIQUE (vlan_id, sort_key), UNIQUE (id, vlan_id)) STRICT;

-- A port is what a member buys: links (physical) plus attachments (VLANs).
CREATE TABLE ports (id INTEGER PRIMARY KEY, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE RESTRICT, name TEXT, description TEXT, mtu INTEGER, tagged INTEGER NOT NULL DEFAULT 0, lag_number INTEGER, lag INTEGER NOT NULL DEFAULT 0, lacp_fast INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))) STRICT;
CREATE INDEX ports_member ON ports(member_id);
CREATE TABLE port_links (
  id INTEGER PRIMARY KEY, port_id INTEGER NOT NULL REFERENCES ports(id) ON DELETE CASCADE, switch_port_id INTEGER UNIQUE REFERENCES switch_ports(id) ON DELETE RESTRICT, fanout_link_id INTEGER UNIQUE REFERENCES port_links(id) ON DELETE SET NULL,
  state TEXT NOT NULL CHECK (state IN ('connected','disabled','notconnected','awaitingxconnect','quarantine')), speed_mbps INTEGER CHECK (speed_mbps > 0), rate_limit_mbps INTEGER CHECK (rate_limit_mbps > 0), duplex TEXT NOT NULL DEFAULT 'full' CHECK (duplex IN ('full','half')), autoneg INTEGER NOT NULL DEFAULT 1, notes TEXT
) STRICT;
CREATE INDEX port_links_port ON port_links(port_id);
CREATE TABLE port_vlans (
  id INTEGER PRIMARY KEY, port_id INTEGER NOT NULL REFERENCES ports(id) ON DELETE CASCADE, vlan_id INTEGER NOT NULL REFERENCES vlans(id) ON DELETE RESTRICT,
  ipv4_enabled INTEGER NOT NULL DEFAULT 0, ipv4_id INTEGER UNIQUE, ipv4_hostname TEXT, ipv4_md5_enc TEXT, ipv4_max_prefixes INTEGER, ipv4_ping INTEGER NOT NULL DEFAULT 1, ipv4_monitor_bgp INTEGER NOT NULL DEFAULT 1,
  ipv6_enabled INTEGER NOT NULL DEFAULT 0, ipv6_id INTEGER UNIQUE, ipv6_hostname TEXT, ipv6_md5_enc TEXT, ipv6_max_prefixes INTEGER, ipv6_ping INTEGER NOT NULL DEFAULT 1, ipv6_monitor_bgp INTEGER NOT NULL DEFAULT 1,
  rs_client INTEGER NOT NULL DEFAULT 0, irr_filter INTEGER NOT NULL DEFAULT 1, allow_more_specifics INTEGER NOT NULL DEFAULT 0, as112_client INTEGER NOT NULL DEFAULT 0, multicast INTEGER NOT NULL DEFAULT 0, busy_host INTEGER NOT NULL DEFAULT 0, notes TEXT,
  UNIQUE (id, vlan_id),
  FOREIGN KEY (ipv4_id, vlan_id) REFERENCES ip_addresses(id, vlan_id) ON DELETE RESTRICT, FOREIGN KEY (ipv6_id, vlan_id) REFERENCES ip_addresses(id, vlan_id) ON DELETE RESTRICT,
  CHECK (ipv4_enabled = 0 OR ipv4_id IS NOT NULL), CHECK (ipv6_enabled = 0 OR ipv6_id IS NOT NULL)
) STRICT;
CREATE INDEX port_vlans_port ON port_vlans(port_id);
CREATE INDEX port_vlans_vlan ON port_vlans(vlan_id);
CREATE TRIGGER port_vlans_family_insert BEFORE INSERT ON port_vlans
WHEN EXISTS (SELECT 1 FROM ip_addresses WHERE (id = NEW.ipv4_id AND family <> 4) OR (id = NEW.ipv6_id AND family <> 6))
BEGIN SELECT RAISE(ABORT, 'address family mismatch'); END;
CREATE TRIGGER port_vlans_family_update BEFORE UPDATE OF ipv4_id, ipv6_id ON port_vlans
WHEN EXISTS (SELECT 1 FROM ip_addresses WHERE (id = NEW.ipv4_id AND family <> 4) OR (id = NEW.ipv6_id AND family <> 6))
BEGIN SELECT RAISE(ABORT, 'address family mismatch'); END;
CREATE TABLE port_macs (id INTEGER PRIMARY KEY, port_vlan_id INTEGER NOT NULL, vlan_id INTEGER NOT NULL, mac TEXT NOT NULL CHECK (length(mac) = 12 AND mac NOT GLOB '*[^0-9a-f]*'), created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')), UNIQUE (vlan_id, mac),
  FOREIGN KEY (port_vlan_id, vlan_id) REFERENCES port_vlans(id, vlan_id) ON DELETE CASCADE ON UPDATE CASCADE) STRICT;
CREATE TABLE learned_macs (port_id INTEGER NOT NULL REFERENCES ports(id) ON DELETE CASCADE, vlan_id INTEGER NOT NULL REFERENCES vlans(id) ON DELETE CASCADE, mac TEXT NOT NULL, first_seen TEXT NOT NULL, last_seen TEXT NOT NULL, PRIMARY KEY (port_id, vlan_id, mac)) STRICT, WITHOUT ROWID;
CREATE INDEX learned_macs_mac ON learned_macs(mac);
CREATE TABLE oui (prefix TEXT PRIMARY KEY, organisation TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE sflow_targets (id INTEGER PRIMARY KEY, port_id INTEGER NOT NULL REFERENCES ports(id) ON DELETE CASCADE, ip TEXT NOT NULL, udp_port INTEGER NOT NULL CHECK (udp_port BETWEEN 1 AND 65535)) STRICT;
CREATE TABLE core_bundles (id INTEGER PRIMARY KEY, kind TEXT NOT NULL CHECK (kind IN ('ecmp','l2-lag','l3-lag')), description TEXT NOT NULL, graph_title TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 0, bfd INTEGER NOT NULL DEFAULT 0, stp INTEGER NOT NULL DEFAULT 0, cost INTEGER, preference INTEGER, subnet TEXT) STRICT;
CREATE TABLE core_links (id INTEGER PRIMARY KEY, bundle_id INTEGER NOT NULL REFERENCES core_bundles(id) ON DELETE CASCADE, link_a_id INTEGER NOT NULL UNIQUE REFERENCES port_links(id) ON DELETE RESTRICT, link_b_id INTEGER NOT NULL UNIQUE REFERENCES port_links(id) ON DELETE RESTRICT, enabled INTEGER NOT NULL DEFAULT 0, bfd INTEGER NOT NULL DEFAULT 0, subnet TEXT, CHECK (link_a_id <> link_b_id)) STRICT;
CREATE TABLE console_servers (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, hostname TEXT, vendor_id INTEGER NOT NULL REFERENCES vendors(id) ON DELETE RESTRICT, rack_id INTEGER NOT NULL REFERENCES racks(id) ON DELETE RESTRICT, model TEXT, serial TEXT, active INTEGER NOT NULL DEFAULT 1, notes TEXT) STRICT;
CREATE TABLE console_connections (id INTEGER PRIMARY KEY, console_server_id INTEGER NOT NULL REFERENCES console_servers(id) ON DELETE RESTRICT, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, port TEXT NOT NULL, description TEXT NOT NULL, serial_settings TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(serial_settings)), notes TEXT, UNIQUE (console_server_id, port)) STRICT;
CREATE TABLE equipment (id INTEGER PRIMARY KEY, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, rack_id INTEGER NOT NULL REFERENCES racks(id) ON DELETE RESTRICT, name TEXT NOT NULL, description TEXT) STRICT;

-- Cross-connects ---------------------------------------------------------------
CREATE TABLE patch_panels (id INTEGER PRIMARY KEY, rack_id INTEGER NOT NULL REFERENCES racks(id) ON DELETE RESTRICT, name TEXT NOT NULL, colo_reference TEXT NOT NULL, cable TEXT NOT NULL CHECK (cable IN ('utp','smf','mmf','other')), connector TEXT NOT NULL CHECK (connector IN ('rj45','sc','lc','mu','other')), colo_numbering TEXT NOT NULL DEFAULT 'duplex' CHECK (colo_numbering IN ('simplex','duplex')), port_prefix TEXT NOT NULL DEFAULT '', installed_on TEXT, active INTEGER NOT NULL DEFAULT 1, default_chargeable TEXT NOT NULL DEFAULT 'no', u_position INTEGER, mounted TEXT CHECK (mounted IN ('front','rear')), notes TEXT) STRICT;
-- The id is printed on letters as PPP-00042, so imports must preserve it.
CREATE TABLE patch_ports (
  id INTEGER PRIMARY KEY, panel_id INTEGER NOT NULL REFERENCES patch_panels(id) ON DELETE RESTRICT, number INTEGER NOT NULL CHECK (number > 0), pair_of_id INTEGER UNIQUE REFERENCES patch_ports(id) ON DELETE SET NULL,
  state TEXT NOT NULL DEFAULT 'available' CHECK (state IN ('available','awaiting_xconnect','connected','awaiting_cease','ceased','broken','reserved','prewired','other')),
  switch_port_id INTEGER UNIQUE REFERENCES switch_ports(id) ON DELETE RESTRICT, member_id INTEGER REFERENCES members(id) ON DELETE RESTRICT, description TEXT, notes TEXT, private_notes TEXT, internal_use INTEGER NOT NULL DEFAULT 0,
  chargeable TEXT NOT NULL DEFAULT 'no' CHECK (chargeable IN ('yes','no','half','other')), owned_by TEXT CHECK (owned_by IN ('member','ixp','provider','facility','other')), colo_circuit_ref TEXT, colo_billing_ref TEXT, ticket_ref TEXT, loa_code TEXT,
  assigned_on TEXT, connected_on TEXT, cease_requested_on TEXT, ceased_on TEXT, state_changed_on TEXT, UNIQUE (panel_id, number), CHECK (pair_of_id IS NULL OR pair_of_id <> id)
) STRICT;
CREATE INDEX patch_ports_member ON patch_ports(member_id);
CREATE TABLE patch_history (id INTEGER PRIMARY KEY, patch_port_id INTEGER NOT NULL REFERENCES patch_ports(id) ON DELETE CASCADE, member_id INTEGER, member_name TEXT, switch_port TEXT, archived_at TEXT NOT NULL, snapshot TEXT NOT NULL CHECK (json_valid(snapshot))) STRICT;
CREATE TABLE patch_files (id INTEGER PRIMARY KEY, patch_port_id INTEGER REFERENCES patch_ports(id) ON DELETE CASCADE, history_id INTEGER REFERENCES patch_history(id) ON DELETE CASCADE, name TEXT NOT NULL, media_type TEXT NOT NULL, size INTEGER NOT NULL, sha256 TEXT NOT NULL, private INTEGER NOT NULL DEFAULT 1, uploaded_by TEXT, uploaded_at TEXT NOT NULL, CHECK ((patch_port_id IS NULL) <> (history_id IS NULL))) STRICT;

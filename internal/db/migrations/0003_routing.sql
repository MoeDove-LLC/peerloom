CREATE TABLE irr_sources (id INTEGER PRIMARY KEY, host TEXT NOT NULL, sources TEXT NOT NULL, notes TEXT) STRICT;
-- Results are stored per member, never per AS-SET, so two members naming the
-- same set cannot pick up each other's data.
CREATE TABLE irr_prefixes (member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, family INTEGER NOT NULL CHECK (family IN (4,6)), prefix TEXT NOT NULL, first_seen TEXT NOT NULL, PRIMARY KEY (member_id, family, prefix)) STRICT, WITHOUT ROWID;
CREATE TABLE irr_asns (member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, family INTEGER NOT NULL CHECK (family IN (4,6)), asn INTEGER NOT NULL CHECK (asn BETWEEN 1 AND 4294967295), first_seen TEXT NOT NULL, PRIMARY KEY (member_id, family, asn)) STRICT, WITHOUT ROWID;
CREATE TABLE irr_runs (member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, family INTEGER NOT NULL CHECK (family IN (4,6)), kind TEXT NOT NULL CHECK (kind IN ('prefix','asn')), attempted_at TEXT NOT NULL, succeeded_at TEXT, error TEXT, PRIMARY KEY (member_id, family, kind)) STRICT, WITHOUT ROWID;

CREATE TABLE routers (
  id INTEGER PRIMARY KEY, handle TEXT NOT NULL UNIQUE CHECK (length(handle) > 0 AND handle NOT GLOB '*[^a-z0-9-]*'), pair_id INTEGER UNIQUE REFERENCES routers(id) ON DELETE SET NULL,
  vlan_id INTEGER NOT NULL REFERENCES vlans(id) ON DELETE RESTRICT, family INTEGER NOT NULL CHECK (family IN (4,6)), kind TEXT NOT NULL CHECK (kind IN ('server','collector','as112','other')),
  name TEXT NOT NULL, short_name TEXT NOT NULL, router_id TEXT NOT NULL, peering_ip TEXT NOT NULL, asn INTEGER NOT NULL CHECK (asn BETWEEN 1 AND 4294967295),
  software TEXT NOT NULL CHECK (software IN ('bird1','bird2','bird3','quagga','frr','openbgpd','cisco','other')), software_version TEXT, os TEXT, os_version TEXT, mgmt_host TEXT,
  looking_glass_url TEXT, looking_glass_access TEXT NOT NULL DEFAULT 'operator' CHECK (looking_glass_access IN ('public','viewer','manager','operator')),
  quarantine INTEGER NOT NULL DEFAULT 0, large_communities INTEGER NOT NULL DEFAULT 1, rpki INTEGER NOT NULL DEFAULT 0, pass_well_known INTEGER NOT NULL DEFAULT 0, skip_md5 INTEGER NOT NULL DEFAULT 0,
  paused INTEGER NOT NULL DEFAULT 0, update_started_at TEXT, updated_at TEXT, last_error TEXT, CHECK (pair_id IS NULL OR pair_id <> id)
) STRICT;
CREATE TABLE rs_rules (
  id INTEGER PRIMARY KEY, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, stage TEXT NOT NULL CHECK (stage IN ('draft','live')), position INTEGER NOT NULL,
  -- NULL means every peer, so losing the peer must delete the rule, not widen it.
  peer_id INTEGER REFERENCES members(id) ON DELETE CASCADE, vlan_id INTEGER REFERENCES vlans(id) ON DELETE CASCADE, family INTEGER CHECK (family IN (4,6)),
  advertise_prefix TEXT, receive_prefix TEXT,
  advertise TEXT CHECK (advertise IN ('as_is','deny','prepend1','prepend2','prepend3')), receive TEXT CHECK (receive IN ('as_is','deny','prepend1','prepend2','prepend3')),
  enabled INTEGER NOT NULL DEFAULT 1, UNIQUE (member_id, stage, position), CHECK (advertise IS NOT NULL OR receive IS NOT NULL), CHECK (peer_id IS NULL OR peer_id <> member_id),
  CHECK (family IS NOT NULL OR (advertise_prefix IS NULL AND receive_prefix IS NULL))
) STRICT;

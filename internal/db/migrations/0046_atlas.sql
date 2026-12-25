-- RIPE Atlas: probes in the networks of members, and traceroutes from member to
-- member. Everything here comes from RIPE or was asked for there.
--
-- A probe belongs to a member by its AS number, so two members that share one
-- both have it. ipv4 and ipv6 say whether a path can be measured to it.
CREATE TABLE atlas_probes (
  id INTEGER PRIMARY KEY, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, probe INTEGER NOT NULL CHECK (probe > 0), asn INTEGER NOT NULL,
  address_v4 TEXT, address_v6 TEXT, ipv4 INTEGER NOT NULL DEFAULT 0 CHECK (ipv4 IN (0,1)), ipv6 INTEGER NOT NULL DEFAULT 0 CHECK (ipv6 IN (0,1)),
  anchor INTEGER NOT NULL DEFAULT 0 CHECK (anchor IN (0,1)), status TEXT NOT NULL DEFAULT '', last_seen_at TEXT, read_at TEXT NOT NULL,
  UNIQUE (member_id, probe), CHECK (ipv4 = 0 OR address_v4 IS NOT NULL), CHECK (ipv6 = 0 OR address_v6 IS NOT NULL)
) STRICT;
CREATE TRIGGER atlas_probes_follow_asn AFTER UPDATE OF asn ON members WHEN OLD.asn IS NOT NEW.asn
BEGIN DELETE FROM atlas_probes WHERE member_id = NEW.id; END;

-- One run measures the paths between some members on one VLAN. The name of the
-- VLAN stays when the VLAN goes. problem says why the last round got nowhere.
CREATE TABLE atlas_runs (
  id INTEGER PRIMARY KEY AUTOINCREMENT, vlan_id INTEGER REFERENCES vlans(id) ON DELETE SET NULL, vlan TEXT NOT NULL, family INTEGER NOT NULL CHECK (family IN (4,6)),
  created_at TEXT NOT NULL, created_by TEXT NOT NULL DEFAULT '', scheduled_at TEXT NOT NULL, started_at TEXT, stopped_at TEXT, finished_at TEXT,
  problem TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX atlas_runs_open ON atlas_runs(scheduled_at) WHERE finished_at IS NULL;

-- One direction of one pair. ended_at is when RIPE was first heard to say that it
-- is over; its results can take some minutes longer. hops is the path as it was
-- read, with the names that its addresses had then. asked_at is when RIPE was asked
-- to start it. As long as no answer says what became of that, the measurement is
-- looked up by its mark, or it would be started and paid twice.
CREATE TABLE atlas_measurements (
  id INTEGER PRIMARY KEY, run_id INTEGER NOT NULL REFERENCES atlas_runs(id) ON DELETE CASCADE,
  source_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, target_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  state TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','sent','running','done','no_result','failed','no_probes','cancelled','abandoned','request_failed')),
  atlas_id INTEGER, address TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 0, mark TEXT NOT NULL DEFAULT (lower(hex(randomblob(8)))), asked_at TEXT, sent_at TEXT, ended_at TEXT, finished_at TEXT,
  verdict TEXT CHECK (verdict IN ('lan','exchange','outside','silent')), hops TEXT CHECK (hops IS NULL OR json_valid(hops)), detail TEXT NOT NULL DEFAULT '',
  UNIQUE (run_id, source_id, target_id), CHECK (source_id <> target_id), CHECK ((state = 'done') = (verdict IS NOT NULL)), CHECK (state NOT IN ('sent','running') OR atlas_id IS NOT NULL)
) STRICT;
CREATE INDEX atlas_measurements_source ON atlas_measurements(source_id);
CREATE INDEX atlas_measurements_target ON atlas_measurements(target_id);
CREATE INDEX atlas_measurements_open ON atlas_measurements(state) WHERE state IN ('waiting','sent','running');

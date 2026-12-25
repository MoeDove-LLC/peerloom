-- PTR records kept at Cloudflare. One row for each VLAN and IP version that is
-- switched on. It outlasts the VLAN and its subnet, until the last record that
-- was made for it is gone as well; name and prefix are those of the last run.
CREATE TABLE ptr_subnets (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  vlan_id INTEGER REFERENCES vlans(id) ON DELETE SET NULL, family INTEGER NOT NULL CHECK (family IN (4,6)),
  vlan TEXT NOT NULL, prefix TEXT NOT NULL,
  ending INTEGER NOT NULL DEFAULT 0 CHECK (ending IN (0,1)),   -- switched off, and its records go too
  problem TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '', problem_since TEXT,
  compared_at TEXT,
  UNIQUE (vlan_id, family)
) STRICT;

-- The records that are ours: made here, or taken over. Nothing else at
-- Cloudflare is ever changed or deleted. ptr_findings names them by their number.
CREATE TABLE ptr_records (
  id INTEGER PRIMARY KEY AUTOINCREMENT, subnet_id INTEGER NOT NULL REFERENCES ptr_subnets(id) ON DELETE CASCADE,
  address TEXT NOT NULL, zone_id TEXT NOT NULL, zone TEXT NOT NULL,
  record_id TEXT,                                              -- NULL from sending it until the answer is there
  content TEXT NOT NULL,
  made INTEGER NOT NULL DEFAULT 1 CHECK (made IN (0,1)),       -- 0: it said the same already and was taken over as it was
  may_go INTEGER NOT NULL DEFAULT 0 CHECK (may_go IN (0,1))    -- an operator agreed to its deletion
) STRICT;
CREATE UNIQUE INDEX ptr_records_record ON ptr_records(zone_id, record_id) WHERE record_id IS NOT NULL;
CREATE INDEX ptr_records_subnet ON ptr_records(subnet_id, address);

-- What the last run found, one line for each address. Written anew each time.
CREATE TABLE ptr_findings (
  id INTEGER PRIMARY KEY, subnet_id INTEGER NOT NULL REFERENCES ptr_subnets(id) ON DELETE CASCADE, address TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('ok','waiting','failed','conflict','left','unknown')),
  step TEXT NOT NULL DEFAULT '' CHECK (step IN ('','add','change','remove')),
  here TEXT NOT NULL DEFAULT '', there TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(there)),
  reason TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '', since TEXT NOT NULL,
  record INTEGER                                               -- the number in ptr_records of a record that nobody wants any more
) STRICT;
CREATE INDEX ptr_findings_subnet ON ptr_findings(subnet_id, address);

-- What somebody decided about records of others, and which names those had then:
-- with other names the question comes up again.
CREATE TABLE ptr_choices (
  subnet_id INTEGER NOT NULL REFERENCES ptr_subnets(id) ON DELETE CASCADE, address TEXT NOT NULL,
  choice TEXT NOT NULL CHECK (choice IN ('take','leave')), there TEXT NOT NULL CHECK (json_valid(there)),
  PRIMARY KEY (subnet_id, address)
) STRICT, WITHOUT ROWID;

-- One row: who is at work, and how Cloudflare answered last.
CREATE TABLE ptr_state (
  id INTEGER PRIMARY KEY CHECK (id = 1), lease_until TEXT,
  asked_at TEXT, problem TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '',
  expires_on TEXT NOT NULL DEFAULT '', zones TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(zones)),
  ran_at TEXT
) STRICT;
INSERT INTO ptr_state (id) VALUES (1);

-- Host names and addresses change in many places: on the pages, by scripts,
-- when a member leaves. A trigger asks for a run, so none of them can forget it.
-- The scheduler sees that once the change is through.
CREATE TRIGGER ptr_port_vlans_added AFTER INSERT ON port_vlans WHEN EXISTS (SELECT 1 FROM ptr_subnets WHERE vlan_id = NEW.vlan_id)
BEGIN UPDATE jobs SET requested_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE name = 'ptr-records' AND requested_at IS NULL; END;
CREATE TRIGGER ptr_port_vlans_removed AFTER DELETE ON port_vlans WHEN EXISTS (SELECT 1 FROM ptr_subnets WHERE vlan_id = OLD.vlan_id)
BEGIN UPDATE jobs SET requested_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE name = 'ptr-records' AND requested_at IS NULL; END;
CREATE TRIGGER ptr_port_vlans_changed AFTER UPDATE OF vlan_id, ipv4_id, ipv4_hostname, ipv6_id, ipv6_hostname ON port_vlans
WHEN (OLD.vlan_id <> NEW.vlan_id OR OLD.ipv4_id IS NOT NEW.ipv4_id OR OLD.ipv4_hostname IS NOT NEW.ipv4_hostname OR OLD.ipv6_id IS NOT NEW.ipv6_id OR OLD.ipv6_hostname IS NOT NEW.ipv6_hostname)
  AND EXISTS (SELECT 1 FROM ptr_subnets WHERE vlan_id IN (OLD.vlan_id, NEW.vlan_id))
BEGIN UPDATE jobs SET requested_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE name = 'ptr-records' AND requested_at IS NULL; END;
CREATE TRIGGER ptr_subnets_added AFTER INSERT ON subnets WHEN EXISTS (SELECT 1 FROM ptr_subnets WHERE vlan_id = NEW.vlan_id)
BEGIN UPDATE jobs SET requested_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE name = 'ptr-records' AND requested_at IS NULL; END;
CREATE TRIGGER ptr_subnets_removed AFTER DELETE ON subnets WHEN EXISTS (SELECT 1 FROM ptr_subnets WHERE vlan_id = OLD.vlan_id)
BEGIN UPDATE jobs SET requested_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE name = 'ptr-records' AND requested_at IS NULL; END;
CREATE TRIGGER ptr_subnets_changed AFTER UPDATE OF prefix ON subnets WHEN OLD.prefix <> NEW.prefix AND EXISTS (SELECT 1 FROM ptr_subnets WHERE vlan_id = NEW.vlan_id)
BEGIN UPDATE jobs SET requested_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE name = 'ptr-records' AND requested_at IS NULL; END;
CREATE TRIGGER ptr_vlans_removed BEFORE DELETE ON vlans WHEN EXISTS (SELECT 1 FROM ptr_subnets WHERE vlan_id = OLD.id)
BEGIN UPDATE jobs SET requested_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE name = 'ptr-records' AND requested_at IS NULL; END;

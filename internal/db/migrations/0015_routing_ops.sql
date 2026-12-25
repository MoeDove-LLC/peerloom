-- Why a router is not updating, so the list can say it instead of a cron mail.
ALTER TABLE routers ADD COLUMN pause_reason TEXT;
ALTER TABLE routers ADD COLUMN paused_at TEXT;
ALTER TABLE routers ADD COLUMN last_error_at TEXT;
ALTER TABLE routers ADD COLUMN last_error_stage TEXT;
ALTER TABLE routers ADD COLUMN lock_by TEXT;

-- What each router fetched, and whether it reported success afterwards. The
-- text holds BGP passwords, so it is compressed and sealed.
CREATE TABLE router_configs (
  id INTEGER PRIMARY KEY, router_id INTEGER NOT NULL REFERENCES routers(id) ON DELETE CASCADE,
  body_enc TEXT NOT NULL, fetched_at TEXT NOT NULL, applied_at TEXT
) STRICT;
CREATE INDEX router_configs_router ON router_configs(router_id, id);

-- query is what was asked. A different query makes the stored answer out of date at once.
ALTER TABLE irr_runs ADD COLUMN query TEXT;
ALTER TABLE irr_runs ADD COLUMN detail TEXT;
ALTER TABLE irr_runs ADD COLUMN entries INTEGER;

-- One row per member doubles as the lock. The lease expires, so a crash cannot
-- block a member for ever, and it holds across the server and the command line.
CREATE TABLE irr_jobs (
  member_id INTEGER PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
  owner TEXT, lease_until TEXT, started_at TEXT, finished_at TEXT,
  report TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(report))
) STRICT;

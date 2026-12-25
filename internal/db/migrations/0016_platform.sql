-- Settings -------------------------------------------------------------------
-- One row per section, holding a JSON object. internal/settings lists the keys.
ALTER TABLE settings ADD COLUMN updated_by INTEGER REFERENCES users(id) ON DELETE SET NULL;

-- Background jobs --------------------------------------------------------------
-- The scheduler owns these rows. The web server only sets requested_at, so a
-- "run now" works whichever process runs the jobs.
CREATE TABLE jobs (
  name TEXT PRIMARY KEY, every_seconds INTEGER, daily_at TEXT, next_run_at TEXT NOT NULL,
  requested_at TEXT, requested_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
  lease_until TEXT, started_at TEXT, finished_at TEXT, succeeded_at TEXT, failures INTEGER NOT NULL DEFAULT 0,
  status TEXT CHECK (status IN ('running','ok','failed','interrupted')), message TEXT NOT NULL DEFAULT '',
  CHECK ((every_seconds IS NULL) <> (daily_at IS NULL))
) STRICT, WITHOUT ROWID;
CREATE TABLE job_runs (
  id INTEGER PRIMARY KEY, job TEXT NOT NULL, requested_by INTEGER REFERENCES users(id) ON DELETE SET NULL, manual INTEGER NOT NULL DEFAULT 0 CHECK (manual IN (0,1)),
  started_at TEXT NOT NULL, finished_at TEXT, status TEXT NOT NULL CHECK (status IN ('running','ok','failed','interrupted')), message TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX job_runs_job ON job_runs(job, id);

-- Documents --------------------------------------------------------------------
-- member_id is NULL for the general library. Contents live in files named by
-- storage_key; the nightly clean-up removes files no version refers to.
CREATE TABLE document_folders (
  id INTEGER PRIMARY KEY, member_id INTEGER REFERENCES members(id) ON DELETE CASCADE, parent_id INTEGER REFERENCES document_folders(id) ON DELETE CASCADE,
  name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', CHECK (parent_id IS NULL OR parent_id <> id)
) STRICT;
CREATE UNIQUE INDEX document_folders_name ON document_folders(coalesce(member_id, 0), coalesce(parent_id, 0), name COLLATE NOCASE);
CREATE TABLE documents (
  id INTEGER PRIMARY KEY, member_id INTEGER REFERENCES members(id) ON DELETE CASCADE, folder_id INTEGER REFERENCES document_folders(id) ON DELETE CASCADE,
  name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', min_role TEXT NOT NULL CHECK (min_role IN ('public','viewer','manager','operator')), updated_at TEXT NOT NULL,
  CHECK (member_id IS NULL OR min_role <> 'public')
) STRICT;
CREATE UNIQUE INDEX documents_name ON documents(coalesce(member_id, 0), coalesce(folder_id, 0), name COLLATE NOCASE);
CREATE TABLE document_versions (
  id INTEGER PRIMARY KEY, document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE, number INTEGER NOT NULL CHECK (number > 0),
  size INTEGER NOT NULL, sha256 TEXT NOT NULL, storage_key TEXT NOT NULL UNIQUE, note TEXT NOT NULL DEFAULT '',
  uploaded_by INTEGER REFERENCES users(id) ON DELETE SET NULL, uploaded_at TEXT NOT NULL, UNIQUE (document_id, number)
) STRICT;
CREATE TABLE document_downloads (
  id INTEGER PRIMARY KEY, document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE, version INTEGER NOT NULL, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, at TEXT NOT NULL
) STRICT;
CREATE INDEX document_downloads_document ON document_downloads(document_id, user_id, at);

-- Search looks addresses up by value across VLANs, and the audit viewer lists by time.
CREATE INDEX platform_ip_value ON ip_addresses(address);
CREATE INDEX platform_mac_value ON port_macs(mac);
CREATE INDEX platform_audit_at ON audit_log(at);

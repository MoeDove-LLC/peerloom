-- An operator acting as someone else keeps their own session row. These two
-- columns say which member and lifetime to go back to.
ALTER TABLE sessions ADD COLUMN actor_member_id INTEGER REFERENCES members(id) ON DELETE SET NULL;
ALTER TABLE sessions ADD COLUMN actor_remember INTEGER NOT NULL DEFAULT 0 CHECK (actor_remember IN (0,1));
CREATE INDEX sessions_actor ON sessions(actor_id) WHERE actor_id IS NOT NULL;

ALTER TABLE password_resets ADD COLUMN created_at TEXT NOT NULL DEFAULT '';
CREATE INDEX password_resets_user ON password_resets(user_id);
CREATE INDEX users_email ON users(email COLLATE NOCASE);

-- One mail per lock-out and one reminder per key, however often the job runs.
ALTER TABLE login_throttle ADD COLUMN notified_at TEXT;
ALTER TABLE totp ADD COLUMN notified_at TEXT;
ALTER TABLE api_keys ADD COLUMN reminded_at TEXT;

-- A new address counts only after someone opens the link sent to it.
CREATE TABLE email_changes (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, digest TEXT NOT NULL UNIQUE, email TEXT NOT NULL,
  created_at TEXT NOT NULL, expires_at TEXT NOT NULL
) STRICT;

-- The person invited decides whether to join, so an address that already has an
-- account looks the same to the inviter as one that has none.
CREATE TABLE invitations (
  id INTEGER PRIMARY KEY, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, email TEXT NOT NULL COLLATE NOCASE, name TEXT NOT NULL DEFAULT '',
  role TEXT NOT NULL CHECK (role IN ('viewer','manager')), language TEXT NOT NULL DEFAULT 'en', digest TEXT NOT NULL UNIQUE,
  invited_by INTEGER REFERENCES users(id) ON DELETE SET NULL, created_at TEXT NOT NULL, sent_at TEXT NOT NULL, expires_at TEXT NOT NULL,
  UNIQUE (member_id, email)
) STRICT;

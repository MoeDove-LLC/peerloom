-- Outbox ---------------------------------------------------------------------
-- A change and the mail about it are stored together. The mail leaves later,
-- and its text and files are removed once nobody is waiting for them.
CREATE TABLE outbox_mails (
  id INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL UNIQUE,  -- the same on every attempt, so a receiver can spot a repeat
  kind TEXT NOT NULL,
  to_list TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(to_list)), cc_list TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(cc_list)),
  reply_to TEXT NOT NULL DEFAULT '',  -- set when a person wrote the mail, who then gets the answers
  subject TEXT NOT NULL,
  body_enc TEXT,                    -- sealed for outbox:<message_id>:body; NULL once removed
  secret INTEGER NOT NULL DEFAULT 0 CHECK (secret IN (0,1)),  -- holds a one-time link: never shown to anybody
  member_id INTEGER REFERENCES members(id) ON DELETE SET NULL,
  patch_mail_id INTEGER REFERENCES patch_mails(id) ON DELETE SET NULL,
  peering_id INTEGER REFERENCES peering_history(id) ON DELETE SET NULL,
  created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
  author TEXT NOT NULL DEFAULT '',  -- their name, for the time after their account is gone
  created_at TEXT NOT NULL,
  expires_at TEXT                   -- not worth sending afterwards
) STRICT;
CREATE INDEX outbox_mails_patch ON outbox_mails(patch_mail_id) WHERE patch_mail_id IS NOT NULL;
CREATE INDEX outbox_mails_peering ON outbox_mails(peering_id) WHERE peering_id IS NOT NULL;

-- The links a text holds. When all of them are gone, so is the reason to send.
CREATE TABLE outbox_links (
  mail_id INTEGER NOT NULL REFERENCES outbox_mails(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('password','invitation','address')), digest TEXT NOT NULL,
  PRIMARY KEY (mail_id, digest)
) STRICT, WITHOUT ROWID;
CREATE TABLE outbox_files (
  mail_id INTEGER NOT NULL REFERENCES outbox_mails(id) ON DELETE CASCADE, position INTEGER NOT NULL,
  name TEXT NOT NULL, type TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY (mail_id, position)
) STRICT;

-- One row per mailbox: a refused address must not hold up or repeat the others.
CREATE TABLE outbox_recipients (
  id INTEGER PRIMARY KEY, mail_id INTEGER NOT NULL REFERENCES outbox_mails(id) ON DELETE CASCADE,
  address TEXT NOT NULL COLLATE NOCASE,
  alone INTEGER NOT NULL DEFAULT 0 CHECK (alone IN (0,1)),  -- the header names only this address
  status TEXT NOT NULL DEFAULT 'waiting' CHECK (status IN ('waiting','sending','sent','failed','cancelled')),
  reason TEXT NOT NULL DEFAULT '' CHECK (reason IN ('','refused','gave_up','expired','unreadable','void','by_hand')),
  error TEXT NOT NULL DEFAULT '',   -- the mail server's own words
  attempts INTEGER NOT NULL DEFAULT 0, next_attempt_at TEXT NOT NULL, give_up_at TEXT NOT NULL,
  lease_until TEXT,                 -- a row still 'sending' afterwards was left behind by a crash
  finished_at TEXT,
  UNIQUE (mail_id, address)
) STRICT;
CREATE INDEX outbox_open ON outbox_recipients(address, id) WHERE status IN ('waiting','sending');
CREATE INDEX outbox_status ON outbox_recipients(status, id);

-- Trouble that staff are told about once when it starts and once when it ends.
-- subject_id is a switch or a member, or 0 for the job as a whole.
CREATE TABLE incidents (
  kind TEXT NOT NULL CHECK (kind IN ('switch','irr')), subject_id INTEGER NOT NULL,
  opened_at TEXT NOT NULL, last_attempt TEXT NOT NULL, failures INTEGER NOT NULL DEFAULT 1, detail TEXT NOT NULL DEFAULT '',
  told_at TEXT, PRIMARY KEY (kind, subject_id)
) STRICT, WITHOUT ROWID;

-- Notes ------------------------------------------------------------------------
CREATE TABLE member_watches (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, member_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX member_watches_member ON member_watches(member_id);
CREATE TABLE note_watches (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, note_id INTEGER NOT NULL REFERENCES member_notes(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, note_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX note_watches_note ON note_watches(note_id);
-- Earlier imports kept these lists with the user's preferences.
INSERT OR IGNORE INTO member_watches (user_id, member_id) SELECT u.id, w.value FROM users u, json_each(u.prefs, '$.watchedMembers') w WHERE w.value IN (SELECT id FROM members);
INSERT OR IGNORE INTO note_watches (user_id, note_id) SELECT u.id, w.value FROM users u, json_each(u.prefs, '$.watchedNotes') w WHERE w.value IN (SELECT id FROM member_notes);
UPDATE users SET prefs = json_remove(prefs, '$.watchedMembers', '$.watchedNotes') WHERE prefs LIKE '%"watched%';

-- Sign-in ------------------------------------------------------------------------
-- The history entry of a session, completed when the second step succeeds.
ALTER TABLE sessions ADD COLUMN login_id INTEGER REFERENCES login_events(id) ON DELETE SET NULL;

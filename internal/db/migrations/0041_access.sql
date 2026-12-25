-- Application passwords ------------------------------------------------------
-- For systems that check passwords themselves and know no second step, such as
-- RADIUS and TACACS. They open nothing in Peerloom. The hash stays in a form that
-- those systems can read. devices marks the one of a person whose hash the lists
-- for network devices carry; such lists take bcrypt and one password for each name.
CREATE TABLE app_passwords (
  id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, description TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('bcrypt','argon2i','argon2id','sha256')), hash TEXT NOT NULL, salt TEXT NOT NULL DEFAULT '',
  devices INTEGER NOT NULL DEFAULT 0 CHECK (devices IN (0,1)),
  expires_at TEXT NOT NULL, created_at TEXT NOT NULL, last_used_at TEXT, last_used_from TEXT, reminded_at TEXT,
  CHECK (devices = 0 OR kind = 'bcrypt')
) STRICT;
CREATE INDEX app_passwords_user ON app_passwords(user_id);
CREATE UNIQUE INDEX app_passwords_devices ON app_passwords(user_id) WHERE devices = 1;
CREATE TABLE app_password_uses (
  id INTEGER PRIMARY KEY, app_password_id INTEGER NOT NULL REFERENCES app_passwords(id) ON DELETE CASCADE,
  at TEXT NOT NULL, source TEXT NOT NULL DEFAULT '', service TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX app_password_uses_of ON app_password_uses(app_password_id, at);
-- Wrong ones by the name that was entered, known or not. This stands apart from
-- login_throttle: guesses at a switch must not keep people from signing in here,
-- and guesses at the sign-in page must not keep them from the switches.
CREATE TABLE app_password_throttle (username TEXT PRIMARY KEY COLLATE NOCASE, failures INTEGER NOT NULL, last_failure_at TEXT NOT NULL, blocked_until TEXT) STRICT, WITHOUT ROWID;

-- Only operators have them. Whoever is none any more loses them at once, and here,
-- so that no way of losing the role can forget it.
CREATE TRIGGER app_passwords_end_with_role AFTER UPDATE OF role ON memberships
WHEN OLD.role = 'operator' AND NOT EXISTS (SELECT 1 FROM memberships WHERE user_id = OLD.user_id AND role = 'operator')
BEGIN
  INSERT INTO audit_log (action, entity, entity_id, summary) SELECT 'delete', 'app_password', id, description FROM app_passwords WHERE user_id = OLD.user_id;
  DELETE FROM app_passwords WHERE user_id = OLD.user_id;
END;
CREATE TRIGGER app_passwords_end_with_membership AFTER DELETE ON memberships
WHEN OLD.role = 'operator' AND NOT EXISTS (SELECT 1 FROM memberships WHERE user_id = OLD.user_id AND role = 'operator')
BEGIN
  INSERT INTO audit_log (action, entity, entity_id, summary) SELECT 'delete', 'app_password', id, description FROM app_passwords WHERE user_id = OLD.user_id;
  DELETE FROM app_passwords WHERE user_id = OLD.user_id;
END;

-- Mailing lists --------------------------------------------------------------
-- handle is the name of the list in the addresses for scripts, and in Mailman 2.
CREATE TABLE mailing_lists (
  id INTEGER PRIMARY KEY AUTOINCREMENT, handle TEXT NOT NULL UNIQUE COLLATE NOCASE, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
  address TEXT NOT NULL DEFAULT '', archive TEXT NOT NULL DEFAULT '', associates INTEGER NOT NULL DEFAULT 0 CHECK (associates IN (0,1)), version INTEGER NOT NULL DEFAULT 1
) STRICT;
-- Mailman 3 knows a list by its address. Two lists with one would undo each other.
CREATE UNIQUE INDEX mailing_lists_address ON mailing_lists(address) WHERE address <> '';
CREATE TRIGGER mailing_lists_version AFTER UPDATE OF handle, name, description, address, archive, associates ON mailing_lists
WHEN (OLD.handle, OLD.name, OLD.description, OLD.address, OLD.archive, OLD.associates)
  IS NOT (NEW.handle, NEW.name, NEW.description, NEW.address, NEW.archive, NEW.associates)
BEGIN UPDATE mailing_lists SET version = version + 1 WHERE id = NEW.id; END;
-- Who wants a list and who does not. Without a row nobody knows.
CREATE TABLE mailing_list_answers (
  list_id INTEGER NOT NULL REFERENCES mailing_lists(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  wanted INTEGER NOT NULL CHECK (wanted IN (0,1)), changed_at TEXT NOT NULL, PRIMARY KEY (list_id, user_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX mailing_list_answers_user ON mailing_list_answers(user_id);
-- Addresses that nobody here has any more, after an account was deleted or its
-- address changed. They have to leave the list as well, and stay here until it
-- does not have them any more.
CREATE TABLE mailing_list_leavers (list_id INTEGER NOT NULL REFERENCES mailing_lists(id) ON DELETE CASCADE, address TEXT NOT NULL COLLATE NOCASE, at TEXT NOT NULL, PRIMARY KEY (list_id, address)) STRICT, WITHOUT ROWID;
CREATE TRIGGER users_leave_mailing_lists BEFORE DELETE ON users BEGIN
  INSERT OR REPLACE INTO mailing_list_leavers (list_id, address, at) SELECT list_id, OLD.email, strftime('%Y-%m-%dT%H:%M:%SZ','now') FROM mailing_list_answers WHERE user_id = OLD.id;
END;
CREATE TRIGGER users_move_on_mailing_lists AFTER UPDATE OF email ON users WHEN lower(OLD.email) <> lower(NEW.email) BEGIN
  INSERT OR REPLACE INTO mailing_list_leavers (list_id, address, at) SELECT list_id, OLD.email, strftime('%Y-%m-%dT%H:%M:%SZ','now') FROM mailing_list_answers WHERE user_id = OLD.id;
END;

-- Earlier imports kept the lists that people had joined with their preferences.
-- A space cannot stand in a handle, and becomes a dash as in the import now.
INSERT INTO mailing_lists (handle, name) SELECT DISTINCT handle, handle FROM (SELECT lower(replace(l.value, ' ', '-')) AS handle FROM users u, json_each(u.prefs, '$.mailingLists') l) WHERE handle GLOB '[a-z0-9]*' AND handle NOT GLOB '*[^a-z0-9._+-]*';
INSERT OR IGNORE INTO mailing_list_answers (list_id, user_id, wanted, changed_at) SELECT m.id, u.id, 1, strftime('%Y-%m-%dT%H:%M:%SZ','now') FROM users u, json_each(u.prefs, '$.mailingLists') l JOIN mailing_lists m ON m.handle = replace(l.value, ' ', '-');
UPDATE users SET prefs = json_remove(prefs, '$.mailingLists') WHERE prefs LIKE '%"mailingLists"%';

-- Logos of members -------------------------------------------------------------
-- storage_key is the name of the file below files/logos and the end of its
-- public address. Imported ones keep theirs, and older files could belong to
-- several members, so it is not unique.
CREATE TABLE member_logos (
  id INTEGER PRIMARY KEY AUTOINCREMENT, member_id INTEGER NOT NULL UNIQUE REFERENCES members(id) ON DELETE CASCADE,
  storage_key TEXT NOT NULL, sha256 TEXT NOT NULL, original_name TEXT NOT NULL, width INTEGER NOT NULL, height INTEGER NOT NULL, backdrop TEXT NOT NULL DEFAULT '' CHECK (backdrop IN ('','light','dark')),
  uploaded_by INTEGER REFERENCES users(id) ON DELETE SET NULL, uploaded_by_username TEXT, uploaded_at TEXT NOT NULL
) STRICT;
CREATE INDEX member_logos_file ON member_logos(storage_key);

-- Pages that an exchange writes itself -----------------------------------------
-- One language is enough: readers of the other one get it as well. position is
-- the order in the menu.
CREATE TABLE pages (
  id INTEGER PRIMARY KEY AUTOINCREMENT, slug TEXT NOT NULL UNIQUE, title_en TEXT NOT NULL DEFAULT '', title_zh TEXT NOT NULL DEFAULT '', body_en TEXT NOT NULL DEFAULT '', body_zh TEXT NOT NULL DEFAULT '',
  min_role TEXT NOT NULL CHECK (min_role IN ('public','viewer','manager','operator')), in_menu INTEGER NOT NULL DEFAULT 1 CHECK (in_menu IN (0,1)), position INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1
) STRICT;
CREATE TRIGGER pages_version AFTER UPDATE OF slug, title_en, title_zh, body_en, body_zh, min_role, in_menu ON pages
WHEN (OLD.slug, OLD.title_en, OLD.title_zh, OLD.body_en, OLD.body_zh, OLD.min_role, OLD.in_menu)
  IS NOT (NEW.slug, NEW.title_en, NEW.title_zh, NEW.body_en, NEW.body_zh, NEW.min_role, NEW.in_menu)
BEGIN UPDATE pages SET version = version + 1 WHERE id = NEW.id; END;
-- Their pictures. The text names them.
CREATE TABLE page_files (
  id INTEGER PRIMARY KEY AUTOINCREMENT, page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE, name TEXT NOT NULL COLLATE NOCASE, media_type TEXT NOT NULL,
  size INTEGER NOT NULL, sha256 TEXT NOT NULL, storage_key TEXT NOT NULL UNIQUE, uploaded_at TEXT NOT NULL, UNIQUE (page_id, name)
) STRICT;

-- See 0034: the name of whoever uploaded a logo stays when the account goes.
CREATE TRIGGER users_leave_their_name_on_content BEFORE DELETE ON users
BEGIN
  UPDATE member_logos SET uploaded_by_username = OLD.username WHERE uploaded_by = OLD.id;
END;

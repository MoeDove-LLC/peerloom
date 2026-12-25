-- Objects that describe the exchange in the RIPE database or in another routing
-- registry. The lines about members are made anew each time from the records
-- here, see internal/registry; the rest is typed.
CREATE TABLE registry_objects (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL CHECK (kind IN ('as-set','aut-num')), name TEXT NOT NULL COLLATE NOCASE,
  channel TEXT NOT NULL CHECK (channel IN ('ripe','ripe-test','mail')), source TEXT NOT NULL,  -- the registry, as the object names it
  before TEXT NOT NULL DEFAULT '', after TEXT NOT NULL DEFAULT '',
  members TEXT NOT NULL CHECK (members IN ('connected','rs','rs4','rs6','none')),
  style TEXT NOT NULL DEFAULT 'simple' CHECK (style IN ('simple','sessions')), announce TEXT NOT NULL DEFAULT '',  -- of an aut-num
  leave_out TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(leave_out)),
  automatic INTEGER NOT NULL DEFAULT 0 CHECK (automatic IN (0,1)),
  version INTEGER NOT NULL DEFAULT 1,
  busy_until TEXT,                            -- while it is being sent, so that nobody sends it twice
  UNIQUE (source, name)
) STRICT;
CREATE TRIGGER registry_objects_version AFTER UPDATE OF kind, name, channel, source, before, after, members, style, announce, leave_out, automatic ON registry_objects
WHEN (OLD.kind, OLD.name, OLD.channel, OLD.source, OLD.before, OLD.after, OLD.members, OLD.style, OLD.announce, OLD.leave_out, OLD.automatic)
  IS NOT (NEW.kind, NEW.name, NEW.channel, NEW.source, NEW.before, NEW.after, NEW.members, NEW.style, NEW.announce, NEW.leave_out, NEW.automatic)
BEGIN UPDATE registry_objects SET version = version + 1 WHERE id = NEW.id; END;

-- What went out, and what came of it. Only what was accepted under the same
-- target counts as known to the registry.
CREATE TABLE registry_sends (
  id INTEGER PRIMARY KEY, object_id INTEGER NOT NULL REFERENCES registry_objects(id) ON DELETE CASCADE,
  target TEXT NOT NULL, at TEXT NOT NULL,
  way TEXT NOT NULL CHECK (way IN ('person','job','shell')), user_id INTEGER REFERENCES users(id) ON DELETE SET NULL, user_name TEXT NOT NULL DEFAULT '',
  result TEXT NOT NULL CHECK (result IN ('accepted','waiting','missing','refused','failed')),
  answer TEXT NOT NULL DEFAULT '',            -- the registry's own words
  body TEXT NOT NULL, entries INTEGER NOT NULL,  -- without a password; how many members were in it
  mail_id INTEGER REFERENCES outbox_mails(id) ON DELETE SET NULL
) STRICT;
CREATE INDEX registry_sends_object ON registry_sends(object_id, id);
CREATE INDEX registry_sends_mail ON registry_sends(mail_id) WHERE mail_id IS NOT NULL;
CREATE TRIGGER users_leave_their_name_on_registry_sends BEFORE DELETE ON users
BEGIN
  UPDATE registry_sends SET user_name = coalesce(nullif(OLD.name,''), OLD.username) WHERE user_id = OLD.id;
END;

-- Names of AS numbers that are not connected here.
CREATE TABLE as_names (asn INTEGER PRIMARY KEY, name TEXT NOT NULL, class TEXT NOT NULL DEFAULT '', country TEXT NOT NULL DEFAULT '') STRICT;

-- Other exchanges, by the member export that they publish. Several exchanges can
-- be in one file, so files are kept by their address.
CREATE TABLE comparison_sources (
  id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE, url TEXT NOT NULL,
  ixp_id INTEGER NOT NULL,                    -- the number of the exchange in the file, which can be 0
  version INTEGER NOT NULL DEFAULT 1
) STRICT;
CREATE TRIGGER comparison_sources_version AFTER UPDATE OF name, url, ixp_id ON comparison_sources
WHEN (OLD.name, OLD.url, OLD.ixp_id) IS NOT (NEW.name, NEW.url, NEW.ixp_id)
BEGIN UPDATE comparison_sources SET version = version + 1 WHERE id = NEW.id; END;
CREATE TABLE comparison_files (
  url TEXT PRIMARY KEY, tried_at TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '',
  read_at TEXT, content TEXT CHECK (json_valid(content))  -- of the last time it could be read
) STRICT;

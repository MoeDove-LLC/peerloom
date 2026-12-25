-- Numbers that are never given out again --------------------------------------
-- The activity log, the history of cross-connects, printed letters and traffic
-- statistics name these records by number long after they are gone. SQLite would
-- give the number of the latest deleted record to the next new one.
--
-- AUTOINCREMENT changes only how a number is chosen, not how rows are stored.
-- Rebuilding the tables instead would delete what hangs on them, because foreign
-- keys stay enforced during a migration, and SQLite documents this way for
-- changes that do not touch the stored rows. The dummy creates sqlite_sequence.
CREATE TABLE number_dummy (id INTEGER PRIMARY KEY AUTOINCREMENT) STRICT;
DROP TABLE number_dummy;
PRAGMA writable_schema = ON;
UPDATE sqlite_master SET sql = replace(sql, 'id INTEGER PRIMARY KEY', 'id INTEGER PRIMARY KEY AUTOINCREMENT')
  WHERE type = 'table' AND name IN ('members','users','ports','port_links','switch_ports','patch_ports') AND sql NOT LIKE '%AUTOINCREMENT%';
PRAGMA writable_schema = RESET;

-- Start above every number that any history still holds. Larger ones than 2^31
-- are damage in imported data. db.KeepNumbers does the same after an import.
CREATE VIEW numbers_held AS
SELECT 'members' AS name, id AS number FROM members UNION ALL SELECT 'members', member_id FROM audit_log UNION ALL SELECT 'members', member_id FROM patch_history
UNION ALL SELECT 'users', id FROM users UNION ALL SELECT 'ports', id FROM ports UNION ALL SELECT 'port_links', id FROM port_links UNION ALL SELECT 'switch_ports', id FROM switch_ports UNION ALL SELECT 'patch_ports', id FROM patch_ports
UNION ALL SELECT CASE entity WHEN 'member' THEN 'members' WHEN 'user' THEN 'users' WHEN 'port' THEN 'ports' WHEN 'port_link' THEN 'port_links' WHEN 'switch_port' THEN 'switch_ports' ELSE 'patch_ports' END, entity_id FROM audit_log
  WHERE entity IN ('member','user','port','port_link','switch_port','patch_port');
INSERT INTO sqlite_sequence (name, seq) SELECT name, max(number) FROM numbers_held WHERE number < 2147483648 GROUP BY name;

-- Names of deleted people ----------------------------------------------------
-- While the account exists its present name is shown. Whoever deletes it leaves
-- the name behind here, whichever way the deletion happens.
ALTER TABLE audit_log ADD COLUMN actor_username TEXT;
ALTER TABLE audit_log ADD COLUMN actor_name TEXT;
ALTER TABLE audit_log ADD COLUMN behalf_username TEXT;
ALTER TABLE audit_log ADD COLUMN behalf_name TEXT;
CREATE INDEX audit_actor ON audit_log(actor_id);
CREATE INDEX audit_behalf ON audit_log(on_behalf_of) WHERE on_behalf_of IS NOT NULL;
CREATE INDEX audit_actor_gone ON audit_log(actor_username) WHERE actor_username IS NOT NULL;
-- Who downloaded a document is kept as well. user_id has no foreign key any
-- more, since nobody else ever gets the number.
CREATE TABLE document_downloads_kept (
  id INTEGER PRIMARY KEY, document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE, version INTEGER NOT NULL, user_id INTEGER NOT NULL, at TEXT NOT NULL,
  username TEXT, name TEXT
) STRICT;
INSERT INTO document_downloads_kept (id, document_id, version, user_id, at) SELECT id, document_id, version, user_id, at FROM document_downloads;
DROP TABLE document_downloads;
ALTER TABLE document_downloads_kept RENAME TO document_downloads;
CREATE INDEX document_downloads_document ON document_downloads(document_id, user_id, at);
CREATE INDEX document_downloads_user ON document_downloads(user_id);
CREATE TRIGGER users_leave_their_name BEFORE DELETE ON users
BEGIN
  UPDATE audit_log SET actor_username = OLD.username, actor_name = OLD.name WHERE actor_id = OLD.id;
  UPDATE audit_log SET behalf_username = OLD.username, behalf_name = OLD.name WHERE on_behalf_of = OLD.id;
  UPDATE document_downloads SET username = OLD.username, name = OLD.name WHERE user_id = OLD.id;
END;

-- What a former connection left on a port ------------------------------------
-- The older system left notes, references, files and even the member on ports
-- that are free. Such things go to the history before anybody else gets the
-- port. The description, private notes, owner and charge describe the port.
CREATE VIEW patch_leftovers AS
SELECT id AS patch_port_id FROM patch_ports p WHERE pair_of_id IS NULL AND state NOT IN ('awaiting_xconnect','connected','awaiting_cease') AND (
  state = 'ceased' OR member_id IS NOT NULL OR internal_use = 1 OR (switch_port_id IS NOT NULL AND state IN ('available','broken','reserved'))
  OR coalesce(notes, colo_circuit_ref, colo_billing_ref, ticket_ref, loa_code, assigned_on, connected_on, cease_requested_on, ceased_on) IS NOT NULL
  OR EXISTS (SELECT 1 FROM patch_files WHERE patch_port_id = p.id) OR EXISTS (SELECT 1 FROM patch_mails WHERE patch_port_id = p.id));

-- Names of deleted people, on more than the activity log ----------------------
-- As in 0032 the present name is shown while the account exists, and whoever
-- deletes it leaves behind here what the pages showed until then.
ALTER TABLE document_versions ADD COLUMN uploaded_by_username TEXT;
ALTER TABLE job_runs ADD COLUMN requested_by_username TEXT;
ALTER TABLE settings ADD COLUMN updated_by_username TEXT;
ALTER TABLE member_notes ADD COLUMN author_name TEXT;
ALTER TABLE invitations ADD COLUMN invited_by_name TEXT;
CREATE TRIGGER users_leave_their_name_on_records BEFORE DELETE ON users
BEGIN
  UPDATE document_versions SET uploaded_by_username = OLD.username WHERE uploaded_by = OLD.id;
  UPDATE job_runs SET requested_by_username = OLD.username WHERE requested_by = OLD.id;
  UPDATE settings SET updated_by_username = OLD.username WHERE updated_by = OLD.id;
  UPDATE member_notes SET author_name = coalesce(nullif(OLD.name,''), OLD.username) WHERE author_id = OLD.id;
  UPDATE invitations SET invited_by_name = coalesce(nullif(OLD.name,''), OLD.username) WHERE invited_by = OLD.id;
END;

-- Numbers of records that people edit ------------------------------------------
-- A page or a form can stay open while somebody deletes its record. If the next
-- new record got the same number, saving would write over it: new records start
-- with version 1 again. Memberships, invitations and API keys have no version,
-- so there the first click would do. See 0032 for the way this is done.
PRAGMA writable_schema = ON;
UPDATE sqlite_master SET sql = replace(sql, 'id INTEGER PRIMARY KEY', 'id INTEGER PRIMARY KEY AUTOINCREMENT')
  WHERE type = 'table' AND sql NOT LIKE '%AUTOINCREMENT%' AND name IN ('facilities','infrastructures','racks','vendors','switches','console_servers','console_connections','equipment','vlans','core_bundles',
    'patch_panels','routers','irr_sources','contacts','contact_groups','tags','member_notes','documents','document_folders','memberships','invitations','api_keys');
PRAGMA writable_schema = RESET;
-- SQLite notes a number only when it gives one out, so records from before this
-- migration would not count: say how far each table got.
INSERT INTO sqlite_sequence (name, seq) SELECT name, number FROM (
  SELECT 'facilities' AS name, max(id) AS number FROM facilities UNION ALL SELECT 'infrastructures', max(id) FROM infrastructures UNION ALL SELECT 'racks', max(id) FROM racks UNION ALL
  SELECT 'vendors', max(id) FROM vendors UNION ALL SELECT 'switches', max(id) FROM switches UNION ALL SELECT 'console_servers', max(id) FROM console_servers UNION ALL
  SELECT 'console_connections', max(id) FROM console_connections UNION ALL SELECT 'equipment', max(id) FROM equipment UNION ALL SELECT 'vlans', max(id) FROM vlans UNION ALL
  SELECT 'core_bundles', max(id) FROM core_bundles UNION ALL SELECT 'patch_panels', max(id) FROM patch_panels UNION ALL SELECT 'routers', max(id) FROM routers UNION ALL
  SELECT 'irr_sources', max(id) FROM irr_sources UNION ALL SELECT 'contacts', max(id) FROM contacts UNION ALL SELECT 'contact_groups', max(id) FROM contact_groups UNION ALL
  SELECT 'tags', max(id) FROM tags UNION ALL SELECT 'member_notes', max(id) FROM member_notes UNION ALL SELECT 'documents', max(id) FROM documents UNION ALL
  SELECT 'document_folders', max(id) FROM document_folders UNION ALL SELECT 'memberships', max(id) FROM memberships UNION ALL SELECT 'invitations', max(id) FROM invitations UNION ALL
  SELECT 'api_keys', max(id) FROM api_keys
) WHERE number IS NOT NULL AND name NOT IN (SELECT name FROM sqlite_sequence);

-- PeeringDB is asked only after somebody switched that on. Whoever stored a key
-- or another address did so.
UPDATE settings SET value = json_set(value, '$.enabled', json('true')) WHERE key = 'peeringdb' AND (coalesce(json_extract(value, '$.apiKeyEnc'),'') <> '' OR coalesce(json_extract(value, '$.url'),'') NOT IN ('','https://www.peeringdb.com/api'));

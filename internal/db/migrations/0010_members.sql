-- Every edit names the version it started from, so two people working on the
-- same member cannot silently overwrite each other.
ALTER TABLE members ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
CREATE INDEX members_reseller ON members(reseller_id) WHERE reseller_id IS NOT NULL;
CREATE INDEX member_tags_tag ON member_tags(tag_id);
CREATE INDEX contacts_member ON contacts(member_id);
CREATE INDEX contact_group_members_group ON contact_group_members(group_id);
CREATE INDEX member_notes_member ON member_notes(member_id, updated_at);
-- When a person last opened a member's notes. Anything newer counts as unread.
CREATE TABLE member_note_reads (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  read_at TEXT NOT NULL, PRIMARY KEY (user_id, member_id)
) STRICT, WITHOUT ROWID;

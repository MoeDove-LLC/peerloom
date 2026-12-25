-- When PeeringDB and MANRS were last asked about a member. Empty for a mark that
-- came with an import, and for a member nobody has asked about yet.
ALTER TABLE members ADD COLUMN peeringdb_checked_at TEXT;
ALTER TABLE members ADD COLUMN manrs_checked_at TEXT;
-- The marks belong to the AS number, not to the member.
CREATE TRIGGER members_marks_follow_asn AFTER UPDATE OF asn ON members WHEN OLD.asn IS NOT NEW.asn
BEGIN
  UPDATE members SET in_peeringdb = 0, in_manrs = 0, peeringdb_checked_at = NULL, manrs_checked_at = NULL WHERE id = NEW.id;
END;

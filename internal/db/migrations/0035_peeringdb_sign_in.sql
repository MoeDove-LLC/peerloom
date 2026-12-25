-- Sign-in with PeeringDB -----------------------------------------------------
-- When a session that PeeringDB vouched for ends at the latest, because only a
-- new sign-in shows whether the person still belongs to the network. Such a
-- session asks for no code. Empty after a sign-in with a password.
ALTER TABLE sessions ADD COLUMN peeringdb_until TEXT;
-- An account that was created by a sign-in with PeeringDB takes its name and
-- mail address from there, until somebody changes one of them here.
ALTER TABLE users ADD COLUMN follows_peeringdb INTEGER NOT NULL DEFAULT 0 CHECK (follows_peeringdb IN (0,1));
-- Who an account belonged to at PeeringDB before it was disconnected. It is
-- still the same person when they come back, and when access is taken away.
ALTER TABLE users ADD COLUMN former_peeringdb_id INTEGER;
-- Access that somebody took away by hand does not come back with the next
-- sign-in. The number is the one of the person at PeeringDB, because the account
-- here may be deleted and created again. rest is what they keep: nothing, or the
-- role of a viewer after somebody lowered theirs.
CREATE TABLE peeringdb_refused (
  peeringdb_id INTEGER NOT NULL, member_id INTEGER NOT NULL REFERENCES members(id) ON DELETE CASCADE, rest TEXT CHECK (rest = 'viewer'), PRIMARY KEY (peeringdb_id, member_id)
) STRICT, WITHOUT ROWID;

-- Members read that the exchange invited somebody, not which of its people. That
-- has to outlast the account of the sender and a change of their role.
ALTER TABLE invitations ADD COLUMN by_staff INTEGER NOT NULL DEFAULT 0 CHECK (by_staff IN (0,1));
UPDATE invitations SET by_staff = 1 WHERE invited_by IN (SELECT user_id FROM memberships WHERE role = 'operator');

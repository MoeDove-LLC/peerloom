-- Cross-connects: letters, archived pairs, stored files and sent mail ----------
-- The issue date is stored, so downloading a letter again never extends it.
ALTER TABLE patch_ports ADD COLUMN loa_issued_on TEXT;
-- Why a port is reserved or broken. Shown to operators, cleared by the next step.
ALTER TABLE patch_ports ADD COLUMN state_reason TEXT;
ALTER TABLE patch_history ADD COLUMN lead_id INTEGER REFERENCES patch_history(id) ON DELETE CASCADE;
ALTER TABLE patch_history ADD COLUMN cause TEXT NOT NULL DEFAULT 'ceased' CHECK (cause IN ('ceased','moved'));
CREATE INDEX patch_history_port ON patch_history(patch_port_id);
CREATE INDEX patch_history_member ON patch_history(member_id);
CREATE INDEX patch_history_lead ON patch_history(lead_id);
-- Random name below files/patch. It says nothing about the port or the upload.
ALTER TABLE patch_files ADD COLUMN storage_key TEXT CHECK (length(storage_key) = 32 AND storage_key NOT GLOB '*[^0-9a-f]*');
CREATE UNIQUE INDEX patch_files_key ON patch_files(storage_key);
CREATE INDEX patch_files_port ON patch_files(patch_port_id);
CREATE INDEX patch_files_history ON patch_files(history_id);
-- Mail belongs to the assignment, like files, and is archived with it.
CREATE TABLE patch_mails (
  id INTEGER PRIMARY KEY, patch_port_id INTEGER REFERENCES patch_ports(id) ON DELETE CASCADE, history_id INTEGER REFERENCES patch_history(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('connect','cease','info','letter')), recipients TEXT NOT NULL CHECK (json_valid(recipients)), copies TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(copies)),
  subject TEXT NOT NULL, body TEXT NOT NULL, attachments TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(attachments)),
  outcome TEXT NOT NULL CHECK (outcome IN ('sending','sent','copy_failed','failed')), sent_by TEXT NOT NULL, sent_at TEXT NOT NULL,
  CHECK ((patch_port_id IS NULL) <> (history_id IS NULL))
) STRICT;
CREATE INDEX patch_mails_port ON patch_mails(patch_port_id);
CREATE INDEX patch_mails_history ON patch_mails(history_id);

-- A pair is a lead strand and a second strand on one panel. Everything about the
-- connection is kept on the lead; the second strand only follows its state.
CREATE TRIGGER patch_pair_insert BEFORE INSERT ON patch_ports WHEN NEW.pair_of_id IS NOT NULL AND (NEW.member_id IS NOT NULL OR NEW.switch_port_id IS NOT NULL
  OR EXISTS (SELECT 1 FROM patch_ports l WHERE l.id = NEW.pair_of_id AND (l.panel_id <> NEW.panel_id OR l.pair_of_id IS NOT NULL)))
BEGIN SELECT RAISE(ABORT, 'invalid port pair'); END;
CREATE TRIGGER patch_pair_update BEFORE UPDATE OF pair_of_id, panel_id, member_id, switch_port_id ON patch_ports WHEN NEW.pair_of_id IS NOT NULL AND (NEW.member_id IS NOT NULL OR NEW.switch_port_id IS NOT NULL
  OR EXISTS (SELECT 1 FROM patch_ports l WHERE l.id = NEW.pair_of_id AND (l.panel_id <> NEW.panel_id OR l.pair_of_id IS NOT NULL))
  OR EXISTS (SELECT 1 FROM patch_ports s WHERE s.pair_of_id = NEW.id) OR EXISTS (SELECT 1 FROM patch_files WHERE patch_port_id = NEW.id))
BEGIN SELECT RAISE(ABORT, 'invalid port pair'); END;
CREATE TRIGGER patch_pair_files BEFORE INSERT ON patch_files WHEN EXISTS (SELECT 1 FROM patch_ports WHERE id = NEW.patch_port_id AND pair_of_id IS NOT NULL)
BEGIN SELECT RAISE(ABORT, 'files belong on the lead strand'); END;
CREATE TRIGGER patch_pair_joined AFTER UPDATE OF pair_of_id ON patch_ports WHEN NEW.pair_of_id IS NOT NULL
BEGIN UPDATE patch_ports SET (state, state_changed_on) = (SELECT state, state_changed_on FROM patch_ports WHERE id = NEW.pair_of_id) WHERE id = NEW.id; END;
CREATE TRIGGER patch_pair_added AFTER INSERT ON patch_ports WHEN NEW.pair_of_id IS NOT NULL
BEGIN UPDATE patch_ports SET (state, state_changed_on) = (SELECT state, state_changed_on FROM patch_ports WHERE id = NEW.pair_of_id) WHERE id = NEW.id; END;
CREATE TRIGGER patch_pair_state AFTER UPDATE OF state ON patch_ports WHEN NEW.pair_of_id IS NULL
BEGIN UPDATE patch_ports SET state = NEW.state, state_changed_on = NEW.state_changed_on WHERE pair_of_id = NEW.id; END;

-- What a port must look like in each state. Every step is checked against this
-- before it is saved; imported data that breaks a rule shows up for attention.
CREATE VIEW patch_problems AS
SELECT id AS patch_port_id, 'member_on_free_port' AS problem FROM patch_ports WHERE pair_of_id IS NULL AND member_id IS NOT NULL AND state IN ('available','broken','reserved','prewired')
UNION ALL SELECT id, 'switch_port_on_free_port' FROM patch_ports WHERE pair_of_id IS NULL AND switch_port_id IS NOT NULL AND state IN ('available','broken','reserved')
UNION ALL SELECT id, 'prewired_without_switch_port' FROM patch_ports WHERE pair_of_id IS NULL AND switch_port_id IS NULL AND state = 'prewired'
UNION ALL SELECT id, 'in_use_without_member' FROM patch_ports WHERE pair_of_id IS NULL AND member_id IS NULL AND internal_use = 0 AND state IN ('awaiting_xconnect','connected','awaiting_cease')
UNION ALL SELECT id, 'ceased_not_archived' FROM patch_ports WHERE pair_of_id IS NULL AND state = 'ceased'
UNION ALL SELECT pp.id, 'switch_port_of_other_member' FROM patch_ports pp JOIN port_links l ON l.switch_port_id = pp.switch_port_id JOIN ports p ON p.id = l.port_id WHERE pp.member_id IS NOT NULL AND p.member_id <> pp.member_id;

-- Port states change from several places: this interface, imports and scripts.
-- A trigger keeps the time and the state before, so none of them can forget.
ALTER TABLE port_links ADD COLUMN state_changed_at TEXT;
ALTER TABLE port_links ADD COLUMN previous_state TEXT CHECK (previous_state IN ('connected','disabled','notconnected','awaitingxconnect','quarantine'));
CREATE TRIGGER port_links_state AFTER UPDATE OF state ON port_links WHEN OLD.state <> NEW.state
BEGIN UPDATE port_links SET previous_state = OLD.state, state_changed_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id = NEW.id; END;

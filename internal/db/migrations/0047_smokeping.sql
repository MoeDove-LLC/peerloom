-- Where each LAN has a Smokeping of its own. Empty means the address in the
-- settings.
ALTER TABLE vlans ADD COLUMN smokeping_url TEXT;
DROP TRIGGER vlans_version;
CREATE TRIGGER vlans_version AFTER UPDATE OF infrastructure_id, name, tag, config_name, private, in_matrix, in_peering_tool, export_ixf, notes, smokeping_url ON vlans
WHEN (OLD.infrastructure_id, OLD.name, OLD.tag, OLD.config_name, OLD.private, OLD.in_matrix, OLD.in_peering_tool, OLD.export_ixf, OLD.notes, OLD.smokeping_url)
  IS NOT (NEW.infrastructure_id, NEW.name, NEW.tag, NEW.config_name, NEW.private, NEW.in_matrix, NEW.in_peering_tool, NEW.export_ixf, NEW.notes, NEW.smokeping_url)
BEGIN UPDATE vlans SET version = version + 1 WHERE id = NEW.id; END;

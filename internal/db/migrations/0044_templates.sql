-- Texts that an exchange writes itself -------------------------------------------
-- output: the shape of an answer to a machine; name is the last part of its address.
-- lines: added at one place of a generated configuration, on the routers that all
--        of router_id, router_kind, vlan_id and family name; asn narrows it down to
--        the sessions of one member. What is empty does not narrow anything.
-- mail: the wording of a mail in one language, instead of the built-in one.
-- target is the output, the place or the mail, by its name in the program.
CREATE TABLE templates (
  id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL CHECK (kind IN ('output','lines','mail')), target TEXT NOT NULL, name TEXT NOT NULL DEFAULT '',
  language TEXT NOT NULL DEFAULT '' CHECK (language IN ('','en','zh')), subject TEXT NOT NULL DEFAULT '', body TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
  router_id INTEGER REFERENCES routers(id), router_kind TEXT NOT NULL DEFAULT '' CHECK (router_kind IN ('','server','collector','as112')),
  asn INTEGER, vlan_id INTEGER REFERENCES vlans(id), family INTEGER CHECK (family IN (4,6)),
  updated_at TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1
) STRICT;
CREATE UNIQUE INDEX templates_output ON templates(target, name) WHERE kind = 'output';
CREATE UNIQUE INDEX templates_mail ON templates(target, language) WHERE kind = 'mail';
CREATE INDEX templates_router ON templates(router_id) WHERE router_id IS NOT NULL;
CREATE INDEX templates_vlan ON templates(vlan_id) WHERE vlan_id IS NOT NULL;
CREATE TRIGGER templates_version AFTER UPDATE OF kind, target, name, language, subject, body, enabled, router_id, router_kind, asn, vlan_id, family ON templates
WHEN (OLD.kind, OLD.target, OLD.name, OLD.language, OLD.subject, OLD.body, OLD.enabled, OLD.router_id, OLD.router_kind, OLD.asn, OLD.vlan_id, OLD.family)
  IS NOT (NEW.kind, NEW.target, NEW.name, NEW.language, NEW.subject, NEW.body, NEW.enabled, NEW.router_id, NEW.router_kind, NEW.asn, NEW.vlan_id, NEW.family)
BEGIN UPDATE templates SET version = version + 1 WHERE id = NEW.id; END;

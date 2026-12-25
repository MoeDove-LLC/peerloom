-- Maps that other programs draw and that pages show in a frame. position is the
-- order in the menu.
CREATE TABLE external_maps (
  id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, url TEXT NOT NULL, height INTEGER NOT NULL CHECK (height > 0),
  min_role TEXT NOT NULL CHECK (min_role IN ('public','viewer','manager','operator')), position INTEGER NOT NULL DEFAULT 0, version INTEGER NOT NULL DEFAULT 1
) STRICT;
CREATE TRIGGER external_maps_version AFTER UPDATE OF name, url, height, min_role ON external_maps
WHEN (OLD.name, OLD.url, OLD.height, OLD.min_role) IS NOT (NEW.name, NEW.url, NEW.height, NEW.min_role)
BEGIN UPDATE external_maps SET version = version + 1 WHERE id = NEW.id; END;

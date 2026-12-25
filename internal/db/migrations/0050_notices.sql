-- Texts of the exchange on pages -----------------------------------------------
-- One row for each place, which exists from the start: a place without a text
-- shows nothing. One language is enough: readers of the other one get it as well.
CREATE TABLE notices (
  id INTEGER PRIMARY KEY AUTOINCREMENT, place TEXT NOT NULL UNIQUE CHECK (place IN ('home','signIn','rules','macs','footer')),
  text_en TEXT NOT NULL DEFAULT '', text_zh TEXT NOT NULL DEFAULT '', shown INTEGER NOT NULL DEFAULT 1 CHECK (shown IN (0,1)),
  updated_at TEXT, version INTEGER NOT NULL DEFAULT 1
) STRICT;
INSERT INTO notices (place) VALUES ('home'), ('signIn'), ('rules'), ('macs'), ('footer');
CREATE TRIGGER notices_version AFTER UPDATE OF text_en, text_zh, shown ON notices
WHEN (OLD.text_en, OLD.text_zh, OLD.shown) IS NOT (NEW.text_en, NEW.text_zh, NEW.shown)
BEGIN UPDATE notices SET version = version + 1 WHERE id = NEW.id; END;

-- Links of the exchange in the menu. position is their order there.
CREATE TABLE menu_links (
  id INTEGER PRIMARY KEY AUTOINCREMENT, label_en TEXT NOT NULL DEFAULT '', label_zh TEXT NOT NULL DEFAULT '', url TEXT NOT NULL,
  min_role TEXT NOT NULL CHECK (min_role IN ('public','viewer','manager','operator')), position INTEGER NOT NULL DEFAULT 0, version INTEGER NOT NULL DEFAULT 1
) STRICT;
CREATE TRIGGER menu_links_version AFTER UPDATE OF label_en, label_zh, url, min_role ON menu_links
WHEN (OLD.label_en, OLD.label_zh, OLD.url, OLD.min_role) IS NOT (NEW.label_en, NEW.label_zh, NEW.url, NEW.min_role)
BEGIN UPDATE menu_links SET version = version + 1 WHERE id = NEW.id; END;

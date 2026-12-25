-- Traffic statistics are kept by number in a file of their own, also after the
-- record is gone. A new VLAN, switch or building must not start with the traffic
-- of a deleted one. See 0032 for the way this is done.
PRAGMA writable_schema = ON;
UPDATE sqlite_master SET sql = replace(sql, 'id INTEGER PRIMARY KEY', 'id INTEGER PRIMARY KEY AUTOINCREMENT')
  WHERE type = 'table' AND name IN ('infrastructures','facilities','switches','vlans','core_bundles') AND sql NOT LIKE '%AUTOINCREMENT%';
PRAGMA writable_schema = RESET;

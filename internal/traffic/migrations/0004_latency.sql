-- How long the addresses of members take to answer, as a machine in the peering
-- LAN measures it.

-- One series for each address of a port: by VLAN of the port and IP version.
-- "mark" says whose it is, as in subjects.
CREATE TABLE latency_series (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  port_vlan INTEGER NOT NULL, family INTEGER NOT NULL CHECK (family IN (4,6)),
  mark TEXT NOT NULL,
  UNIQUE (port_vlan, family, mark)
) STRICT;

-- The machines that measure, by the address they report from.
CREATE TABLE latency_probes (
  source TEXT PRIMARY KEY, host TEXT NOT NULL, username TEXT NOT NULL,
  first_at INTEGER NOT NULL, last_at INTEGER NOT NULL, -- of its reports, in seconds
  time INTEGER NOT NULL,                               -- end of the last period it measured
  targets INTEGER NOT NULL, answered INTEGER NOT NULL, -- in that period
  elsewhere INTEGER NOT NULL,                          -- targets outside the networks of the machine
  ignored INTEGER NOT NULL                             -- results the server could not use
) STRICT, WITHOUT ROWID;

-- One row for each period, "time" is its END in Unix seconds. Whole
-- microseconds. A period without a row was not measured. One in which requests
-- were sent and none came back has a row without times. "rounds" is how many
-- five-minute rows are inside.
CREATE TABLE latency_5m (
  series INTEGER NOT NULL, time INTEGER NOT NULL, rounds INTEGER NOT NULL,
  sent INTEGER NOT NULL CHECK (sent > 0), received INTEGER NOT NULL CHECK (received BETWEEN 0 AND sent),
  low INTEGER, median INTEGER, high INTEGER,
  PRIMARY KEY (series, time), CHECK ((received = 0) = (median IS NULL))
) STRICT, WITHOUT ROWID;

CREATE TABLE latency_30m (
  series INTEGER NOT NULL, time INTEGER NOT NULL, rounds INTEGER NOT NULL,
  sent INTEGER NOT NULL, received INTEGER NOT NULL, low INTEGER, median INTEGER, high INTEGER,
  PRIMARY KEY (series, time)
) STRICT, WITHOUT ROWID;

CREATE TABLE latency_2h (
  series INTEGER NOT NULL, time INTEGER NOT NULL, rounds INTEGER NOT NULL,
  sent INTEGER NOT NULL, received INTEGER NOT NULL, low INTEGER, median INTEGER, high INTEGER,
  PRIMARY KEY (series, time)
) STRICT, WITHOUT ROWID;

-- UTC days, kept for good.
CREATE TABLE latency_1d (
  series INTEGER NOT NULL, time INTEGER NOT NULL, rounds INTEGER NOT NULL,
  sent INTEGER NOT NULL, received INTEGER NOT NULL, low INTEGER, median INTEGER, high INTEGER,
  PRIMARY KEY (series, time)
) STRICT, WITHOUT ROWID;

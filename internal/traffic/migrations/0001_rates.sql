-- Measurements live in a file of their own, so that writing them never makes
-- anybody wait who works with the records. Nothing here refers to the main
-- database by a foreign key; "ref" is the id of a record there.

-- What a series belongs to. "mark" says whose record of that id is meant,
-- because a port or link can be handed to another member, who must not see the
-- traffic of the one before.
CREATE TABLE subjects (
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('exchange','infrastructure','facility','switch','vlan','member','port','link','switchport','core-a','core-b')),
  ref INTEGER NOT NULL,
  mark TEXT NOT NULL DEFAULT '',
  UNIQUE (kind, ref, mark)
) STRICT;

-- The last reading of each switch, and how reading it goes.
CREATE TABLE agents (
  switch_id INTEGER PRIMARY KEY,
  address TEXT NOT NULL DEFAULT '',      -- counters of another device are not comparable
  slot INTEGER NOT NULL DEFAULT 0,       -- end of the five minutes last stored
  read_at INTEGER NOT NULL DEFAULT 0,    -- milliseconds, when the switch answered
  uptime INTEGER,                        -- its own clock at that moment, 1/100 s
  tried_at INTEGER NOT NULL DEFAULT 0,   -- seconds
  took_ms INTEGER NOT NULL DEFAULT 0,
  failures INTEGER NOT NULL DEFAULT 0,   -- in a row
  error TEXT NOT NULL DEFAULT '',
  ports INTEGER NOT NULL DEFAULT 0,
  silent TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(silent)) -- ports without a rate, by reason
) STRICT;

-- The raw counters of each switch port, to compare the next reading with.
CREATE TABLE counters (
  switch_port_id INTEGER PRIMARY KEY,
  switch_id INTEGER NOT NULL,
  if_index INTEGER NOT NULL,
  discontinuity INTEGER NOT NULL,
  raw TEXT NOT NULL,                     -- unsigned 64-bit numbers do not fit an INTEGER
  problem TEXT NOT NULL DEFAULT ''       -- why there was no rate last time
) STRICT;
CREATE INDEX counters_switch ON counters (switch_id);

-- Rates for each five minutes. "time" is the END of the period in Unix
-- seconds. Bytes (not bits) per second, and thousandths per second for the
-- rest: whole numbers take less room. NULL is unknown, never zero.
-- "present" of the "expected" ports were measured.
CREATE TABLE rates_5m (
  subject INTEGER NOT NULL, time INTEGER NOT NULL,
  present INTEGER NOT NULL, expected INTEGER NOT NULL,
  bytes_in INTEGER, bytes_out INTEGER, packets_in INTEGER, packets_out INTEGER, broadcasts_in INTEGER, broadcasts_out INTEGER,
  errors_in INTEGER, errors_out INTEGER, discards_in INTEGER, discards_out INTEGER,
  PRIMARY KEY (subject, time)
) STRICT, WITHOUT ROWID;

-- Longer periods keep the average and the highest five minutes. "samples" is
-- how many five-minute rows are inside; "present" and "expected" are sums.
CREATE TABLE rates_30m (
  subject INTEGER NOT NULL, time INTEGER NOT NULL,
  samples INTEGER NOT NULL, present INTEGER NOT NULL, expected INTEGER NOT NULL,
  bytes_in INTEGER, bytes_out INTEGER, packets_in INTEGER, packets_out INTEGER, broadcasts_in INTEGER, broadcasts_out INTEGER,
  errors_in INTEGER, errors_out INTEGER, discards_in INTEGER, discards_out INTEGER,
  max_bytes_in INTEGER, max_bytes_out INTEGER, max_packets_in INTEGER, max_packets_out INTEGER, max_broadcasts_in INTEGER, max_broadcasts_out INTEGER,
  max_errors_in INTEGER, max_errors_out INTEGER, max_discards_in INTEGER, max_discards_out INTEGER,
  PRIMARY KEY (subject, time)
) STRICT, WITHOUT ROWID;

CREATE TABLE rates_2h (
  subject INTEGER NOT NULL, time INTEGER NOT NULL,
  samples INTEGER NOT NULL, present INTEGER NOT NULL, expected INTEGER NOT NULL,
  bytes_in INTEGER, bytes_out INTEGER, packets_in INTEGER, packets_out INTEGER, broadcasts_in INTEGER, broadcasts_out INTEGER,
  errors_in INTEGER, errors_out INTEGER, discards_in INTEGER, discards_out INTEGER,
  max_bytes_in INTEGER, max_bytes_out INTEGER, max_packets_in INTEGER, max_packets_out INTEGER, max_broadcasts_in INTEGER, max_broadcasts_out INTEGER,
  max_errors_in INTEGER, max_errors_out INTEGER, max_discards_in INTEGER, max_discards_out INTEGER,
  PRIMARY KEY (subject, time)
) STRICT, WITHOUT ROWID;

-- One row for each UTC day, kept for good.
CREATE TABLE rates_1d (
  subject INTEGER NOT NULL, time INTEGER NOT NULL,
  samples INTEGER NOT NULL, present INTEGER NOT NULL, expected INTEGER NOT NULL,
  bytes_in INTEGER, bytes_out INTEGER, packets_in INTEGER, packets_out INTEGER, broadcasts_in INTEGER, broadcasts_out INTEGER,
  errors_in INTEGER, errors_out INTEGER, discards_in INTEGER, discards_out INTEGER,
  max_bytes_in INTEGER, max_bytes_out INTEGER, max_packets_in INTEGER, max_packets_out INTEGER, max_broadcasts_in INTEGER, max_broadcasts_out INTEGER,
  max_errors_in INTEGER, max_errors_out INTEGER, max_discards_in INTEGER, max_discards_out INTEGER,
  PRIMARY KEY (subject, time)
) STRICT, WITHOUT ROWID;

-- Up to where each longer period is complete.
CREATE TABLE progress (seconds INTEGER PRIMARY KEY, until INTEGER NOT NULL) STRICT;

-- Up to where the rows of a step have been deleted, because they are too old.
CREATE TABLE pruned (seconds INTEGER PRIMARY KEY, until INTEGER NOT NULL) STRICT;

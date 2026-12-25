-- Traffic between ports, from the frames that switches sample (sFlow).

-- What is measured from samples has kinds of its own; layout.go lists them.
-- Numbers are not used twice any more: the rows below name series for longer
-- than their records exist.
CREATE TABLE subjects_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,
  ref INTEGER NOT NULL,
  mark TEXT NOT NULL DEFAULT '',
  UNIQUE (kind, ref, mark)
) STRICT;
INSERT INTO subjects_new (id, kind, ref, mark) SELECT id, kind, ref, mark FROM subjects;
DROP TABLE subjects;
ALTER TABLE subjects_new RENAME TO subjects;

-- The programs that send samples.
CREATE TABLE flow_collectors (
  source TEXT PRIMARY KEY, username TEXT NOT NULL, first_at INTEGER NOT NULL, last_at INTEGER NOT NULL,
  calls INTEGER NOT NULL DEFAULT 0,
  lost INTEGER NOT NULL DEFAULT 0, lost_at INTEGER NOT NULL DEFAULT 0 -- samples it had no room for, and when it last said so
) STRICT, WITHOUT ROWID;

-- Every portion that has been counted. One that comes again, because its answer
-- got lost, finds itself here.
CREATE TABLE flow_portions (
  run TEXT NOT NULL, time INTEGER NOT NULL, number INTEGER NOT NULL,
  answer TEXT NOT NULL, PRIMARY KEY (run, time, number)
) STRICT, WITHOUT ROWID;

-- The addresses that samples come from. "last_at" is the end of the last period
-- in which one sent something, "rate" how many frames a sample stands for.
CREATE TABLE flow_agents (
  agent TEXT PRIMARY KEY, switch_id INTEGER NOT NULL, infrastructure INTEGER NOT NULL, -- 0 for unknown
  first_at INTEGER NOT NULL, last_at INTEGER NOT NULL, rate INTEGER NOT NULL DEFAULT 0
) STRICT, WITHOUT ROWID;

-- How much of it could be placed. "reason" is empty for what was, otherwise it
-- says why not. Kept for two days.
CREATE TABLE flow_counts (
  time INTEGER NOT NULL, agent TEXT NOT NULL, reason TEXT NOT NULL,
  samples INTEGER NOT NULL, bytes INTEGER NOT NULL, PRIMARY KEY (time, agent, reason)
) STRICT, WITHOUT ROWID;

-- MAC addresses that belong to no port, by UTC day. Kept for today and yesterday.
CREATE TABLE flow_strangers (
  day INTEGER NOT NULL, mac TEXT NOT NULL, tag INTEGER NOT NULL,
  agent TEXT NOT NULL, port INTEGER NOT NULL, -- where one came in; port is 0 for one that was only sent to
  last_at INTEGER NOT NULL, samples INTEGER NOT NULL, bytes INTEGER NOT NULL, PRIMARY KEY (day, mac, tag)
) STRICT, WITHOUT ROWID;

-- For which periods samples arrived at all. A pair without a row below had no
-- traffic then; without a row here nobody knows. "time" is the end of the
-- period. "present" of "expected" switches sent samples. Infrastructure 0
-- stands for all, in days that came from the older system.
CREATE TABLE flow_periods (
  infrastructure INTEGER NOT NULL, time INTEGER NOT NULL, seconds INTEGER NOT NULL,
  present INTEGER NOT NULL, expected INTEGER NOT NULL, PRIMARY KEY (infrastructure, time)
) STRICT, WITHOUT ROWID;

-- Traffic between two ends. "low" and "high" are series numbers of port VLANs,
-- of one IP version, the smaller one first; "up" went from low to high and
-- "down" from high to low. Amounts are bytes and packets of the whole period,
-- "max" those of the busiest five minutes in it. The time comes first in the
-- key, so that a new period is written in one place of the file.
CREATE TABLE flows_5m (
  time INTEGER NOT NULL, low INTEGER NOT NULL, high INTEGER NOT NULL,
  bytes_up INTEGER NOT NULL, bytes_down INTEGER NOT NULL, packets_up INTEGER NOT NULL, packets_down INTEGER NOT NULL, samples_up INTEGER NOT NULL, samples_down INTEGER NOT NULL,
  PRIMARY KEY (time, low, high)
) STRICT, WITHOUT ROWID;
CREATE INDEX flows_5m_high ON flows_5m (time, high);

CREATE TABLE flows_30m (
  time INTEGER NOT NULL, low INTEGER NOT NULL, high INTEGER NOT NULL,
  bytes_up INTEGER NOT NULL, bytes_down INTEGER NOT NULL, packets_up INTEGER NOT NULL, packets_down INTEGER NOT NULL, samples_up INTEGER NOT NULL, samples_down INTEGER NOT NULL,
  max_bytes_up INTEGER NOT NULL, max_bytes_down INTEGER NOT NULL, max_packets_up INTEGER NOT NULL, max_packets_down INTEGER NOT NULL,
  PRIMARY KEY (time, low, high)
) STRICT, WITHOUT ROWID;
CREATE INDEX flows_30m_high ON flows_30m (time, high);

CREATE TABLE flows_2h (
  time INTEGER NOT NULL, low INTEGER NOT NULL, high INTEGER NOT NULL,
  bytes_up INTEGER NOT NULL, bytes_down INTEGER NOT NULL, packets_up INTEGER NOT NULL, packets_down INTEGER NOT NULL, samples_up INTEGER NOT NULL, samples_down INTEGER NOT NULL,
  max_bytes_up INTEGER NOT NULL, max_bytes_down INTEGER NOT NULL, max_packets_up INTEGER NOT NULL, max_packets_down INTEGER NOT NULL,
  PRIMARY KEY (time, low, high)
) STRICT, WITHOUT ROWID;
CREATE INDEX flows_2h_high ON flows_2h (time, high);

CREATE TABLE flows_1d (
  time INTEGER NOT NULL, low INTEGER NOT NULL, high INTEGER NOT NULL,
  bytes_up INTEGER NOT NULL, bytes_down INTEGER NOT NULL, packets_up INTEGER NOT NULL, packets_down INTEGER NOT NULL, samples_up INTEGER NOT NULL, samples_down INTEGER NOT NULL,
  max_bytes_up INTEGER NOT NULL, max_bytes_down INTEGER NOT NULL, max_packets_up INTEGER NOT NULL, max_packets_down INTEGER NOT NULL,
  PRIMARY KEY (time, low, high)
) STRICT, WITHOUT ROWID;
CREATE INDEX flows_1d_high ON flows_1d (time, high);

-- UTC days between members, kept for good. What went over private VLANs has a
-- row of its own, because nobody else may see it. Packets and samples are NULL
-- in days that came from the older system.
CREATE TABLE flows_members (
  time INTEGER NOT NULL, low INTEGER NOT NULL, high INTEGER NOT NULL, private INTEGER NOT NULL,
  bytes_up INTEGER NOT NULL, bytes_down INTEGER NOT NULL, packets_up INTEGER, packets_down INTEGER, samples_up INTEGER, samples_down INTEGER,
  max_bytes_up INTEGER NOT NULL, max_bytes_down INTEGER NOT NULL, max_packets_up INTEGER, max_packets_down INTEGER,
  PRIMARY KEY (time, low, high, private)
) STRICT, WITHOUT ROWID;
CREATE INDEX flows_members_high ON flows_members (time, high);

-- Periods whose sums have to be made again. "version" counts what came in.
CREATE TABLE flow_todo (time INTEGER PRIMARY KEY, version INTEGER NOT NULL) STRICT;

-- What "progress" and "pruned" are for the counters of switches.
CREATE TABLE flow_progress (seconds INTEGER PRIMARY KEY, until INTEGER NOT NULL) STRICT;
CREATE TABLE flow_pruned (seconds INTEGER PRIMARY KEY, until INTEGER NOT NULL) STRICT;

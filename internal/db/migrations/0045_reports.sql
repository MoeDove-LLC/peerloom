-- What became of the reports that go out by mail. When they do and what they
-- list is in the settings report_full, report_errors and report_changes.
CREATE TABLE report_runs (
  id INTEGER PRIMARY KEY,
  report TEXT NOT NULL CHECK (report IN ('full','errors','changes')),
  due TEXT,                      -- the moment it was due; NULL when somebody sent it
  at TEXT NOT NULL,
  found INTEGER NOT NULL,        -- entries it had
  mails INTEGER NOT NULL,        -- people it went to
  outcome TEXT NOT NULL CHECK (outcome IN ('sent','nothing','unmeasured','mail_off'))
) STRICT;
CREATE INDEX report_runs_report ON report_runs(report, id);

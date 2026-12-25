package jobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var (
	ErrUnknown = errors.New("unknown job")
	ErrRunning = errors.New("job is already running")
)

// State is what operators see about one job. Times are RFC 3339 or empty.
type State struct {
	Name         string `json:"name"`
	EverySeconds int64  `json:"everySeconds,omitempty"`
	DailyAt      string `json:"dailyAt,omitempty"` // UTC
	NextRunAt    string `json:"nextRunAt"`
	Requested    bool   `json:"requested"` // a "run now" the scheduler has not picked up yet
	Running      bool   `json:"running"`
	Status       string `json:"status"` // "", running, ok, failed, interrupted
	// Result says how the last run went, Message is raw text about it when there
	// is no result.
	Result      *Result `json:"result,omitempty"`
	Message     string  `json:"message"`
	StartedAt   string  `json:"startedAt"`
	FinishedAt  string  `json:"finishedAt"`
	SucceededAt string  `json:"succeededAt"`
	Failures    int     `json:"failures"`
	Overdue     bool    `json:"overdue"` // nobody picked it up: the scheduler is probably not running
}

// Run is one line of a job's history.
type Run struct {
	ID         int64   `json:"id"`
	Status     string  `json:"status"`
	Result     *Result `json:"result,omitempty"`
	Message    string  `json:"message"`
	StartedAt  string  `json:"startedAt"`
	FinishedAt string  `json:"finishedAt"`
	Manual     bool    `json:"manual"`
	By         string  `json:"by"`
}

type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// overdue leaves room for a restart or a machine that was asleep.
const overdue = 5 * time.Minute

// List shows every job. Like Request it does not know the scheduler's lease,
// so both allow a long one.
func List(ctx context.Context, q Queryer, now time.Time) ([]State, error) {
	rs, err := q.QueryContext(ctx, `SELECT name, coalesce(every_seconds,0), coalesce(daily_at,''), next_run_at, requested_at IS NOT NULL, `+leased+`,
		coalesce(status,''), message, coalesce(started_at,''), coalesce(finished_at,''), coalesce(succeeded_at,''), failures,
		NOT `+leased+` AND (min(next_run_at, coalesce(requested_at, next_run_at)) < ?3 OR `+astray+`) FROM jobs ORDER BY name`, stamp(now), held(now, time.Hour), stamp(now.Add(-overdue)))
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []State{}
	for rs.Next() {
		var s State
		if err := rs.Scan(&s.Name, &s.EverySeconds, &s.DailyAt, &s.NextRunAt, &s.Requested, &s.Running, &s.Status, &s.Message, &s.StartedAt, &s.FinishedAt, &s.SucceededAt, &s.Failures, &s.Overdue); err != nil {
			return nil, err
		}
		s.Result, s.Message = read(s.Message)
		if s.Status == "running" && !s.Running {
			s.Status = "interrupted" // the process died before it could say so
		}
		out = append(out, s)
	}
	return out, rs.Err()
}

func History(ctx context.Context, q Queryer, job string, limit int) ([]Run, error) {
	rs, err := q.QueryContext(ctx, `SELECT r.id, r.status, r.message, r.started_at, coalesce(r.finished_at,''), r.manual, coalesce(u.username, r.requested_by_username, '')
		FROM job_runs r LEFT JOIN users u ON u.id = r.requested_by WHERE r.job = ? ORDER BY r.id DESC LIMIT ?`, job, limit)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []Run{}
	for rs.Next() {
		var r Run
		if err := rs.Scan(&r.ID, &r.Status, &r.Message, &r.StartedAt, &r.FinishedAt, &r.Manual, &r.By); err != nil {
			return nil, err
		}
		r.Result, r.Message = read(r.Message)
		out = append(out, r)
	}
	return out, rs.Err()
}

// Request asks the scheduler to run a job soon. Asking twice is the same as
// asking once.
func Request(ctx context.Context, tx *sql.Tx, job string, user int64, now time.Time) error {
	var busy bool
	err := tx.QueryRowContext(ctx, `SELECT `+leased+` FROM jobs WHERE name = ?3`, stamp(now), held(now, time.Hour), job).Scan(&busy)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrUnknown
	case err != nil:
		return err
	case busy:
		return ErrRunning
	}
	_, err = tx.ExecContext(ctx, `UPDATE jobs SET requested_at = ?, requested_by = ? WHERE name = ? AND requested_at IS NULL`, stamp(now), user, job)
	return err
}

// RequestAfter is Request for news that a run under way may have missed. The job
// then starts once more when that run is over.
func RequestAfter(ctx context.Context, tx *sql.Tx, job string, user int64, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE jobs SET requested_at = ?, requested_by = nullif(?, 0) WHERE name = ? AND requested_at IS NULL`, stamp(now), user, job)
	return err
}

// Sooner moves the next run of a job forward. A job calls it while it runs, when
// it wants to try again before its time.
func Sooner(ctx context.Context, d *sql.DB, job string, at time.Time) error {
	_, err := d.ExecContext(ctx, `UPDATE jobs SET next_run_at = ?1 WHERE name = ?2 AND next_run_at > ?1`, stamp(at), job)
	return err
}

// Package jobs runs named background jobs and remembers how each run ended.
//
// State lives in the database, not in memory: a job missed while the server
// was down runs at the next start, two processes never run the same job at
// once, and the web interface can ask for a run without holding a scheduler.
package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// Schedule says when a job is due. Build one with Every, Clock or Daily.
type Schedule struct {
	every        time.Duration
	round        bool
	hour, minute int
}

// Every runs a job at a fixed distance from its previous start, and at once
// when it has never run.
func Every(d time.Duration) Schedule { return Schedule{every: max(d, time.Second)} }

// Clock runs a job at round times, such as each full five minutes, however long
// the previous run waited or took. It also runs at once when it is overdue.
func Clock(d time.Duration) Schedule { return Schedule{every: max(d, time.Second), round: true} }

// Daily runs a job once a day at the given UTC time.
func Daily(hour, minute int) Schedule { return Schedule{hour: hour, minute: minute} }

// after returns the first moment later than t at which the job is due.
func (s Schedule) after(t time.Time) time.Time {
	if s.round {
		return t.UTC().Truncate(s.every).Add(s.every)
	}
	if s.every > 0 {
		return t.Add(s.every)
	}
	t = t.UTC()
	next := time.Date(t.Year(), t.Month(), t.Day(), s.hour, s.minute, 0, 0, time.UTC)
	if !next.After(t) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func (s Schedule) columns() (every, daily any) {
	if s.every > 0 {
		return int64(s.every / time.Second), nil
	}
	return nil, fmt.Sprintf("%02d:%02d", s.hour, s.minute)
}

// Job is one named piece of work. Run returns what it did, made with Say, and
// operators see that next to the job. An error made with Fail says why it did
// not work; any other error is shown as raw text.
type Job struct {
	Name    string
	When    Schedule
	Timeout time.Duration // 30 minutes when zero
	Run     func(context.Context) (string, error)
}

const (
	layout     = "2006-01-02T15:04:05.000Z"
	maxMessage = 2000
)

func stamp(t time.Time) string { return t.UTC().Format(layout) }

type Scheduler struct {
	DB *sql.DB
	// Failed, when set, is told about every failed run and how many have now
	// failed in a row.
	Failed func(ctx context.Context, job string, inARow int, err error)

	Now   func() time.Time // tests
	Tick  time.Duration    // how often due jobs are looked for; 2 seconds when zero
	Lease time.Duration    // how long a crashed run blocks the job; 1 minute when zero

	jobs    []Job
	running sync.WaitGroup
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Add registers jobs. It panics on a mistake in the program, such as two jobs
// sharing a name, so that it shows at start-up.
func (s *Scheduler) Add(jobs ...Job) {
	for _, j := range jobs {
		if j.Name == "" || j.Run == nil || j.When.hour < 0 || j.When.hour > 23 || j.When.minute < 0 || j.When.minute > 59 {
			panic(fmt.Sprintf("jobs: %q is incomplete", j.Name))
		}
		for _, old := range s.jobs {
			if old.Name == j.Name {
				panic(fmt.Sprintf("jobs: %q is registered twice", j.Name))
			}
		}
		if j.Timeout == 0 {
			j.Timeout = 30 * time.Minute
		}
		s.jobs = append(s.jobs, j)
	}
}

// Run starts due jobs until ctx ends, then waits for running jobs to notice.
func (s *Scheduler) Run(ctx context.Context) error {
	defer s.running.Wait()
	if err := s.register(ctx); err != nil {
		return fmt.Errorf("register jobs: %w", err)
	}
	tick := time.NewTicker(cmp(s.Tick, 2*time.Second))
	defer tick.Stop()
	for {
		if err := s.poll(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "looking for due jobs", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func cmp(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}

// register makes the table match the jobs this program has. A job that is
// already known keeps its due time, which is how missed runs are caught up.
func (s *Scheduler) register(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now()
	names := map[string]bool{}
	for _, j := range s.jobs {
		names[j.Name] = true
		every, daily := j.When.columns()
		first := now
		if j.When.every == 0 {
			first = j.When.after(now)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO jobs (name, every_seconds, daily_at, next_run_at) VALUES (?1,?2,?3,?4)
			ON CONFLICT (name) DO UPDATE SET every_seconds = ?2, daily_at = ?3, next_run_at = ?4 WHERE every_seconds IS NOT ?2 OR daily_at IS NOT ?3`, j.Name, every, daily, stamp(first)); err != nil {
			return err
		}
	}
	rs, err := tx.QueryContext(ctx, `SELECT name FROM jobs`)
	if err != nil {
		return err
	}
	defer rs.Close()
	var gone []string
	for rs.Next() {
		var n string
		if err := rs.Scan(&n); err != nil {
			return err
		}
		if !names[n] {
			gone = append(gone, n)
		}
	}
	if err := rs.Err(); err != nil {
		return err
	}
	for _, n := range gone {
		if _, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE name = ?`, n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Dates that no clock running right could have written yet do not count. They
// stem from a clock that ran ahead, and everything would wait for that day. ?1
// is the present time and ?2 comes from held.
const (
	astray = `next_run_at > strftime('%Y-%m-%dT%H:%M:%fZ', ?1, '+' || (coalesce(every_seconds, 25 * 3600) + 1) || ' seconds')`
	leased = `(coalesce(lease_until,'') >= ?1 AND lease_until <= ?2)`
	due    = ` (next_run_at <= ?1 OR requested_at IS NOT NULL OR ` + astray + `) AND NOT ` + leased
)

// held is the latest end a lease can have.
func held(now time.Time, lease time.Duration) string {
	return stamp(now.Add(2 * cmp(lease, time.Minute)))
}

func (s *Scheduler) poll(ctx context.Context) error {
	rs, err := s.DB.QueryContext(ctx, `SELECT name FROM jobs WHERE`+due, stamp(s.now()), held(s.now(), s.Lease))
	if err != nil {
		return err
	}
	ready := map[string]bool{}
	for rs.Next() {
		var n string
		if err := rs.Scan(&n); err != nil {
			rs.Close()
			return err
		}
		ready[n] = true
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return err
	}
	for _, j := range s.jobs {
		if !ready[j.Name] {
			continue
		}
		id, ok, err := s.claim(ctx, j)
		if err != nil {
			return fmt.Errorf("%s: %w", j.Name, err)
		}
		if ok {
			s.running.Go(func() { s.run(ctx, j, id) })
		}
	}
	return nil
}

// claim takes the lease. The conditions are checked again inside the write
// transaction, so only one process can win.
func (s *Scheduler) claim(ctx context.Context, j Job) (run int64, ok bool, err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	now := s.now()
	var by sql.NullInt64
	var asked, lapsed bool
	err = tx.QueryRowContext(ctx, `SELECT requested_by, requested_at IS NOT NULL, lease_until IS NOT NULL FROM jobs WHERE name = ?3 AND`+due, stamp(now), held(now, s.Lease), j.Name).Scan(&by, &asked, &lapsed)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if lapsed {
		if _, err := tx.ExecContext(ctx, `UPDATE job_runs SET status = 'interrupted', finished_at = ? WHERE job = ? AND status = 'running'`, stamp(now), j.Name); err != nil {
			return 0, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET lease_until = ?, started_at = ?, finished_at = NULL, status = 'running', message = '', requested_at = NULL, requested_by = NULL, next_run_at = ? WHERE name = ?`,
		stamp(now.Add(cmp(s.Lease, time.Minute))), stamp(now), stamp(j.When.after(now)), j.Name); err != nil {
		return 0, false, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO job_runs (job, requested_by, manual, started_at, status) VALUES (?,?,?,?,'running')`, j.Name, by, asked, stamp(now))
	if err != nil {
		return 0, false, err
	}
	run, err = res.LastInsertId()
	if err != nil {
		return 0, false, err
	}
	return run, true, tx.Commit()
}

func (s *Scheduler) run(ctx context.Context, j Job, id int64) {
	work, cancel := context.WithTimeout(ctx, j.Timeout)
	defer cancel()
	stop := make(chan struct{})
	var renewing sync.WaitGroup
	renewing.Go(func() { s.renew(work, cancel, stop, j.Name, id) })
	message, err := protect(work, j)
	close(stop)
	renewing.Wait()
	if err != nil && errors.Is(work.Err(), context.DeadlineExceeded) {
		err = Fail("timeout", fmt.Errorf("stopped after %s: %w", j.Timeout, err), err.Error(), "minutes", int64(j.Timeout.Minutes()))
	}
	// The result must be stored even while the server shuts down.
	save, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	stopping := err != nil && ctx.Err() != nil
	failures, saveErr := s.finish(save, j, id, message, err, stopping)
	if saveErr != nil {
		slog.ErrorContext(save, "storing a job result", "job", j.Name, "err", saveErr)
	}
	if err != nil && !stopping {
		slog.ErrorContext(save, "job failed", "job", j.Name, "in_a_row", failures, "err", err)
		if s.Failed != nil {
			s.Failed(save, j.Name, failures, err)
		}
	}
}

// protect turns a panic into a failed run, so one bad job cannot stop the server.
func protect(ctx context.Context, j Job) (message string, err error) {
	defer func() {
		if v := recover(); v != nil {
			slog.ErrorContext(ctx, "job panicked", "job", j.Name, "panic", v, "stack", string(debug.Stack()))
			message, err = "", Fail("crashed", fmt.Errorf("panic: %v", v), fmt.Sprint(v))
		}
	}()
	return j.Run(ctx)
}

// renew keeps the lease while the job works. Losing it means another process
// took over, so this run must stop.
func (s *Scheduler) renew(ctx context.Context, cancel context.CancelFunc, stop <-chan struct{}, name string, id int64) {
	lease := cmp(s.Lease, time.Minute)
	tick := time.NewTicker(lease / 3)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		res, err := s.DB.ExecContext(ctx, `UPDATE jobs SET lease_until = ? WHERE name = ? AND EXISTS (SELECT 1 FROM job_runs WHERE id = ? AND status = 'running')`, stamp(s.now().Add(lease)), name, id)
		if err != nil {
			slog.WarnContext(ctx, "renewing a job lease", "job", name, "err", err)
			continue
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			slog.WarnContext(ctx, "job lost its lease", "job", name)
			cancel()
			return
		}
	}
}

// finish stores how a run ended. One cut short by the server stopping has not
// failed: it is due again at once, which means at the next start.
func (s *Scheduler) finish(ctx context.Context, j Job, id int64, message string, failed error, stopping bool) (failures int, err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := s.now()
	status := "ok"
	switch {
	case stopping:
		status, message = "interrupted", Say("server_stopped")
	case failed != nil:
		status, message = "failed", failed.Error()
		if known := (*Problem)(nil); errors.As(failed, &known) {
			message = known.String()
		}
	}
	message = cut(message, maxMessage)
	res, err := tx.ExecContext(ctx, `UPDATE job_runs SET status = ?, message = ?, finished_at = ? WHERE id = ? AND status = 'running'`, status, message, stamp(now), id)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return 0, err // the lease lapsed and another run owns the job now
	}
	var next string
	if err := tx.QueryRowContext(ctx, `SELECT next_run_at FROM jobs WHERE name = ?`, j.Name).Scan(&next); err != nil {
		return 0, err
	}
	// Slots that passed while the job was working are skipped, not queued up.
	if at, err := time.Parse(layout, next); err != nil || !at.After(now) {
		next = stamp(j.When.after(now))
	}
	if stopping {
		next = stamp(now)
	}
	err = tx.QueryRowContext(ctx, `UPDATE jobs SET lease_until = NULL, finished_at = ?1, status = ?2, message = ?3, next_run_at = ?4,
		succeeded_at = CASE ?2 WHEN 'ok' THEN ?1 ELSE succeeded_at END, failures = CASE ?2 WHEN 'ok' THEN 0 WHEN 'failed' THEN failures + 1 ELSE failures END WHERE name = ?5 RETURNING failures`, stamp(now), status, message, next, j.Name).Scan(&failures)
	if err != nil {
		return 0, err
	}
	return failures, tx.Commit()
}

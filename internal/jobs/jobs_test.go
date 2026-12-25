package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"peerloom/internal/db"
)

func open(t *testing.T) *sql.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

// clock is a settable time shared by the scheduler and the test.
type clock struct{ at atomic.Int64 }

func (c *clock) now() time.Time          { return time.UnixMilli(c.at.Load()) }
func (c *clock) set(s string)            { t, _ := time.Parse(time.RFC3339, s); c.at.Store(t.UnixMilli()) }
func (c *clock) advance(d time.Duration) { c.at.Add(d.Milliseconds()) }
func newClock(s string) (c *clock)       { c = &clock{}; c.set(s); return c }
func state(t *testing.T, d *sql.DB, c *clock, name string) State {
	t.Helper()
	all, err := List(context.Background(), d, c.now())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("job %q is not listed in %+v", name, all)
	return State{}
}

func TestSchedule(t *testing.T) {
	at := time.Date(2026, 12, 31, 2, 10, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		s    Schedule
		want string
	}{
		"interval":          {Every(6 * time.Hour), "2026-12-31T08:10:00.000Z"},
		"later today":       {Daily(2, 11), "2026-12-31T02:11:00.000Z"},
		"this very minute":  {Daily(2, 10), "2027-01-01T02:10:00.000Z"},
		"already gone by":   {Daily(0, 5), "2027-01-01T00:05:00.000Z"},
		"never a busy loop": {Every(0), "2026-12-31T02:10:01.000Z"},
		"next round time":   {Clock(15 * time.Minute), "2026-12-31T02:15:00.000Z"},
		"round just now":    {Clock(5 * time.Minute), "2026-12-31T02:15:00.000Z"},
	} {
		if got := stamp(c.s.after(at)); got != c.want {
			t.Errorf("%s: %s want %s", name, got, c.want)
		}
	}
}

// step polls once and waits for whatever it started.
func step(t *testing.T, s *Scheduler) {
	t.Helper()
	if err := s.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.running.Wait()
}

func TestResultsAreStoredAndMissedRunsCaughtUp(t *testing.T) {
	d, c, ctx := open(t), newClock("2026-05-01T10:00:00Z"), context.Background()
	fail, runs, alerts := false, 0, []int{}
	build := func() *Scheduler {
		s := &Scheduler{DB: d, Now: c.now, Failed: func(_ context.Context, _ string, n int, _ error) { alerts = append(alerts, n) }}
		s.Add(Job{Name: "poll", When: Every(time.Hour), Run: func(context.Context) (string, error) {
			runs++
			if fail {
				return "ignored", errors.New("switch sw1 is unreachable")
			}
			return "3 switches polled", nil
		}}, Job{Name: "nightly", When: Daily(2, 0), Run: func(context.Context) (string, error) { return "tidied", nil }})
		if err := s.register(ctx); err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := build()
	step(t, s)
	if got := state(t, d, c, "poll"); got.Status != "ok" || got.Message != "3 switches polled" || got.NextRunAt != "2026-05-01T11:00:00.000Z" || got.SucceededAt == "" || got.EverySeconds != 3600 {
		t.Errorf("after the first run: %+v", got)
	}
	if got := state(t, d, c, "nightly"); got.Status != "" || got.NextRunAt != "2026-05-02T02:00:00.000Z" || got.DailyAt != "02:00" {
		t.Errorf("a daily job waits for its time: %+v", got)
	}
	step(t, s)
	if runs != 1 {
		t.Errorf("ran again before it was due: %d", runs)
	}
	fail = true
	for range 2 {
		c.advance(time.Hour)
		step(t, s)
	}
	if got := state(t, d, c, "poll"); got.Status != "failed" || got.Failures != 2 || !strings.Contains(got.Message, "sw1") || !strings.HasPrefix(got.SucceededAt, "2026-05-01T10") {
		t.Errorf("after two failures: %+v", got)
	}
	if len(alerts) != 2 || alerts[1] != 2 {
		t.Errorf("failure alerts: %v", alerts)
	}
	fail = false
	c.set("2026-05-03T09:00:00Z") // the server was down over two nights
	if got := state(t, d, c, "nightly"); !got.Overdue {
		t.Errorf("a missed job is not reported as overdue: %+v", got)
	}
	step(t, build())
	if got := state(t, d, c, "nightly"); got.Status != "ok" || got.NextRunAt != "2026-05-04T02:00:00.000Z" || got.Overdue {
		t.Errorf("the missed night was not caught up: %+v", got)
	}
	if got := state(t, d, c, "poll"); got.Failures != 0 || got.Status != "ok" {
		t.Errorf("success clears the failure count: %+v", got)
	}
	if h, err := History(ctx, d, "poll", 10); err != nil || len(h) != 4 || h[0].Status != "ok" || h[1].Status != "failed" {
		t.Errorf("history: %+v %v", h, err)
	}
	only := &Scheduler{DB: d, Now: c.now}
	only.Add(Job{Name: "poll", When: Every(time.Minute), Run: func(context.Context) (string, error) { return "", nil }})
	if err := only.register(ctx); err != nil {
		t.Fatal(err)
	}
	if all, _ := List(ctx, d, c.now()); len(all) != 1 || all[0].NextRunAt != stamp(c.now()) {
		t.Errorf("retired jobs go and a new interval counts from now: %+v", all)
	}
}

func TestNoOverlapAcrossSchedulers(t *testing.T) {
	d, c, ctx := open(t), newClock("2026-05-01T10:00:00Z"), context.Background()
	var active, most, runs atomic.Int32
	entered, release := make(chan struct{}, 8), make(chan struct{})
	job := Job{Name: "slow", When: Every(time.Second), Run: func(context.Context) (string, error) {
		if n := active.Add(1); n > most.Load() {
			most.Store(n)
		}
		runs.Add(1)
		entered <- struct{}{}
		<-release
		active.Add(-1)
		return "", nil
	}}
	var all []*Scheduler
	for range 4 {
		s := &Scheduler{DB: d, Now: c.now, Lease: time.Hour}
		s.Add(job)
		if err := s.register(ctx); err != nil {
			t.Fatal(err)
		}
		all = append(all, s)
	}
	var polls sync.WaitGroup
	for _, s := range all {
		polls.Go(func() {
			for range 5 {
				if err := s.poll(ctx); err != nil {
					t.Error(err)
				}
			}
		})
	}
	polls.Wait()
	<-entered
	c.advance(time.Minute) // due many times over, but still running
	for _, s := range all {
		if err := s.poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tx, _ := d.Begin()
	if err := Request(ctx, tx, "slow", 1, c.now()); !errors.Is(err, ErrRunning) {
		t.Errorf("request while running: %v", err)
	}
	if err := Request(ctx, tx, "nope", 1, c.now()); !errors.Is(err, ErrUnknown) {
		t.Errorf("request for an unknown job: %v", err)
	}
	tx.Rollback()
	close(release)
	for _, s := range all {
		s.running.Wait()
	}
	if most.Load() != 1 || runs.Load() != 1 {
		t.Errorf("%d runs, %d at the same time", runs.Load(), most.Load())
	}
	if got := state(t, d, c, "slow"); got.NextRunAt != "2026-05-01T10:01:01.000Z" {
		t.Errorf("missed slots are skipped: %+v", got)
	}
}

func TestCrashPanicTimeoutAndRunNow(t *testing.T) {
	d, c, ctx := open(t), newClock("2026-05-01T10:00:00Z"), context.Background()
	d.Exec(`INSERT INTO users (id,username,email) VALUES (7,'ops','o@example.net')`)
	s := &Scheduler{DB: d, Now: c.now}
	s.Add(Job{Name: "crash", When: Daily(3, 0), Run: func(context.Context) (string, error) { panic("index out of range") }},
		Job{Name: "stuck", When: Daily(3, 0), Timeout: 20 * time.Millisecond, Run: func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }},
		Job{Name: "ok", When: Daily(3, 0), Run: func(context.Context) (string, error) { return strings.Repeat("界", 5000), nil }})
	if err := s.register(ctx); err != nil {
		t.Fatal(err)
	}
	step(t, s)
	if h, _ := History(ctx, d, "ok", 5); len(h) != 0 {
		t.Fatalf("ran without being asked: %+v", h)
	}
	for _, name := range []string{"crash", "stuck", "ok", "ok"} { // asking twice is one run
		tx, err := d.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := Request(ctx, tx, name, 7, c.now()); err != nil {
			t.Fatal(err)
		}
		tx.Commit()
	}
	if got := state(t, d, c, "ok"); !got.Requested {
		t.Errorf("the request is not visible: %+v", got)
	}
	step(t, s)
	step(t, s)
	for name, want := range map[string]Result{"crash": {Code: "crashed", Detail: "index out of range"}, "stuck": {Code: "timeout", Counts: []Count{{"minutes", 0}}, Detail: "context deadline exceeded"}} {
		if got := state(t, d, c, name); got.Status != "failed" || got.Message != "" || got.Result == nil || !reflect.DeepEqual(*got.Result, want) {
			t.Errorf("%s: %+v %+v", name, got, got.Result)
		}
	}
	h, _ := History(ctx, d, "ok", 5)
	if len(h) != 1 || !h[0].Manual || h[0].By != "ops" || len([]rune(h[0].Message)) != maxMessage {
		t.Errorf("run now: %d runs", len(h))
	}
	// A process that dies keeps its lease until it lapses, then the run is
	// recorded as interrupted and the job starts again.
	c.set("2026-05-02T03:00:00Z")
	if _, ok, err := s.claim(ctx, s.jobs[2]); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if got := state(t, d, c, "ok"); !got.Running {
		t.Errorf("a claimed job shows as running: %+v", got)
	}
	c.advance(2 * time.Minute)
	if got := state(t, d, c, "ok"); got.Running || got.Status != "interrupted" {
		t.Errorf("a lapsed run shows as interrupted: %+v", got)
	}
	c.set("2026-05-03T03:00:00Z")
	step(t, s)
	if h, _ = History(ctx, d, "ok", 5); h[0].Status != "ok" || h[1].Status != "interrupted" || h[1].FinishedAt == "" {
		t.Errorf("after the lease lapsed: %v %v", h[0].Status, h[1].Status)
	}
}

func TestRunStopsAndLosesLease(t *testing.T) {
	d := open(t)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	s := &Scheduler{DB: d, Tick: 10 * time.Millisecond, Lease: 60 * time.Millisecond}
	s.Add(Job{Name: "long", When: Every(time.Hour), Run: func(ctx context.Context) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}})
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	<-started
	time.Sleep(150 * time.Millisecond) // longer than the lease: it must be renewed
	if got, _ := List(context.Background(), d, time.Now()); !got[0].Running {
		t.Errorf("the lease was not renewed: %+v", got[0])
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduler did not stop")
	}
	if got, _ := List(context.Background(), d, time.Now()); got[0].Status != "interrupted" || got[0].Running || got[0].Failures != 0 || got[0].NextRunAt > stamp(time.Now()) {
		t.Errorf("a run cut short is no failure and starts again next time: %+v", got[0])
	}
	defer func() {
		if recover() == nil {
			t.Error("two jobs with one name were accepted")
		}
	}()
	s.Add(Job{Name: "long", When: Daily(1, 0), Run: func(context.Context) (string, error) { return "", nil }})
}

// A clock that ran ahead and was put right again must not stop anything until
// that future date comes.
func TestClockThatRanAhead(t *testing.T) {
	d, c := open(t), newClock("2026-05-01T12:00:00Z")
	ran := map[string]int{}
	s := &Scheduler{DB: d, Now: c.now}
	for name, when := range map[string]Schedule{"often": Every(5 * time.Minute), "nightly": Daily(2, 0)} {
		s.Add(Job{Name: name, When: when, Run: func(context.Context) (string, error) { ran[name]++; return "", nil }})
	}
	if err := s.register(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.set("2031-05-01T12:00:00Z")
	step(t, s)
	if ran["often"] != 1 || ran["nightly"] != 1 {
		t.Fatalf("ahead: %v", ran)
	}
	c.set("2026-05-01T12:10:00Z")
	for name := range ran {
		if !state(t, d, c, name).Overdue {
			t.Errorf("%s does not look overdue", name)
		}
	}
	step(t, s)
	if ran["often"] != 2 || ran["nightly"] != 2 {
		t.Errorf("after the correction: %v", ran)
	}
	if next := state(t, d, c, "often").NextRunAt; next != "2026-05-01T12:15:00.000Z" {
		t.Errorf("next run at %s", next)
	}
	step(t, s)
	c.set("2026-05-01T12:09:59Z") // a small correction is nothing unusual
	step(t, s)
	if ran["often"] != 2 || ran["nightly"] != 2 {
		t.Errorf("run without need: %v", ran)
	}

	// The process died while the clock was ahead: its lease ends then too.
	if _, err := d.Exec(`UPDATE jobs SET lease_until = '2031-05-01T12:01:00.000Z', status = 'running' WHERE name = 'often'`); err != nil {
		t.Fatal(err)
	}
	if st := state(t, d, c, "often"); st.Running || st.Status != "interrupted" {
		t.Errorf("a lease from the future: %+v", st)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := Request(t.Context(), tx, "often", 0, c.now()); err != nil && !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Errorf("asking for a run: %v", err)
	}
	tx.Rollback()
	c.set("2026-05-01T12:20:00Z")
	step(t, s)
	if ran["often"] != 3 {
		t.Errorf("the lease blocks the job: %v", ran)
	}
}

// Operators read results in their own language, so what a run did is a code
// with numbers. Raw text of a device and sentences of earlier versions are
// kept apart from it.
func TestResults(t *testing.T) {
	d, c, ctx := open(t), newClock("2026-05-01T10:00:00Z"), context.Background()
	long := strings.Repeat("界", 5000)
	s := &Scheduler{DB: d, Now: c.now}
	for name, run := range map[string]func(context.Context) (string, error){
		"good": func(context.Context) (string, error) {
			return Say("switches_polled", "polled", 3, "failed", int64(1)), nil
		},
		"known": func(context.Context) (string, error) {
			return "ignored", fmt.Errorf("wrapped: %w", Fail("no_switch_answered", errors.New("no switch answered"), long, "asked", 2))
		},
		"other": func(context.Context) (string, error) { return "", errors.New("disk I/O error") },
	} {
		s.Add(Job{Name: name, When: Every(time.Hour), Run: run})
	}
	if err := s.register(ctx); err != nil {
		t.Fatal(err)
	}
	step(t, s)
	if got := state(t, d, c, "good"); got.Result == nil || got.Result.Code != "switches_polled" || !slices.Equal(got.Result.Counts, []Count{{"polled", 3}, {"failed", 1}}) || got.Message != "" {
		t.Errorf("good: %+v %+v", got, got.Result)
	}
	if got := state(t, d, c, "known"); got.Status != "failed" || got.Result == nil || got.Result.Code != "no_switch_answered" || !slices.Equal(got.Result.Counts, []Count{{"asked", 2}}) || len([]rune(got.Result.Detail)) != maxDetail {
		t.Errorf("a long detail must not spoil the code: %+v", got.Result)
	}
	if got := state(t, d, c, "other"); got.Status != "failed" || got.Result != nil || got.Message != "disk I/O error" {
		t.Errorf("an unforeseen error is raw text: %+v", got)
	}
	d.Exec(`UPDATE job_runs SET message = '12 switches polled' WHERE job = 'good'`)
	if h, err := History(ctx, d, "good", 5); err != nil || len(h) != 1 || h[0].Result != nil || h[0].Message != "12 switches polled" {
		t.Errorf("a result of an earlier version: %+v %v", h, err)
	}
	if h, err := History(ctx, d, "known", 5); err != nil || len(h) != 1 || h[0].Result == nil || h[0].Message != "" {
		t.Errorf("history: %+v %v", h, err)
	}
}

// Raw text grows in the stored form: quotes, line breaks and control characters
// are written with several characters. The code has to survive that.
func TestResultFitsWithAnyDetail(t *testing.T) {
	for name, c := range map[string]string{"markup": "<", "quotes": `"`, "lines": "\n", "control characters": "\x01", "other script": "界", "no text at all": "\xff"} {
		p := Fail("vendor_list_unread", errors.New("x"), strings.Repeat(c, 3000), "tried", 7).(*Problem)
		r, raw := read(cut(p.String(), maxMessage))
		if r == nil || r.Code != "vendor_list_unread" || !slices.Equal(r.Counts, []Count{{"tried", 7}}) || len(r.Detail) < 100 || raw != "" {
			t.Errorf("%s: %+v %.60q", name, r, raw)
		}
	}
	if s := Say("a", "b", 1); s != `{"code":"a","counts":[{"name":"b","n":1}]}` {
		t.Errorf("stored as %s", s)
	}
}

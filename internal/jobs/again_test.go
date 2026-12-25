package jobs

import (
	"context"
	"testing"
	"time"
)

// A job that wants to try again sooner gets that, and news that arrive while it
// works lead to another run.
func TestSoonerAndAfter(t *testing.T) {
	d, c, ctx := open(t), newClock("2026-05-01T10:00:00Z"), context.Background()
	runs := 0
	s := &Scheduler{DB: d, Now: c.now}
	s.Add(Job{Name: "sync", When: Every(6 * time.Hour), Run: func(ctx context.Context) (string, error) {
		if runs++; runs == 1 {
			tx, err := d.Begin()
			if err != nil {
				return "", err
			}
			defer tx.Rollback()
			if err := RequestAfter(ctx, tx, "sync", 0, c.now()); err != nil {
				return "", err
			}
			return "", tx.Commit()
		}
		return "", Sooner(ctx, d, "sync", c.now().Add(5*time.Minute))
	}})
	if err := s.register(ctx); err != nil {
		t.Fatal(err)
	}
	step(t, s)
	if got := state(t, d, c, "sync"); runs != 1 || !got.Requested || got.NextRunAt != "2026-05-01T16:00:00.000Z" {
		t.Errorf("asked for while it ran: %d runs, %+v", runs, got)
	}
	step(t, s)
	if got := state(t, d, c, "sync"); runs != 2 || got.Requested || got.NextRunAt != "2026-05-01T10:05:00.000Z" {
		t.Errorf("sooner: %d runs, %+v", runs, got)
	}
	// Never later than planned.
	if err := Sooner(ctx, d, "sync", c.now().Add(time.Hour)); err != nil || state(t, d, c, "sync").NextRunAt != "2026-05-01T10:05:00.000Z" {
		t.Errorf("a run was put off: %v", err)
	}
}

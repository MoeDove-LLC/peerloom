package traffic

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// rollUp makes the longer periods that are over at t from the shorter ones.
// Periods are made again when rows from redo on were written late.
//
// The highest value of a sum is found among its five-minute sums. Adding up
// the highest values of its ports would claim a peak that never was, because
// ports are not busiest at the same moment.
//
// Series made from samples arrive on their own, so they have a progress of their
// own.
func rollUp(ctx context.Context, tx *sql.Tx, t, redo int64, sampled bool) error {
	progress, which := "progress", "NOT IN"
	if sampled {
		progress, which = "flow_progress", "IN"
	}
	for i := 1; i < len(Steps); i++ {
		from, to := Steps[i-1], Steps[i]
		end := closed(t, to.Seconds)
		var until int64
		if err := tx.QueryRowContext(ctx, `SELECT until FROM `+progress+` WHERE seconds = ?`, to.Seconds).Scan(&until); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if until > end {
			until = end - to.Seconds // made while the server's clock was ahead
		}
		// A row belongs to the period that starts just before it.
		if start := closed(redo-1, to.Seconds); start < until {
			until = start
		}
		// Nothing is made again from rows of which some have been deleted. That
		// would happen after the server's clock was far behind for a moment, and
		// leave a part of the day where the whole day was.
		var gone int64
		if err := tx.QueryRowContext(ctx, `SELECT until FROM pruned WHERE seconds = ?`, from.Seconds).Scan(&gone); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if whole := closed(gone+to.Seconds-1, to.Seconds); until < whole && whole < end {
			until = whole
		}
		if until >= end {
			continue
		}
		avg, highest, count := `sum($ * r.samples) * 1.0 / sum(CASE WHEN $ IS NOT NULL THEN r.samples END)`, `max(r.max_$)`, `sum(r.samples)`
		if i == 1 {
			avg, highest, count = `avg($)`, `max($)`, `count(*)`
		}
		// CROSS JOIN keeps SQLite from reading the whole table: it goes from
		// series to series and uses the key.
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO `+to.table+` (subject, time, samples, present, expected, `+strings.Join(rateColumns, ", ")+`, `+each(rateColumns, "max_$")+`)
			SELECT s.id, ((r.time + ?1 - 1) / ?1) * ?1 AS period, `+count+`, sum(r.present), sum(r.expected),
				`+each(rateColumns, `CAST(round(`+avg+`) AS INTEGER)`)+`, `+each(rateColumns, highest)+`
			FROM subjects s CROSS JOIN `+from.table+` r ON r.subject = s.id AND r.time > ?2 AND r.time <= ?3
			WHERE s.kind `+which+` `+flowKinds+` GROUP BY s.id, period`, to.Seconds, until, end); err != nil {
			return fmt.Errorf("periods of %d seconds: %w", to.Seconds, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+progress+` (seconds, until) VALUES (?1, ?2) ON CONFLICT (seconds) DO UPDATE SET until = ?2`, to.Seconds, end); err != nil {
			return err
		}
	}
	return nil
}

// Maintain closes the periods that ended while no switch was read, and deletes
// fine rows that are older than their step is kept. The daily values stay.
func (s *Store) Maintain(ctx context.Context, now time.Time) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	at := closed(now.Unix(), slot)
	for _, sampled := range []bool{false, true} {
		if err := rollUp(ctx, tx, at, at, sampled); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	subjects, err := s.numbers(ctx)
	if err != nil {
		return "", err
	}
	var deleted int64
	for _, step := range Steps {
		if step.Keep == 0 {
			continue
		}
		before, err := s.before(ctx, "pruned", step, now)
		if err != nil {
			return "", err
		}
		// In small portions, so that a reading never waits long.
		for part := range slices.Chunk(subjects, 50) {
			tx, err := s.db.BeginTx(ctx, nil)
			if err != nil {
				return "", err
			}
			for _, id := range part {
				res, err := tx.ExecContext(ctx, `DELETE FROM `+step.table+` WHERE subject = ? AND time <= ?`, id, before)
				if err != nil {
					tx.Rollback()
					return "", err
				}
				n, _ := res.RowsAffected()
				deleted += n
			}
			if err := tx.Commit(); err != nil {
				return "", err
			}
		}
	}
	old, err := s.tidyLatency(ctx, now)
	if err != nil {
		return "", err
	}
	deleted += old
	pairs, err := s.tidyFlows(ctx, now)
	if err != nil {
		return "", err
	}
	deleted += pairs
	size, err := s.Size(ctx)
	return fmt.Sprintf("%d series, %d old rows deleted, %d MB", len(subjects), deleted, (size+500_000)/1_000_000), err
}

// before is up to where the rows of a step go now. A clock that is far ahead for
// a moment must not cost the whole history, so one night takes little more than
// the night before.
func (s *Store) before(ctx context.Context, table string, step Step, now time.Time) (int64, error) {
	old := now.Add(-step.Keep).Unix()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO `+table+` (seconds, until) VALUES (?1, ?2) ON CONFLICT (seconds) DO UPDATE SET until = max(until, min(?2, until + ?3))`, step.Seconds, old, int64(2*day/time.Second)); err != nil {
		return 0, err
	}
	var allowed int64
	err := s.db.QueryRowContext(ctx, `SELECT until FROM `+table+` WHERE seconds = ?`, step.Seconds).Scan(&allowed)
	return min(old, allowed), err
}

// grace is how long the history of a deleted record stays, in case the main
// database is put back from a backup.
const grace = 62 * day

// Forget deletes the series of records that have been gone for two months.
// Their numbers are not given out again, so nobody could ever open them.
func (s *Store) Forget(ctx context.Context, main Queryer, now time.Time) (int, error) {
	living := map[Subject]bool{{Exchange, 1, ""}: true}
	for kind := range records {
		all, err := ResolveAll(ctx, main, kind)
		if err != nil {
			return 0, err
		}
		for _, v := range all {
			living[v] = true
		}
	}
	rs, err := main.QueryContext(ctx, `SELECT link_a_id FROM core_links UNION ALL SELECT link_b_id FROM core_links`)
	if err != nil {
		return 0, err
	}
	defer rs.Close()
	for rs.Next() {
		var link int64
		if err := rs.Scan(&link); err != nil {
			return 0, err
		}
		living[CoreEnd(link)] = true
	}
	if err := rs.Err(); err != nil {
		return 0, err
	}
	// The pairs of a port VLAN or member that is gone belong to the other side
	// too, for as long as the days of port VLANs are kept.
	ends := now.Add(-FlowSteps[3].Keep - grace).Unix()
	rs, err = s.db.QueryContext(ctx, `SELECT s.id, s.kind, s.ref, s.mark FROM subjects s
		WHERE max(coalesce((SELECT max(time) FROM rates_5m WHERE subject = s.id), 0), coalesce((SELECT max(time) FROM rates_1d WHERE subject = s.id), 0)) < iif(s.kind IN ('portvlan-4', 'portvlan-6', 'member-4', 'member-6'), ?, ?)`, ends, now.Add(-grace).Unix())
	if err != nil {
		return 0, err
	}
	defer rs.Close()
	var gone []int64
	for rs.Next() {
		var id int64
		var v Subject
		if err := rs.Scan(&id, &v.Kind, &v.Ref, &v.Mark); err != nil {
			return 0, err
		}
		if !living[v] {
			gone = append(gone, id)
		}
	}
	if err := rs.Err(); err != nil {
		return 0, err
	}
	// Days that came from the older system are in no series.
	gone, err = s.withoutDays(ctx, gone, ends)
	if err != nil {
		return 0, err
	}
	for i, id := range gone {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return i, err
		}
		for _, step := range Steps {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+step.table+` WHERE subject = ?`, id); err != nil {
				tx.Rollback()
				return i, err
			}
		}
		// Day by day, because the key begins with the time.
		for _, side := range []string{"low", "high"} {
			if _, err := tx.ExecContext(ctx, `WITH RECURSIVE d (time) AS (SELECT min(time) FROM flows_members UNION ALL SELECT time + 86400 FROM d WHERE time < (SELECT max(time) FROM flows_members))
				DELETE FROM flows_members WHERE (time, low, high) IN (SELECT f.time, f.low, f.high FROM d CROSS JOIN flows_members f ON f.time = d.time AND f.`+side+` = ?)`, id); err != nil {
				tx.Rollback()
				return i, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM subjects WHERE id = ?`, id); err != nil {
			tx.Rollback()
			return i, err
		}
		if err := tx.Commit(); err != nil {
			return i, err
		}
	}
	addresses, err := s.forgetLatency(ctx, main, now)
	return len(gone) + addresses, err
}

// withoutDays leaves out the members that have days from the older system which
// ended after a moment.
func (s *Store) withoutDays(ctx context.Context, members []int64, after int64) ([]int64, error) {
	if len(members) == 0 {
		return nil, nil
	}
	rs, err := s.db.QueryContext(ctx, `SELECT DISTINCT v.value FROM flow_periods p CROSS JOIN flows_members f ON f.time = p.time AND f.samples_up IS NULL CROSS JOIN json_each(?1) v ON v.value IN (f.low, f.high)
		WHERE p.infrastructure = 0 AND p.time > ?2`, list(members), after)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			return nil, err
		}
		members = slices.DeleteFunc(members, func(x int64) bool { return x == id })
	}
	return members, rs.Err()
}

func (s *Store) numbers(ctx context.Context) ([]int64, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT id FROM subjects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []int64
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rs.Err()
}

// Size is how much of the file is in use, in bytes.
func (s *Store) Size(ctx context.Context) (n int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT (page_count - freelist_count) * page_size FROM pragma_page_count, pragma_freelist_count, pragma_page_size`).Scan(&n)
	return n, err
}

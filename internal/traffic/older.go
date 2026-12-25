package traffic

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// What another program measured before Peerloom did lies in the same tables, so
// that every chart, list and address shows it. Such rows are "expected" to hold
// no port at all: that program did not say how many ports were in a sum. A row
// measured here always expects at least one, which tells the two apart.

// Past is one period of a series that another program measured.
type Past struct {
	End              int64
	Samples          int64 // five-minute periods in it that have a value
	Average, Highest Rates // bytes, packets or frames per second
}

// NoRates is what nothing is known about.
func NoRates() Rates { return unknown() }

// untilOwn is when the first value measured here began.
func untilOwn(ctx context.Context, tx *sql.Tx, id int64) (int64, error) {
	own := int64(math.MaxInt64)
	for _, step := range Steps {
		var first sql.Null[int64]
		if err := tx.QueryRowContext(ctx, `SELECT min(time) FROM `+step.table+` WHERE subject = ? AND expected > 0`, id).Scan(&first); err != nil {
			return 0, err
		}
		// A longer period may have begun before its first value did. It counts
		// only when it is over before the shorter ones begin, which have been
		// deleted for the time before.
		if first.Valid && first.V <= own {
			own = first.V - step.Seconds
		}
	}
	return own, nil
}

// AddPast stores what lies before the first value of a series that was measured
// here, by the length of the periods. A period that has a row keeps it, unless
// more of the period is known now, so the same history can come any number of
// times. It returns how many rows were new and, for a dry run, throws them away
// again.
//
// The last ten minutes are left out: a switch that missed a reading may still
// write them.
func (s *Store) AddPast(ctx context.Context, subject Subject, past map[int64][]Past, now time.Time, dry bool) (added int, err error) {
	added, err = s.addPast(ctx, subject, past, now, dry)
	return added, s.explain(err)
}

func (s *Store) addPast(ctx context.Context, subject Subject, past map[int64][]Past, now time.Time, dry bool) (added int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM subjects WHERE kind = ? AND ref = ? AND mark = ?`, subject.Kind, subject.Ref, subject.Mark).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `INSERT INTO subjects (kind, ref, mark) VALUES (?,?,?) RETURNING id`, subject.Kind, subject.Ref, subject.Mark).Scan(&id)
	}
	if err != nil {
		return 0, err
	}
	own, err := untilOwn(ctx, tx, id)
	if err != nil {
		return 0, err
	}
	last := min(own, closed(now.Unix(), slot)-2*slot)
	for i, step := range Steps {
		columns, highest, conflict := strings.Join(rateColumns, ", "), i > 0, "DO NOTHING"
		if highest {
			columns = "samples, " + columns + ", " + each(rateColumns, "max_$")
			// A period in which an earlier copy of the files ended becomes whole.
			conflict = `(subject, time) DO UPDATE SET samples = excluded.samples, ` + each(rateColumns, "$ = excluded.$, max_$ = excluded.max_$") + ` WHERE expected = 0 AND excluded.samples > samples`
		}
		insert, err := tx.PrepareContext(ctx, `INSERT INTO `+step.table+` (subject, time, present, expected, `+columns+`) VALUES (?,?,0,0`+strings.Repeat(",?", strings.Count(columns, ",")+1)+`) ON CONFLICT `+conflict)
		if err != nil {
			return 0, err
		}
		defer insert.Close()
		for _, p := range past[step.Seconds] {
			if p.End%step.Seconds != 0 {
				return 0, fmt.Errorf("traffic: %d is not the end of a period of %d seconds", p.End, step.Seconds)
			}
			if p.End > last || step.Keep > 0 && p.End <= now.Add(-step.Keep).Unix() {
				continue
			}
			row := []any{id, p.End}
			if highest {
				row = append(row, p.Samples)
			}
			row = append(row, p.Average.stored()...)
			if highest {
				row = append(row, p.Highest.stored()...)
			}
			res, err := insert.ExecContext(ctx, row...)
			if err != nil {
				return 0, err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return 0, err
			}
			added += int(n)
		}
		if highest && own < math.MaxInt64 {
			n, err := remake(ctx, tx, id, Steps[i-1], step, closed(own, step.Seconds)+step.Seconds)
			if err != nil {
				return 0, err
			}
			added += n
		}
		// Before the first reading nobody has said yet up to where the longer
		// periods are complete, and the first one would make them all again, from
		// shorter ones that do not go back as far.
		if highest {
			if _, err := tx.ExecContext(ctx, `INSERT INTO `+progressOf(subject.Kind)+` (seconds, until) VALUES (?,?) ON CONFLICT DO NOTHING`, step.Seconds, closed(closed(now.Unix(), slot)-2*slot, step.Seconds)); err != nil {
				return 0, err
			}
		}
	}
	if dry || added == 0 {
		return added, nil
	}
	return added, tx.Commit()
}

// remake makes the period again in which Peerloom began. If it was over before the
// history came, it holds only what was measured here. The rows inside it stay for
// longer than it takes anybody to import; where they are gone, there are fewer
// samples than before, and it stays as it is.
func remake(ctx context.Context, tx *sql.Tx, id int64, from, to Step, end int64) (int, error) {
	samples, highest := "samples", "max_$"
	if from.Seconds == slot {
		samples, highest = "1", "$"
	}
	res, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO `+to.table+` (subject, time, samples, present, expected, `+strings.Join(rateColumns, ", ")+`, `+each(rateColumns, "max_$")+`)
		SELECT ?1, ?2, sum(`+samples+`), sum(present), sum(expected), `+each(rateColumns, `CAST(round(sum($ * `+samples+`) * 1.0 / sum(CASE WHEN $ IS NOT NULL THEN `+samples+` END)) AS INTEGER)`)+`, `+each(rateColumns, `max(`+highest+`)`)+`
		FROM `+from.table+` WHERE subject = ?1 AND time > ?2 - ?3 AND time <= ?2
		HAVING sum(`+samples+`) > (SELECT samples FROM `+to.table+` WHERE subject = ?1 AND time = ?2)`, id, end, to.Seconds)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// stored are the rates as the file holds them.
func (r Rates) stored() []any {
	out := make([]any, len(r))
	for i, v := range r {
		if v *= Category(i / 2).scale(); v < 1<<62 { // false for NaN
			out[i] = int64(math.Round(v))
		}
	}
	return out
}

// Coarser makes the periods of a window longer until they go back as far as the
// series does. Another program kept its short periods for a shorter time than
// Peerloom keeps its own.
func (s *Store) Coarser(ctx context.Context, subject Subject, w Window) (Window, error) {
	id, err := s.find(ctx, subject)
	if err != nil || id == 0 {
		return w, err
	}
	for i, step := range Steps[:len(Steps)-1] {
		if step.Seconds < w.Step {
			continue
		}
		var first sql.Null[int64]
		if err := s.db.QueryRowContext(ctx, `SELECT min(time) - ? FROM `+step.table+` WHERE subject = ?`, step.Seconds, id).Scan(&first); err != nil {
			return w, err
		}
		if first.Valid && first.V <= w.From {
			return w, nil
		}
		older := false
		for _, next := range Steps[i+1:] {
			// All of the window when nothing shorter is in it, otherwise what was
			// over when that began.
			to := w.To + next.Seconds - 1
			if first.Valid && first.V < w.To {
				to = first.V
			}
			if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+next.table+` WHERE subject = ? AND time > ? AND time <= ? AND expected = 0)`, id, w.From, to).Scan(&older); err != nil {
				return w, err
			}
			if older {
				break
			}
		}
		if !older {
			return w, nil
		}
		w.Step = Steps[i+1].Seconds
	}
	return w, nil
}

// PastSeries says how many series have a history from another program, and when
// the oldest of it began.
func (s *Store) PastSeries(ctx context.Context) (series int, since int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(min(first), 0) FROM (SELECT (SELECT iif(expected = 0, time - 86400, NULL) FROM rates_1d WHERE subject = s.id ORDER BY time LIMIT 1) AS first FROM subjects s) WHERE first IS NOT NULL`).Scan(&series, &since)
	return series, since, err
}

// OpenBeside opens the file for a command that runs beside the server. Unlike Open, it
// leaves a damaged file where it is: the server may be using it.
func OpenBeside(ctx context.Context, path string) (*Store, error) {
	s, err := open(ctx, path)
	if damaged(err) {
		return nil, fmt.Errorf("the traffic history is damaged. Restart the server, which puts the file aside and begins a new one, and try again: %w", err)
	}
	return s, err
}

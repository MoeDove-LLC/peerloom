package traffic

import (
	"context"
	"database/sql"
	"fmt"
)

// FlowDay is what one member received from and sent to another one on a day, as
// the older system wrote it down. Highest values are bytes per second.
type FlowDay struct {
	End           int64   // of the UTC day
	Of, With      Subject // members, of one IP version
	In, Out       int64   // bytes
	MaxIn, MaxOut int64
}

// FlowImport fills the days between members with those of the older system. All of
// them arrive together with Commit, or none.
type FlowImport struct {
	tx     *sql.Tx
	number map[Subject]int64
	days   map[int64]bool
	insert *sql.Stmt
}

func (s *Store) ImportDays(ctx context.Context) (*FlowImport, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// The older system had a row for each side. They say the same, unless one of
	// them was read too early.
	insert, err := tx.PrepareContext(ctx, `INSERT INTO flows_members (time, low, high, private, bytes_up, bytes_down, max_bytes_up, max_bytes_down) VALUES (?,?,?,0,?,?,?,?)
		ON CONFLICT DO UPDATE SET bytes_up = max(bytes_up, excluded.bytes_up), bytes_down = max(bytes_down, excluded.bytes_down), max_bytes_up = max(max_bytes_up, excluded.max_bytes_up), max_bytes_down = max(max_bytes_down, excluded.max_bytes_down)`)
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return &FlowImport{tx, map[Subject]int64{}, map[int64]bool{}, insert}, nil
}

func (f *FlowImport) Add(ctx context.Context, d FlowDay) error {
	if d.End <= 0 || d.End%FlowDays.Seconds != 0 || d.Of == d.With {
		return fmt.Errorf("traffic: %+v is no day between two members", d)
	}
	for _, s := range []Subject{d.Of, d.With} {
		if f.number[s] == 0 {
			n, err := ids(ctx, f.tx, map[Subject]bool{s: true})
			if err != nil {
				return err
			}
			f.number[s] = n[s]
		}
	}
	low, high, up, down, maxUp, maxDown := f.number[d.Of], f.number[d.With], d.Out, d.In, d.MaxOut, d.MaxIn
	if low > high {
		low, high, up, down, maxUp, maxDown = high, low, down, up, maxDown, maxUp
	}
	if !f.days[d.End] {
		if _, err := f.tx.ExecContext(ctx, `INSERT INTO flow_periods (infrastructure, time, seconds, present, expected) VALUES (0,?,?,1,1) ON CONFLICT DO NOTHING`, d.End, FlowDays.Seconds); err != nil {
			return err
		}
		f.days[d.End] = true
	}
	_, err := f.insert.ExecContext(ctx, d.End, low, high, up, down, maxUp*slot, maxDown*slot)
	return err
}

func (f *FlowImport) Commit() error { return f.tx.Commit() }

// Rollback does nothing after a Commit.
func (f *FlowImport) Rollback() { _ = f.tx.Rollback() }

// ImportedTotals adds up what each member exchanged with all others on the days
// that came from the older system and are not in the series of the member: that
// one is there only when the files of the older collector came over as well.
func (s *Store) ImportedTotals(ctx context.Context, w Window) (map[Subject]int64, error) {
	const alone = ` AND NOT EXISTS (SELECT 1 FROM rates_1d d WHERE d.time = p.time AND d.subject = `
	rs, err := s.db.QueryContext(ctx, `SELECT m.kind, m.ref, m.mark, sum(x.bytes) FROM (
			SELECT f.low AS id, f.bytes_up + f.bytes_down AS bytes FROM flow_periods p CROSS JOIN flows_members f ON f.time = p.time WHERE p.infrastructure = 0 AND p.time > ?1 AND p.time <= ?2 AND f.samples_up IS NULL`+alone+`f.low)
			UNION ALL SELECT f.high, f.bytes_up + f.bytes_down FROM flow_periods p CROSS JOIN flows_members f ON f.time = p.time WHERE p.infrastructure = 0 AND p.time > ?1 AND p.time <= ?2 AND f.samples_up IS NULL`+alone+`f.high)) x
		JOIN subjects m ON m.id = x.id GROUP BY m.id`, w.From, w.To)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[Subject]int64{}
	for rs.Next() {
		var m Subject
		var bytes int64
		if err := rs.Scan(&m.Kind, &m.Ref, &m.Mark, &bytes); err != nil {
			return nil, err
		}
		out[m] = bytes
	}
	return out, rs.Err()
}

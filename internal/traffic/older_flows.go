package traffic

import (
	"context"
	"time"
)

// progressOf names the table that says up to where longer periods are complete.
func progressOf(k Kind) string {
	if k.sampled() {
		return "flow_progress"
	}
	return "progress"
}

// PastPair is what two members exchanged on a day, as the older collector counted
// it. Amounts are bytes and packets from the first to the second and back;
// packets are -1 where nobody counted them. The busiest are those of five minutes.
type PastPair struct {
	End                  int64 // of the UTC day
	Private              bool
	Bytes, Packets       [2]int64
	TopBytes, TopPackets [2]int64
}

// AddPastPairs stores the days between two members, both in the same IP version,
// that were over when the first own samples arrived. A day that has a row keeps
// it. Like AddPast it returns how many were new.
func (s *Store) AddPastPairs(ctx context.Context, a, b Subject, days []PastPair, now time.Time, dry bool) (added int, err error) {
	added, err = s.addPastPairs(ctx, a, b, days, now, dry)
	return added, s.explain(err)
}

func (s *Store) addPastPairs(ctx context.Context, a, b Subject, days []PastPair, now time.Time, dry bool) (added int, err error) {
	last := closed(now.Unix(), FlowDays.Seconds)
	first, _, err := s.FlowSpan(ctx, false)
	if err != nil {
		return 0, err
	}
	if first != 0 {
		last = min(last, first-slot)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	number, err := ids(ctx, tx, map[Subject]bool{a: true, b: true})
	if err != nil {
		return 0, err
	}
	low, high, up, down := number[a], number[b], 0, 1
	if low > high {
		low, high, up, down = high, low, 1, 0
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO flows_members (time, low, high, private, bytes_up, bytes_down, packets_up, packets_down, max_bytes_up, max_bytes_down, max_packets_up, max_packets_down) VALUES (?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer insert.Close()
	// Infrastructure 0 stands for all in days that came from the older system.
	measured, err := tx.PrepareContext(ctx, `INSERT INTO flow_periods (infrastructure, time, seconds, present, expected) VALUES (0,?,?,1,1) ON CONFLICT DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer measured.Close()
	for _, d := range days {
		if d.End > last || d.Bytes[0]+d.Bytes[1] <= 0 {
			continue
		}
		row := []any{d.End, low, high, d.Private, d.Bytes[up], d.Bytes[down], nil, nil, d.TopBytes[up], d.TopBytes[down], nil, nil}
		if d.Packets[0] >= 0 && d.Packets[1] >= 0 {
			row[6], row[7], row[10], row[11] = d.Packets[up], d.Packets[down], d.TopPackets[up], d.TopPackets[down]
		}
		res, err := insert.ExecContext(ctx, row...)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		added++
		if _, err := measured.ExecContext(ctx, d.End, FlowDays.Seconds); err != nil {
			return 0, err
		}
	}
	if dry || added == 0 {
		return added, nil
	}
	return added, tx.Commit()
}

// PastFamilies is the end of the newest day in a series by IP version, or 0. Days
// between two members have none: they came without the files of the collector.
func (s *Store) PastFamilies(ctx context.Context) (last int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT coalesce(max((SELECT max(time) FROM rates_1d WHERE subject = s.id)), 0) FROM subjects s WHERE s.kind IN `+flowKinds).Scan(&last)
	return last, err
}

// SumPast adds up the port VLANs of a member. They need not have been busiest at
// the same moment, so the highest value of a longer period is one that certainly
// occurred: that of a single VLAN, or the average of all together.
func SumPast(parts []map[int64][]Past) map[int64][]Past {
	out := map[int64][]Past{}
	for _, step := range Steps {
		at := map[int64]*Past{}
		for _, part := range parts {
			for _, p := range part[step.Seconds] {
				q := at[p.End]
				if q == nil {
					at[p.End] = &p
					continue
				}
				q.Samples, q.Average = max(q.Samples, p.Samples), q.Average.plus(p.Average)
				for i, v := range p.Highest {
					q.Highest[i] = higher(higher(q.Highest[i], v), q.Average[i])
				}
			}
		}
		for _, p := range at {
			out[step.Seconds] = append(out[step.Seconds], *p)
		}
	}
	return out
}

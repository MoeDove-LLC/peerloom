package traffic

import (
	"context"
	"fmt"
	"math"
	"os"
	"slices"
)

// Existing opens a history that is there already, for commands on the server's
// shell. Unlike Open it never puts a damaged file aside: the server may have it
// open. While nothing was measured yet, the error is fs.ErrNotExist.
func Existing(ctx context.Context, path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path + found); err == nil {
		return nil, fmt.Errorf("traffic database: %w", errDamaged)
	}
	return open(ctx, path)
}

// All reads every series of a kind in one go, for a page with a small chart of
// each. A point covers width seconds, a multiple of the step, so that they all
// have the same moments. A period nobody measured is missing.
func (s *Store) All(ctx context.Context, kind Kind, c Category, w Window, width int64) (map[Subject][]Point, error) {
	until, err := s.until(ctx, kind, w.Step)
	if err != nil {
		return nil, err
	}
	out := map[Subject][]Point{}
	seconds := map[Subject][2]int64{} // with a value, in and out, of the last point
	add := func(step, from, to int64) error {
		if from >= to {
			return nil
		}
		in, o, maxIn, maxOut, samples := columns(c, step)
		rs, err := s.db.QueryContext(ctx, `SELECT s.ref, s.mark, min(((r.time + ?1 - 1) / ?1) * ?1, ?2) AS period, sum(`+samples+`), sum(r.present), sum(r.expected), coalesce(sum(`+in+` * `+samples+`), 0), coalesce(sum(`+o+` * `+samples+`), 0),
				coalesce(sum(CASE WHEN `+in+` IS NOT NULL THEN `+samples+` END), 0), coalesce(sum(CASE WHEN `+o+` IS NOT NULL THEN `+samples+` END), 0), coalesce(max(`+maxIn+`), -1), coalesce(max(`+maxOut+`), -1)
			FROM subjects s CROSS JOIN `+table(step)+` r ON r.subject = s.id AND r.time > ?3 AND r.time <= ?4 WHERE s.kind = ?5 GROUP BY s.id, period ORDER BY s.id, period`, width, w.To, from, to, kind)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			subject, p := Subject{Kind: kind}, Point{}
			var samples, present, expected int64
			var sum, highest [2]float64
			var with [2]int64
			if err := rs.Scan(&subject.Ref, &subject.Mark, &p.Time, &samples, &present, &expected, &sum[0], &sum[1], &with[0], &with[1], &highest[0], &highest[1]); err != nil {
				return err
			}
			p.Seconds, p.Whole = samples*slot, 1
			if present < expected {
				p.Whole = float64(present) / float64(expected)
			}
			for i, side := range []struct{ mean, top *float64 }{{&p.In, &p.MaxIn}, {&p.Out, &p.MaxOut}} {
				*side.mean, *side.top = math.NaN(), math.NaN()
				if with[i] > 0 {
					*side.mean, *side.top = sum[i]*c.unit()/float64(with[i]), highest[i]*c.unit()
				}
			}
			list := out[subject]
			if n := len(list) - 1; n >= 0 && list[n].Time == p.Time {
				// The point that is still growing has a finished part and a fresh one.
				old, had := &list[n], seconds[subject]
				p.In, p.Out = joined(old.In, had[0], p.In, with[0]), joined(old.Out, had[1], p.Out, with[1])
				p.MaxIn, p.MaxOut = higher(old.MaxIn, p.MaxIn), higher(old.MaxOut, p.MaxOut)
				p.Whole = (old.Whole*float64(old.Seconds) + p.Whole*float64(p.Seconds)) / float64(old.Seconds+p.Seconds)
				p.Seconds += old.Seconds
				*old = p
				continue
			}
			out[subject] = append(list, p)
			seconds[subject] = with
		}
		return rs.Err()
	}
	if err := add(w.Step, w.From, min(w.To, until)); err != nil {
		return nil, err
	}
	if until < w.To {
		err = add(slot, max(w.From, until), w.To)
	}
	return out, err
}

// joined is the average of two parts by their length.
func joined(a float64, forA int64, b float64, forB int64) float64 {
	switch {
	case forA == 0 || math.IsNaN(a):
		return b
	case forB == 0 || math.IsNaN(b):
		return a
	}
	return (a*float64(forA) + b*float64(forB)) / float64(forA+forB)
}

// Moments lists the ends of the points that All makes, oldest first.
func Moments(w Window, width int64) (out []int64) {
	for t := closed(w.From, width) + width; t < w.To; t += width {
		out = append(out, t)
	}
	return slices.Clip(append(out, w.To))
}

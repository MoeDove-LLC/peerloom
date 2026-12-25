package traffic

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// FlowView says which traffic between ports is meant: whose, over which VLANs
// and in which IP version.
type FlowView struct {
	Member  int64
	Partner int64          // 0 for everybody
	Family  int            // 4, 6 or 0 for both
	VLANs   map[int64]bool // nil for all
	// Open is for others: only PublicVLANs count. One whose record is gone is
	// not among them, because nobody knows any more whether it was private.
	Open        bool
	PublicVLANs map[int64]bool
	Port        int64 // one port VLAN of the member, with Other for that of the partner
	Other       int64
}

func (v FlowView) sees(vlan int64) bool {
	return (v.VLANs == nil || v.VLANs[vlan]) && (!v.Open || v.PublicVLANs[vlan])
}

// FlowStepFor chooses the resolution for a view. Days between members reach
// back for good, but know no VLANs; only is set when nothing else is left.
func FlowStepFor(from, to int64, points int, now time.Time) (step int64, members bool) {
	for _, s := range FlowSteps {
		if (to-from)/s.Seconds <= int64(points) && from >= now.Add(-s.Keep).Unix() {
			return s.Seconds, false
		}
	}
	return FlowDays.Seconds, true
}

func flowTable(step int64, members bool) string {
	if members {
		return FlowDays.table
	}
	for _, s := range FlowSteps {
		if s.Seconds == step {
			return s.table
		}
	}
	panic(fmt.Sprintf("traffic: no flows of %d seconds", step))
}

// FlowAmount is what went between two ends. In came from the partner, Out went
// to it. Both are bytes, packets or samples.
type FlowAmount struct{ In, Out int64 }

// FlowPartner is one member that exchanged traffic, in one IP version.
type FlowPartner struct {
	Member                  int64
	Family                  int
	Bytes, Packets, Samples FlowAmount
}

// periods lists the ends of all periods of a window, for a JOIN: the time comes
// first in the keys of the tables, so each period is looked up by itself.
const periods = `WITH RECURSIVE t (time) AS (SELECT ?1 UNION ALL SELECT time + ?2 FROM t WHERE time + ?2 <= ?3)`

func (w Window) periods() (first, step, last int64) {
	return closed(w.From, w.Step) + w.Step, w.Step, closed(w.To+w.Step-1, w.Step)
}

// pieces are a window in the longest periods that fit, see longest.
func (w Window) pieces() []Window {
	first, step, last := w.periods()
	at := slices.IndexFunc(FlowSteps, func(s Step) bool { return s.Seconds == step })
	return longest(FlowSteps[at:], first-step, last, func(Step) int64 { return last })
}

// sides are the series numbers of the member and of everybody else in a view.
func (s *Store) sides(ctx context.Context, v FlowView, members bool) (own, others []int64, who map[int64]flowEnd, err error) {
	own, others = []int64{}, []int64{}
	if members {
		who = map[int64]flowEnd{}
		rs, err := s.db.QueryContext(ctx, `SELECT id, kind, ref, mark FROM subjects WHERE kind IN ('member-4', 'member-6')`)
		if err != nil {
			return nil, nil, nil, err
		}
		defer rs.Close()
		for rs.Next() {
			var e flowEnd
			if err := rs.Scan(&e.id, &e.Kind, &e.Ref, &e.Mark); err != nil {
				return nil, nil, nil, err
			}
			e.member = e.Ref
			who[e.id] = e
		}
		if err := rs.Err(); err != nil {
			return nil, nil, nil, err
		}
	} else if who, err = s.flowEnds(ctx); err != nil {
		return nil, nil, nil, err
	}
	for id, e := range who {
		if v.Family != 0 && e.Kind.family() != v.Family || !members && !v.sees(e.vlan) {
			continue
		}
		switch e.member {
		case v.Member:
			if members || v.Port == 0 || e.Ref == v.Port {
				own = append(own, id)
			}
		case v.Partner:
			if members || v.Other == 0 || e.Ref == v.Other {
				others = append(others, id)
			}
		}
	}
	return own, others, who, nil
}

// FlowPorts lists the series of the port VLANs in a view with the member each
// belongs to, also of those that are gone. Without a member it lists all.
func (s *Store) FlowPorts(ctx context.Context, v FlowView) (map[Subject]int64, error) {
	ends, err := s.flowEnds(ctx)
	if err != nil {
		return nil, err
	}
	out := map[Subject]int64{}
	for _, e := range ends {
		if (v.Member == 0 || e.member == v.Member) && (v.Family == 0 || e.Kind.family() == v.Family) && v.sees(e.vlan) {
			out[e.Subject] = e.member
		}
	}
	return out, nil
}

func list(ids []int64) string {
	b, _ := json.Marshal(ids)
	return string(b)
}

// Partners adds up what a member exchanged with everybody else. members takes
// the days that are kept for good instead of the rows of port VLANs.
func (s *Store) Partners(ctx context.Context, v FlowView, w Window, members bool) ([]FlowPartner, error) {
	own, _, who, err := s.sides(ctx, v, members)
	if err != nil || len(own) == 0 {
		return []FlowPartner{}, err
	}
	sums := map[[2]int64]*FlowPartner{}
	parts := []Window{w}
	if !members {
		parts = w.pieces()
	}
	for _, part := range parts {
		if err := s.partners(ctx, v, part, members, own, who, sums); err != nil {
			return nil, err
		}
	}
	out := make([]FlowPartner, 0, len(sums))
	for _, x := range sums {
		out = append(out, *x)
	}
	return out, nil
}

func (s *Store) partners(ctx context.Context, v FlowView, w Window, members bool, own []int64, who map[int64]flowEnd, sums map[[2]int64]*FlowPartner) error {
	table, private := flowTable(w.Step, members), ""
	if members && v.Open {
		private = ` AND f.private = 0`
	}
	first, step, last := w.periods()
	// The member is the lower end of some pairs and the higher one of others.
	for i, q := range []string{
		`SELECT f.high, sum(bytes_down), sum(bytes_up), coalesce(sum(packets_down), 0), coalesce(sum(packets_up), 0), coalesce(sum(samples_down), 0), coalesce(sum(samples_up), 0)
			FROM t CROSS JOIN ` + table + ` f ON f.time = t.time AND f.low IN (SELECT value FROM json_each(?4))` + private + ` GROUP BY f.high`,
		`SELECT f.low, sum(bytes_up), sum(bytes_down), coalesce(sum(packets_up), 0), coalesce(sum(packets_down), 0), coalesce(sum(samples_up), 0), coalesce(sum(samples_down), 0)
			FROM t CROSS JOIN ` + table + ` f INDEXED BY ` + table + `_high ON f.time = t.time AND f.high IN (SELECT value FROM json_each(?4))` + private + ` GROUP BY f.low`,
	} {
		rs, err := s.db.QueryContext(ctx, periods+q, first, step, last, list(own))
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var id int64
			var p FlowPartner
			if err := rs.Scan(&id, &p.Bytes.In, &p.Bytes.Out, &p.Packets.In, &p.Packets.Out, &p.Samples.In, &p.Samples.Out); err != nil {
				return err
			}
			e := who[id]
			if e.member == 0 || e.member == v.Member {
				continue // from one of its ports to another
			}
			k := [2]int64{e.member, int64(e.Kind.family())}
			x := sums[k]
			if x == nil {
				x = &FlowPartner{Member: e.member, Family: e.Kind.family()}
				sums[k] = x
			}
			for _, a := range [][2]*FlowAmount{{&x.Bytes, &p.Bytes}, {&x.Packets, &p.Packets}, {&x.Samples, &p.Samples}} {
				a[0].In, a[0].Out = a[0].In+a[1].In, a[0].Out+a[1].Out
			}
		}
		if err := rs.Err(); err != nil {
			return fmt.Errorf("side %d: %w", i, err)
		}
	}
	return nil
}

// flowInfrastructures lists those in flow_periods without reading all its rows.
const flowInfrastructures = `i (id) AS (SELECT min(infrastructure) FROM flow_periods UNION ALL SELECT (SELECT min(infrastructure) FROM flow_periods WHERE infrastructure > id) FROM i WHERE id IS NOT NULL)`

// flowMeasured says for how much of each period samples arrived, and from which
// share of the switches. infrastructures is empty for all of them; the best
// one counts, because a member can be on several.
//
// members asks about the days between members, some of which may come from the
// older system.
func (s *Store) flowMeasured(ctx context.Context, infrastructures []int64, w Window, members bool) (map[int64]Point, error) {
	// These rows are there for good.
	rs, err := s.db.QueryContext(ctx, `WITH RECURSIVE `+flowInfrastructures+` SELECT (p.time + ?1 - 1) / ?1 * ?1 AS period, max(p.time), sum(p.seconds), sum(p.present), sum(p.expected), i.id = 0 FROM i CROSS JOIN flow_periods p ON p.infrastructure = i.id AND p.time > ?2 AND p.time <= ?3
		WHERE iif(i.id = 0, ?5, ?4 = '[]' OR i.id IN (SELECT value FROM json_each(?4))) GROUP BY i.id, period`,
		w.Step, closed(w.From, w.Step), closed(w.To+w.Step-1, w.Step), list(append([]int64{}, infrastructures...)), members)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[int64]Point{}
	for rs.Next() {
		var period, newest, seconds int64
		var present, expected float64
		var older bool // days that an import brought
		if err := rs.Scan(&period, &newest, &seconds, &present, &expected, &older); err != nil {
			return nil, err
		}
		whole := 1.0
		if present < expected {
			whole = present / expected
		}
		if p, ok := out[period]; !ok || seconds > p.Seconds || seconds == p.Seconds && whole > p.Whole {
			p = Point{Time: period, Seconds: min(seconds, w.Step), Whole: whole, Older: older}
			if period > w.To { // going on; it reaches to the newest five minutes
				p.Time = newest
			}
			out[period] = p
		}
	}
	return out, rs.Err()
}

// Pair is the traffic between a member and a partner over time: In came from
// the partner, Out went to it. Periods without samples from any switch are
// missing. Samples counts those behind it, 0 for days whose number is not known.
//
// Several IP versions or VLANs are kept apart, so the busiest five minutes of
// their sum are not known for longer periods. What is given then is the highest
// value that certainly occurred, and sure is false.
func (s *Store) Pair(ctx context.Context, v FlowView, infrastructures []int64, c Category, w Window, members bool) (points []Point, samples FlowAmount, sure bool, err error) {
	points, sure = []Point{}, true
	// Nobody counted the packets of the days that came from the older system.
	measured, err := s.flowMeasured(ctx, infrastructures, w, members && c != Packets)
	if err != nil || len(measured) == 0 {
		return points, samples, sure, err
	}
	own, others, who, err := s.sides(ctx, v, members)
	if err != nil {
		return nil, samples, false, err
	}
	// Before both had a port there was nothing to see, which is not the same as
	// no traffic.
	born := int64(0)
	for _, side := range [][]int64{own, others} {
		first := int64(math.MaxInt64)
		for _, id := range side {
			first = min(first, who[id].born)
		}
		born = max(born, first)
	}
	name := "bytes"
	if c == Packets {
		name = "packets"
	}
	top := "max_" + name
	if w.Step == slot {
		top = name
	}
	table, private := flowTable(w.Step, members), ""
	if members && v.Open {
		private = ` AND f.private = 0`
	}
	first, step, last := w.periods()
	type sum struct{ in, out, topIn, topOut, parts float64 }
	sums := map[int64]*sum{}
	for _, q := range []struct {
		in, out   string
		low, high []int64
	}{{"down", "up", own, others}, {"up", "down", others, own}} {
		if len(q.low) == 0 || len(q.high) == 0 {
			continue
		}
		rs, err := s.db.QueryContext(ctx, periods+`SELECT t.time, count(*), coalesce(sum(`+name+`_`+q.in+`), 0), coalesce(sum(`+name+`_`+q.out+`), 0), coalesce(max(`+top+`_`+q.in+`), 0), coalesce(max(`+top+`_`+q.out+`), 0), coalesce(sum(samples_`+q.in+`), 0), coalesce(sum(samples_`+q.out+`), 0)
			FROM t CROSS JOIN `+table+` f ON f.time = t.time AND f.low IN (SELECT value FROM json_each(?4)) AND f.high IN (SELECT value FROM json_each(?5))`+private+` GROUP BY t.time`, first, step, last, list(q.low), list(q.high))
		if err != nil {
			return nil, samples, false, err
		}
		defer rs.Close()
		for rs.Next() {
			var at int64
			var x sum
			var n FlowAmount
			if err := rs.Scan(&at, &x.parts, &x.in, &x.out, &x.topIn, &x.topOut, &n.In, &n.Out); err != nil {
				return nil, samples, false, err
			}
			if sums[at] == nil {
				sums[at] = &sum{}
			}
			y := sums[at]
			y.in, y.out, y.parts, y.topIn, y.topOut = y.in+x.in, y.out+x.out, y.parts+x.parts, max(y.topIn, x.topIn), max(y.topOut, x.topOut)
			samples.In, samples.Out = samples.In+n.In, samples.Out+n.Out
		}
		if err := rs.Err(); err != nil {
			return nil, samples, false, err
		}
	}
	unit := 1.0
	if c == Bits {
		unit = 8
	}
	for at, p := range measured {
		if at <= born && sums[at] == nil && len(own) > 0 && len(others) > 0 {
			continue
		}
		if x := sums[at]; x != nil && p.Seconds > 0 {
			p.In, p.Out = x.in*unit/float64(p.Seconds), x.out*unit/float64(p.Seconds)
			if w.Step == slot {
				p.MaxIn, p.MaxOut = p.In, p.Out
			} else {
				sure = sure && x.parts == 1
				p.MaxIn, p.MaxOut = max(p.In, x.topIn*unit/slot), max(p.Out, x.topOut*unit/slot)
			}
		}
		points = append(points, p)
	}
	slices.SortFunc(points, func(a, b Point) int { return int(a.Time - b.Time) })
	return points, samples, sure, nil
}

// Join adds up several series, such as the VLANs of a port or both IP versions.
// As with Pair, the highest value of a longer step is one that certainly
// occurred, and sure is false when there may have been a higher one.
func Join(step int64, all ...[]Point) (out []Point, sure bool) {
	out, sure = []Point{}, true
	at := map[int64]int{}
	for _, points := range all {
		for _, p := range points {
			i, ok := at[p.Time]
			if !ok {
				at[p.Time] = len(out)
				out = append(out, p)
				continue
			}
			q := &out[i]
			q.In, q.Out = q.In+p.In, q.Out+p.Out
			if step == slot {
				q.MaxIn, q.MaxOut = q.In, q.Out
			} else {
				sure = false
				q.MaxIn, q.MaxOut = math.Max(q.In, math.Max(q.MaxIn, p.MaxIn)), math.Max(q.Out, math.Max(q.MaxOut, p.MaxOut))
			}
			q.Seconds, q.Whole = max(q.Seconds, p.Seconds), min(q.Whole, p.Whole)
		}
	}
	slices.SortFunc(out, func(a, b Point) int { return int(a.Time - b.Time) })
	return out, sure
}

// FlowFirst is the beginning of the first day on which a member exchanged
// traffic with another one, or 0.
func (s *Store) FlowFirst(ctx context.Context, member int64) (first int64, err error) {
	own, _, _, err := s.sides(ctx, FlowView{Member: member}, true)
	if err != nil || len(own) == 0 {
		return 0, err
	}
	for _, side := range []string{"low", "high"} {
		var t int64
		err := s.db.QueryRowContext(ctx, `WITH RECURSIVE t (time) AS (SELECT min(time) FROM flows_members UNION ALL SELECT time + 86400 FROM t WHERE time < (SELECT max(time) FROM flows_members))
			SELECT f.time FROM t CROSS JOIN flows_members f ON f.time = t.time AND f.`+side+` IN (SELECT value FROM json_each(?)) LIMIT 1`, list(own)).Scan(&t)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if t != 0 && (first == 0 || t-FlowDays.Seconds < first) {
			first = t - FlowDays.Seconds
		}
	}
	return first, nil
}

// FlowMeasured is for how much of a window samples arrived, in seconds.
func (s *Store) FlowMeasured(ctx context.Context, w Window, members bool) (seconds int64, err error) {
	all, err := s.flowMeasured(ctx, nil, w, members)
	for _, p := range all {
		seconds += p.Seconds
	}
	return seconds, err
}

// FlowRate is how many frames a sample stands for on average on the switches of
// an infrastructure, 0 when unknown. A switch that samples more counts for more.
func (s *Store) FlowRate(ctx context.Context, infrastructure int64) (rate float64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT coalesce(sum(a.rate * n.samples) * 1.0 / sum(n.samples), avg(a.rate), 0) FROM flow_agents a
		LEFT JOIN (SELECT agent, sum(samples) AS samples FROM flow_counts GROUP BY agent) n ON n.agent = a.agent WHERE a.rate > 0 AND a.infrastructure = ?`, infrastructure).Scan(&rate)
	return rate, err
}

// FlowVLANs are those over which two members exchanged traffic, by number.
func (s *Store) FlowVLANs(ctx context.Context, a, b int64) ([]int64, error) {
	ends, err := s.flowEnds(ctx)
	if err != nil {
		return nil, err
	}
	had, out := map[[2]int64]bool{}, []int64{}
	for _, e := range ends {
		had[[2]int64{e.member, e.vlan}] = true
	}
	for k := range had {
		if k[0] == a && had[[2]int64{b, k[1]}] {
			out = append(out, k[1])
		}
	}
	slices.Sort(out)
	return out, nil
}

// FlowSpan is the end of the first and last period with samples, or 0. Days of
// the older system count for the first one only when imported is set.
func (s *Store) FlowSpan(ctx context.Context, imported bool) (first, last int64, err error) {
	rs, err := s.db.QueryContext(ctx, `WITH RECURSIVE `+flowInfrastructures+` SELECT (SELECT min(time) FROM flow_periods WHERE infrastructure = i.id), (SELECT max(time) FROM flow_periods WHERE infrastructure = i.id) FROM i WHERE i.id > 0 OR i.id = 0 AND ?`, imported)
	if err != nil {
		return 0, 0, err
	}
	defer rs.Close()
	for rs.Next() {
		var a, b sql.NullInt64
		if err := rs.Scan(&a, &b); err != nil {
			return 0, 0, err
		}
		if a.Valid && (first == 0 || a.Int64 < first) {
			first = a.Int64
		}
		last = max(last, b.Int64)
	}
	return first, last, rs.Err()
}

// tidyFlows deletes what has been kept for long enough. Every period is a
// transaction of its own, so that others can write in between.
func (s *Store) tidyFlows(ctx context.Context, now time.Time) (deleted int64, err error) {
	for _, step := range FlowSteps {
		before, err := s.before(ctx, "flow_pruned", step, now)
		if err != nil {
			return deleted, err
		}
		for {
			res, err := s.db.ExecContext(ctx, `DELETE FROM `+step.table+` WHERE time = (SELECT min(time) FROM `+step.table+`) AND time <= ?`, before)
			if err != nil {
				return deleted, err
			}
			n, _ := res.RowsAffected()
			if deleted += n; n == 0 {
				break
			}
		}
	}
	old := now.Add(-2 * day).Unix()
	for _, q := range []string{`DELETE FROM flow_counts WHERE time <= ?`, `DELETE FROM flow_portions WHERE time <= ?`, `DELETE FROM flow_strangers WHERE day <= ?`} {
		if _, err := s.db.ExecContext(ctx, q, old); err != nil {
			return deleted, err
		}
	}
	// Addresses and collectors that fell silent long ago say nothing any more.
	for _, table := range []string{"flow_agents", "flow_collectors"} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE last_at < ?`, now.Add(-grace).Unix()); err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

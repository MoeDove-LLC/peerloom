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

// Point is one period of a series in the units people use: bits, packets or
// frames per second. In is what the switch received. NaN is unknown.
type Point struct {
	Time          int64 // end of the period
	In, Out       float64
	MaxIn, MaxOut float64 // highest five minutes inside
	Seconds       int64   // measured time; less than the step where readings are missing
	Whole         float64 // share of the ports that were measured, 1 for all
	Older         bool    // measured by another program, see older.go
}

// Window is a stretch of time to read, and the resolution to read it in.
type Window struct {
	From, To int64 // periods that end after From and not after To
	Step     int64
}

// StepFor chooses the finest step that needs no more than the given number of
// points and still has rows as old as from.
func StepFor(from, to int64, points int, now time.Time) int64 {
	for _, s := range Steps {
		if (to-from)/s.Seconds <= int64(points) && (s.Keep == 0 || from >= now.Add(-s.Keep).Unix()) {
			return s.Seconds
		}
	}
	return Steps[len(Steps)-1].Seconds
}

func table(step int64) string {
	for _, s := range Steps {
		if s.Seconds == step {
			return s.table
		}
	}
	panic(fmt.Sprintf("traffic: no step of %d seconds", step))
}

// columns names the four values of a category in one of the tables.
func columns(c Category, step int64) (in, out, maxIn, maxOut, samples string) {
	in, out = rateColumns[2*int(c)], rateColumns[2*int(c)+1]
	if step == slot {
		return in, out, in, out, "1"
	}
	return in, out, "max_" + in, "max_" + out, "samples"
}

// unit is what a stored value is multiplied with.
func (c Category) unit() float64 {
	if c == Bits {
		return 8
	}
	return 1 / c.scale()
}

// find returns the number of a series, or 0 when nothing was ever measured.
func (s *Store) find(ctx context.Context, subject Subject) (id int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT id FROM subjects WHERE kind = ? AND ref = ? AND mark = ?`, subject.Kind, subject.Ref, subject.Mark).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// until is the end of the last finished period of a step, for series of a kind.
func (s *Store) until(ctx context.Context, kind Kind, step int64) (t int64, err error) {
	if step == slot {
		return math.MaxInt64, nil
	}
	progress := "progress"
	if kind.sampled() {
		progress = "flow_progress"
	}
	err = s.db.QueryRowContext(ctx, `SELECT until FROM `+progress+` WHERE seconds = ?`, step).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return t, err
}

// Read returns a series, oldest period first. A period nobody measured is
// missing. The period going on now is made from the five-minute rows, so a
// long view is as recent as a short one.
func (s *Store) Read(ctx context.Context, subject Subject, c Category, w Window) ([]Point, error) {
	id, err := s.find(ctx, subject)
	if err != nil || id == 0 {
		return []Point{}, err
	}
	until, err := s.until(ctx, subject.Kind, w.Step)
	if err != nil {
		return nil, err
	}
	in, out, maxIn, maxOut, samples := columns(c, w.Step)
	points, err := s.points(ctx, c, []Point{}, `SELECT time, `+samples+`, present, expected, `+in+`, `+out+`, `+maxIn+`, `+maxOut+` FROM `+table(w.Step)+`
		WHERE subject = ? AND time > ? AND time <= ? ORDER BY time`, id, w.From, min(w.To, until))
	if err != nil || until >= w.To {
		return points, err
	}
	return s.points(ctx, c, points, `SELECT max(time), count(*), sum(present), sum(expected), avg(`+in+`), avg(`+out+`), max(`+in+`), max(`+out+`) FROM rates_5m
		WHERE subject = ? AND time > ? AND time <= ? GROUP BY (time + ?4 - 1) / ?4 ORDER BY 1`, id, max(w.From, until), w.To, w.Step)
}

func (s *Store) points(ctx context.Context, c Category, into []Point, query string, args ...any) ([]Point, error) {
	rs, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var p Point
		var samples, present, expected int64
		var v [4]sql.NullFloat64
		if err := rs.Scan(&p.Time, &samples, &present, &expected, &v[0], &v[1], &v[2], &v[3]); err != nil {
			return nil, err
		}
		for i, to := range []*float64{&p.In, &p.Out, &p.MaxIn, &p.MaxOut} {
			*to = value(v[i]) * c.unit()
		}
		p.Seconds, p.Whole, p.Older = samples*slot, 1, expected == 0
		if present < expected {
			p.Whole = float64(present) / float64(expected)
		}
		into = append(into, p)
	}
	return into, rs.Err()
}

func value(v sql.NullFloat64) float64 {
	if !v.Valid {
		return math.NaN()
	}
	return v.Float64
}

// Stats sums up a series. Totals are bits, packets or frames; they hold what
// was measured and make no guess for the gaps.
type Stats struct {
	CurrentIn, CurrentOut float64
	AverageIn, AverageOut float64
	MaxIn, MaxOut         float64
	MaxInAt, MaxOutAt     int64
	TotalIn, TotalOut     float64
	Last                  int64 // end of the newest period
	Seconds               int64 // measured time
}

// Summarise returns nil when there is nothing to sum up.
func Summarise(points []Point) *Stats {
	if len(points) == 0 {
		return nil
	}
	last := points[len(points)-1]
	st := &Stats{CurrentIn: last.In, CurrentOut: last.Out, Last: last.Time}
	side := func(get func(Point) (avg, high float64)) (average, highest, total float64, at int64) {
		seconds := 0.0
		highest = math.NaN()
		for _, p := range points {
			avg, high := get(p)
			if !math.IsNaN(avg) {
				total += avg * float64(p.Seconds)
				seconds += float64(p.Seconds)
			}
			if !math.IsNaN(high) && !(high <= highest) {
				highest, at = high, p.Time
			}
		}
		return total / seconds, highest, total, at // no measured second gives NaN
	}
	for _, p := range points {
		st.Seconds += p.Seconds
	}
	st.AverageIn, st.MaxIn, st.TotalIn, st.MaxInAt = side(func(p Point) (float64, float64) { return p.In, p.MaxIn })
	st.AverageOut, st.MaxOut, st.TotalOut, st.MaxOutAt = side(func(p Point) (float64, float64) { return p.Out, p.MaxOut })
	return st
}

// Percentile returns the value that is not exceeded for the given percentage
// of the time, and the step it was found in. It uses five-minute values, as
// invoices do, for as long as they are kept, and otherwise the averages shown.
// read brings the values, and has five-minute ones for as long as fine says.
func Percentile(read func(Window) ([]Point, error), fine time.Duration, w Window, shown []Point, percent float64, now time.Time) (in, out float64, step int64, err error) {
	step = w.Step
	if step != slot && w.From >= now.Add(-fine).Unix() {
		fine, err := read(Window{w.From, w.To, slot})
		if err != nil {
			return 0, 0, 0, err
		}
		if reaches(fine, shown) {
			shown, step = fine, slot
		}
	}
	return percentile(shown, percent, func(p Point) float64 { return p.In }), percentile(shown, percent, func(p Point) float64 { return p.Out }), step, nil
}

// reaches is false when the five-minute values cover less of the time than those
// shown, because another program had kept them for a shorter time.
func reaches(fine, shown []Point) bool {
	return len(shown) == 0 || !shown[0].Older || len(fine) > 0 && fine[0].Time-slot <= shown[0].Time
}

func percentile(points []Point, percent float64, get func(Point) float64) float64 {
	var v []float64
	for _, p := range points {
		if x := get(p); !math.IsNaN(x) {
			v = append(v, x)
		}
	}
	if len(v) == 0 {
		return math.NaN()
	}
	slices.Sort(v)
	return v[max(int(math.Ceil(percent/100*float64(len(v))))-1, 0)]
}

// First is when the oldest value of a series was taken, or 0 when there is none.
func (s *Store) First(ctx context.Context, subject Subject) (t int64, err error) {
	id, err := s.find(ctx, subject)
	if err != nil || id == 0 {
		return 0, err
	}
	for i := len(Steps) - 1; i >= 0 && t == 0; i-- {
		if err := s.db.QueryRowContext(ctx, `SELECT coalesce(min(time), 0) FROM `+Steps[i].table+` WHERE subject = ?`, id).Scan(&t); err != nil {
			return 0, err
		}
		if t != 0 {
			t -= Steps[i].Seconds // rows carry the end of their period
		}
	}
	return t, nil
}

// Last is the end of the newest period of a series, or 0. Rows from the future
// were written while the server's clock was ahead and do not count.
func (s *Store) Last(ctx context.Context, subject Subject, now time.Time) (t int64, err error) {
	id, err := s.find(ctx, subject)
	if err != nil || id == 0 {
		return 0, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT max(coalesce((SELECT max(time) FROM rates_5m WHERE subject = ?1 AND time <= ?2), 0), coalesce((SELECT max(time) FROM rates_1d WHERE subject = ?1 AND time <= ?2), 0))`, id, now.Unix()).Scan(&t)
	return t, err
}

// longest cuts the time between two round moments of the first step into the
// longest periods that fit. Every step holds the same amounts, so the sum of a
// month is that of its days and of a few hours at both ends, and there is a tenth
// of the rows to read. until says how far a longer step is complete.
func longest(steps []Step, from, to int64, until func(Step) int64) (out []Window) {
	if len(steps) > 1 {
		next := steps[1].Seconds
		if a, b := closed(from+next-1, next), closed(min(to, until(steps[1])), next); a < b {
			out = append(longest(steps[:1], from, a, until), longest(steps[1:], a, b, until)...)
			from = b
		}
	}
	if from < to {
		out = append(out, Window{from, to, steps[0].Seconds})
	}
	return out
}

// Compare sums up every series of a kind in one go, for lists. CurrentIn and
// CurrentOut stay unknown, and so do the moments of the highest values. What
// was never counted is unknown as well.
func (s *Store) Compare(ctx context.Context, kind Kind, c Category, w Window) (map[Subject]*Stats, error) {
	until, err := s.until(ctx, kind, w.Step)
	if err != nil {
		return nil, err
	}
	out := map[Subject]*Stats{}
	counted := map[Subject][2]int64{} // seconds with a value, in and out
	add := func(step, from, to int64) error {
		in, o, maxIn, maxOut, samples := columns(c, step)
		rs, err := s.db.QueryContext(ctx, `SELECT s.ref, s.mark, sum(`+samples+`), max(r.time), sum(`+in+` * `+samples+`), sum(`+o+` * `+samples+`), max(`+maxIn+`), max(`+maxOut+`),
				coalesce(sum(CASE WHEN `+in+` IS NOT NULL THEN `+samples+` END), 0), coalesce(sum(CASE WHEN `+o+` IS NOT NULL THEN `+samples+` END), 0)
			FROM subjects s CROSS JOIN `+table(step)+` r ON r.subject = s.id AND r.time > ? AND r.time <= ? WHERE s.kind = ? GROUP BY s.id`, from, to, kind)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			subject := Subject{Kind: kind}
			var samples, last int64
			var v [4]sql.NullFloat64
			var with [2]int64
			if err := rs.Scan(&subject.Ref, &subject.Mark, &samples, &last, &v[0], &v[1], &v[2], &v[3], &with[0], &with[1]); err != nil {
				return err
			}
			st := out[subject]
			if st == nil {
				nan := math.NaN()
				st = &Stats{CurrentIn: nan, CurrentOut: nan, AverageIn: nan, AverageOut: nan, TotalIn: nan, TotalOut: nan, MaxIn: nan, MaxOut: nan}
				out[subject] = st
			}
			st.Seconds, st.Last = st.Seconds+samples*slot, max(st.Last, last)
			n := counted[subject]
			for i, side := range []struct{ total, average *float64 }{{&st.TotalIn, &st.AverageIn}, {&st.TotalOut, &st.AverageOut}} {
				if v[i].Valid {
					n[i] += with[i] * slot
					*side.total = known(*side.total) + v[i].Float64*c.unit()*slot
					*side.average = *side.total / float64(n[i])
				}
			}
			counted[subject] = n
			st.MaxIn, st.MaxOut = higher(st.MaxIn, value(v[2])*c.unit()), higher(st.MaxOut, value(v[3])*c.unit())
		}
		return rs.Err()
	}
	at, done := slices.IndexFunc(Steps, func(s Step) bool { return s.Seconds == w.Step }), map[Step]int64{}
	for _, step := range Steps[1:] {
		if done[step], err = s.until(ctx, kind, step.Seconds); err != nil {
			return nil, err
		}
	}
	complete := func(s Step) int64 { return done[s] }
	parts := longest(Steps[at:], closed(w.From, w.Step), closed(min(w.To, until), w.Step), complete)
	if until < w.To { // the period going on now, as in Read
		parts = append(parts, longest(Steps, closed(max(w.From, until), slot), closed(w.To, slot), complete)...)
	}
	for _, x := range parts {
		if err := add(x.Step, x.From, x.To); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func known(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return v
}

func higher(a, b float64) float64 {
	if math.IsNaN(a) || b > a {
		return b
	}
	return a
}

// Current is the newest five minutes of every series of a kind, no older than
// the given time before now.
func (s *Store) Current(ctx context.Context, kind Kind, c Category, now time.Time, old time.Duration) (map[Subject]Point, error) {
	in, o, _, _, _ := columns(c, slot)
	rs, err := s.db.QueryContext(ctx, `SELECT s.ref, s.mark, r.time, r.`+in+`, r.`+o+` FROM subjects s CROSS JOIN rates_5m r ON r.subject = s.id AND r.time = (SELECT max(time) FROM rates_5m WHERE subject = s.id AND time <= ?1)
		WHERE s.kind = ?2 AND r.time > ?3`, now.Unix(), kind, now.Add(-old).Unix())
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[Subject]Point{}
	for rs.Next() {
		subject, p := Subject{Kind: kind}, Point{Seconds: slot, Whole: 1}
		var a, b sql.NullFloat64
		if err := rs.Scan(&subject.Ref, &subject.Mark, &p.Time, &a, &b); err != nil {
			return nil, err
		}
		p.In, p.Out = value(a)*c.unit(), value(b)*c.unit()
		p.MaxIn, p.MaxOut = p.In, p.Out
		out[subject] = p
	}
	return out, rs.Err()
}

// Days lists the finished days that have values for the exchange, by their
// end, newest first.
func (s *Store) Days(ctx context.Context, limit int, now time.Time) ([]int64, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT time FROM rates_1d WHERE subject = (SELECT id FROM subjects WHERE kind = 'exchange') AND time <= ? ORDER BY time DESC LIMIT ?`, now.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []int64{}
	for rs.Next() {
		var t int64
		if err := rs.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rs.Err()
}

// Health is how reading one switch goes.
type Health struct {
	SwitchID int64
	Slot     int64 // end of the last period with values, 0 for none
	Tried    int64
	Took     time.Duration
	Failures int
	Error    string // code, see snmp.Error; also "credential"
	Ports    int
	Silent   map[string]int // ports without a value last time, by reason
}

func (s *Store) Health(ctx context.Context) (map[int64]Health, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT switch_id, slot, tried_at, took_ms, failures, error, ports, silent FROM agents`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[int64]Health{}
	for rs.Next() {
		var h Health
		var took int64
		var silent string
		if err := rs.Scan(&h.SwitchID, &h.Slot, &h.Tried, &took, &h.Failures, &h.Error, &h.Ports, &silent); err != nil {
			return nil, err
		}
		h.Took = time.Duration(took) * time.Millisecond
		if err := json.Unmarshal([]byte(silent), &h.Silent); err != nil {
			return nil, err
		}
		out[h.SwitchID] = h
	}
	return out, rs.Err()
}

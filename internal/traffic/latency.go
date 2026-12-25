package traffic

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Latency lives beside the rates, in the same steps, but in tables of its own:
// it belongs to addresses, comes from another machine and has other values.

// Address names one series of latency. Mark says whose address it was, so that
// the next holder of a port does not see what others had there.
type Address struct {
	PortVLAN int64
	Family   int
	Mark     string
}

// AddressMark is that as SQL, for queries that call the VLAN of a port pv and the
// port p.
const AddressMark = `p.member_id || ' ' || p.created_at || ' ' || pv.vlan_id`

// Marks names the present holder of every VLAN of a port.
func Marks(ctx context.Context, main Queryer) (map[int64]string, error) {
	rs, err := main.QueryContext(ctx, `SELECT pv.id, `+AddressMark+` FROM port_vlans pv JOIN ports p ON p.id = pv.port_id`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[int64]string{}
	for rs.Next() {
		var id int64
		var mark string
		if err := rs.Scan(&id, &mark); err != nil {
			return nil, err
		}
		out[id] = mark
	}
	return out, rs.Err()
}

// Answers is how an address answered in one period. Times are microseconds and
// NaN when nothing came back.
type Answers struct {
	Time              int64 // end of the period
	Rounds            int64 // five-minute rounds inside
	Sent, Received    int64
	Low, Median, High float64
}

// Lost is the share of requests without an answer.
func (a Answers) Lost() float64 { return 1 - float64(a.Received)/float64(a.Sent) }

// Probe is a machine that measures, and how its last round went.
type Probe struct {
	Source, Host, Username       string
	FirstAt, LastAt, Time        int64
	Targets, Answered, Elsewhere int64
	Ignored                      int64
}

func latencyTable(s Step) string { return strings.Replace(s.table, "rates", "latency", 1) }

// AddLatency stores one round of a probe and brings the longer periods it lies
// in up to date. The first report for a period stays: it may come again because
// its answer got lost, or from a second machine in the same network.
func (s *Store) AddLatency(ctx context.Context, at int64, probe Probe, results map[Address]Answers) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	known, err := addresses(ctx, tx)
	if err != nil {
		return err
	}
	var fresh []int64
	for a, r := range results {
		id := known[a]
		if id == 0 {
			if err := tx.QueryRowContext(ctx, `INSERT INTO latency_series (port_vlan, family, mark) VALUES (?,?,?) RETURNING id`, a.PortVLAN, a.Family, a.Mark).Scan(&id); err != nil {
				return err
			}
		}
		done, err := tx.ExecContext(ctx, `INSERT INTO latency_5m (series, time, rounds, sent, received, low, median, high) VALUES (?,?,1,?,?,?,?,?) ON CONFLICT DO NOTHING`,
			id, at, r.Sent, r.Received, micros(r.Low), micros(r.Median), micros(r.High))
		if err != nil {
			return err
		}
		if n, _ := done.RowsAffected(); n > 0 {
			fresh = append(fresh, id)
		}
	}
	list, err := json.Marshal(fresh)
	if err != nil {
		return err
	}
	for i := 1; i < len(Steps) && len(fresh) > 0; i++ {
		from, to := Steps[i-1], Steps[i]
		end := (at + to.Seconds - 1) / to.Seconds * to.Seconds
		// A period is never made again from fewer rows than it holds: the finer
		// ones may be deleted already when a clock was wrong for a moment.
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+latencyTable(to)+` (series, time, rounds, sent, received, low, median, high)
			SELECT s.id, ?1, sum(r.rounds), sum(r.sent), sum(r.received), min(r.low), CAST(round(sum(r.median * r.received) * 1.0 / sum(r.received)) AS INTEGER), max(r.high)
			FROM latency_series s CROSS JOIN `+latencyTable(from)+` r ON r.series = s.id AND r.time > ?1 - ?2 AND r.time <= ?1
			WHERE s.id IN (SELECT value FROM json_each(?3)) GROUP BY s.id
			ON CONFLICT DO UPDATE SET rounds = excluded.rounds, sent = excluded.sent, received = excluded.received, low = excluded.low, median = excluded.median, high = excluded.high
			WHERE excluded.rounds >= rounds`, end, to.Seconds, string(list)); err != nil {
			return fmt.Errorf("latency over %d seconds: %w", to.Seconds, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO latency_probes (source, host, username, first_at, last_at, time, targets, answered, elsewhere, ignored) VALUES (?1,?2,?3,?4,?4,?5,?6,?7,?8,?9)
		ON CONFLICT (source) DO UPDATE SET host = ?2, username = ?3, last_at = ?4, time = max(time, ?5), targets = ?6, answered = ?7, elsewhere = ?8, ignored = ?9`,
		probe.Source, probe.Host, probe.Username, probe.LastAt, at, probe.Targets, probe.Answered, probe.Elsewhere, probe.Ignored); err != nil {
		return err
	}
	return s.explain(tx.Commit())
}

func addresses(ctx context.Context, q Queryer) (map[Address]int64, error) {
	rs, err := q.QueryContext(ctx, `SELECT id, port_vlan, family, mark FROM latency_series`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[Address]int64{}
	for rs.Next() {
		var id int64
		var a Address
		if err := rs.Scan(&id, &a.PortVLAN, &a.Family, &a.Mark); err != nil {
			return nil, err
		}
		out[a] = id
	}
	return out, rs.Err()
}

func micros(v float64) any {
	if math.IsNaN(v) {
		return nil
	}
	return int64(math.Round(v))
}

const answers = `r.time, r.rounds, r.sent, r.received, r.low, r.median, r.high`

func (a *Answers) scan(rs *sql.Rows, before ...any) error {
	var v [3]sql.NullFloat64
	if err := rs.Scan(append(before, &a.Time, &a.Rounds, &a.Sent, &a.Received, &v[0], &v[1], &v[2])...); err != nil {
		return err
	}
	a.Low, a.Median, a.High = value(v[0]), value(v[1]), value(v[2])
	return nil
}

// ReadLatency returns a series, oldest period first. The period that is going
// on is there as far as it has come, and ends at the end of the window.
func (s *Store) ReadLatency(ctx context.Context, a Address, w Window) ([]Answers, error) {
	i := slices.IndexFunc(Steps, func(x Step) bool { return x.Seconds == w.Step })
	if i < 0 {
		return nil, fmt.Errorf("traffic: no step of %d seconds", w.Step)
	}
	rs, err := s.db.QueryContext(ctx, `SELECT `+answers+` FROM latency_series s JOIN `+latencyTable(Steps[i])+` r ON r.series = s.id
		WHERE s.port_vlan = ? AND s.family = ? AND s.mark = ? AND r.time > ? AND r.time < ? ORDER BY r.time`, a.PortVLAN, a.Family, a.Mark, w.From, w.To+w.Step)
	if err != nil {
		return nil, s.explain(err)
	}
	defer rs.Close()
	out := []Answers{}
	for rs.Next() {
		var x Answers
		if err := x.scan(rs); err != nil {
			return nil, err
		}
		x.Time = min(x.Time, w.To)
		out = append(out, x)
	}
	return out, s.explain(rs.Err())
}

// LatestLatency is the newest five-minute row of every series.
func (s *Store) LatestLatency(ctx context.Context) (map[Address]Answers, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT s.port_vlan, s.family, s.mark, `+answers+` FROM latency_series s
		CROSS JOIN latency_5m r ON r.series = s.id AND r.time = (SELECT max(time) FROM latency_5m WHERE series = s.id)`)
	if err != nil {
		return nil, s.explain(err)
	}
	defer rs.Close()
	out := map[Address]Answers{}
	for rs.Next() {
		var a Address
		var x Answers
		if err := x.scan(rs, &a.PortVLAN, &a.Family, &a.Mark); err != nil {
			return nil, err
		}
		out[a] = x
	}
	return out, s.explain(rs.Err())
}

// LastLatency is the end of the newest period of a series, or 0.
func (s *Store) LastLatency(ctx context.Context, a Address) (t int64, err error) {
	// Longer periods end in the future while they are going on.
	err = s.db.QueryRowContext(ctx, `SELECT coalesce(max(coalesce((SELECT max(time) FROM latency_5m WHERE series = s.id), (SELECT max(time) FROM latency_1d WHERE series = s.id))), 0)
		FROM latency_series s WHERE port_vlan = ? AND family = ? AND mark = ?`, a.PortVLAN, a.Family, a.Mark).Scan(&t)
	return t, s.explain(err)
}

// FirstLatency is when the first day began in which an address of a member was
// measured, or 0. Marks begin with the number of the member.
func (s *Store) FirstLatency(ctx context.Context, member int64) (t int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT coalesce(min((SELECT min(time) FROM latency_1d WHERE series = s.id)) - 86400, 0) FROM latency_series s WHERE mark LIKE ? || ' %'`, member).Scan(&t)
	return t, s.explain(err)
}

// Probes lists the machines that measure, the one heard of last first.
func (s *Store) Probes(ctx context.Context) ([]Probe, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT source, host, username, first_at, last_at, time, targets, answered, elsewhere, ignored FROM latency_probes ORDER BY last_at DESC, source`)
	if err != nil {
		return nil, s.explain(err)
	}
	defer rs.Close()
	out := []Probe{}
	for rs.Next() {
		var p Probe
		if err := rs.Scan(&p.Source, &p.Host, &p.Username, &p.FirstAt, &p.LastAt, &p.Time, &p.Targets, &p.Answered, &p.Elsewhere, &p.Ignored); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rs.Err()
}

// tidyLatency deletes the rows of the finer steps that are older than they are
// kept, up to the times that Maintain has noted for them.
func (s *Store) tidyLatency(ctx context.Context, now time.Time) (deleted int64, err error) {
	var last int64
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM latency_series`).Scan(&last); err != nil {
		return 0, err
	}
	for _, step := range Steps {
		if step.Keep == 0 {
			continue
		}
		for from := int64(0); from < last; from += 200 { // in small portions, see Maintain
			done, err := s.db.ExecContext(ctx, `DELETE FROM `+latencyTable(step)+` WHERE (series, time) IN (SELECT r.series, r.time FROM latency_series s CROSS JOIN `+latencyTable(step)+` r ON r.series = s.id AND r.time <= min(?3, (SELECT until FROM pruned WHERE seconds = ?1))
				WHERE s.id > ?2 AND s.id <= ?2 + 200)`, step.Seconds, from, now.Add(-step.Keep).Unix())
			if err != nil {
				return deleted, err
			}
			n, _ := done.RowsAffected()
			deleted += n
		}
	}
	return deleted, nil
}

// forgetLatency deletes the series of addresses that belong to nobody any more,
// after the same time as Forget, and probes that have been silent for as long.
func (s *Store) forgetLatency(ctx context.Context, main Queryer, now time.Time) (int, error) {
	marks, err := Marks(ctx, main)
	if err != nil {
		return 0, err
	}
	before := now.Add(-grace).Unix()
	rs, err := s.db.QueryContext(ctx, `SELECT id, port_vlan, mark FROM latency_series s WHERE NOT EXISTS (SELECT 1 FROM latency_1d WHERE series = s.id AND time > ?)`, before)
	if err != nil {
		return 0, err
	}
	defer rs.Close()
	var gone []int64
	for rs.Next() {
		var id, port int64
		var mark string
		if err := rs.Scan(&id, &port, &mark); err != nil {
			return 0, err
		}
		if marks[port] != mark {
			gone = append(gone, id)
		}
	}
	if err := rs.Err(); err != nil {
		return 0, err
	}
	for i, id := range gone {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return i, err
		}
		for _, step := range Steps {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+latencyTable(step)+` WHERE series = ?`, id); err != nil {
				tx.Rollback()
				return i, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM latency_series WHERE id = ?`, id); err != nil {
			tx.Rollback()
			return i, err
		}
		if err := tx.Commit(); err != nil {
			return i, err
		}
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM latency_probes WHERE last_at < ?`, before)
	return len(gone), err
}

// Together sums up periods as if they were one. The median is the one that half
// of the answers were faster than, as far as the medians of the periods tell.
func Together(list []Answers) Answers {
	nan := math.NaN()
	out := Answers{Low: nan, Median: nan, High: nan}
	for _, x := range list {
		out.Time = max(out.Time, x.Time)
		out.Rounds, out.Sent, out.Received = out.Rounds+x.Rounds, out.Sent+x.Sent, out.Received+x.Received
		if x.Received > 0 {
			out.Low, out.High = -higher(-out.Low, -x.Low), higher(out.High, x.High)
		}
	}
	seen := int64(0)
	for _, x := range slices.SortedFunc(slices.Values(list), func(a, b Answers) int { return cmp.Compare(a.Median, b.Median) }) { // NaN comes first
		if seen += x.Received; x.Received > 0 && 2*seen >= out.Received {
			out.Median = x.Median
			break
		}
	}
	return out
}

package traffic

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Flows are the traffic between ports, estimated from the frames that switches
// sample. A collector sends them in portions (AddFlows). Each portion brings the
// rows of its period up to date in every resolution at once, so nothing has to
// be rolled up later and a write stays short. The series of single ports, VLANs
// and members are made from these rows when a period is over (SumFlows).

// FlowSteps are the resolutions that are kept between port VLANs, FlowDays that
// between members. Pairs are many, so they stay for a shorter time than series.
var (
	FlowSteps = []Step{
		{slot, 2 * day, "flows_5m"},
		{1800, 15 * day, "flows_30m"},
		{7200, 62 * day, "flows_2h"},
		{86400, 400 * day, "flows_1d"},
	}
	FlowDays = Step{86400, 0, "flows_members"}
)

// flowKinds are the kinds of series made from samples, as SQL.
const flowKinds = `('portvlan-4', 'portvlan-6', 'vlan-4', 'vlan-6', 'member-4', 'member-6')`

func (k Kind) sampled() bool {
	return strings.HasSuffix(string(k), "-4") || strings.HasSuffix(string(k), "-6")
}

// InFamily is the kind of series that holds only IPv4 or IPv6 of the same thing.
func (k Kind) InFamily(family int) Kind { return Kind(fmt.Sprintf("%s-%d", k, family)) }

func (k Kind) family() int { return int(k[len(k)-1] - '0') }

// PortVLAN stands for one VLAN of a port. All its series are by IP version.
const PortVLAN Kind = "portvlan"

// FlowAgent is a switch that sent samples, by the address it uses.
type FlowAgent struct {
	Address        string
	Switch         int64 // 0 when no switch has this address
	Infrastructure int64
	Rate           int64 // frames that one sample stands for
}

// FlowPair is what went from one port VLAN to another in one direction. The
// port VLANs and members are series of the same IP version.
type FlowPair struct {
	From, To                Subject
	FromMember, ToMember    Subject
	Private                 bool
	Bytes, Packets, Samples int64
}

// FlowCount says how many samples of a switch were placed, or why not.
type FlowCount struct {
	Agent, Reason  string
	Samples, Bytes int64
}

// FlowStranger is a MAC address that belongs to no port.
type FlowStranger struct {
	MAC            string
	Tag            int64
	Agent          string
	Port           int64 // interface number where it came in, 0 when it was only sent to
	LastAt         int64
	Samples, Bytes int64
}

// FlowPortion is a part of what a collector saw in one period.
type FlowPortion struct {
	Run              string // names the running program; a restart makes a new one
	Time             int64  // end of the period
	Number           int64  // within run and period
	Source, Username string
	Lost             int64
	Agents           []FlowAgent
	Pairs            []FlowPair
	Counts           []FlowCount
	Strangers        []FlowStranger
	Answer           string // kept for when the same portion comes again
}

// flowCall notes that a collector called.
const flowCall = `INSERT INTO flow_collectors (source, username, first_at, last_at, calls, lost, lost_at) VALUES (?1,?2,?3,?3,1,?4,iif(?4 > 0, ?3, 0))
	ON CONFLICT (source) DO UPDATE SET username = ?2, last_at = ?3, calls = calls + 1, lost = lost + ?4, lost_at = iif(?4 > 0, ?3, lost_at)`

// strangersKept is how many unknown addresses are remembered for a day. A loop
// or an attack could bring any number of them.
const strangersKept = 500

// heard is for how long a switch that sent samples is expected to send more.
const heard = int64(day / time.Second)

// AddFlows counts a portion. When it has been counted before, nothing changes
// and the answer given then is returned.
//
// A call without a run only says that the collector is there.
func (s *Store) AddFlows(ctx context.Context, p FlowPortion, now time.Time) (before string, again bool, err error) {
	if p.Run == "" {
		_, err := s.db.ExecContext(ctx, flowCall, p.Source, p.Username, now.Unix(), p.Lost)
		return "", false, s.explain(err)
	}
	if p.Time <= 0 || p.Time%slot != 0 {
		return "", false, fmt.Errorf("traffic: %d is not the end of a period", p.Time)
	}
	before, again, err = s.addFlows(ctx, p, now)
	return before, again, s.explain(err)
}

func (s *Store) addFlows(ctx context.Context, p FlowPortion, now time.Time) (before string, again bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `SELECT answer FROM flow_portions WHERE run = ? AND time = ? AND number = ?`, p.Run, p.Time, p.Number).Scan(&before)
	if err == nil {
		return before, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	do := func(query string, args ...any) {
		if err == nil {
			_, err = tx.ExecContext(ctx, query, args...)
		}
	}
	err = nil
	do(`INSERT INTO flow_portions (run, time, number, answer) VALUES (?,?,?,?)`, p.Run, p.Time, p.Number, p.Answer)
	do(flowCall, p.Source, p.Username, now.Unix(), p.Lost)
	places := map[int64]bool{}
	for _, a := range p.Agents {
		do(`INSERT INTO flow_agents (agent, switch_id, infrastructure, first_at, last_at, rate) VALUES (?1,?2,?3,?4 - ?6,?4,?5)
			ON CONFLICT (agent) DO UPDATE SET switch_id = ?2, infrastructure = ?3, first_at = min(first_at, ?4 - ?6), last_at = max(last_at, ?4), rate = iif(?5 > 0, ?5, rate)`,
			a.Address, a.Switch, a.Infrastructure, p.Time, a.Rate, int64(slot))
		if a.Infrastructure != 0 {
			places[a.Infrastructure] = true
		}
	}
	for infrastructure := range places {
		do(`INSERT INTO flow_periods (infrastructure, time, seconds, present, expected)
			SELECT ?1, ?2, ?3, count(CASE WHEN last_at >= ?2 THEN 1 END), count(*) FROM flow_agents WHERE infrastructure = ?1 AND last_at > ?2 - ?4 AND first_at < ?2
			ON CONFLICT (infrastructure, time) DO UPDATE SET present = excluded.present, expected = excluded.expected`, infrastructure, p.Time, int64(slot), heard)
	}
	for _, c := range p.Counts {
		do(`INSERT INTO flow_counts (time, agent, reason, samples, bytes) VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET samples = samples + excluded.samples, bytes = bytes + excluded.bytes`, p.Time, c.Agent, c.Reason, c.Samples, c.Bytes)
	}
	today := closed(p.Time-1, 86400)
	for _, x := range p.Strangers {
		do(`INSERT INTO flow_strangers (day, mac, tag, agent, port, last_at, samples, bytes) VALUES (?1,?2,?3,?4,?5,?6,?7,?8)
			ON CONFLICT DO UPDATE SET agent = iif(?5 > 0 OR port = 0, ?4, agent), port = iif(?5 > 0, ?5, port), last_at = max(last_at, ?6), samples = samples + ?7, bytes = bytes + ?8`, today, x.MAC, x.Tag, x.Agent, x.Port, p.Time, x.Samples, x.Bytes)
	}
	if len(p.Strangers) > 0 {
		// Made up addresses all have the same amount, so the order needs more than that.
		do(`DELETE FROM flow_strangers WHERE day = ?1 AND (mac, tag) NOT IN (SELECT mac, tag FROM flow_strangers WHERE day = ?1 ORDER BY bytes DESC, mac, tag LIMIT ?2)`, today, strangersKept)
	}
	do(`INSERT INTO flow_todo (time, version) VALUES (?,1) ON CONFLICT (time) DO UPDATE SET version = version + 1`, p.Time)
	if err != nil {
		return "", false, err
	}
	if err := addPairs(ctx, tx, p.Time, p.Pairs); err != nil {
		return "", false, err
	}
	return "", false, tx.Commit()
}

// amounts are bytes, packets and samples, each from low to high and back.
type amounts [6]int64

func (a *amounts) add(b amounts) {
	for i := range a {
		a[i] += b[i]
	}
}

func addPairs(ctx context.Context, tx *sql.Tx, at int64, pairs []FlowPair) error {
	if len(pairs) == 0 {
		return nil
	}
	want := map[Subject]bool{}
	for _, p := range pairs {
		want[p.From], want[p.To], want[p.FromMember], want[p.ToMember] = true, true, true, true
	}
	number, err := ids(ctx, tx, want)
	if err != nil {
		return err
	}
	type key struct {
		low, high int64
		private   bool
	}
	ports, members := map[key]*amounts{}, map[key]*amounts{}
	put := func(into map[key]*amounts, from, to int64, private bool, p FlowPair) {
		a := amounts{0: p.Bytes, 2: p.Packets, 4: p.Samples}
		k := key{from, to, private}
		if from > to {
			k.low, k.high = to, from
			a = amounts{1: p.Bytes, 3: p.Packets, 5: p.Samples}
		}
		if into[k] == nil {
			into[k] = &amounts{}
		}
		into[k].add(a)
	}
	for _, p := range pairs {
		put(ports, number[p.From], number[p.To], false, p)
		if p.FromMember != p.ToMember { // its own ports are no partners of a member
			put(members, number[p.FromMember], number[p.ToMember], p.Private, p)
		}
	}
	const columns = `bytes_up, bytes_down, packets_up, packets_down, samples_up, samples_down`
	const sums = `bytes_up = bytes_up + excluded.bytes_up, bytes_down = bytes_down + excluded.bytes_down, packets_up = packets_up + excluded.packets_up, packets_down = packets_down + excluded.packets_down,
		samples_up = samples_up + excluded.samples_up, samples_down = samples_down + excluded.samples_down`
	fine, err := tx.PrepareContext(ctx, `INSERT INTO flows_5m (time, low, high, `+columns+`) VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET `+sums+` RETURNING bytes_up, bytes_down, packets_up, packets_down`)
	if err != nil {
		return err
	}
	defer fine.Close()
	var coarse []*sql.Stmt
	for _, step := range FlowSteps[1:] {
		st, err := tx.PrepareContext(ctx, `INSERT INTO `+step.table+` (time, low, high, `+columns+`, max_bytes_up, max_bytes_down, max_packets_up, max_packets_down) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET `+sums+`,
			max_bytes_up = max(max_bytes_up, excluded.max_bytes_up), max_bytes_down = max(max_bytes_down, excluded.max_bytes_down), max_packets_up = max(max_packets_up, excluded.max_packets_up), max_packets_down = max(max_packets_down, excluded.max_packets_down)`)
		if err != nil {
			return err
		}
		defer st.Close()
		coarse = append(coarse, st)
	}
	order := func(m map[key]*amounts) []key { // neighbours in the file one after the other
		return slices.SortedFunc(maps.Keys(m), func(a, b key) int { return cmp.Or(cmp.Compare(a.low, b.low), cmp.Compare(a.high, b.high)) })
	}
	for _, k := range order(ports) {
		a := ports[k]
		// The five minutes may have come in two portions. Their sum decides
		// whether they are the busiest ones.
		var top [4]int64
		if err := fine.QueryRowContext(ctx, at, k.low, k.high, a[0], a[1], a[2], a[3], a[4], a[5]).Scan(&top[0], &top[1], &top[2], &top[3]); err != nil {
			return err
		}
		for i, st := range coarse {
			if _, err := st.ExecContext(ctx, closed(at-1, FlowSteps[i+1].Seconds)+FlowSteps[i+1].Seconds, k.low, k.high, a[0], a[1], a[2], a[3], a[4], a[5], top[0], top[1], top[2], top[3]); err != nil {
				return err
			}
		}
	}
	// The busiest five minutes of a member are found when all portions of the
	// period are there, see SumFlows.
	days, err := tx.PrepareContext(ctx, `INSERT INTO flows_members (time, low, high, private, `+columns+`, max_bytes_up, max_bytes_down, max_packets_up, max_packets_down) VALUES (?,?,?,?,?,?,?,?,?,?,0,0,0,0) ON CONFLICT DO UPDATE SET
		bytes_up = bytes_up + excluded.bytes_up, bytes_down = bytes_down + excluded.bytes_down, packets_up = coalesce(packets_up, 0) + excluded.packets_up, packets_down = coalesce(packets_down, 0) + excluded.packets_down,
		samples_up = coalesce(samples_up, 0) + excluded.samples_up, samples_down = coalesce(samples_down, 0) + excluded.samples_down, max_packets_up = coalesce(max_packets_up, 0), max_packets_down = coalesce(max_packets_down, 0)`)
	if err != nil {
		return err
	}
	defer days.Close()
	for _, k := range order(members) {
		a := members[k]
		if _, err := days.ExecContext(ctx, closed(at-1, 86400)+86400, k.low, k.high, k.private, a[0], a[1], a[2], a[3], a[4], a[5]); err != nil {
			return err
		}
	}
	return nil
}

// flowEnd is a port VLAN as its series names it, whoever has it now.
type flowEnd struct {
	Subject
	id, member, vlan int64
	born             int64 // when the port was made, 0 when that cannot be read
}

// flowEnds reads every port VLAN that ever had traffic, by the number of its
// series.
func (s *Store) flowEnds(ctx context.Context) (map[int64]flowEnd, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT id, kind, ref, mark FROM subjects WHERE kind IN ('portvlan-4', 'portvlan-6')`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[int64]flowEnd{}
	for rs.Next() {
		var e flowEnd
		if err := rs.Scan(&e.id, &e.Kind, &e.Ref, &e.Mark); err != nil {
			return nil, err
		}
		e.member, e.vlan, e.born = e.Holder()
		out[e.id] = e
	}
	return out, rs.Err()
}

// Holder reads the mark of a port VLAN: whose it is, on which VLAN, and when its
// port was made.
func (s Subject) Holder() (member, vlan, born int64) {
	owner, rest, _ := strings.Cut(s.Mark, " ")
	member, _ = strconv.ParseInt(owner, 10, 64)
	cut := strings.LastIndexByte(rest, ' ')
	vlan, _ = strconv.ParseInt(rest[cut+1:], 10, 64)
	if at, err := time.Parse(time.RFC3339, rest[:max(cut, 0)]); err == nil {
		born = at.Unix()
	}
	return member, vlan, born
}

// places is what the records say now.
type places struct {
	in      map[Subject][]int64 // the infrastructures of each series that still has a record
	private map[int64]bool      // VLANs
}

func flowPlaces(ctx context.Context, main Queryer) (places, error) {
	out := places{map[Subject][]int64{}, map[int64]bool{}}
	rs, err := main.QueryContext(ctx, `SELECT id FROM vlans WHERE private = 1`)
	if err != nil {
		return out, err
	}
	defer rs.Close()
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			return out, err
		}
		out.private[id] = true
	}
	if err := rs.Err(); err != nil {
		return out, err
	}
	for _, q := range []struct {
		kinds [2]Kind
		query string
	}{
		{[2]Kind{PortVLAN4, PortVLAN6}, `SELECT DISTINCT pv.id, ` + portVLANMark + `, v.infrastructure_id FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id`},
		{[2]Kind{VLAN4, VLAN6}, `SELECT v.id, '', v.infrastructure_id FROM vlans v`},
		{[2]Kind{Member4, Member6}, `SELECT DISTINCT m.id, ` + memberMark + `, v.infrastructure_id FROM members m JOIN ports p ON p.member_id = m.id JOIN port_vlans pv ON pv.port_id = p.id JOIN vlans v ON v.id = pv.vlan_id`},
	} {
		rs, err := main.QueryContext(ctx, q.query)
		if err != nil {
			return out, err
		}
		defer rs.Close()
		for rs.Next() {
			var sub Subject
			var infrastructure int64
			if err := rs.Scan(&sub.Ref, &sub.Mark, &infrastructure); err != nil {
				return out, err
			}
			for _, k := range q.kinds {
				sub.Kind = k
				out.in[sub] = append(out.in[sub], infrastructure)
			}
		}
		if err := rs.Err(); err != nil {
			return out, err
		}
	}
	return out, nil
}

// SumFlows makes the series of ports, VLANs and members for every period to
// which something was added since the last time. It can be repeated at will.
func (s *Store) SumFlows(ctx context.Context, main Queryer) (int, error) {
	n, err := s.sumFlows(ctx, main)
	return n, s.explain(err)
}

func (s *Store) sumFlows(ctx context.Context, main Queryer) (int, error) {
	s.summing.Lock() // two collectors may finish a period at the same moment
	defer s.summing.Unlock()
	type task struct{ time, version int64 }
	rs, err := s.db.QueryContext(ctx, `SELECT time, version FROM flow_todo ORDER BY time`)
	if err != nil {
		return 0, err
	}
	defer rs.Close()
	var todo []task
	for rs.Next() {
		var t task
		if err := rs.Scan(&t.time, &t.version); err != nil {
			return 0, err
		}
		todo = append(todo, t)
	}
	if err := rs.Err(); err != nil || len(todo) == 0 {
		return 0, err
	}
	now, err := flowPlaces(ctx, main)
	if err != nil {
		return 0, err
	}
	for i, t := range todo {
		if err := s.sumPeriod(ctx, t.time, t.version, now); err != nil {
			return i, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return len(todo), err
	}
	defer tx.Rollback()
	newest := todo[len(todo)-1].time
	if err := rollUp(ctx, tx, newest, newest, true); err != nil { // what is older has been marked by sumPeriod
		return len(todo), err
	}
	return len(todo), tx.Commit()
}

type flowRow struct {
	low, high int64
	amounts
}

func (s *Store) sumPeriod(ctx context.Context, at, version int64, records places) error {
	// Reading comes first and outside the transaction, so that nobody who
	// writes has to wait for it.
	rs, err := s.db.QueryContext(ctx, `SELECT low, high, bytes_up, bytes_down, packets_up, packets_down, samples_up, samples_down FROM flows_5m WHERE time = ?`, at)
	if err != nil {
		return err
	}
	defer rs.Close()
	var rows []flowRow
	for rs.Next() {
		var r flowRow
		if err := rs.Scan(&r.low, &r.high, &r.amounts[0], &r.amounts[1], &r.amounts[2], &r.amounts[3], &r.amounts[4], &r.amounts[5]); err != nil {
			return err
		}
		rows = append(rows, r)
	}
	if err := rs.Err(); err != nil {
		return err
	}
	ends, err := s.flowEnds(ctx)
	if err != nil {
		return err
	}
	type state struct{ present, expected int64 }
	measured := map[int64]state{}
	rs, err = s.db.QueryContext(ctx, `WITH RECURSIVE `+flowInfrastructures+` SELECT p.infrastructure, p.present, p.expected FROM i CROSS JOIN flow_periods p ON p.infrastructure = i.id AND p.time = ?`, at)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var infrastructure int64
		var st state
		if err := rs.Scan(&infrastructure, &st.present, &st.expected); err != nil {
			return err
		}
		measured[infrastructure] = st
	}
	if err := rs.Err(); err != nil {
		return err
	}
	// Members by number: their mark is not part of that of a port VLAN.
	owners := map[[2]int64]Subject{}
	for sub := range records.in {
		if sub.Kind == Member4 || sub.Kind == Member6 {
			owners[[2]int64{sub.Ref, int64(sub.Kind.family())}] = sub
		}
	}
	// In is what the exchange receives, as in every other series.
	type sum struct{ bytesIn, bytesOut, packetsIn, packetsOut int64 }
	sums := map[Subject]*sum{}
	add := func(sub Subject, in, out, packetsIn, packetsOut int64) {
		if sums[sub] == nil {
			sums[sub] = &sum{}
		}
		x := sums[sub]
		x.bytesIn, x.bytesOut, x.packetsIn, x.packetsOut = x.bytesIn+in, x.bytesOut+out, x.packetsIn+packetsIn, x.packetsOut+packetsOut
	}
	type couple struct {
		low, high Subject
		private   bool
	}
	tops := map[couple]*amounts{}
	for _, r := range rows {
		low, high := ends[r.low], ends[r.high]
		if low.id == 0 || high.id == 0 {
			continue
		}
		family := int64(low.Kind.family())
		a := r.amounts
		add(low.Subject, a[0], a[1], a[2], a[3])
		add(high.Subject, a[1], a[0], a[3], a[2])
		add(Subject{VLAN.InFamily(int(family)), low.vlan, ""}, a[0]+a[1], a[0]+a[1], a[2]+a[3], a[2]+a[3])
		x, y := owners[[2]int64{low.member, family}], owners[[2]int64{high.member, family}]
		if x.Ref != 0 {
			add(x, a[0], a[1], a[2], a[3])
		}
		if y.Ref != 0 {
			add(y, a[1], a[0], a[3], a[2])
		}
		if x.Ref == 0 || y.Ref == 0 || x == y {
			continue
		}
		c := couple{low: x, high: y, private: records.private[low.vlan]}
		if x.Ref > y.Ref {
			c.low, c.high = y, x
			a[0], a[1], a[2], a[3] = a[1], a[0], a[3], a[2]
		}
		if tops[c] == nil {
			tops[c] = &amounts{}
		}
		tops[c].add(a)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Whoever has a series had traffic before. In a period without any, the
	// answer is nothing at all, not an unknown amount.
	number := map[Subject]int64{}
	rs, err = tx.QueryContext(ctx, `SELECT id, kind, ref, mark FROM subjects WHERE kind IN `+flowKinds)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var sub Subject
		var id int64
		if err := rs.Scan(&id, &sub.Kind, &sub.Ref, &sub.Mark); err != nil {
			return err
		}
		number[sub] = id
	}
	if err := rs.Err(); err != nil {
		return err
	}
	fresh := map[Subject]bool{}
	for sub := range sums {
		if number[sub] == 0 {
			fresh[sub] = true
		}
	}
	if len(fresh) > 0 {
		more, err := ids(ctx, tx, fresh)
		if err != nil {
			return err
		}
		maps.Copy(number, more)
	}
	insert, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO rates_5m (subject, time, present, expected, bytes_in, bytes_out, packets_in, packets_out) VALUES (?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	rate := func(amount int64, scale float64) int64 { return int64(math.Round(float64(amount) * scale / slot)) }
	for sub, id := range number {
		var here state
		for _, infrastructure := range records.in[sub] {
			here.present, here.expected = here.present+measured[infrastructure].present, here.expected+measured[infrastructure].expected
		}
		x := sums[sub]
		if x == nil && here.present == 0 {
			continue // no record any more, or nothing arrived from its switches
		}
		if x == nil {
			x = &sum{}
		}
		if here.expected == 0 {
			here = state{1, 1}
		}
		if _, err := insert.ExecContext(ctx, id, at, here.present, here.expected, rate(x.bytesIn, 1), rate(x.bytesOut, 1), rate(x.packetsIn, Packets.scale()), rate(x.packetsOut, Packets.scale())); err != nil {
			return err
		}
	}
	raise, err := tx.PrepareContext(ctx, `UPDATE flows_members SET max_bytes_up = max(max_bytes_up, ?5), max_bytes_down = max(max_bytes_down, ?6), max_packets_up = max(coalesce(max_packets_up, 0), ?7), max_packets_down = max(coalesce(max_packets_down, 0), ?8)
		WHERE time = ?1 AND low = ?2 AND high = ?3 AND private = ?4 AND (max_bytes_up < ?5 OR max_bytes_down < ?6 OR coalesce(max_packets_up, 0) < ?7 OR coalesce(max_packets_down, 0) < ?8)`)
	if err != nil {
		return err
	}
	defer raise.Close()
	for c, a := range tops {
		low, high := number[c.low], number[c.high]
		b := *a
		if low > high {
			low, high, b[0], b[1], b[2], b[3] = high, low, a[1], a[0], a[3], a[2]
		}
		if _, err := raise.ExecContext(ctx, closed(at-1, 86400)+86400, low, high, c.private, b[0], b[1], b[2], b[3]); err != nil {
			return err
		}
	}
	// The longer periods around this one have to be made again. That is noted
	// here, in case nobody gets that far this time.
	if _, err := tx.ExecContext(ctx, `UPDATE flow_progress SET until = min(until, (?1 - 1) / seconds * seconds)`, at); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM flow_todo WHERE time = ? AND version = ?`, at, version); err != nil {
		return err
	}
	return tx.Commit()
}

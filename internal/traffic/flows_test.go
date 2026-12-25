package traffic

import (
	"database/sql"
	"fmt"
	"math"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"peerloom/internal/db"
)

// flowLab has a main database with members 1 to n. Member m has port m with
// port VLAN m on VLAN 1; those with an even number also have port VLAN 1000+m on
// the private VLAN 2.
type flowLab struct {
	*testing.T
	main  *sql.DB
	store *Store
	calls int64
}

const flowBorn = "2026-01-01T00:00:00Z"

func newFlowLab(t *testing.T, members int) *flowLab {
	ctx := t.Context()
	d, err := db.Open(filepath.Join(t.TempDir(), "main.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	l := &flowLab{T: t, main: d, store: s}
	l.exec(d, `INSERT INTO infrastructures (id,name,short_name) VALUES (1,'One','one'),(2,'Two','two'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (1,1,'LAN',10,'lan',0,1),(2,1,'Own',20,'own',1,0)`)
	l.exec(d, fmt.Sprintf(`WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d) INSERT INTO members (id,name,short_name,display_name,kind,asn,created_at) SELECT i, 'M'||i, 'm'||i, 'M'||i, 'full', 64500+i, '%s' FROM n`, members, flowBorn))
	l.exec(d, `INSERT INTO ports (id,member_id,created_at) SELECT id, id, created_at FROM members; INSERT INTO port_vlans (id,port_id,vlan_id) SELECT id, id, 1 FROM ports; INSERT INTO port_vlans (id,port_id,vlan_id) SELECT 1000+id, id, 2 FROM ports WHERE id % 2 = 0`)
	return l
}

func (l *flowLab) exec(d *sql.DB, query string, args ...any) {
	l.Helper()
	if _, err := d.Exec(query, args...); err != nil {
		l.Fatal(err)
	}
}

func (l *flowLab) value(d *sql.DB, query string, args ...any) (v string) {
	l.Helper()
	if err := d.QueryRow(query, args...).Scan(&v); err != nil {
		l.Fatal(err)
	}
	return v
}

// flow is traffic from one member to another in the family 4 or 6.
func flow(from, to int64, family int, bytes int64) FlowPair {
	end := func(pv, member, vlan int64) (Subject, Subject) {
		return Subject{PortVLAN.InFamily(family), pv, fmt.Sprintf("%d %s %d", member, flowBorn, vlan)}, Subject{Member.InFamily(family), member, flowBorn}
	}
	p := FlowPair{Bytes: bytes, Packets: bytes / 1000, Samples: max(bytes/1_000_000, 1), Private: from > 1000}
	vlan := int64(1)
	if p.Private {
		vlan = 2
	}
	p.From, p.FromMember = end(from, from%1000, vlan)
	p.To, p.ToMember = end(to, to%1000, vlan)
	return p
}

var flowSwitch = FlowAgent{Address: "192.0.2.1", Switch: 1, Infrastructure: 1, Rate: 1000}

// add sends one portion and sums the period up.
func (l *flowLab) add(at int64, pairs ...FlowPair) {
	l.Helper()
	l.portion(FlowPortion{Time: at, Agents: []FlowAgent{flowSwitch}, Pairs: pairs})
	if _, err := l.store.SumFlows(l.Context(), l.main); err != nil {
		l.Fatal(err)
	}
}

func (l *flowLab) portion(p FlowPortion) {
	l.Helper()
	l.calls++
	p.Run, p.Number, p.Source, p.Username = "run", l.calls, "192.0.2.200", "collector"
	if _, again, err := l.store.AddFlows(l.Context(), p, time.Unix(p.Time, 0)); err != nil || again {
		l.Fatal(again, err)
	}
}

func (l *flowLab) pair(v FlowView, w Window, members bool) (*Stats, FlowAmount, bool) {
	l.Helper()
	points, samples, sure, err := l.store.Pair(l.Context(), v, []int64{1}, Bits, w, members)
	if err != nil {
		l.Fatal(err)
	}
	return Summarise(points), samples, sure
}

var flowDay = time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC).Unix()

// What went one way is received by the other side, in every resolution, and the
// highest values are those of five minutes added up over all ports.
func TestFlowsFromBothSides(t *testing.T) {
	l := newFlowLab(t, 4)
	const mb = 1_000_000
	at := flowDay + 7200
	l.add(at, flow(1, 2, 4, 300*mb), flow(2, 1, 4, 30*mb), flow(1, 2, 6, 3*mb), flow(1002, 1004, 4, 600*mb))
	l.add(at+slot, flow(1, 2, 4, 30*mb), flow(1, 2, 6, 60*mb))
	l.add(at+2*slot, flow(3, 2, 4, 9*mb))
	w := Window{at - slot, at + 2*slot, slot}
	for _, x := range []struct {
		v             FlowView
		in, out, high float64 // bits per second
	}{
		{FlowView{Member: 1, Partner: 2}, 30 * mb * 8 / 900.0, 393 * mb * 8 / 900.0, 303 * mb * 8 / 300}, {FlowView{Member: 2, Partner: 1}, 393 * mb * 8 / 900.0, 30 * mb * 8 / 900.0, 30 * mb * 8 / 300},
		{FlowView{Member: 1, Partner: 2, Family: 6}, 0, 63 * mb * 8 / 900.0, 60 * mb * 8 / 300}, {FlowView{Member: 1, Partner: 2, Family: 4}, 30 * mb * 8 / 900.0, 330 * mb * 8 / 900.0, 300 * mb * 8 / 300},
		{FlowView{Member: 2, Partner: 4}, 0, 600 * mb * 8 / 900.0, 600 * mb * 8 / 300}, {FlowView{Member: 2, Partner: 4, Open: true, PublicVLANs: map[int64]bool{1: true}}, 0, 0, 0},
		{FlowView{Member: 2, Partner: 4, VLANs: map[int64]bool{1: true}}, 0, 0, 0}, {FlowView{Member: 3, Partner: 4}, 0, 0, 0},
	} {
		st, _, sure := l.pair(x.v, w, false)
		if st.AverageIn != x.in || st.AverageOut != x.out || st.MaxOut != x.high || !sure || st.Seconds != 900 {
			t.Errorf("%+v: %+v, want %g and %g, highest %g", x.v, st, x.in, x.out, x.high)
		}
		// Longer periods hold the same amount over the same fifteen minutes.
		for _, step := range []int64{1800, 7200, 86400} {
			for _, members := range []bool{false, true} {
				if members && (step != 86400 || x.v.VLANs != nil) {
					continue
				}
				long, _, sure := l.pair(x.v, Window{at - slot, at + 2*slot, step}, members)
				if long == nil || math.Abs(long.TotalIn-st.TotalIn) > 1 || math.Abs(long.TotalOut-st.TotalOut) > 1 || long.Seconds != 900 {
					t.Errorf("%+v in steps of %d (%v): %+v, want %+v", x.v, step, members, long, st)
				}
				// With one IP version and VLAN the peak is exact. Otherwise it never
				// claims more than there was.
				if sure && long.MaxOut != x.high || long.MaxOut > x.high || !sure && x.v.Family != 0 {
					t.Errorf("%+v in steps of %d (%v): highest %g (%v), want %g", x.v, step, members, long.MaxOut, sure, x.high)
				}
			}
		}
	}
	if _, n, _ := l.pair(FlowView{Member: 1, Partner: 2}, w, false); n != (FlowAmount{30, 393}) {
		t.Errorf("samples: %+v", n)
	}
	// The list agrees with the pairs, also when it is made from days of members.
	for _, x := range []struct {
		w       Window
		members bool
	}{{w, false}, {Window{at - slot, at + 2*slot, 1800}, false}, {Window{flowDay, flowDay + 86400, 86400}, false}, {Window{flowDay, flowDay + 86400, 86400}, true}} {
		for open, want := range map[bool]string{false: "[{1 4 {330000000 30000000}} {1 6 {63000000 0}} {3 4 {9000000 0}} {4 4 {0 600000000}}]", true: "[{1 4 {330000000 30000000}} {1 6 {63000000 0}} {3 4 {9000000 0}}]"} {
			all, err := l.store.Partners(t.Context(), FlowView{Member: 2, Open: open, PublicVLANs: map[int64]bool{1: true}}, x.w, x.members)
			if err != nil {
				t.Fatal(err)
			}
			type short struct {
				member int64
				family int
				bytes  FlowAmount
			}
			got := []short{}
			for _, p := range all {
				got = append(got, short{p.Member, p.Family, p.Bytes})
			}
			slices.SortFunc(got, func(a, b short) int { return int(a.member-b.member)*10 + a.family - b.family })
			if s := fmt.Sprint(got); s != want {
				t.Errorf("%+v, open %v: %s, want %s", x, open, s, want)
			}
		}
	}
}

// A portion that comes again changes nothing; the second half of a period that
// a restart cut in two is added to the first.
func TestFlowPortionsCountOnce(t *testing.T) {
	l := newFlowLab(t, 2)
	at := flowDay + slot
	p := FlowPortion{Run: "a", Time: at, Number: 1, Source: "192.0.2.200", Username: "x", Agents: []FlowAgent{flowSwitch}, Pairs: []FlowPair{flow(1, 2, 4, 3_000_000)}, Counts: []FlowCount{{Agent: "192.0.2.1", Samples: 3, Bytes: 3_000_000}}, Answer: "first"}
	send := func(p FlowPortion, want bool) {
		t.Helper()
		before, again, err := l.store.AddFlows(t.Context(), p, time.Unix(at, 0))
		if err != nil || again != want || again && before != "first" {
			t.Errorf("%q %v %v", before, again, err)
		}
	}
	send(p, false)
	send(p, true)
	if _, err := l.store.SumFlows(t.Context(), l.main); err != nil {
		t.Fatal(err)
	}
	send(p, true)
	p.Run, p.Answer = "b", "second"
	send(p, false)
	if n, err := l.store.SumFlows(t.Context(), l.main); n != 1 || err != nil {
		t.Error(n, err)
	}
	if n, err := l.store.SumFlows(t.Context(), l.main); n != 0 || err != nil {
		t.Error("nothing is left to do:", n, err)
	}
	if st, _, _ := l.pair(FlowView{Member: 1, Partner: 2}, Window{flowDay, at, slot}, false); st.TotalOut != 6_000_000*8 {
		t.Errorf("%+v", st)
	}
	points, err := l.store.Read(t.Context(), Subject{Member4, 1, flowBorn}, Bits, Window{flowDay, at, slot})
	if err != nil || len(points) != 1 || points[0].In != 6_000_000*8/300 || points[0].Out != 0 {
		t.Errorf("%v %+v", err, points)
	}
	if s := l.value(l.store.db, `SELECT samples || ' ' || bytes FROM flow_counts`); s != "6 6000000" {
		t.Error(s)
	}
	if _, _, err := l.store.AddFlows(t.Context(), FlowPortion{Run: "a", Time: at + 1}, time.Now()); err == nil {
		t.Error("a period that ends in between was taken")
	}
}

// Nobody knows what happened while no samples arrived. Where they did arrive, a
// pair that is not among them had no traffic, which is something else.
func TestFlowGapsAreNoZeros(t *testing.T) {
	l := newFlowLab(t, 4)
	for i := range int64(12) {
		switch at := flowDay + (i+1)*slot; {
		case i < 3:
			l.add(at, flow(1, 2, 4, 30_000_000))
		case i < 6: // something else is going on
			l.add(at, flow(3, 4, 4, 30_000_000))
		case i >= 9:
			l.add(at, flow(1, 2, 4, 30_000_000))
		}
	}
	w := Window{flowDay, flowDay + 3600, slot}
	points, _, _, err := l.store.Pair(t.Context(), FlowView{Member: 2, Partner: 1}, []int64{1}, Bits, w, false)
	if err != nil {
		t.Fatal(err)
	}
	series, err := l.store.Read(t.Context(), Subject{PortVLAN4, 2, "2 " + flowBorn + " 1"}, Bits, w)
	if err != nil {
		t.Fatal(err)
	}
	vlan, err := l.store.Read(t.Context(), Subject{VLAN4, 1, ""}, Bits, w)
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 9 || len(series) != 9 || len(vlan) != 9 {
		t.Fatalf("%d, %d and %d of 9 periods", len(points), len(series), len(vlan))
	}
	for i, p := range points {
		want := 800_000.0
		if i >= 3 && i < 6 {
			want = 0
		}
		if p.In != want || p.Out != 0 || series[i].Out != want || series[i].Time != p.Time || vlan[i].In != 800_000 || vlan[i].Out != 800_000 {
			t.Errorf("%d: %+v and %+v, want %g", i, p, series[i], want)
		}
	}
	// The average of half an hour knows the quiet periods, also in lists.
	for _, step := range []int64{1800, 7200} {
		half, err := l.store.Read(t.Context(), Subject{PortVLAN4, 2, "2 " + flowBorn + " 1"}, Bits, Window{flowDay, flowDay + 3600, step})
		if err != nil || len(half) == 0 || math.Abs(Summarise(half).TotalOut-6*30_000_000*8) > 5000 {
			t.Errorf("step %d: %v %+v", step, err, half)
		}
		st, _, _ := l.pair(FlowView{Member: 2, Partner: 1}, Window{flowDay, flowDay + 3600, step}, false)
		if st.TotalIn != 6*30_000_000*8 || st.Seconds != 2700 || st.MaxIn != 800_000 {
			t.Errorf("step %d: %+v", step, st)
		}
	}
	// Samples of another infrastructure say nothing about this one.
	l.portion(FlowPortion{Time: flowDay + 3600 + slot, Agents: []FlowAgent{{Address: "192.0.2.9", Infrastructure: 2}}})
	if points, _, _, _ := l.store.Pair(t.Context(), FlowView{Member: 2, Partner: 1}, []int64{1}, Bits, Window{flowDay + 3600, flowDay + 7200, slot}, false); len(points) != 0 {
		t.Errorf("%+v", points)
	}
}

// A port that somebody else gets does not show what went there before. The side
// that stays keeps its history with the one who left.
func TestFlowsBelongToOneHolder(t *testing.T) {
	l := newFlowLab(t, 4)
	at := flowDay + slot
	l.add(at, flow(1, 2, 4, 3_000_000), flow(2, 1, 4, 1_000_000))
	l.exec(l.main, `DELETE FROM port_vlans WHERE port_id = 2; DELETE FROM ports WHERE id = 2; INSERT INTO ports (id,member_id,created_at) VALUES (2,3,'2026-05-04T01:00:00Z'); INSERT INTO port_vlans (id,port_id,vlan_id) VALUES (2,2,1)`)
	next := Subject{PortVLAN4, 2, "3 2026-05-04T01:00:00Z 1"}
	if s, err := Resolve(t.Context(), l.main, PortVLAN4, 2); err != nil || s != next {
		t.Fatal(s, err)
	}
	if points, err := l.store.Read(t.Context(), next, Bits, Window{flowDay, at, slot}); err != nil || len(points) != 0 {
		t.Errorf("the next holder sees %+v, %v", points, err)
	}
	if st, _, _ := l.pair(FlowView{Member: 3, Partner: 1}, Window{flowDay, at, slot}, false); st.TotalIn+st.TotalOut != 0 {
		t.Errorf("the next holder has traffic with member 1: %+v", st)
	}
	if st, _, _ := l.pair(FlowView{Member: 1, Partner: 2}, Window{flowDay, at, slot}, false); st.TotalOut != 24_000_000 {
		t.Errorf("member 1 lost its history: %+v", st)
	}
	// A pair begins when both have a port. Quiet periods before that are no zeros.
	l.add(flowDay+7200, flow(1, 4, 4, 1_000_000)) // member 3 has its port since 01:00
	later := flow(1, 2, 4, 5_000_000)
	later.To, later.ToMember = next, Subject{Member4, 3, flowBorn}
	l.add(flowDay+7200+slot, later)
	if points, _, _, err := l.store.Pair(t.Context(), FlowView{Member: 1, Partner: 3}, nil, Bits, Window{flowDay, flowDay + 7200 + slot, slot}, false); err != nil || len(points) != 2 || points[0].Out != 0 || points[1].Out == 0 {
		t.Errorf("%v %+v", err, points)
	}
	// The other VLAN of a port is a series of its own, even with the same number.
	l.exec(l.main, `UPDATE port_vlans SET vlan_id = 2 WHERE id = 1`)
	if s, _ := Resolve(t.Context(), l.main, PortVLAN4, 1); s.Mark != "1 "+flowBorn+" 2" {
		t.Errorf("mark: %q", s.Mark)
	}
}

// Random traffic over three days, with portions that come late, compared with
// sums made from the plain numbers.
func TestFlowsAgainstPlainSums(t *testing.T) {
	l := newFlowLab(t, 6)
	random := rand.New(rand.NewPCG(3, 4))
	begin := flowDay - 3*3600
	type key struct {
		from, to int64
		family   int
	}
	plain := map[int64]map[key]int64{}
	var late []func()
	end := begin
	for n := range int64(700) {
		at := begin + (n+1)*slot
		if n > 200 && n < 240 {
			continue
		}
		plain[at], end = map[key]int64{}, at
		portions := 1 + random.IntN(2)
		for range portions {
			var pairs []FlowPair
			for range random.IntN(8) {
				k := key{1 + random.Int64N(6), 1 + random.Int64N(6), 4 + 2*random.IntN(2)}
				if random.IntN(4) == 0 {
					k.from, k.to = 1000+2*(1+random.Int64N(3)), 1000+2*(1+random.Int64N(3))
				}
				if k.from == k.to {
					continue
				}
				bytes := random.Int64N(1e9)
				plain[at][k] += bytes
				pairs = append(pairs, flow(k.from, k.to, k.family, bytes))
			}
			send := func() { l.add(at, pairs...) }
			if random.IntN(10) == 0 {
				late = append(late, send)
			} else {
				send()
			}
		}
		if len(late) > 5 {
			for _, f := range late {
				f()
			}
			late = nil
		}
	}
	for _, f := range late {
		f()
	}
	if _, err := l.store.Maintain(t.Context(), time.Unix(end, 0)); err != nil {
		t.Fatal(err)
	}
	for _, step := range []int64{300, 1800, 7200, 86400} {
		w := Window{flowDay, closed(end, 86400), step}
		if step == slot { // pairs of five minutes have been deleted before that
			w.From = max(w.From, end-2*86400)
		}
		for _, family := range []int{4, 6} {
			for _, member := range []int64{1, 2} {
				var in, out, highest float64
				inside := 0
				with := map[int64]int64{}
				for at, all := range plain {
					if at <= w.From || at > w.To {
						continue
					}
					inside++
					sent := 0.0
					for k, bytes := range all {
						if k.family != family {
							continue
						}
						if k.from%1000 == member {
							sent += float64(bytes)
							with[k.to%1000] += bytes
						}
						if k.to%1000 == member {
							out += float64(bytes)
						}
					}
					in += sent
					highest = max(highest, sent)
				}
				points, err := l.store.Read(t.Context(), Subject{Member.InFamily(family), member, flowBorn}, Bits, w)
				if err != nil {
					t.Fatal(err)
				}
				st := Summarise(points)
				near := func(a, b float64) bool { return math.Abs(a-b) <= float64(inside)*slot*8 }
				if !near(st.TotalIn, in*8) || !near(st.TotalOut, out*8) || math.Abs(st.MaxIn-highest*8/slot) > 8 || st.Seconds != int64(inside*slot) {
					t.Errorf("member %d, IPv%d, step %d: %+v, want %g and %g, highest %g over %d", member, family, step, st, in*8, out*8, highest*8/slot, inside*slot)
				}
				for _, members := range []bool{false, true} {
					if members && step != 86400 {
						continue
					}
					all, err := l.store.Partners(t.Context(), FlowView{Member: member, Family: family}, w, members)
					if err != nil {
						t.Fatal(err)
					}
					for _, p := range all {
						if with[p.Member] != p.Bytes.Out {
							t.Errorf("member %d to %d, IPv%d, step %d (%v): %d, want %d", member, p.Member, family, step, members, p.Bytes.Out, with[p.Member])
						}
						delete(with, p.Member)
					}
					for other, bytes := range with {
						if bytes > 0 {
							t.Errorf("member %d to %d is missing in step %d", member, other, step)
						}
					}
					for k := range with {
						delete(with, k)
					}
					for at, all := range plain { // for the second round
						for k, bytes := range all {
							if at > w.From && at <= w.To && k.family == family && k.from%1000 == member {
								with[k.to%1000] += bytes
							}
						}
					}
				}
			}
		}
	}
}

// Somebody sends frames of one size from addresses that are made up. The one with
// most traffic, which an operator looks for, stays.
func TestStrangersAreLimited(t *testing.T) {
	l := newFlowLab(t, 2)
	most := FlowStranger{MAC: "02ffffffffff", Tag: 10, Agent: "192.0.2.1", Samples: 9, Bytes: 9000}
	for i := range 8 {
		p := FlowPortion{Time: flowDay + slot, Agents: []FlowAgent{flowSwitch}, Strangers: []FlowStranger{most}}
		for n := range 99 {
			p.Strangers = append(p.Strangers, FlowStranger{MAC: fmt.Sprintf("0200%08x", i*100+n), Tag: 10, Agent: "192.0.2.1", Samples: 1, Bytes: 64})
		}
		l.portion(p)
	}
	if got := l.value(l.store.db, `SELECT count(*) || ' ' || max(iif(mac = '02ffffffffff', bytes, 0)) FROM flow_strangers`); got != "500 72000" {
		t.Error(got)
	}
}

// Lists are added up from the longest steps that fit. That must not show in the
// amounts, wherever a window begins and ends.
func TestFlowPartnersOfAnyWindow(t *testing.T) {
	l := newFlowLab(t, 3)
	random := rand.New(rand.NewPCG(5, 6))
	const periods = 700
	sent := map[int64][2]int64{} // to and from member 2, by period
	for n := range int64(periods) {
		at, x := flowDay+(n+1)*slot, [2]int64{1 + random.Int64N(1e9), 1 + random.Int64N(1e9)}
		sent[at] = x
		l.portion(FlowPortion{Time: at, Agents: []FlowAgent{flowSwitch}, Pairs: []FlowPair{flow(1, 2, 4, x[0]), flow(2, 1, 4, x[1])}})
	}
	for range 200 {
		step := FlowSteps[random.IntN(4)].Seconds
		from := flowDay + random.Int64N(periods*slot)
		w := Window{from, from + 1 + random.Int64N(flowDay+periods*slot-from), step}
		first, _, last := w.periods()
		var want FlowAmount
		for at, x := range sent {
			if at > first-step && at <= last {
				want.Out, want.In = want.Out+x[0], want.In+x[1]
			}
		}
		got, err := l.store.Partners(t.Context(), FlowView{Member: 1}, w, false)
		if err != nil || len(got) != 1 || got[0].Bytes != want {
			t.Errorf("%+v in %+v: %v %+v, want %+v", w, w.pieces(), err, got, want)
		}
	}
	// A week that begins and ends somewhere.
	if n := len(Window{flowDay + 5000, flowDay + 5000 + 7*86400, 1800}.pieces()); n != 4 {
		t.Errorf("%d parts", n)
	}
}

func TestFlowsAreTidiedUp(t *testing.T) {
	l := newFlowLab(t, 4)
	at := flowDay + slot
	l.add(at, flow(1, 2, 4, 3_000_000), flow(3, 4, 4, 3_000_000))
	l.portion(FlowPortion{Time: at, Agents: []FlowAgent{flowSwitch}, Counts: []FlowCount{{"192.0.2.1", "unknown_mac", 1, 1}}, Strangers: []FlowStranger{{MAC: "02aabbccddee", Tag: 10, Agent: "192.0.2.1", Samples: 1, Bytes: 1}}})
	if _, err := l.store.SumFlows(t.Context(), l.main); err != nil {
		t.Fatal(err)
	}
	count := func() string {
		return l.value(l.store.db, `SELECT (SELECT count(*) FROM flows_5m) || (SELECT count(*) FROM flows_30m) || (SELECT count(*) FROM flows_2h) || (SELECT count(*) FROM flows_1d) || (SELECT count(*) FROM flows_members) || ' ' || (SELECT count(*) FROM flow_counts) || (SELECT count(*) FROM flow_strangers) || (SELECT count(*) FROM flow_portions) || (SELECT count(*) FROM flow_agents) || ' ' || (SELECT count(*) FROM flow_periods)`)
	}
	last := 0
	for _, x := range []struct {
		days int
		want string
	}{{1, "22222 1121 1"}, {3, "02222 0001 1"}, {16, "00222 0001 1"}, {63, "00022 0000 1"}, {401, "00002 0000 1"}} {
		for d := last; d <= x.days; d++ { // night by night
			if _, err := l.store.Forget(t.Context(), l.main, time.Unix(at, 0).AddDate(0, 0, d)); err != nil {
				t.Fatal(err)
			}
			if _, err := l.store.Maintain(t.Context(), time.Unix(at, 0).AddDate(0, 0, d)); err != nil {
				t.Fatal(err)
			}
		}
		if last = x.days; count() != x.want {
			t.Errorf("after %d days: %s, want %s", x.days, count(), x.want)
		}
	}
	// A member that has been deleted stays in the figures of the others for a
	// long time, and then goes with everything about it.
	l.exec(l.main, `DELETE FROM port_vlans WHERE port_id = 2; DELETE FROM ports WHERE member_id = 2; DELETE FROM members WHERE id = 2`)
	if _, err := l.store.Forget(t.Context(), l.main, time.Unix(at, 0).AddDate(0, 0, 450)); err != nil {
		t.Fatal(err)
	}
	if count() != "00002 0000 1" {
		t.Error("too soon:", count())
	}
	if _, err := l.store.Forget(t.Context(), l.main, time.Unix(at, 0).AddDate(0, 0, 480)); err != nil {
		t.Fatal(err)
	}
	if count() != "00001 0000 1" || l.value(l.store.db, `SELECT count(*) FROM subjects WHERE ref = 2`) != "0" {
		t.Error("its days are still there:", count())
	}
	// Numbers are not used again, or its rows would become somebody else's.
	highest := l.value(l.store.db, `SELECT max(seq) FROM sqlite_sequence`)
	l.exec(l.store.db, `DELETE FROM subjects`)
	l.exec(l.store.db, `INSERT INTO subjects (kind, ref) VALUES ('member', 1)`)
	if n := l.value(l.store.db, `SELECT max(id) > `+highest+` FROM subjects`); n != "1" {
		t.Error("a number was given out again")
	}
}

// A measurements file of the first version keeps its series and their numbers.
func TestFlowMigrationKeepsSeries(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "traffic.db")
	d, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := schema.ReadFile("migrations/0001_rates.sql")
	if _, err := d.Exec(string(first) + `; INSERT INTO subjects (id, kind, ref, mark) VALUES (7,'member',3,'x'),(9,'link',4,'core'); INSERT INTO rates_5m (subject,time,present,expected,bytes_in,bytes_out) VALUES (7,300,1,1,5,6);
		CREATE TABLE schema_migrations (name TEXT PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT ''); INSERT INTO schema_migrations (name) VALUES ('0001_rates')`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	points, err := s.Read(ctx, Subject{Member, 3, "x"}, Bits, Window{0, 300, 300})
	if err != nil || len(points) != 1 || points[0].In != 40 {
		t.Errorf("%v %+v", err, points)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if n, err := ids(ctx, tx, map[Subject]bool{{VLAN4, 1, ""}: true}); err != nil || n[Subject{VLAN4, 1, ""}] != 10 {
		t.Error(n, err)
	}
}

// Adding up can stop half way, because a disk is full or somebody hangs up. What
// was made by then must still reach the longer periods.
func TestFlowSumsGoOnAfterAFailure(t *testing.T) {
	l := newFlowLab(t, 2)
	for i := range int64(24) {
		l.add(flowDay+(i+1)*slot, flow(1, 2, 4, 3_000_000))
	}
	next := flowDay + 25*slot
	l.portion(FlowPortion{Time: flowDay + slot, Agents: []FlowAgent{flowSwitch}, Pairs: []FlowPair{flow(1, 2, 4, 300_000_000)}}) // late
	l.portion(FlowPortion{Time: next, Agents: []FlowAgent{flowSwitch}, Pairs: []FlowPair{flow(1, 2, 4, 3_000_000)}})
	l.exec(l.store.db, fmt.Sprintf(`CREATE TRIGGER full BEFORE INSERT ON rates_5m WHEN new.time = %d BEGIN SELECT raise(ABORT, 'full'); END`, next))
	if _, err := l.store.SumFlows(t.Context(), l.main); err == nil {
		t.Fatal("no failure")
	}
	l.exec(l.store.db, `DROP TRIGGER full`)
	if _, err := l.store.SumFlows(t.Context(), l.main); err != nil {
		t.Fatal(err)
	}
	for _, step := range []int64{slot, 1800, 7200} {
		points, err := l.store.Read(t.Context(), Subject{Member4, 1, flowBorn}, Bits, Window{flowDay, flowDay + 7200, step})
		if err != nil || math.Abs(Summarise(points).TotalIn-(24*3_000_000+300_000_000)*8) > 7200*8 { // rates are whole bytes per second
			t.Errorf("steps of %d: %v %+v", step, err, Summarise(points))
		}
	}
}

// The sampling rate of a VLAN is that of its own switches, by how much they sample.
func TestFlowRate(t *testing.T) {
	l := newFlowLab(t, 2)
	l.portion(FlowPortion{Time: flowDay + slot, Agents: []FlowAgent{flowSwitch, {"192.0.2.2", 2, 1, 50}, {"192.0.2.3", 3, 2, 100_000}},
		Counts: []FlowCount{{"192.0.2.1", "", 200, 1}, {"192.0.2.1", "unknown_mac", 100, 1}, {"192.0.2.2", "", 2, 1}, {"192.0.2.3", "", 900, 1}}})
	for infrastructure, want := range map[int64]float64{1: (1000*300 + 50*2) / 302.0, 2: 100_000, 3: 0} {
		if rate, err := l.store.FlowRate(t.Context(), infrastructure); err != nil || rate != want {
			t.Errorf("infrastructure %d: %g %v, want %g", infrastructure, rate, err, want)
		}
	}
}

// A member that left before the first samples has imported days only. They stay
// as long as any others.
func TestFlowImportedDaysOfADeletedMember(t *testing.T) {
	l := newFlowLab(t, 3)
	in, err := l.store.ImportDays(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range [][2]int64{{1, 2}, {1, 3}} {
		if err := in.Add(t.Context(), FlowDay{End: flowDay, Of: Subject{Member4, x[0], flowBorn}, With: Subject{Member4, x[1], flowBorn}, In: 10, Out: 20}); err != nil {
			t.Fatal(err)
		}
	}
	if err := in.Commit(); err != nil {
		t.Fatal(err)
	}
	l.exec(l.main, `DELETE FROM port_vlans WHERE port_id = 2; DELETE FROM ports WHERE member_id = 2; DELETE FROM members WHERE id = 2`)
	for _, x := range []struct {
		days int
		want string
	}{{1, "2"}, {450, "2"}, {470, "1"}} {
		if _, err := l.store.Forget(t.Context(), l.main, time.Unix(flowDay, 0).AddDate(0, 0, x.days)); err != nil {
			t.Fatal(err)
		}
		if n := l.value(l.store.db, `SELECT count(*) FROM flows_members`); n != x.want {
			t.Errorf("after %d days: %s rows, want %s", x.days, n, x.want)
		}
	}
}

// Sums over a long time are taken from long periods. Whatever a window begins and
// ends with, they have to be those of its own short ones, and few in number.
func TestPartnersInPieces(t *testing.T) {
	l := newFlowLab(t, 3)
	random := rand.New(rand.NewPCG(3, 3))
	sent := map[int64][2]int64{} // to members 2 and 3, by the end of the five minutes
	for range 120 {
		at := flowDay + slot*(1+random.Int64N(9*288))
		n := 1 + random.Int64N(50)
		l.portion(FlowPortion{Time: at, Agents: []FlowAgent{flowSwitch}, Pairs: []FlowPair{flow(1, 2, 4, n*1_000_000), flow(3, 1, 6, 7_000_000)}})
		sent[at] = [2]int64{sent[at][0] + n*1_000_000, sent[at][1] + 7_000_000}
	}
	for range 60 {
		step := FlowSteps[random.IntN(len(FlowSteps))].Seconds
		w := Window{Step: step, From: flowDay + random.Int64N(6*86400)}
		w.To = w.From + random.Int64N(5*86400)
		var want [2]int64
		for at, n := range sent {
			if at > closed(w.From, step) && at <= closed(w.To+step-1, step) {
				want[0], want[1] = want[0]+n[0], want[1]+n[1]
			}
		}
		all, err := l.store.Partners(t.Context(), FlowView{Member: 1}, w, false)
		if err != nil {
			t.Fatal(err)
		}
		var got [2]int64
		for _, x := range all {
			got[x.Member-2] = x.Bytes.In + x.Bytes.Out
		}
		if got != want {
			t.Errorf("%+v: %v, want %v", w, got, want)
		}
		periods := int64(0)
		for _, x := range w.pieces() {
			periods += (x.To - x.From) / x.Step
		}
		if most := min(int64(2*(5+3+11)+5), (w.To-w.From)/step+2); periods > most {
			t.Errorf("%+v is read in %d periods, %d would do", w, periods, most)
		}
	}
}

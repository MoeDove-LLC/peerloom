package traffic

import (
	"math"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Every way to read a series is compared with sums made here from the plain
// five-minute values, over three days with gaps, late answers and nights.
func TestFiguresAgainstPlainSums(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	random := rand.New(rand.NewPCG(1, 2))
	layout := &Layout{Ports: []Port{{ID: 1, SwitchID: 1, SpeedMbps: 100_000}, {ID: 2, SwitchID: 2, SpeedMbps: 100_000}}}
	for i := range layout.Ports {
		p := &layout.Ports[i]
		p.Link, p.PortID, p.MemberID, p.State, p.infrastructure, p.facility = p.ID, 1, 1, "connected", 1, 1
	}
	subject := Subject{Member, 1, ""}
	begin := time.Date(2026, 3, 28, 21, 0, 0, 0, time.UTC).Unix() // a night and a change to summer time lie inside
	type value struct{ in, out float64 }
	plain := map[int64][]value{} // by end of the period
	last := [2]int64{begin, begin}
	end := begin
	for n := 1; n <= 3*288; n++ {
		at := begin + int64(n)*slot
		if n > 100 && n < 130 || random.IntN(40) == 0 {
			continue // the server is off
		}
		all := make([]outcome, 2)
		for i := range all {
			o := &all[i]
			o.agent.ID = int64(i + 1)
			o.before = agentState{slot: last[i], counters: map[int64]portState{}}
			o.problems, o.now, o.rates = map[int64]string{o.agent.ID: ""}, map[int64]snapshot{}, map[int64]Rates{}
			o.clock.At = time.Unix(at, 0)
			if random.IntN(12) == 0 {
				o.err = ErrBusy
				continue
			}
			o.missed = at-last[i] == 2*slot
			r := unknown()
			if at-last[i] <= 2*slot {
				v := value{float64(random.IntN(1e9)), float64(random.IntN(1e6))}
				if random.IntN(50) == 0 {
					v = value{}
				}
				r[0], r[1] = v.in, v.out
				plain[at] = append(plain[at], v)
				if o.missed {
					plain[at-slot] = append(plain[at-slot], v)
				}
			}
			o.rates[o.agent.ID] = r
			last[i] = at
		}
		if err := store.save(ctx, layout, all, map[int64]agentState{1: all[0].before, 2: all[1].before}, at, time.Unix(at, 0)); err != nil {
			t.Fatal(err)
		}
		end = at
	}
	near := func(got, want, tolerance float64) bool { return math.Abs(got-want) <= tolerance }
	for _, w := range []Window{{begin, end, 300}, {begin, end, 1800}, {begin, end, 7200}, {begin, end, 86400}, {begin + 7200, end - 3600, 1800}, {closed(end, 86400) - 86400, closed(end, 86400), 86400}} {
		for _, step := range Steps { // the longest are complete
			if step.Seconds == w.Step && w.From%w.Step != 0 {
				w.From = closed(w.From, w.Step)
			}
		}
		points, err := store.Read(ctx, subject, Bits, w)
		if err != nil {
			t.Fatal(err)
		}
		sums := map[int64][]value{}
		var whole []value
		for at, parts := range plain {
			if at <= w.From || at > w.To {
				continue
			}
			v := value{}
			for _, p := range parts {
				v.in, v.out = v.in+p.in, v.out+p.out
			}
			period := closed(at+w.Step-1, w.Step)
			sums[period] = append(sums[period], v)
			whole = append(whole, v)
		}
		if len(points) != len(sums) {
			t.Fatalf("step %d: %d periods, want %d", w.Step, len(points), len(sums))
		}
		figures := func(all []value) (average, highest value) {
			for _, v := range all {
				average.in, average.out = average.in+v.in*8/float64(len(all)), average.out+v.out*8/float64(len(all))
				highest.in, highest.out = max(highest.in, v.in*8), max(highest.out, v.out*8)
			}
			return average, highest
		}
		for _, p := range points {
			all := sums[closed(p.Time+w.Step-1, w.Step)]
			average, highest := figures(all)
			if !near(p.In, average.in, 40) || !near(p.Out, average.out, 40) || p.MaxIn != highest.in || p.MaxOut != highest.out || p.Seconds != int64(len(all))*slot {
				t.Errorf("step %d at %d: %+v, want %+v %+v from %d", w.Step, p.Time, p, average, highest, len(all))
			}
		}
		average, highest := figures(whole)
		st := Summarise(points)
		seconds := float64(len(whole) * slot)
		if !near(st.AverageIn, average.in, 40) || !near(st.TotalIn, average.in*seconds, 40*seconds) || st.MaxIn != highest.in || st.MaxOut != highest.out || st.Seconds != int64(seconds) {
			t.Errorf("step %d: %+v, want %+v %+v", w.Step, st, average, highest)
		}
		all, err := store.Compare(ctx, Member, Bits, w)
		if err != nil {
			t.Fatal(err)
		}
		if c := all[subject]; c == nil || !near(c.AverageOut, average.out, 40) || !near(c.TotalOut, average.out*seconds, 40*seconds) || c.MaxIn != highest.in || c.Seconds != st.Seconds || c.Last != st.Last {
			t.Errorf("step %d in a list: %+v, want %+v", w.Step, c, st)
		}
		for _, width := range []int64{w.Step, 3 * w.Step} {
			series, err := store.All(ctx, Member, Bits, w, width)
			if err != nil {
				t.Fatal(err)
			}
			parts := map[int64][]value{}
			for period, all := range sums {
				wide := min(closed(period+width-1, width), w.To)
				parts[wide] = append(parts[wide], all...)
			}
			if len(series[subject]) != len(parts) || !slices.IsSortedFunc(series[subject], func(a, b Point) int { return int(a.Time - b.Time) }) {
				t.Errorf("step %d in points of %d: %d, want %d", w.Step, width, len(series[subject]), len(parts))
			}
			for _, p := range series[subject] {
				average, highest := figures(parts[p.Time])
				if !near(p.In, average.in, 40) || !near(p.Out, average.out, 40) || p.MaxIn != highest.in || p.MaxOut != highest.out || p.Seconds != int64(len(parts[p.Time]))*slot || !slices.Contains(Moments(w, width), p.Time) {
					t.Errorf("step %d in points of %d at %d: %+v, want %+v %+v", w.Step, width, p.Time, p, average, highest)
				}
			}
		}
		in, _, step, err := Percentile(func(w Window) ([]Point, error) { return store.Read(ctx, subject, Bits, w) }, Steps[0].Keep, w, points, 95, time.Unix(end, 0))
		if err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(whole, func(a, b value) int { return int(math.Copysign(1, a.in-b.in)) })
		above := 0
		for _, v := range whole {
			if v.in*8 > in {
				above++
			}
		}
		if step != slot || float64(above) > 0.05*float64(len(whole)) || float64(above) < 0.05*float64(len(whole))-1 {
			t.Errorf("step %d: %d of %d values lie above the 95th percentile of step %d", w.Step, above, len(whole), step)
		}
	}
}

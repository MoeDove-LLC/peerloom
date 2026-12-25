package traffic

import (
	"context"
	"sync"
	"testing"
	"time"
)

// TestFlowLoad writes the periods of a busy exchange: 300 members and 20,000
// pairs of port VLANs with traffic both ways. It measures how long one portion
// keeps others from writing, how large the rows are, and how long the pages
// take. The numbers in docs/conventions.md come from here.
func TestFlowLoad(t *testing.T) {
	const pairs, periods, portion = 20_000, 6, 2000 // samples in both directions, as a collector sends them
	l := newFlowLab(t, 300)
	var all []FlowPair
	for from := int64(1); from < 300 && len(all) < 2*pairs; from++ {
		for to := from + 1; to <= 300 && len(all) < 2*pairs; to++ {
			family := 4 + 2*int(from*to%7/6)
			all = append(all, flow(from, to, family, 40_000_000+from*to*1000), flow(to, from, family, 3_000_000+from*1000))
		}
	}
	empty, err := l.store.Size(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Somebody else writes all the time, as the reading of switches would.
	ctx, stop := context.WithCancel(t.Context())
	var worst time.Duration
	var other sync.WaitGroup
	other.Go(func() {
		for ctx.Err() == nil {
			began := time.Now()
			if _, err := l.store.db.ExecContext(ctx, `INSERT INTO progress (seconds, until) VALUES (1, 1) ON CONFLICT DO UPDATE SET until = until + 1`); err == nil {
				worst = max(worst, time.Since(began))
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
	var writing, summing time.Duration
	for i := range int64(periods) {
		at := flowDay + (i+1)*slot
		for from := 0; from < len(all); from += portion {
			began := time.Now()
			l.portion(FlowPortion{Time: at, Agents: []FlowAgent{flowSwitch}, Pairs: all[from:min(from+portion, len(all))]})
			writing += time.Since(began)
		}
		began := time.Now()
		if _, err := l.store.SumFlows(t.Context(), l.main); err != nil {
			t.Fatal(err)
		}
		summing += time.Since(began)
	}
	stop()
	other.Wait()
	full, err := l.store.Size(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Six periods of five minutes and one row in each longer step.
	room := func(table string) float64 {
		size, rows := 0.0, 0.0
		// The index has the pages of its own.
		if err := l.store.db.QueryRow(`SELECT (SELECT sum(pgsize) FROM dbstat WHERE name IN (?1, ?1 || '_high')), (SELECT count(*) FROM `+table+`)`, table).Scan(&size, &rows); err != nil {
			t.Fatal(err)
		}
		return size / rows
	}
	fine, coarse, members := room("flows_5m"), room("flows_30m"), room("flows_members")
	kept := pairs * (fine*2.5*288 + coarse*(15*48+62*12+400))
	t.Logf("%d pairs: writing a period takes %v in %d portions, summing it up %v; another writer waited %v at most", pairs, writing/periods, (len(all)+portion-1)/portion, summing/periods, worst)
	t.Logf("%.0f, %.0f and %.0f bytes a row, %.1f GB for all steps and %.1f GB a year for days of members; %.1f MB in this file", fine, coarse, members, kept/1e9, pairs*members*365/1e9, float64(full-empty)/1e6)
	if fine > 75 || coarse > 100 || members > 100 {
		t.Error("the size given in docs/conventions.md is wrong now")
	}
	if worst > 8*time.Second { // a writer gives up after ten; this machine may be busy with more than the test
		t.Errorf("another writer waited %v", worst)
	}
	for name, read := range map[string]func() error{
		"partners": func() error {
			_, err := l.store.Partners(t.Context(), FlowView{Member: 150}, Window{flowDay - 86400, flowDay + 1800, 1800}, false)
			return err
		},
		"pair": func() error {
			_, _, _, err := l.store.Pair(t.Context(), FlowView{Member: 1, Partner: 2}, nil, Bits, Window{flowDay - 86400, flowDay + 1800, slot}, false)
			return err
		},
	} {
		began := time.Now()
		if err := read(); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s in %v", name, time.Since(began))
	}
}

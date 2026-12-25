package api

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"peerloom/internal/traffic"
)

// numbers gives member 2, its port with two links, and the exchange a history of
// a hundred days in every step, as the store would have rolled it up.
func (l *trafficLab) numbers() {
	l.t.Helper()
	random := rand.New(rand.NewPCG(7, 7))
	now := time.Now()
	last := now.Unix() - now.Unix()%300
	first := last - last%86400 - 100*86400
	n := int((last - first) / 300)
	add := func(series map[traffic.Kind]int64, rate func(i int) (in, out float64)) {
		past, from := map[int64][]traffic.Past{}, []traffic.Past{}
		for i := range n {
			p := traffic.Past{End: first + int64(i+1)*300, Samples: 1, Average: traffic.NoRates()}
			p.Average[0], p.Average[1] = rate(i)
			p.Highest = p.Average
			from = append(from, p)
		}
		past[300] = from
		for s := 1; s < len(traffic.Steps); s++ {
			seconds := traffic.Steps[s].Seconds
			per := int(seconds / traffic.Steps[s-1].Seconds)
			to := []traffic.Past{}
			for i := 0; i+per <= len(from); i += per {
				p := traffic.Past{End: from[i+per-1].End, Average: traffic.NoRates(), Highest: traffic.NoRates()}
				for d := range 2 {
					sum, top := 0.0, 0.0
					for _, x := range from[i : i+per] {
						sum, top = sum+x.Average[d], max(top, x.Highest[d])
					}
					p.Average[d], p.Highest[d] = math.Round(sum/float64(per)), top
				}
				p.Samples = from[0].Samples * int64(per)
				to = append(to, p)
			}
			past[seconds], from = to, to
		}
		for kind, id := range series {
			subject, err := traffic.Resolve(l.t.Context(), l.DB, kind, id)
			if err != nil {
				l.t.Fatal(err)
			}
			if _, err := l.Traffic.AddPast(l.t.Context(), subject, past, now, false); err != nil {
				l.t.Fatal(err)
			}
		}
	}
	// Now and then somebody is very busy for five minutes.
	values := make([][4]float64, n)
	for i := range values {
		for k := range values[i] {
			values[i][k] = float64(random.IntN(30_000_000))
			if random.IntN(40) == 0 {
				values[i][k] *= 1 + 3*random.Float64()
			}
			values[i][k] = math.Round(values[i][k])
		}
	}
	add(map[traffic.Kind]int64{traffic.Link: 1}, func(i int) (float64, float64) { return values[i][0], values[i][1] })
	add(map[traffic.Kind]int64{traffic.Link: 2}, func(i int) (float64, float64) { return values[i][2], values[i][3] })
	add(map[traffic.Kind]int64{traffic.MemberPort: 1, traffic.Member: 2, traffic.Exchange: 1}, func(i int) (float64, float64) { return values[i][0] + values[i][2], values[i][1] + values[i][3] })
}

// TestNumbersAgree looks at the traffic of one member on every page and address
// that shows it. Whoever compares two of them for the same time must find the
// same total, average and highest value.
func TestNumbersAgree(t *testing.T) {
	l := newTrafficLab(t)
	l.numbers()
	type figures struct{ total, average, peak TrafficPair }
	of := func(s *TrafficStats) figures {
		if s == nil {
			t.Fatal("no values")
		}
		return figures{s.Total, s.Average, s.Peak}
	}
	nan := trafficNumber(math.NaN()) // not shown there
	look := func(say func(string, ...any)) {
		same := func(what string, got, want figures) {
			t.Helper()
			pairs := [][2]trafficNumber{{got.total.In, want.total.In}, {got.total.Out, want.total.Out}, {got.average.In, want.average.In}, {got.average.Out, want.average.Out}, {got.peak.In, want.peak.In}, {got.peak.Out, want.peak.Out}}
			for i, x := range pairs {
				// Answers are rounded to whole bits and bytes.
				if a, b := float64(x[0]), float64(x[1]); !math.IsNaN(a) && math.Abs(a-b) > 2+b*1e-6 {
					say("%s: %s is %.0f, on the page of the member %.0f (%+.2f%%)", what, []string{"total in", "total out", "average in", "average out", "highest in", "highest out"}[i], a, b, 100*(a-b)/b)
				}
			}
		}
		series := func(path string) (s TrafficSeries) {
			t.Helper()
			l.must(200, "op", "GET", path, nil, &s)
			return s
		}
		for _, period := range []string{"day", "week", "month", "year"} {
			member := series("/traffic/members/2?period=" + period)
			want := of(member.Stats)
			same(period+", port", of(series("/traffic/ports/1?period="+period).Stats), want)
			same(period+", exchange", of(series("/traffic/exchange?period="+period).Stats), want)
			var ports struct{ Items []TrafficPort }
			l.must(200, "op", "GET", "/traffic/members/2/ports?period="+period, nil, &ports)
			same(period+", ports of the member", of(ports.Items[0].Stats), want)
			var all struct{ Items []ReportsMember }
			l.must(200, "op", "GET", "/traffic/members?period="+period, nil, &all)
			same(period+", page of all members", figures{all.Items[0].Total, TrafficPair{nan, nan}, all.Items[0].Highest}, want)
			var use struct{ Items []TrafficUse }
			l.must(200, "op", "GET", "/traffic/utilisation?period="+period, nil, &use)
			same(period+", utilisation", figures{TrafficPair{nan, nan}, use.Items[0].Average, use.Items[0].Peak}, want)
			if period == "day" || period == "week" {
				l.must(200, "op", "PUT", "/reports/full", obj{"weekday": map[string]string{"day": "daily", "week": "monday"}[period], "percent": 1, "version": l.version("report_full")}, nil)
				var full reportAnswer[TrafficUse]
				l.must(200, "op", "GET", "/reports/full", nil, &full)
				same(period+", report", figures{TrafficPair{nan, nan}, full.Items[0].Average, full.Items[0].Peak}, want)
			}
			// The same range, as other sites ask for it.
			var graph struct{ Statistics map[string]float64 }
			l.must(200, "op", "GET", fmt.Sprintf("/grapher/customer?id=2&type=json&start=%d&end=%d", member.Start, member.End), nil, &graph)
			free := of(series(fmt.Sprintf("/traffic/members/2?start=%d&end=%d", member.Start, member.End)).Stats)
			x := func(name string) trafficNumber { return trafficNumber(graph.Statistics[name]) }
			same(period+", address of the graph", figures{TrafficPair{x("totalin") / 8, x("totalout") / 8}, TrafficPair{x("averagein"), x("averageout")}, TrafficPair{x("maxin"), x("maxout")}}, free)
		}
		// The ranking takes whole days.
		for period, days := range map[string]int64{"day": 1, "week": 7, "month": 30} {
			var rank struct {
				Items []TrafficRank
				First string
			}
			l.must(200, "op", "GET", "/traffic/ranking?period="+period, nil, &rank)
			from, err := time.Parse(time.DateOnly, rank.First)
			if err != nil {
				t.Fatal(err)
			}
			member := series(fmt.Sprintf("/traffic/members/2?start=%d&end=%d", from.Unix(), from.Unix()+days*86400))
			same(period+", ranking", figures{rank.Items[0].Total, rank.Items[0].Average, rank.Items[0].Peak}, of(member.Stats))
		}
		var months []mrtgMonth
		l.must(200, "op", "GET", "/v4/statistics/overall-by-month", nil, &months)
		for _, m := range months[2:] {
			whole := of(series(fmt.Sprintf("/traffic/exchange?start=%d&end=%d", m.StartTs, m.EndTs+1)).Stats)
			if want := max(whole.peak.In, whole.peak.Out); math.Abs(float64(m.Max-want)) > 1 && len(months) > 0 {
				say("%s: highest of the month %.0f, on the page of traffic %.0f", m.Start, m.Max, want)
			}
		}
	}
	// Whatever began before a round time and ended after it saw two windows.
	for {
		var wrong []string
		began := time.Now().Unix() / 300
		look(func(format string, args ...any) { wrong = append(wrong, fmt.Sprintf(format, args...)) })
		if time.Now().Unix()/300 != began {
			continue
		}
		for _, x := range wrong {
			t.Error(x)
		}
		return
	}
}

// TestSmallRates: one faulty frame in an hour is little for each second, but not
// nothing.
func TestSmallRates(t *testing.T) {
	for v, want := range map[trafficNumber]string{0: "0", 1.0 / 3600: "0.000278", 0.0033333: "0.003333", 1.23456: "1.235", 999.9: "999.9", 1e12: "1000000000000", trafficNumber(math.NaN()): "null"} {
		if b, err := json.Marshal(v); err != nil || string(b) != want {
			t.Errorf("%v became %s, %v", float64(v), b, err)
		}
	}
}

// TestImportedDaysCountOnce brings over what the files of the older collector
// hold: the days of a pair, and those of one of its members alone. The list of
// all members must not add up the two.
func TestImportedDaysCountOnce(t *testing.T) {
	h := newFlowsLab(t)
	now := time.Now()
	today := now.Unix() - now.Unix()%86400
	var who [2]traffic.Subject
	for i, id := range []int64{2, 3} {
		var err error
		if who[i], err = traffic.Resolve(t.Context(), h.DB, traffic.Member4, id); err != nil {
			t.Fatal(err)
		}
	}
	const days, day = 10, int64(86400)
	past, pairs := map[int64][]traffic.Past{}, []traffic.PastPair{}
	for i := range int64(days) {
		p := traffic.Past{End: today - i*day, Samples: 288, Average: traffic.NoRates(), Highest: traffic.NoRates()}
		p.Average[0], p.Average[1], p.Highest[0], p.Highest[1] = 100, 200, 300, 400
		past[day] = append(past[day], p)
		pairs = append(pairs, traffic.PastPair{End: p.End, Bytes: [2]int64{100 * day, 200 * day}, Packets: [2]int64{-1, -1}})
	}
	if _, err := h.Traffic.AddPast(t.Context(), who[0], past, now, false); err != nil {
		t.Fatal(err)
	}
	if n, err := h.Traffic.AddPastPairs(t.Context(), who[0], who[1], pairs, now, false); err != nil || n != days {
		t.Fatal(n, err)
	}
	var got struct{ Items []FlowsMember }
	for _, q := range []string{"?period=month", "?period=year", fmt.Sprintf("?start=%d&end=%d", today-days*day, today)} {
		h.must(200, "op", "GET", "/traffic/partners"+q, nil, &got)
		if len(got.Items) != 2 || got.Items[0].Sum != days*300*86400 || got.Items[1].Sum != days*300*86400 {
			t.Errorf("%s: %+v, want %d for both", q, got.Items, days*300*day)
		}
	}
}

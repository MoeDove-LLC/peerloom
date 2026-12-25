package api

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"peerloom/internal/traffic"
)

// What came over from the older system shows wherever its series does. It kept
// five minutes for two days only, so a day last week has values of half hours.
func TestTrafficOfTheOlderSystem(t *testing.T) {
	l := newTrafficLab(t)
	ctx, begin := t.Context(), time.Now().Add(-20*time.Minute)
	var state struct{ History TrafficHistory }
	history := func(want TrafficHistory) {
		t.Helper()
		if c := l.call("op", "GET", "/traffic/collection", nil, &state); c != 200 || state.History != want {
			t.Errorf("%d: %+v, want %+v", c, state.History, want)
		}
	}
	history(TrafficHistory{})
	l.exec(`INSERT INTO settings (key, value) VALUES ('legacy.numbers', '{}')`)
	history(TrafficHistory{Expected: true})

	past := map[int64][]traffic.Past{}
	for step, rows := range map[int64]int64{300: 600, 1800: 700, 7200: 775, 86400: 797} {
		for n := range rows {
			p := traffic.Past{End: begin.Unix()/step*step - n*step, Samples: step / 300, Average: traffic.NoRates(), Highest: traffic.NoRates()}
			p.Average[0], p.Average[1], p.Highest[0], p.Highest[1] = 1e6, 2e6, 3e6, 4e6
			past[step] = append(past[step], p)
		}
	}
	member, err := traffic.Resolve(ctx, l.DB, traffic.Member, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Traffic.AddPast(ctx, member, past, begin, false); err != nil {
		t.Fatal(err)
	}
	history(TrafficHistory{Expected: true, Series: 1, Since: begin.Unix()/86400*86400 - 797*86400})
	l.measure(begin, 5)

	get := func(who, query string) (s TrafficSeries) {
		t.Helper()
		if c := l.call(who, "GET", "/traffic/members/2?"+query, nil, &s); c != 200 {
			t.Fatalf("%s: %d", query, c)
		}
		return s
	}
	s := get("mgr", "period=day")
	last := s.Points[len(s.Points)-1]
	if s.Step != 300 || s.Older == 0 || s.Older >= s.LastAt || s.Points[0][1] != 8e6 || last[1] != 240e6 || s.Stats.Current.In != 240e6 {
		t.Errorf("the last day: steps of %d, older until %d, last at %d, from %v to %v", s.Step, s.Older, s.LastAt, s.Points[0], last)
	}
	if s = get("mgr", "period=week"); s.Stats.PercentileOf != 1800 || s.Older == 0 || s.Points[0][3] != 24e6 {
		t.Errorf("the last week: 95th percentile of steps of %d, %v", s.Stats.PercentileOf, s.Points[0])
	}
	midnight := begin.Unix() / 86400 * 86400
	for _, c := range []struct{ from, to, step int64 }{{midnight - 5*86400, midnight - 4*86400, 1800}, {midnight - 40*86400, midnight - 39*86400, 7200}, {midnight - 200*86400, midnight - 190*86400, 86400}, {midnight - 200*86400 + 3600, midnight - 200*86400 + 7200, 86400}} {
		s = get("op", fmt.Sprintf("start=%d&end=%d", c.from, c.to))
		if whole := (s.End - s.Start) / c.step; s.Step != c.step || int64(len(s.Points)) != whole || whole < 1 || s.Start%c.step != 0 || s.Points[0][1] != 8e6 || s.Older != s.End || s.Stats.Measured != 1 {
			t.Errorf("from %d to %d: %d values in steps of %d from %d to %d", c.from, c.to, len(s.Points), s.Step, s.Start, s.End)
		}
	}
	// The addresses that other sites use answer from the same values.
	w := l.get("op", "", fmt.Sprintf("/grapher/customer?id=2&type=log&start=%d&end=%d", midnight-5*86400, midnight-4*86400))
	var rows [][5]float64
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 48 || rows[0] != [5]float64{float64(midnight - 5*86400 + 1800), 8e6, 16e6, 24e6, 32e6} {
		t.Errorf("%v, %d rows: %v", err, len(rows), rows[:min(1, len(rows))])
	}
	w = l.get("op", "", "/grapher/customer?id=2&type=log&period=year")
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) < 366 {
		t.Errorf("a year: %v, %d rows", err, len(rows))
	}
	// The page of all members reads every series at once, in steps of its own.
	for _, period := range []string{"day", "week", "month", "year"} {
		var all Page[struct {
			ID             int64
			Highest, Total TrafficPair
		}]
		if c := l.call("op", "GET", "/traffic/members?period="+period, nil, &all); c != 200 || len(all.Items) == 0 || all.Items[0].ID != 2 {
			t.Fatalf("%s: %d %+v", period, c, all)
		}
		one, x := get("op", "period="+period).Stats, all.Items[0]
		if x.Highest != one.Peak || math.Abs(float64(x.Total.Out/one.Total.Out)-1) > 0.02 {
			t.Errorf("%s: all members say %+v, the member %+v and %+v", period, x, one.Peak, one.Total)
		}
	}
	// A list of ports asks for each of them by itself.
	link, err := traffic.Resolve(ctx, l.DB, traffic.Link, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Traffic.AddPast(ctx, link, past, begin, false); err != nil {
		t.Fatal(err)
	}
	var ports Page[TrafficPort]
	if c := l.call("mgr", "GET", fmt.Sprintf("/traffic/members/2/ports?start=%d&end=%d", midnight-5*86400, midnight-4*86400), nil, &ports); c != 200 || ports.Items[0].Links[0].Stats == nil || ports.Items[0].Links[0].Stats.Average.In != 8e6 || ports.Items[0].Links[1].Stats != nil {
		t.Errorf("%d %+v", c, ports.Items)
	}
}

// The older system wrote down twice what members exchanged: by the day in its
// database, and in the files of its collector. Both come over, and count once.
func TestOlderSamplesCountOnce(t *testing.T) {
	h := newFlowsLab(t)
	ctx, today := t.Context(), time.Now().UTC().Truncate(24*time.Hour)
	in, err := h.Traffic.ImportDays(ctx)
	if err != nil {
		t.Fatal(err)
	}
	of := map[int64]traffic.Subject{}
	for _, id := range []int64{2, 3} {
		if of[id], err = traffic.Resolve(ctx, h.DB, traffic.Member4, id); err != nil {
			t.Fatal(err)
		}
	}
	for d := range 5 {
		if err := in.Add(ctx, traffic.FlowDay{End: today.AddDate(0, 0, -2-d).Unix(), Of: of[2], With: of[3], In: 10 * mega, Out: 100 * mega, MaxIn: 1000, MaxOut: 2000}); err != nil {
			t.Fatal(err)
		}
	}
	if err := in.Commit(); err != nil {
		t.Fatal(err)
	}
	check := func(what string, protocols int) {
		t.Helper()
		for _, period := range []string{"month", "year"} {
			var members struct{ Items []FlowsMember }
			h.must(200, "op", "GET", "/traffic/partners?period="+period, nil, &members)
			if len(members.Items) != 2 || math.Abs(float64(members.Items[0].Sum)-550*mega) > mega || math.Abs(float64(members.Items[1].Sum)-550*mega) > mega {
				t.Errorf("%s, %s: %+v", what, period, members.Items)
			}
		}
		var one TrafficSeries
		h.must(200, "op", "GET", "/traffic/members/2?period=month", nil, &one)
		if len(one.Protocols) != protocols {
			t.Errorf("%s: IP versions to choose from: %v", what, one.Protocols)
		}
	}
	check("days alone", 0) // there is no chart that could show one IP version
	// The files hold the same days for one of the two members.
	past := map[int64][]traffic.Past{}
	for d := range int64(5) {
		p := traffic.Past{End: today.Unix() - (2+d)*86400, Samples: 288, Average: traffic.NoRates(), Highest: traffic.NoRates()}
		p.Average[0], p.Average[1] = 100*mega/86400., 10*mega/86400.
		p.Highest[0], p.Highest[1] = 2000, 1000
		past[86400] = append(past[86400], p)
		for _, step := range []int64{1800, 7200} {
			for end := p.End; end > p.End-86400; end -= step {
				q := p
				q.End, q.Samples = end, step/300
				past[step] = append(past[step], q)
			}
		}
	}
	if _, err := h.Traffic.AddPast(ctx, of[2], past, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	check("days and files", 2)
	var one, pair TrafficSeries
	h.must(200, "op", "GET", "/traffic/members/2?period=month&protocol=ipv4", nil, &one)
	if !one.Sampled || one.Older == 0 || math.Abs(float64(one.Stats.Total.In)-500*mega) > mega {
		t.Errorf("a member: %+v, until %d", one.Stats, one.Older)
	}
	h.must(200, "mgr", "GET", "/traffic/members/2/partners/3?period=week", nil, &pair)
	if pair.Older != today.AddDate(0, 0, -2).Unix() {
		t.Errorf("a pair does not say that its days come from the older system: %d", pair.Older)
	}
}

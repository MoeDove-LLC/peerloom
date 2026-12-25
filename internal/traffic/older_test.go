package traffic

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

// flat is a history with the same value in every period, as long as MRTG kept
// each length, up to the given moment.
func flat(until int64, bytes float64) map[int64][]Past {
	out := map[int64][]Past{}
	for step, rows := range map[int64]int64{300: 600, 1800: 700, 7200: 775, 86400: 797} {
		for n := range rows {
			p := Past{End: closed(until, step) - n*step, Samples: step / slot, Average: NoRates(), Highest: NoRates()}
			p.Average[0], p.Average[1], p.Highest[0], p.Highest[1] = bytes, bytes/2, 2*bytes, bytes
			out[step] = append(out[step], p)
		}
	}
	return out
}

// The day of the move holds both: what the other program measured in the morning
// and what the switches said after that.
func TestHistoryGoesOnWithOwnValues(t *testing.T) {
	l := newLab(t)
	ctx := t.Context()
	link, err := Resolve(ctx, l.main, Link, 1)
	if err != nil {
		t.Fatal(err)
	}
	begin := l.now // noon
	if n, err := l.store.AddPast(ctx, link, flat(begin.Unix(), 5000), begin, false); err != nil || n != 600-2+700-1+775-1+797 {
		t.Fatalf("%d rows, %v", n, err)
	}
	poll := func(times int) {
		for range times {
			if _, err := l.poller.Run(ctx); err != nil {
				t.Fatal(err)
			}
			l.pass(5 * time.Minute)
		}
	}
	poll(4)
	// Somebody runs the import once more. Nothing comes between own values.
	if n, err := l.store.AddPast(ctx, link, flat(l.now.Unix(), 5000), l.now, false); err != nil || n != 4 {
		t.Errorf("a second import after the first readings: %d rows, %v; want the ten minutes before them, and the half hour and the two hours that end with them", n, err)
	}
	poll(145)
	midnight := begin.Truncate(24*time.Hour).Unix() + 86400
	day, err := l.store.Read(ctx, link, Bits, Window{From: midnight - 3*86400, To: midnight, Step: 86400})
	if err != nil || len(day) != 3 {
		t.Fatalf("%+v %v", day, err)
	}
	// Half a day of 5000 bytes and half a day of 1000.
	if d := day[2]; d.In != 8*3000 || d.Seconds != 86400 || d.MaxIn != 80_000 || d.Older || !day[1].Older || day[1].In != 40_000 {
		t.Errorf("the day of the move: %+v; the day before: %+v", d, day[1])
	}
	if first, err := l.store.First(ctx, link); err != nil || first != midnight-86400-797*86400 {
		t.Errorf("the history begins at %d, %v", first, err)
	}
}

// Somebody imports a day after Peerloom began, when the periods in which it began
// are over. What came before its first value belongs into them.
func TestHistoryThatComesLater(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	midnight := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC).Unix()
	began, now := midnight+8*3600+1200, time.Unix(midnight+34*3600+60, 0) // from 08:20 to ten the next day
	who := Subject{Exchange, 1, ""}
	if _, err := s.db.Exec(`INSERT INTO subjects (id, kind, ref) VALUES (1, 'exchange', 1);
		WITH RECURSIVE n (time) AS (SELECT ?1 + 300 UNION ALL SELECT time + 300 FROM n WHERE time + 300 <= ?2)
		INSERT INTO rates_5m (subject, time, present, expected, bytes_in, bytes_out) SELECT 1, time, 2, 2, 3000, 3000 FROM n`, began, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Maintain(ctx, now); err != nil {
		t.Fatal(err)
	}
	past := flat(now.Unix(), 1000) // MRTG went on
	if n, err := s.AddPast(ctx, who, past, now, true); err != nil || n == 0 {
		t.Fatalf("%d %v", n, err)
	}
	if v, err := s.Read(ctx, who, Bits, Window{midnight, midnight + 86400, 86400}); err != nil || len(v) != 1 || v[0].Seconds != 86400-(began-midnight) {
		t.Errorf("a dry run left %+v, %v", v, err)
	}
	if _, err := s.AddPast(ctx, who, past, now, false); err != nil {
		t.Fatal(err)
	}
	want := 8 * float64(1000*(began-midnight)+3000*(midnight+86400-began))
	for _, step := range Steps {
		v, err := s.Read(ctx, who, Bits, Window{midnight, midnight + 86400, step.Seconds})
		if err != nil {
			t.Fatal(err)
		}
		// Averages are whole bytes per second, so a day may be off by one of them.
		if st := Summarise(v); st.Seconds != 86400 || math.Abs(st.TotalIn-want) > 8*86400 || st.MaxIn != 24_000 {
			t.Errorf("the first day in steps of %d: %+v, want a sum of %v", step.Seconds, st, want)
		}
		for _, v := range v {
			if v.Older != (v.Time <= began) || v.Whole != 1 {
				t.Errorf("steps of %d: %+v", step.Seconds, v)
			}
		}
	}
	if n, err := s.AddPast(ctx, who, past, now, false); err != nil || n != 0 {
		t.Errorf("a second time adds %d values, %v", n, err)
	}
}

// The files were copied early, and once more on the day after. The periods in
// which the first copy ends become whole.
func TestHistoryThatComesInTwoParts(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	midnight := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC).Unix()
	who := Subject{Exchange, 1, ""}
	early := flat(midnight+9*3600+2400, 1000)
	early[1800] = append(early[1800], Past{End: midnight + 10*3600, Samples: 2, Average: early[1800][0].Average, Highest: early[1800][0].Highest})
	early[7200] = append(early[7200], Past{End: midnight + 10*3600, Samples: 20, Average: early[1800][0].Average, Highest: early[1800][0].Highest})
	if _, err := s.AddPast(ctx, who, early, time.Unix(midnight+11*3600, 0), false); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(midnight+34*3600, 0)
	if _, err := s.Maintain(ctx, now); err != nil {
		t.Fatal(err)
	}
	late := flat(now.Unix(), 1000)
	if n, err := s.AddPast(ctx, who, late, now, false); err != nil || n == 0 {
		t.Fatalf("%d %v", n, err)
	}
	for _, step := range Steps {
		v, err := s.Read(ctx, who, Bits, Window{midnight, midnight + 86400, step.Seconds})
		if st := Summarise(v); err != nil || st == nil || st.Seconds != 86400 || st.TotalIn != 8000*86400 {
			t.Errorf("the day in steps of %d: %+v, %v", step.Seconds, st, err)
		}
	}
	for _, again := range []map[int64][]Past{late, early} {
		if n, err := s.AddPast(ctx, who, again, now, false); err != nil || n != 0 {
			t.Errorf("once more adds %d values, %v", n, err)
		}
	}
}

func TestWindowsReachBackToOlderValues(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	older, own := Subject{Member, 1, "x"}, Subject{Member, 2, "x"}
	if _, err := s.AddPast(ctx, older, flat(now.Unix(), 5000), now, false); err != nil {
		t.Fatal(err)
	}
	// The other one was measured here since yesterday at three.
	since := now.Add(-21 * time.Hour).Unix()
	if _, err := s.db.Exec(`INSERT INTO subjects (id, kind, ref, mark) VALUES (50, 'member', 2, 'x');
		INSERT INTO rates_5m (subject, time, present, expected, bytes_in, bytes_out) VALUES (50, ?1 + 300, 1, 1, 1, 1);
		INSERT INTO rates_30m (subject, time, samples, present, expected, bytes_in, bytes_out) VALUES (50, ?1 + 1800, 1, 1, 1, 1, 1);
		INSERT INTO rates_1d (subject, time, samples, present, expected, bytes_in, bytes_out) VALUES (50, ?2, 1, 1, 1, 1, 1)`, since, closed(now.Unix(), 86400)); err != nil {
		t.Fatal(err)
	}
	ago := func(d time.Duration) int64 { return now.Add(-d).Unix() }
	for _, c := range []struct {
		what     string
		subject  Subject
		from, to int64
		step     int64
		want     int64
	}{
		{"the last day", older, ago(day), now.Unix(), 300, 300},
		{"three days, of which the files had two in detail", older, ago(3 * day), now.Unix(), 300, 1800},
		{"a day last week", older, ago(6 * day), ago(5 * day), 300, 1800},
		{"an hour a month ago", older, ago(30 * day), ago(30*day - time.Hour), 1800, 7200},
		{"a week half a year ago", older, ago(180 * day), ago(173 * day), 7200, 86400},
		{"years", older, ago(700 * day), now.Unix(), 86400, 86400},
		{"before all values", older, ago(3000 * day), ago(2990 * day), 300, 300},
		{"a day that began before the first own value", own, ago(day), now.Unix(), 300, 300},
		{"the hour before the first own value", own, since - 3600, since, 300, 300},
		{"somebody without values", Subject{Member, 3, "x"}, ago(6 * day), now.Unix(), 300, 300},
	} {
		if w, err := s.Coarser(ctx, c.subject, Window{c.from, c.to, c.step}); err != nil || w != (Window{c.from, c.to, c.want}) {
			t.Errorf("%s: %+v %v, want steps of %d", c.what, w, err, c.want)
		}
	}
	// A percentile of the last week must not come from two days of it.
	w := Window{ago(7 * day), now.Unix(), 1800}
	read := func(w Window) ([]Point, error) { return s.Read(ctx, older, Bits, w) }
	shown, err := s.Read(ctx, older, Bits, w)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, step, err := Percentile(read, Steps[0].Keep, w, shown, 95, now); err != nil || step != 1800 {
		t.Errorf("the percentile of a week is made from steps of %d, %v", step, err)
	}
	w.From = ago(40 * time.Hour)
	if shown, err = s.Read(ctx, older, Bits, w); err != nil {
		t.Fatal(err)
	}
	if _, _, step, err := Percentile(read, Steps[0].Keep, w, shown, 95, now); err != nil || step != slot {
		t.Errorf("that of 40 hours from steps of %d, %v", step, err)
	}
}

func TestAddPastRefusesAndBounds(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	who := Subject{Exchange, 1, ""}
	p := Past{End: now.Unix() - 6*3600, Samples: 1, Average: NoRates(), Highest: NoRates()}
	p.Average[0], p.Average[1], p.Average[6] = math.Inf(1), 1e30, 0.0625
	odd := p
	odd.End++
	if _, err := s.AddPast(ctx, who, map[int64][]Past{300: {odd}}, now, false); err == nil {
		t.Error("a period that ends at no round time was stored")
	}
	old := p
	old.End -= 20 * 86400 // longer than five minutes are kept
	if n, err := s.AddPast(ctx, who, map[int64][]Past{300: {p, old}}, now, false); err != nil || n != 1 {
		t.Fatalf("%d rows, %v", n, err)
	}
	var in, out, errors any
	if err := s.db.QueryRow(`SELECT bytes_in, bytes_out, errors_in FROM rates_5m`).Scan(&in, &out, &errors); err != nil || in != nil || out != nil || errors != int64(62_500) {
		t.Errorf("stored %v, %v and %v, %v", in, out, errors, err)
	}
}

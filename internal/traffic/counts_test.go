package traffic

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

// TestRareErrors gives a port one faulty frame an hour for three days. Every step
// has to say how many there were, or the page of the port and the report name
// different numbers for the same time.
func TestRareErrors(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l := &Layout{Agents: []Agent{{ID: 1}}, Ports: []Port{{ID: 7, SwitchID: 1}}}
	first := closed(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC).Unix(), 86400)
	const days = 3
	states := map[int64]agentState{}
	for n := int64(1); n <= days*288; n++ {
		at, r := first+n*slot, Rates{}
		if n%12 == 5 {
			r[2*int(Errors)], r[2*int(Discards)+1] = 1.0/slot, 1.0/slot
		}
		o := outcome{agent: l.Agents[0], before: states[1], clock: clock{At: time.Unix(at, 0)}, problems: map[int64]string{7: ""}, rates: map[int64]Rates{7: r}}
		if err := s.save(ctx, l, []outcome{o}, states, at, time.Unix(at, 0)); err != nil {
			t.Fatal(err)
		}
		states[1] = agentState{slot: at}
	}
	port := l.Ports[0].Subjects()[0]
	for _, step := range Steps {
		for _, c := range []Category{Errors, Discards} {
			points, err := s.Read(ctx, port, c, Window{first, first + days*86400, step.Seconds})
			if err != nil {
				t.Fatal(err)
			}
			st := Summarise(points)
			if got := st.TotalIn + st.TotalOut; math.Abs(got-days*24) > 1 {
				t.Errorf("%s in steps of %d seconds: %.1f frames, there were %d", c, step.Seconds, got, days*24)
			}
		}
	}
}

// TestCountsOfBefore opens a file whose rates of errors are in thousandths.
func TestCountsOfBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traffic.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM schema_migrations WHERE name = '0005_counts'; INSERT INTO rates_5m (subject, time, present, expected, bytes_in, packets_in, errors_in) VALUES (1, 300, 1, 1, 5, 5, 3), (1, 600, 1, 1, 5, 5, 0);
		INSERT INTO rates_1d (subject, time, samples, present, expected, bytes_in, discards_in, max_discards_in, errors_in, max_errors_in) VALUES (1, 86400, 288, 1, 1, 5, 0, 7, NULL, NULL)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got string
	if err := s.db.QueryRow(`SELECT (SELECT group_concat(concat_ws(' ', bytes_in, packets_in, errors_in), ', ') FROM rates_5m) || ', ' || (SELECT concat_ws(' ', bytes_in, discards_in, max_discards_in, coalesce(errors_in, 'null'), coalesce(max_errors_in, 'null')) FROM rates_1d)`).Scan(&got); err != nil || got != "5 5 3000, 5 5 0, 5 0 7000 null null" {
		t.Errorf("%q, %v", got, err)
	}
}

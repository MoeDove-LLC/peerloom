package traffic

import (
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"peerloom/internal/db"
)

func answered(received int64, low, median, high float64) Answers {
	return Answers{Sent: 20, Received: received, Low: low, Median: median, High: high}
}

var silence = Answers{Sent: 20, Low: math.NaN(), Median: math.NaN(), High: math.NaN()}

func latencyStore(t *testing.T) *Store {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func latencyMain(t *testing.T) *sql.DB {
	d, err := db.Open(filepath.Join(t.TempDir(), "main.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestLatencyPeriods(t *testing.T) {
	s, a := latencyStore(t), Address{7, 4, "2 x 1"}
	midnight := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC).Unix()
	add := func(at int64, r Answers) {
		t.Helper()
		if err := s.AddLatency(t.Context(), at, Probe{Source: "192.0.2.1", LastAt: at, Targets: 1}, map[Address]Answers{a: r}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(from, to, step int64) string {
		t.Helper()
		list, err := s.ReadLatency(t.Context(), a, Window{from, to, step})
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, x := range list {
			out += fmt.Sprintf("%d:%d %d/%d %g %g %g|", (x.Time-midnight)/60, x.Rounds, x.Received, x.Sent, x.Low, x.Median, x.High)
		}
		return out
	}
	// Two good rounds, one that was not measured, one without any answer.
	add(midnight+300, answered(20, 200, 300, 900))
	add(midnight+600, answered(10, 250, 600, 700))
	add(midnight+1200, silence)
	if got, want := read(midnight, midnight+1200, 300), "5:1 20/20 200 300 900|10:1 10/20 250 600 700|20:1 0/20 NaN NaN NaN|"; got != want {
		t.Errorf("five minutes: %s", got)
	}
	// The median counts every answer once, and silence has none. The period goes on and ends now.
	if got, want := read(midnight, midnight+1200, 1800), "20:3 30/60 200 400 900|"; got != want {
		t.Errorf("half an hour so far: %s", got)
	}
	if got, want := read(midnight, midnight+86400, 86400), "1440:3 30/60 200 400 900|"; got != want {
		t.Errorf("the day: %s", got)
	}
	// What comes late, or again, changes the sums once.
	add(midnight+900, answered(20, 100, 200, 400))
	add(midnight+900, answered(20, 1, 1, 1))
	add(midnight+1800, silence)
	add(midnight+2100, silence)
	if got, want := read(midnight, midnight+7200, 1800), "30:5 50/100 100 320 900|60:1 0/20 NaN NaN NaN|"; got != want {
		t.Errorf("half hours after a late report: %s", got)
	}
	// Whole periods of the past end where the window ends.
	if got, want := read(midnight, midnight+1800, 1800), "30:5 50/100 100 320 900|"; got != want {
		t.Errorf("one half hour: %s", got)
	}
	if last, err := s.LastLatency(t.Context(), a); err != nil || last != midnight+2100 {
		t.Errorf("last: %d %v", last-midnight, err)
	}
	if last, _ := s.LastLatency(t.Context(), Address{7, 4, "3 x 1"}); last != 0 {
		t.Error("the next holder of the port sees the values of the one before")
	}
	now, err := s.LatestLatency(t.Context())
	if err != nil || len(now) != 1 || now[a].Time != midnight+2100 || now[a].Lost() != 1 {
		t.Errorf("latest: %v %v", now, err)
	}
	for member, want := range map[int64]int64{2: midnight, 22: 0} {
		if first, err := s.FirstLatency(t.Context(), member); err != nil || first != want {
			t.Errorf("member %d has values since %d %v", member, first, err)
		}
	}
	probes, err := s.Probes(t.Context())
	if err != nil || len(probes) != 1 || probes[0].Time != midnight+2100 || probes[0].FirstAt != midnight+300 || probes[0].Targets != 1 {
		t.Errorf("probes: %+v %v", probes, err)
	}
}

// Fine rows go when they are old, the days stay, and a clock that is far
// behind for a moment does not empty a day that was measured.
func TestLatencyIsKept(t *testing.T) {
	s, d, now := latencyStore(t), latencyMain(t), time.Date(2026, 5, 20, 1, 0, 0, 0, time.UTC)
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind) VALUES (2,'A','a','A','full'); INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i');
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'LAN',10,'lan'); INSERT INTO ports (id,member_id) VALUES (1,2); INSERT INTO port_vlans (id,port_id,vlan_id) VALUES (7,1,1)`); err != nil {
		t.Fatal(err)
	}
	marks, err := Marks(t.Context(), d)
	if err != nil || marks[7] == "" {
		t.Fatal(marks, err)
	}
	living, gone := Address{7, 4, marks[7]}, Address{8, 6, "2 x 1"}
	old := now.Add(-15 * day).Truncate(day)
	for i := range int64(4) {
		if err := s.AddLatency(t.Context(), old.Unix()+300*(i+1), Probe{Source: "a", LastAt: now.Unix()}, map[Address]Answers{living: answered(20, 1, 2, 3), gone: answered(20, 1, 2, 3)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddLatency(t.Context(), now.Unix(), Probe{Source: "a", LastAt: now.Unix()}, map[Address]Answers{living: answered(20, 1, 2, 3)}); err != nil {
		t.Fatal(err)
	}
	text, err := s.Maintain(t.Context(), now)
	if err != nil || text[:29] != "0 series, 8 old rows deleted," {
		t.Errorf("%q %v", text, err)
	}
	count := func(table string) (n int) {
		t.Helper()
		if err := s.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if a, b, c := count("latency_5m"), count("latency_30m"), count("latency_1d"); a != 1 || b != 3 || c != 3 {
		t.Errorf("rows left: %d %d %d", a, b, c)
	}
	if err := s.AddLatency(t.Context(), old.Unix()+1500, Probe{Source: "a", LastAt: now.Unix()}, map[Address]Answers{living: silence}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ReadLatency(t.Context(), living, Window{old.Unix(), old.Unix() + 86400, 86400})
	if err != nil || len(list) != 1 || list[0].Rounds != 4 || list[0].Received != 80 {
		t.Errorf("the day in the past: %+v %v", list, err)
	}
	if n, err := s.Forget(t.Context(), d, now.Add(30*day)); err != nil || n != 0 {
		t.Errorf("forgotten too early: %d %v", n, err)
	}
	if n, err := s.Forget(t.Context(), d, now.Add(100*day)); err != nil || n != 1 || count("latency_series") != 1 || count("latency_probes") != 0 {
		t.Errorf("forgotten: %d %v", n, err)
	}
}

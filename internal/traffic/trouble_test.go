package traffic

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// all reads a whole series in five-minute steps.
func (l *lab) all(kind Kind, ref int64) []Point {
	l.t.Helper()
	s, err := Resolve(l.t.Context(), l.main, kind, ref)
	if err != nil {
		l.t.Fatal(err)
	}
	points, err := l.store.Read(l.t.Context(), s, Bits, Window{0, 1 << 40, slot})
	if err != nil {
		l.t.Fatal(err)
	}
	return points
}

// A VLAN, switch, building or core link that is made after another one was
// deleted has no traffic of its own yet.
func TestNewRecordsStartWithoutTraffic(t *testing.T) {
	l := newLab(t)
	l.exec(`UPDATE port_vlans SET vlan_id = 3 WHERE port_id = 9 AND vlan_id = 2; DELETE FROM port_vlans WHERE rowid NOT IN (SELECT min(rowid) FROM port_vlans GROUP BY port_id)`)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	l.want(l.now, map[string]float64{"vlan 3": 2048, "core-a 1": 64, "switch 3": 2048, "infrastructure 2": 2048, "facility 2": 2 + 2048})
	l.exec(`DELETE FROM port_vlans; DELETE FROM vlans WHERE id = 3; DELETE FROM core_links; DELETE FROM core_bundles; DELETE FROM port_links WHERE switch_port_id IN (SELECT id FROM switch_ports WHERE switch_id > 1);
		DELETE FROM switches WHERE id > 1; DELETE FROM vlans; DELETE FROM infrastructures WHERE id = 2; DELETE FROM racks WHERE id = 2; DELETE FROM facilities WHERE id = 2`)
	for kind, insert := range map[Kind]string{
		VLAN:           `INSERT INTO vlans (infrastructure_id,name,tag,config_name) VALUES (1,'New',30,'new') RETURNING id`,
		CoreA:          `INSERT INTO core_bundles (kind,description,graph_title) VALUES ('ecmp','New','New') RETURNING id`,
		Switch:         `INSERT INTO switches (infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,'new','new') RETURNING id`,
		Infrastructure: `INSERT INTO infrastructures (name,short_name) VALUES ('New','new') RETURNING id`,
		Facility:       `INSERT INTO facilities (name,short_name,tag) VALUES ('New','new','new') RETURNING id`,
	} {
		var id int64
		if err := l.main.QueryRow(insert).Scan(&id); err != nil {
			t.Fatal(kind, err)
		}
		if points := l.all(kind, id); len(points) != 0 {
			t.Errorf("the new %s has the number %d and %d values of the deleted one", kind, id, len(points))
		}
	}
}

// The clock of the server was an hour ahead and is put right. What was stored
// for the hour to come must not be added to what is measured then.
func TestServerClockIsPutBack(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	for range 13 {
		l.pass(5 * time.Minute)
		l.poll(Summary{Read: 3, Ports: 18})
	}
	l.now = l.now.Add(-time.Hour)
	l.poll(Summary{Read: 3}) // nothing to compare with
	right := l.now
	s, _ := Resolve(t.Context(), l.main, Exchange, 1)
	if last, err := l.store.Last(t.Context(), s, l.now); err != nil || last > l.now.Unix() {
		t.Errorf("the newest value is %d seconds in the future: %v", last-l.now.Unix(), err)
	}
	current, err := l.store.Current(t.Context(), Member, Bits, l.now, time.Hour)
	if err != nil || len(current) != 4 {
		t.Errorf("%v %v", current, err)
	}
	for k, p := range current {
		if p.Time > l.now.Unix() {
			t.Errorf("%v: the newest value is %d seconds in the future", k, p.Time-l.now.Unix())
		}
	}
	const members = 1.0 + 2 + 16 + 2048
	for range 3 {
		l.pass(5 * time.Minute)
		l.poll(Summary{Read: 3, Ports: 18})
		l.want(l.now, map[string]float64{"exchange 1": members, "member 2": 3, "switchport 101": 1})
		if _, whole := l.in(Exchange, 1, l.now); whole != 1 {
			t.Errorf("%v of the ports", whole)
		}
	}
	// A switch that answers late in such a period is still added.
	l.agents[2].Silent(true)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 2, Failed: 1, Ports: 12})
	l.want(l.now, map[string]float64{"member 2": 1, "switch 2": -1})
	l.agents[2].Silent(false)
	l.pass(time.Minute)
	l.poll(Summary{Read: 1, Already: 2, Ports: 6})
	l.want(l.now, map[string]float64{"member 2": 3, "exchange 1": members})
	// Nothing measured before the jump is lost.
	if first := l.all(Exchange, 1)[0].Time; first >= right.Unix() {
		t.Errorf("the first value is from %d", first)
	}
}

// A day that was made while the clock was wrong is made again.
func TestDayAfterAWrongClock(t *testing.T) {
	l := newLab(t)
	l.now = time.Date(2027, 3, 1, 23, 50, 1, 0, time.UTC)
	l.poll(Summary{Read: 3})
	for range 3 {
		l.pass(5 * time.Minute)
		l.poll(Summary{Read: 3, Ports: 18})
	}
	l.now = time.Date(2026, 5, 1, 23, 40, 1, 0, time.UTC)
	l.poll(Summary{Read: 3})
	for range 3 {
		l.pass(5 * time.Minute)
		l.poll(Summary{Read: 3, Ports: 18})
	}
	l.pass(15 * time.Minute) // nothing is read around midnight
	l.poll(Summary{Read: 3})
	days, err := l.store.Days(t.Context(), 10, l.now)
	if want := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC).Unix(); err != nil || len(days) != 1 || days[0] != want {
		t.Errorf("days %v %v, want %d", days, err, want)
	}
}

// Another device answers under the same name. It has been running for longer,
// so nothing restarted, but its counters have nothing to do with the old ones.
func TestAnotherDeviceAnswers(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	l.pass(5 * time.Minute)
	l.devices[1].Uptime += 100 * 24 * 360_000
	for n, c := range l.devices[1].Counters {
		c.Octets = [2]uint64{c.Octets[0] + 1<<50, c.Octets[1] + 1<<49}
		l.devices[1].Counters[n] = c
	}
	l.serve()
	l.poll(Summary{Read: 3, Ports: 12})
	l.want(l.now, map[string]float64{"switchport 101": -1, "exchange 1": 2 + 2048})
}

// A port in quarantine is being tested. It counts for its member and its
// switch, not for the figures of the exchange.
func TestQuarantineIsNotExchangeTraffic(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	l.want(l.now, map[string]float64{"exchange 1": 1 + 2 + 16 + 2048, "infrastructure 1": 1 + 2 + 16, "facility 1": 1 + 16, "vlan 1": 1 + 2 + 16, "member 3": 4 + 2048, "port 2": 4, "link 3": 4, "switch 1": 1 + 4 + 8 + 16 + 32 + 64})
}

// The switch lists a port but leaves its counters out this time. The sums must
// say that something is missing, but only as long as there is hope.
func TestPartialAnswer(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	for i, want := range []float64{0.5, 1} {
		l.pass(5 * time.Minute)
		c := l.devices[1].Counters[1]
		c.Narrow = true // only the 32-bit half, which is worth nothing at 10 Gbit/s
		l.devices[1].Counters[1] = c
		l.serve()
		l.poll(Summary{Read: 3, Ports: 17})
		if in, whole := l.in(Facility, 1, l.now); in != 16 || whole != want {
			t.Errorf("reading %d without counters: %v from %v of the ports, want 16 and %v", i+1, in, whole, want)
		}
	}
	h, _ := l.store.Health(t.Context())
	if h[1].Silent[noValues] != 1 {
		t.Errorf("%+v", h[1])
	}

	// A slow port with narrow counters misses one reading. That is a gap, and
	// not a port that cannot be measured.
	before, now := counted(32, 1e6, 0), counted(32, 4e6, 0)
	if _, why := rates(before, now, 600, 100); why != longGap {
		t.Errorf("narrow counters after a missed reading: %q", why)
	}
}

// Many switches answer very slowly. Those that did answer must not be lost.
func TestReadingRunsOutOfTime(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	// Five seconds are left for the switch that does answer, also on a busy machine.
	l.poller.Deadline, l.poller.Timeout, l.poller.Spare = time.Minute, time.Minute, 25*time.Second
	l.agents[2].Silent(true)
	l.agents[3].Silent(true)
	run := func(workers int) (Summary, map[int64]Health) {
		t.Helper()
		l.poller.Workers = workers
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		got, err := l.poller.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		h, err := l.store.Health(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return got, h
	}
	got, h := run(3)
	if got != (Summary{Read: 1, Failed: 2, Ports: 6}) || h[2].Error != "timeout" || h[3].Error != "timeout" {
		t.Errorf("%+v %+v", got, h)
	}
	l.want(l.now, map[string]float64{"link 1": 1})
	// Those that never had their turn are not blamed for it.
	l.agents[1].Silent(true)
	l.pass(5 * time.Minute)
	got, h = run(1)
	codes := map[string]int{}
	for _, x := range h {
		codes[x.Error]++
	}
	if got.Failed != 3 || codes["timeout"] != 1 || codes["late"] != 2 {
		t.Errorf("%+v %v", got, codes)
	}
}

// The clock is two years ahead for one night. The fine history is still there.
func TestCleaningWithAWrongClock(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	for _, at := range []time.Time{l.now, l.now.AddDate(2, 0, 0), l.now.Add(24 * time.Hour)} {
		if _, err := l.store.Maintain(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	l.want(l.now, map[string]float64{"member 2": 3})
}

// The clock is years behind for a moment, as it is on a machine that starts
// before it has asked for the time. Days that are kept for good stay whole.
func TestClockFarBehind(t *testing.T) {
	l := newLab(t)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	edge := closed(now.Add(-400*day).Unix(), 86400) + 86400 // this day loses its two-hour rows bit by bit
	if _, err := l.store.db.Exec(`INSERT INTO subjects (id,kind,ref) VALUES (1,'exchange',1);
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 12)
		INSERT INTO rates_2h (subject,time,samples,present,expected,bytes_in,bytes_out,max_bytes_in,max_bytes_out) SELECT 1, ?1 - 86400 + i * 7200, 24, 24, 24, i, i, i, i FROM n;
		INSERT INTO rates_1d (subject,time,samples,present,expected,bytes_in,bytes_out,max_bytes_in,max_bytes_out) VALUES (1,?1,288,288,288,6,6,12,12);
		INSERT INTO progress (seconds, until) VALUES (1800,?2),(7200,?2),(86400,?2)`, edge, closed(now.Unix(), 86400)); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{now, time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC), now.Add(time.Hour)} {
		if _, err := l.store.Maintain(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	days, err := l.store.Read(t.Context(), Subject{Kind: Exchange, Ref: 1}, Bits, Window{edge - 86400, edge, 86400})
	if err != nil || len(days) != 1 || days[0].Seconds != 86400 || days[0].MaxIn != 96 {
		t.Errorf("%+v %v", days, err)
	}
}

// The server starts ten seconds before a round time. A rate over so short a
// moment would be wrong, because switches count in steps, and it would stay as
// the highest value of the year.
func TestReadingsCloseTogether(t *testing.T) {
	l := newLab(t)
	l.now = l.now.Truncate(5 * time.Minute)
	l.poll(Summary{Read: 3})
	l.pass(9*time.Minute + 50*time.Second)
	l.poll(Summary{Read: 3, Ports: 18})
	c := l.devices[1].Counters[1]
	c.Octets[0] += 20 * 1000 // counted for 20 seconds longer than the clock says
	c.Octets[1] += 10 * 1000
	l.devices[1].Counters[1] = c
	l.pass(10 * time.Second)
	l.poll(Summary{Already: 3})
	c.Octets[0], c.Octets[1] = c.Octets[0]-20*1000, c.Octets[1]-10*1000
	l.devices[1].Counters[1] = c
	middle := l.now
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	for _, p := range l.all(Exchange, 1) {
		if p.In > 1.01*8000*(1+2+16+2048) || p.Whole != 1 {
			t.Errorf("%+v", p)
		}
	}
	for _, at := range []time.Time{middle.Add(-5 * time.Minute), middle, l.now} {
		if in, whole := l.in(Exchange, 1, at); in < 0 || whole != 1 {
			t.Errorf("%s: %v from %v of the ports", at.Format(time.TimeOnly), in, whole)
		}
	}
}

// A switch is taken out of polling while another one has just missed a
// reading. What was measured on the first one stays.
func TestSwitchLeavesWhileAnotherIsLate(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.agents[2].Silent(true)
	l.agents[3].Silent(true)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 1, Failed: 2, Ports: 6})
	missed := l.now
	l.exec(`UPDATE switches SET poll = 0 WHERE id = 1`)
	l.agents[2].Silent(false)
	l.agents[3].Silent(false)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 2, Ports: 12})
	l.want(missed, map[string]float64{"switchport 101": 1, "facility 1": 17, "exchange 1": 1 + 2 + 16 + 2048, "member 2": 3})
}

// Nobody can open the history of a deleted record, so it goes too, but not at
// once: the main database may be put back from a backup.
func TestDeletedRecordsAreForgotten(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	if _, err := l.store.Maintain(t.Context(), l.now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	count := func() (series, rows int) {
		t.Helper()
		if err := l.store.db.QueryRow(`SELECT (SELECT count(*) FROM subjects), (SELECT count(DISTINCT subject) FROM rates_1d)`).Scan(&series, &rows); err != nil {
			t.Fatal(err)
		}
		return series, rows
	}
	forget := func(after time.Duration, want int) {
		t.Helper()
		if n, err := l.store.Forget(t.Context(), l.main, l.now.Add(after)); err != nil || n != want {
			t.Errorf("after %s: %d series forgotten, want %d: %v", after, n, want, err)
		}
	}
	before, _ := count()
	forget(500*day, 0) // all of them are still in use, even when nothing has been measured for a year
	l.exec(`DELETE FROM ports WHERE member_id = 2; DELETE FROM members WHERE id = 2`)
	forget(30*day, 0)
	forget(70*day, 4) // the member, port 1 and its two links; the switch ports live on
	if series, rows := count(); series != before-4 || rows != series {
		t.Errorf("%d series are left of %d, %d with days", series, before, rows)
	}
	l.want(l.now, map[string]float64{"exchange 1": 1 + 2 + 16 + 2048, "switchport 101": 1, "core-a 1": 64})
}

// Unknown is not zero, in lists as little as in charts.
func TestCompareKnowsUnknown(t *testing.T) {
	l := newLab(t)
	if _, err := l.store.db.Exec(`INSERT INTO subjects (id,kind,ref,mark) VALUES (1,'member',1,'a'),(2,'member',2,'b');
		INSERT INTO rates_1d (subject,time,samples,present,expected,bytes_in,bytes_out,packets_in,max_packets_in,max_bytes_in) VALUES (1,86400,288,1,1,100,100,NULL,NULL,100),(2,86400,288,1,1,100,100,NULL,NULL,100),(2,172800,288,1,1,100,100,5000,5000,100);
		INSERT INTO progress (seconds, until) VALUES (86400, 172800)`); err != nil {
		t.Fatal(err)
	}
	all, err := l.store.Compare(t.Context(), Member, Packets, Window{0, 172800, 86400})
	if err != nil {
		t.Fatal(err)
	}
	one, two := all[Subject{Member, 1, "a"}], all[Subject{Member, 2, "b"}]
	if !math.IsNaN(one.TotalIn) || !math.IsNaN(one.AverageIn) || !math.IsNaN(one.MaxIn) {
		t.Errorf("never counted: %+v", one)
	}
	if two.AverageIn != 5 || two.TotalIn != 5*86400 || !math.IsNaN(two.TotalOut) || two.Seconds != 172800 {
		t.Errorf("counted on one of two days: %+v", two)
	}
}

// The history is worth less than everything else. When its file is damaged, it
// is put aside and the server starts all the same.
func TestDamagedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "traffic.db")
	if err := os.WriteFile(path, []byte("this has never been a database, whatever its name says. It is long enough to have a header, though: 0123456789012345678901234567890123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Maintain(t.Context(), time.Now()); err != nil {
		t.Error(err)
	}
	if kept, _ := filepath.Glob(path + ".damaged-*"); len(kept) != 1 {
		t.Errorf("the damaged file is gone: %v", kept)
	}

	// A part of a file can be broken without anything showing at the start.
	l := newLab(t)
	l.poll(Summary{Read: 3})
	for range 12 {
		l.pass(5 * time.Minute)
		l.poll(Summary{Read: 3, Ports: 18})
	}
	if _, err := l.store.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	var first, second int // where two tables begin
	if err := l.store.db.QueryRow(`SELECT (SELECT rootpage FROM sqlite_master WHERE name = 'rates_5m'), (SELECT rootpage FROM sqlite_master WHERE name = 'rates_30m')`).Scan(&first, &second); err != nil {
		t.Fatal(err)
	}
	path = l.store.path
	l.store.Close()
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	good := path + ".good"
	if err := os.WriteFile(good, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, page := range []int{first, second} {
		for i := 4096 * (page - 1); i < 4096*page; i++ {
			whole[i] = byte(i * 7)
		}
	}
	if err := os.WriteFile(path, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, broken := range []bool{true, false} {
		if l.store, err = Open(t.Context(), path); err != nil {
			t.Fatal(err)
		}
		l.poller.Store = l.store
		l.pass(5 * time.Minute)
		if _, err := l.poller.Run(t.Context()); (err != nil) != broken {
			t.Errorf("reading with a damaged file (%v): %v", broken, err)
		}
		l.store.Close()
	}
	if kept, _ := filepath.Glob(path + ".dam*"); len(kept) != 1 {
		t.Errorf("beside the new file: %v", kept)
	}
	// A copy that somebody put in its place meanwhile is used.
	if err := os.WriteFile(good+found, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if l.store, err = Open(t.Context(), good); err != nil {
		t.Fatal(err)
	}
	defer l.store.Close()
	if n := len(l.all(Exchange, 1)); n != 12 {
		t.Errorf("%d values in the good copy", n)
	}
	if _, err := os.Stat(good + found); err == nil {
		t.Error("the good copy is still under suspicion")
	}

	// Anything else, such as a folder that is not there, is still an error.
	if _, err := Open(t.Context(), filepath.Join(dir, "none", "traffic.db")); err == nil {
		t.Error("a missing folder is no error")
	}
}

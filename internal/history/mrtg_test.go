package history

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/db"
	"peerloom/internal/rrd/rrdtest"
	"peerloom/internal/traffic"
)

// The files were last written at this moment, and the import runs a little later.
var (
	written = time.Date(2026, 3, 10, 9, 41, 17, 0, time.UTC)
	now     = written.Add(20 * time.Minute)
)

type place struct {
	t     *testing.T
	main  *sql.DB
	path  string // of the measurements
	store *traffic.Store
	dir   string // of the older files
}

// newPlace has member 2 on a LAG of links 1 and 2, member 3 on port 2 with one
// link, and a core link between links 4 and 5. Records above 100 were made after
// the move.
func newPlace(t *testing.T) *place {
	t.Helper()
	p := &place{t: t, path: filepath.Join(t.TempDir(), "traffic.db"), dir: t.TempDir()}
	var err error
	if p.main, err = db.Open(filepath.Join(t.TempDir(), "main.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.main.Close() })
	if _, err := db.Migrate(t.Context(), p.main); err != nil {
		t.Fatal(err)
	}
	if p.store, err = traffic.OpenBeside(t.Context(), p.path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.store.Close() })
	if _, err := p.main.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (1,'IX','ix','IX','internal',65500),(2,'A','a','A','full',64500),(3,'B','b','B','full',64501),(101,'N','n','N','full',64502);
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'One','one'),(1234,'Two','two'); INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North','n','n'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R1');
		INSERT INTO vendors (id,name) VALUES (1,'Arista'); INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'sw1','sw1.example.net');
		INSERT INTO ports (id,member_id) VALUES (1,2),(2,3),(3,1),(4,1),(5,3),(101,101);
		INSERT INTO port_links (id,port_id,state) VALUES (1,1,'connected'),(2,1,'connected'),(3,2,'connected'),(4,3,'connected'),(5,4,'connected'),(6,5,'connected'),(101,101,'connected');
		INSERT INTO core_bundles (id,kind,description,graph_title,enabled) VALUES (1,'ecmp','Core','Core',1); INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id,enabled) VALUES (1,1,4,5,1);
		INSERT INTO settings (key, value) VALUES ('legacy.numbers', '{"members":100,"ports":100,"port_links":100,"infrastructures":2000,"facilities":100,"switches":100,"core_bundles":100}')`); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *place) put(name string, b []byte) {
	p.t.Helper()
	name = filepath.Join(p.dir, name)
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(name, b, 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *place) run(dry bool) (*Report, string) {
	p.t.Helper()
	rep, err := Run(p.t.Context(), Options{Main: p.main, Store: p.store, MRTG: p.dir, Dry: dry, Now: now})
	if err != nil {
		p.t.Fatal(err)
	}
	var b strings.Builder
	if err := rep.Write(&b); err != nil {
		p.t.Fatal(err)
	}
	return rep, b.String()
}

// rows is everything that is stored, as text.
func (p *place) rows() string {
	p.t.Helper()
	d, err := db.Open(p.path)
	if err != nil {
		p.t.Fatal(err)
	}
	defer d.Close()
	var out strings.Builder
	for _, step := range []string{"5m", "30m", "2h", "1d"} {
		var n, times, sum int64
		if err := d.QueryRow(`SELECT count(*), coalesce(sum(time * (subject + 7) % 1000003), 0), coalesce(sum(bytes_in * (subject + 7) % 1000003 + bytes_out % 1009), 0) FROM rates_`+step).Scan(&n, &times, &sum); err != nil {
			p.t.Fatal(err)
		}
		fmt.Fprintln(&out, step, n, times, sum)
	}
	return out.String()
}

func (p *place) series(kind traffic.Kind, id int64) traffic.Subject {
	p.t.Helper()
	s, err := traffic.Resolve(p.t.Context(), p.main, kind, id)
	if err != nil {
		p.t.Fatal(err)
	}
	return s
}

func (p *place) read(s traffic.Subject, c traffic.Category, step int64) []traffic.Point {
	p.t.Helper()
	points, err := p.store.Read(p.t.Context(), s, c, traffic.Window{From: 1, To: now.Unix(), Step: step})
	if err != nil {
		p.t.Fatal(err)
	}
	return points
}

// steady is a file of MRTG with a value that says which file it is. The time from
// two days ago for two hours is not known.
func steady(weight float64) rrdtest.Value {
	return func(end, seconds int64) (in, out, maxIn, maxOut float64) {
		if ago := written.Unix() - end; ago > 40*3600 && ago < 42*3600 && seconds < 86400 {
			nan := math.NaN()
			return nan, nan, nan, nan
		}
		v := weight*1000 + float64(end/300%50)
		return v, v / 2, v + 100, v/2 + 100
	}
}

func file(v rrdtest.Value) []byte {
	return rrdtest.New(written.Unix(), [2]string{"ds0", "ds1"}, rrdtest.MRTG, v).Binary(rrdtest.AMD64)
}

func TestMRTG(t *testing.T) {
	p := newPlace(t)
	names := map[string]float64{
		"ixp/ixp001": 1, "infras/001/ixp001-infra001": 2, "infras/1234/ixp001-infra1234": 3, "locations/001/location-aggregate-00001": 4, "switches/001/switch-aggregate-00001": 5,
		"members/2/00002/aggregate-00002": 6, "members/2/00002/lags/vi00001": 7, "members/2/00002/ints/pi00001": 8, "members/2/00002/ints/pi00002": 9, "members/3/00003/ints/pi00003": 10,
		"corebundles/00001/ints/cl00004-sidea": 11, "corebundles/00001/ints/cl00005-sideb": 12, "corebundles/00001/cb-aggregate-00001-sidea": 13, "corebundles/00001/cb-aggregate-00001-sideb": 14,
		// Nobody may get these.
		"members/2/00002/ints/pi00003": 20, "members/2/00002/lags/vi00002": 21, "members/9/00009/aggregate-00009": 22, "members/5/00101/aggregate-00101": 23, "members/5/00101/ints/pi00101": 24,
		"infras/002/ixp001-infra002": 25, "corebundles/00001/ints/cl00004-sideb": 26, "corebundles/00002/cb-aggregate-00002-sidea": 27,
	}
	for name, weight := range names {
		for i, counts := range []string{"bits", "pkts", "errs", "discs", "bcasts"} {
			p.put(name+"-"+counts+".rrd", file(steady(weight+float64(i)/10)))
		}
	}
	p.put("trunks/core.rrd", file(steady(1)))
	p.put("mrtg-self.log", []byte("hello\n"))
	p.put("members/2/00002/ints/pi00001-bits-day.png", nil)

	empty := p.rows()
	if rep, text := p.run(true); p.rows() != empty || rep.added() == 0 || !strings.HasPrefix(text, "Dry run, nothing was kept. Read 112 files of MRTG in ") {
		t.Errorf("a dry run stored something or found nothing\n%s", text)
	}
	_, text := p.run(false)
	for _, want := range []string{"the exchange 5 1 2845 2024-01-03", "infrastructures 10 2 ", "links of ports 15 3 ", "ends of core links 10 2 ", "core links 10 2 ", "ports 10 2 ", // 797 days before
		"- 10 × is about a port that belonged to another member then. Nobody gets it, because its present holder must not see it (members/2/00002/lags/vi00002-*, members/2/00002/ints/pi00003-*)", "- 30 × names a record that is gone (infras/002/ixp001-infra002-*, ",
		"- 1 × is the graph of a trunk", "- 1 × is none of the files that the older system had MRTG write (mrtg-self.log)", "Its own values stay as they are."} {
		if !strings.Contains(strings.Join(strings.Fields(text), " "), want) {
			t.Errorf("the report does not say %q\n%s", want, text)
		}
	}
	check := func(what string, s traffic.Subject, weight float64) {
		t.Helper()
		for i, c := range []traffic.Category{traffic.Bits, traffic.Packets, traffic.Errors, traffic.Discards, traffic.Broadcasts} {
			unit := 1.0
			if c == traffic.Bits {
				unit = 8
			}
			for _, step := range traffic.Steps {
				points := p.read(s, c, step.Seconds)
				// The oldest period of the file, or the oldest that is kept, and the
				// one going on.
				oldest := map[int64]int64{300: 599, 1800: 699, 7200: 774, 86400: 796}[step.Seconds] * step.Seconds
				if first := written.Unix()/step.Seconds*step.Seconds - oldest; len(points) == 0 || points[0].Time != first || points[len(points)-1].Time != written.Unix()/300*300 {
					t.Fatalf("%s: %d values of %s in steps of %d", what, len(points), c, step.Seconds)
				}
				for _, v := range points {
					if v.Seconds < step.Seconds {
						continue // at the edge of the gap, or still going on
					}
					in, out, maxIn, maxOut := steady(weight+float64(i)/10)(v.Time, step.Seconds)
					if step.Seconds == 300 {
						maxIn, maxOut = in, out
					}
					// Values rise and fall by less than 50, and those of a long period may
					// be made from the short ones in it.
					slack := unit
					if step.Seconds > 300 {
						slack = 50 * unit
					}
					if near := func(a, b float64) bool { return math.Abs(a-b*unit) <= slack }; !v.Older || v.Whole != 1 || v.Seconds != step.Seconds || !near(v.In, in) || !near(v.Out, out) || !near(v.MaxIn, maxIn) || !near(v.MaxOut, maxOut) {
						t.Fatalf("%s, %s, steps of %d: %+v, want %v %v %v %v", what, c, step.Seconds, v, in*unit, out*unit, maxIn*unit, maxOut*unit)
					}
				}
			}
		}
	}
	check("exchange", p.series(traffic.Exchange, 1), 1)
	check("infrastructure", p.series(traffic.Infrastructure, 1234), 3)
	check("facility", p.series(traffic.Facility, 1), 4)
	check("switch", p.series(traffic.Switch, 1), 5)
	check("member", p.series(traffic.Member, 2), 6)
	check("LAG", p.series(traffic.MemberPort, 1), 7)
	check("link", p.series(traffic.Link, 2), 9)
	check("link of a port with one", p.series(traffic.Link, 3), 10)
	check("port with one link", p.series(traffic.MemberPort, 2), 10)
	check("end of a core link", traffic.CoreEnd(5), 12)
	check("side A", p.series(traffic.CoreA, 1), 13)
	check("side B", p.series(traffic.CoreB, 1), 14)
	for what, s := range map[string]traffic.Subject{"a member made here": p.series(traffic.Member, 101), "its link": p.series(traffic.Link, 101), "a port without a file": p.series(traffic.MemberPort, 5)} {
		if points := p.read(s, traffic.Bits, 86400); len(points) != 0 {
			t.Errorf("%s got %d values of somebody else", what, len(points))
		}
	}
	before := p.rows()
	again, text := p.run(false)
	if again.added() != 0 || p.rows() != before || !strings.Contains(text, "Nothing was new for 15 series.") {
		t.Errorf("a second run added %d values\n%s", again.added(), text)
	}
	if n, since, err := p.store.PastSeries(t.Context()); err != nil || n != 15 || since != written.Unix()/86400*86400-797*86400 {
		t.Errorf("%d series since %d, %v", n, since, err)
	}
}

// own puts a value in that was measured here.
func (p *place) own(s traffic.Subject, table string, end, bytes int64) {
	p.t.Helper()
	d, err := db.Open(p.path)
	if err != nil {
		p.t.Fatal(err)
	}
	defer d.Close()
	samples, value := "", ""
	if table != "5m" {
		samples, value = "samples, ", "2, "
	}
	if _, err := d.Exec(`INSERT INTO subjects (kind, ref, mark) VALUES (?1,?2,?3) ON CONFLICT DO NOTHING`, s.Kind, s.Ref, s.Mark); err != nil {
		p.t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO rates_`+table+` (subject, time, present, expected, `+samples+`bytes_in, bytes_out) SELECT id, ?4, 1, 1, `+value+`?5, ?5 FROM subjects WHERE kind = ?1 AND ref = ?2 AND mark = ?3`, s.Kind, s.Ref, s.Mark, end, bytes); err != nil {
		p.t.Fatal(err)
	}
}

func TestOwnValuesStay(t *testing.T) {
	p := newPlace(t)
	p.put("members/2/00002/aggregate-00002-bits.rrd", file(steady(6)))
	p.put("members/3/00003/aggregate-00003-bits.rrd", file(steady(7)))
	round := written.Unix() / 7200 * 7200 // 08:00
	a, b := p.series(traffic.Member, 2), p.series(traffic.Member, 3)
	// Peerloom began at 08:20, and the half hour is over.
	for i := range int64(4) {
		p.own(a, "5m", round+1200+300*(i+1), 1_000_000)
	}
	p.own(a, "30m", round+1800, 1_000_000)
	p.run(false)
	fine := p.read(a, traffic.Bits, 300)
	n := slices.IndexFunc(fine, func(v traffic.Point) bool { return !v.Older })
	if n < 0 || fine[n].Time != round+1500 || fine[n-1].Time != round+1200 || len(fine)-n != 4 {
		t.Errorf("own values begin at %d of %d", n, len(fine))
	}
	for _, v := range fine[max(n, 0):] {
		if v.In != 8_000_000 || v.Older {
			t.Errorf("a value measured here changed: %+v", v)
		}
	}
	half := p.read(a, traffic.Bits, 1800)
	// The period that holds the first own value holds both, and counts as
	// Peerloom's: 20 minutes of about 6000 bytes and ten of its own.
	if last := half[len(half)-1]; last.Time != round+1800 || math.Abs(last.In-8*(4*6000+2*1_000_000)/6) > 8*50 || last.MaxIn != 8_000_000 || last.Seconds != 1800 || last.Older || half[len(half)-2].Time != round || !half[len(half)-2].Older {
		t.Errorf("half hours: %+v", half[len(half)-2:])
	}
	// The last ten minutes belong to the poller, whatever the file holds.
	if all := p.read(b, traffic.Bits, 300); all[len(all)-1].Time != written.Unix()/300*300 {
		t.Errorf("without own values the history ends at %d", all[len(all)-1].Time)
	}

	// A second run fills the gap between the first one and Peerloom's own values.
	later := now
	defer func() { now = later }()
	now = written.Add(-24 * time.Hour)
	q := newPlace(t)
	s := q.series(traffic.Member, 2)
	q.put("members/2/00002/aggregate-00002-bits.rrd", file(steady(6)))
	q.run(false)
	short := len(q.read(s, traffic.Bits, 300))
	now = later
	q.own(s, "5m", round+1500, 1_000_000)
	q.run(false)
	points := q.read(s, traffic.Bits, 300)
	if last := points[len(points)-2]; len(points) <= short || last.Time != round+1200 || !last.Older {
		t.Errorf("%d values after the first run, %d after the second, up to %+v", short, len(points), last)
	}
}

// What passed is the same in every step: 100 Mbit/s for as long as somebody
// counted. A long period in the file says that it was measured as a whole when
// only more than half of it was.
func TestTheSameTrafficInEveryStep(t *testing.T) {
	p := newPlace(t)
	midnight := written.Unix() / 86400 * 86400
	type gap struct{ from, to int64 }
	outages := []gap{{midnight - 40*86400 + 7200, midnight - 40*86400 + 7*7200}, {midnight - 6*86400 + 7200, midnight - 6*86400 + 7*7200}, {midnight - 86400 + 3600, midnight - 86400 + 6*3600 + 1200}}
	steady := file(func(end, seconds int64) (in, out, maxIn, maxOut float64) {
		lost := int64(0)
		for _, o := range outages {
			lost += max(min(end, o.to)-max(end-seconds, o.from), 0)
		}
		if 2*lost > seconds {
			n := math.NaN()
			return n, n, n, n
		}
		return 12_500_000, 6_250_000, 12_500_000, 6_250_000
	})
	p.put("ixp/ixp001-bits.rrd", steady)
	p.run(false)
	ixp := p.series(traffic.Exchange, 1)
	for i, o := range outages {
		day := o.from / 86400 * 86400
		for _, step := range traffic.Steps {
			points, err := p.store.Read(t.Context(), ixp, traffic.Bits, traffic.Window{From: day, To: day + 86400, Step: step.Seconds})
			if err != nil {
				t.Fatal(err)
			}
			if len(points) == 0 && step.Seconds < 7200 {
				continue // the file did not keep them for that long
			}
			st := traffic.Summarise(points)
			if want := 86400 - (o.to - o.from); st.AverageIn != 100_000_000 || st.MaxIn != 100_000_000 || st.Seconds != want || st.TotalIn != 1e8*float64(want) || st.TotalOut != 5e7*float64(want) {
				t.Errorf("outage %d in steps of %d: %+v, want %d seconds", i, step.Seconds, st, want)
			}
		}
	}
	// The day on which the file ends has everything up to there.
	now = now.Add(24 * time.Hour)
	defer func() { now = now.Add(-24 * time.Hour) }()
	q := newPlace(t)
	q.put("ixp/ixp001-bits.rrd", steady)
	q.run(false)
	last := q.read(ixp, traffic.Bits, 86400)
	if v := last[len(last)-1]; v.Time != midnight+86400 || v.Seconds != written.Unix()/300*300-midnight {
		t.Errorf("the last day: %+v", v)
	}
}

func TestLogsOfMRTG(t *testing.T) {
	p := newPlace(t)
	began := written.Unix()/86400*86400 - 100*86400
	since := func(v rrdtest.Value) rrdtest.Value {
		return func(end, seconds int64) (in, out, maxIn, maxOut float64) {
			if end <= began {
				return math.NaN(), 0, 0, 0
			}
			return v(end, seconds)
		}
	}
	none := func(_, _ int64) (in, out, maxIn, maxOut float64) { return 0, 0, 0, 0 }
	even := func(_, _ int64) (in, out, maxIn, maxOut float64) { return 5000, 6000, 7000, 8000 }
	p.put("members/3/00003/ints/pi00003-bits.log", []byte(rrdtest.Log(written.Unix(), since(even))))
	p.put("members/3/00003/ints/pi00003-errs.log", []byte(rrdtest.Log(written.Unix(), none)))
	p.put("members/2/00002/ints/pi00001-bits.log", []byte(rrdtest.Log(written.Unix(), none)))
	_, text := p.run(false)
	if !strings.Contains(text, "1 × holds no values (members/2/00002/ints/pi00001-bits.log)") {
		t.Error(text)
	}
	link := p.series(traffic.Link, 3)
	for _, step := range traffic.Steps {
		points, errs := p.read(link, traffic.Bits, step.Seconds), p.read(link, traffic.Errors, step.Seconds)
		// Zeros from before the port was measured are no values. Those of the
		// errors are, once the traffic says that somebody was counting.
		first := map[int64]int64{300: 0, 1800: 0, 7200: 0, 86400: began + 86400}[step.Seconds]
		if len(points) == 0 || len(errs) != len(points) || first != 0 && points[0].Time != first || errs[0].In != 0 {
			t.Fatalf("steps of %d: %d values, %d of errors, since %d", step.Seconds, len(points), len(errs), points[0].Time)
		}
		for i, v := range points {
			if v.In != 40_000 || v.Out != 48_000 || step.Seconds > 300 && v.Seconds == step.Seconds && step.Seconds > 1800 && v.MaxIn != 56_000 && v.MaxIn != 40_000 {
				t.Fatalf("steps of %d: %+v", step.Seconds, v)
			}
			if i > 0 && v.Older && i < len(points)-1 && v.Time != points[i-1].Time+step.Seconds {
				t.Fatalf("steps of %d: a gap before %d", step.Seconds, v.Time)
			}
		}
	}

	// A log file from before the change to databases fills the time before that.
	young := rrdtest.New(written.Unix(), [2]string{"ds0", "ds1"}, rrdtest.MRTG, func(end, seconds int64) (in, out, maxIn, maxOut float64) {
		if end-seconds < written.Unix()-30*86400 {
			return math.NaN(), math.NaN(), math.NaN(), math.NaN()
		}
		return 9000, 9000, 9000, 9000
	})
	q := newPlace(t)
	q.put("ixp/ixp001-bits.rrd", young.Binary(rrdtest.AMD64))
	q.put("ixp/ixp001-bits.log", []byte(rrdtest.Log(written.Unix(), since(even))))
	q.run(false)
	days := q.read(q.series(traffic.Exchange, 1), traffic.Bits, 86400)
	if len(days) != 101 || days[0].In != 40_000 || days[69].In != 40_000 || days[71].In != 72_000 || days[99].In != 72_000 {
		t.Errorf("%d days: %v %v", len(days), days[0], days[len(days)-1])
	}
}

func TestPortThatWasALAG(t *testing.T) {
	p := newPlace(t)
	// Port 2 had two links from 40 to 20 days ago, and one before and after.
	from, to := written.Unix()/86400*86400-40*86400, written.Unix()/86400*86400-20*86400
	p.put("members/3/00003/lags/vi00002-bits.rrd", rrdtest.New(to+100, [2]string{"ds0", "ds1"}, rrdtest.MRTG, func(end, seconds int64) (in, out, maxIn, maxOut float64) {
		if end-seconds < from {
			return math.NaN(), math.NaN(), math.NaN(), math.NaN()
		}
		return 2000, 2000, 2000, 2000
	}).Binary(rrdtest.AMD64))
	p.put("members/3/00003/ints/pi00003-bits.rrd", file(func(_, _ int64) (in, out, maxIn, maxOut float64) { return 1000, 1000, 1000, 1000 }))
	p.run(false)
	for _, v := range p.read(p.series(traffic.MemberPort, 2), traffic.Bits, 86400) {
		want := 8000.0
		if v.Time > from && v.Time <= to {
			want = 16000
		}
		if v.In != want {
			t.Fatalf("on the day that ended %d days ago: %v, want %v", (written.Unix()-v.Time)/86400, v.In, want)
		}
	}
	for _, v := range p.read(p.series(traffic.Link, 3), traffic.Bits, 86400) {
		if v.In != 8000 {
			t.Fatalf("the link has a value of the port: %+v", v)
		}
	}
}

func TestFilesThatCannotBeUsed(t *testing.T) {
	p := newPlace(t)
	whole := rrdtest.New(written.Unix(), [2]string{"ds0", "ds1"}, rrdtest.MRTG, steady(1))
	odd := whole.Binary(rrdtest.AMD64)
	odd[20]++ // no known way of writing numbers
	p.put("ixp/ixp001-bits.rrd", odd)
	p.put("ixp/ixp001-pkts.rrd", odd)
	p.put("ixp/ixp001-bits.log", []byte(rrdtest.Log(written.Unix(), steady(1)))) // older, and no dump
	p.put("ixp/ixp001-pkts.xml", []byte(whole.Dump()))
	p.put("ixp/ixp001-errs.rrd.xml", []byte(whole.Dump()))
	p.put("ixp/ixp001-discs.rrd", rrdtest.New(written.Unix(), [2]string{"a", "b"}, rrdtest.MRTG, steady(1)).Binary(rrdtest.AMD64))
	rep, text := p.run(false)
	for _, want := range []string{`1 × the file is cut off, or was written by a kind of computer whose layout is not known. If it is complete, run "rrdtool dump FILE.rrd > FILE.xml" on the computer that wrote it, copy the result beside the file, and run this command again (ixp/ixp001-bits.rrd)`,
		"1 × cannot be used: the file holds a, b, not ds0 and ds1 (ixp/ixp001-discs.rrd)"} {
		if !strings.Contains(text, want) {
			t.Errorf("the report does not say %q\n%s", want, text)
		}
	}
	ixp := p.series(traffic.Exchange, 1)
	if len(rep.Left) != 2 || len(p.read(ixp, traffic.Packets, 86400)) != 798 || math.IsNaN(p.read(ixp, traffic.Bits, 86400)[700].In) || math.IsNaN(p.read(ixp, traffic.Errors, 86400)[0].In) {
		t.Error("the dumps were not read")
	}
}

func TestRunRefuses(t *testing.T) {
	p := newPlace(t)
	try := func(ctx context.Context, dir string) string {
		_, err := Run(ctx, Options{Main: p.main, Store: p.store, MRTG: dir, Now: now})
		return fmt.Sprint(err)
	}
	if got := try(t.Context(), p.dir); !strings.Contains(got, "there are no files of MRTG in "+p.dir) || !strings.Contains(got, "GRAPHER_BACKEND_MRTG_LOGDIR") {
		t.Error(got)
	}
	if got := try(t.Context(), filepath.Join(p.dir, "none")); !strings.Contains(got, "no such file") {
		t.Error(got)
	}
	p.put("ixp/ixp001-bits.rrd", file(steady(1)))
	if err := os.Symlink("/etc/hostname", filepath.Join(p.dir, "ixp/ixp001-errs.rrd")); err != nil {
		t.Fatal(err)
	}
	if got := try(t.Context(), p.dir); !strings.Contains(got, "ixp001-errs.rrd") {
		t.Errorf("a link that leads out of the directory: %s", got)
	}
	os.Remove(filepath.Join(p.dir, "ixp/ixp001-errs.rrd"))
	if os.Getuid() != 0 {
		p.put("ixp/ixp001-errs.rrd", nil)
		os.Chmod(filepath.Join(p.dir, "ixp/ixp001-errs.rrd"), 0)
		if got := try(t.Context(), p.dir); !strings.Contains(got, "permission denied") {
			t.Errorf("a file that may not be read: %s", got)
		}
	}
	ended, stop := context.WithCancel(t.Context())
	stop()
	if got := try(ended, p.dir); !strings.Contains(got, "canceled") {
		t.Error(got)
	}
	if _, err := p.main.Exec(`DELETE FROM settings WHERE key = 'legacy.numbers'`); err != nil {
		t.Fatal(err)
	}
	if got := try(t.Context(), p.dir); !strings.Contains(got, "not filled by import-legacy") {
		t.Errorf("a database that was set up by hand: %s", got)
	}
}

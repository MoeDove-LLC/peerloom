package api

import (
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/db"
	"peerloom/internal/mail"
	"peerloom/internal/traffic"
)

// reportLab is the traffic lab with a history that tests write by hand.
type reportLab struct {
	*trafficLab
	rows *sql.DB
	box  *mail.Recorder
	now  int64 // end of the newest five minutes
}

func newReportLab(t *testing.T) *reportLab {
	l := &reportLab{trafficLab: newTrafficLab(t), box: &mail.Recorder{}}
	path := filepath.Join(t.TempDir(), "history.db")
	var err error
	if l.Traffic, err = traffic.Open(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if l.rows, err = db.Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.rows.Close(); l.Traffic.Close() })
	l.now = time.Now().Unix()
	l.now -= l.now % 300
	l.Mail = l.box
	return l
}

// write stores one period of a series. Rates are per second, as they are kept:
// bytes, and millionths of frames that had errors or were discarded.
func (l *reportLab) write(kind traffic.Kind, id int64, step string, at int64, columns string, values ...int64) {
	l.t.Helper()
	subject, err := traffic.Resolve(l.t.Context(), l.DB, kind, id)
	if kind == traffic.Link && (id == 4 || id == 5) { // the ends of the core link
		subject = traffic.CoreEnd(id)
	}
	if err != nil {
		l.t.Fatal(err)
	}
	do := func(q string, args ...any) {
		if _, err := l.rows.Exec(q, args...); err != nil {
			l.t.Fatal(q, err)
		}
	}
	do(`INSERT OR IGNORE INTO subjects (kind, ref, mark) VALUES (?,?,?)`, subject.Kind, subject.Ref, subject.Mark)
	names := strings.Split(columns, ",")
	args := []any{subject.Kind, subject.Ref, subject.Mark, at}
	list, marks := "", ""
	for i, v := range values {
		args = append(args, v)
		list, marks = list+", "+names[i], marks+fmt.Sprintf(", ?%d", len(args))
		if step != "rates_5m" {
			list, marks = list+", max_"+names[i], marks+fmt.Sprintf(", ?%d", len(args))
		}
	}
	if step != "rates_5m" {
		seconds := map[string]int64{"rates_30m": 1800, "rates_2h": 7200, "rates_1d": 86400}[step]
		list, marks = list+", samples", marks+fmt.Sprintf(", %d", seconds/300)
		do(`INSERT INTO progress (seconds, until) VALUES (?1, ?2) ON CONFLICT (seconds) DO UPDATE SET until = max(until, ?2)`, seconds, at)
	}
	do(`INSERT INTO `+step+` (subject, time, present, expected`+list+`) SELECT id, ?4, 1, 1`+marks+` FROM subjects WHERE kind = ?1 AND ref = ?2 AND mark = ?3`, args...)
}

func (l *reportLab) rowsDo(q string, args ...any) {
	l.t.Helper()
	if _, err := l.rows.Exec(q, args...); err != nil {
		l.t.Fatal(err)
	}
}

const reportBytes = "bytes_in,bytes_out"

type reportAnswer[T any] struct {
	Report
	Items []T `json:"items"`
}

func TestReportFullPorts(t *testing.T) {
	l := newReportLab(t)
	// Of member 2, port 1 has two links of 1 Gbit/s; port 2 of member 3 is agreed
	// to carry 100 Mbit/s; the core link has one end that is nearly full.
	l.exec(`UPDATE port_links SET rate_limit_mbps = 100 WHERE id = 3`)
	const mbit = 1e6 / 8
	at := l.now - 3*86400
	at -= at % 1800
	l.write(traffic.MemberPort, 1, "rates_5m", at, reportBytes, 1000*mbit, 10*mbit)
	l.write(traffic.Link, 1, "rates_5m", at, reportBytes, 900*mbit, 5*mbit)
	l.write(traffic.Link, 2, "rates_5m", at, reportBytes, 100*mbit, 5*mbit)
	l.write(traffic.MemberPort, 2, "rates_5m", at, reportBytes, 1*mbit, 79*mbit)
	l.write(traffic.CoreA, 1, "rates_5m", at, reportBytes, 850*mbit, 1*mbit)
	var got reportAnswer[TrafficUse]
	l.must(200, "op", "GET", "/reports/full", nil, &got)
	if got.Found != 2 || got.Items[0].Busiest != "sw1 Et1" || got.Items[0].BusiestUse != 90 || got.Items[0].Percent != 50 || got.Items[1].Kind != "core" || got.Items[1].Percent != 85 || got.Until-got.From != 7*86400 || got.Unmeasured {
		t.Errorf("%+v", got)
	}
	// The page of port utilisation says the same.
	var page Page[TrafficUse]
	l.must(200, "op", "GET", "/traffic/utilisation?period=week&least=80", nil, &page)
	if len(page.Items) != 2 || page.Items[0].ID != got.Items[0].ID || page.Items[0].Peak != got.Items[0].Peak || page.Items[1].Percent != got.Items[1].Percent {
		t.Errorf("the page has %+v, the report %+v", page.Items, got.Items)
	}
	var m struct{ Subject, Text string }
	l.must(200, "op", "GET", "/reports/full/mail", nil, &m)
	for _, want := range []string{"Used to 80% or more in the last 7 days", "\nExample, sw1 Et1, sw1 Et2\n  50% of 2 Gbit/s, highest 1 Gbit/s in\n  sw1 Et1 alone: 90%\n  https://ixp.example.net/ports/1?period=week\n", "\nCore one, sw1 Et4\n  85% of 1 Gbit/s, highest 850 Mbit/s in\n  https://ixp.example.net/network/core-links/1?period=week\n", "https://ixp.example.net/traffic/reports?report=full"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("no %q in\n%s", want, m.Text)
		}
	}
	if m.Subject != "Full ports: 2" {
		t.Error(m.Subject)
	}
	// Every day means the last day, and 79 of the agreed 100 Mbit/s count then.
	l.must(200, "op", "PUT", "/reports/full", obj{"weekday": "daily", "hour": 8, "percent": 79}, nil)
	l.write(traffic.MemberPort, 2, "rates_5m", l.now-3600, reportBytes, 1*mbit, 79*mbit)
	got = reportAnswer[TrafficUse]{}
	if l.must(200, "op", "GET", "/reports/full", nil, &got); got.Found != 1 || got.Items[0].Percent != 79 || got.Items[0].MemberID != 3 || got.Until-got.From != 86400 {
		t.Errorf("%+v", got)
	}
	// Without a speed nobody can say how full a port is, and the report says so.
	l.exec(`UPDATE port_links SET rate_limit_mbps = NULL WHERE id = 3; UPDATE switch_ports SET speed_mbps = NULL WHERE id = 3`)
	got = reportAnswer[TrafficUse]{}
	if l.must(200, "op", "GET", "/reports/full", nil, &got); got.Found != 0 || got.Speedless != 1 || got.Unmeasured {
		t.Errorf("%+v", got)
	}
}

func TestReportErrors(t *testing.T) {
	l := newReportLab(t)
	var got reportAnswer[ReportCount]
	if l.must(200, "op", "GET", "/reports/errors", nil, &got); !got.Unmeasured || got.Found != 0 {
		t.Errorf("nothing measured: %+v", got)
	}
	const all = "errors_in,errors_out,discards_in,discards_out"
	// 300 seconds at 2, 0.01, 0 and 1 frames a second; the day before a tenth.
	l.write(traffic.Link, 1, "rates_5m", l.now-3600, all, 2_000_000, 10_000, 0, 1_000_000)
	l.write(traffic.Link, 1, "rates_5m", l.now-3600-86400, all, 200_000, 0, 0, 0)
	l.write(traffic.Link, 2, "rates_5m", l.now-3600, all, 0, 0, 0, 0)
	l.write(traffic.Link, 3, "rates_5m", l.now-3600, all, 0, 0, 0, 500_000) // nobody looked the day before
	l.write(traffic.Link, 4, "rates_5m", l.now-3600, all, 10_000, 0, 0, 0)  // side A of the core link
	l.write(traffic.SwitchPort, 6, "rates_5m", l.now-3600, all, 9_999_000, 0, 0, 0)
	got = reportAnswer[ReportCount]{}
	l.must(200, "op", "GET", "/reports/errors", nil, &got)
	if got.Found != 3 || got.Unmeasured {
		t.Fatalf("%+v", got)
	}
	// By port: the other link of the same member is fine and not named.
	if v := got.Items[0]; v.Name != "Example" || v.Port != "sw1 Et1" || v.ID != 1 || v.MemberID != 2 || v.Errors != trafficPair(600, 3) || v.Discards != trafficPair(0, 300) || v.Sum != 903 || v.Before != 60 {
		t.Errorf("%+v", v)
	}
	var plain struct{ Items []obj }
	l.must(200, "op", "GET", "/reports/errors", nil, &plain)
	if v := plain.Items[1]; v["name"] != "Other" || v["sum"] != 150.0 || v["before"] != nil {
		t.Errorf("%+v", v)
	}
	if v := got.Items[2]; v.Kind != "core" || v.Name != "Core one" || v.Side != "a" || v.ID != 1 || v.MemberID != 0 || v.Port != "sw1 Et4" {
		t.Errorf("%+v", v)
	}
	var m struct{ Subject, Text string }
	l.must(200, "op", "GET", "/reports/errors/mail", nil, &m)
	for _, want := range []string{"\nExample, sw1 Et1\n  errors: 600 in, 3 out\n  discards: 0 in, 300 out\n  in the 24 hours before: 60\n  https://ixp.example.net/ports/1?category=errors\n", "\nOther, sw1 Et3\n  discards: 0 in, 150 out\n  https://ixp.example.net/ports/2?category=discards\n"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("no %q in\n%s", want, m.Text)
		}
	}
	l.must(200, "op", "PUT", "/reports/errors", obj{"weekday": "daily", "hour": 8, "counted": "discards", "frames": 200}, nil)
	got, plain.Items = reportAnswer[ReportCount]{}, nil
	l.must(200, "op", "GET", "/reports/errors", nil, &got)
	l.must(200, "op", "GET", "/reports/errors", nil, &plain)
	if got.Found != 1 || got.Items[0].Sum != 300 || got.Items[0].Before != 0 || plain.Items[0]["errors"].(obj)["in"] != nil {
		t.Errorf("only discards: %+v", got)
	}
}

func TestReportUnusualChanges(t *testing.T) {
	l := newReportLab(t)
	const mbit = 1e6 / 8
	l.exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn,left_on) VALUES (5,'Tiny','tiny','Tiny','full',64505,NULL),(6,'New','new','New','full',64506,NULL),(7,'Gone','gone','Gone','full',64507,'2026-01-01')`)
	end := l.now - l.now%86400
	for day := range int64(100) {
		at, weeks := end-day*86400, day%7 == 0
		l.write(traffic.Exchange, 1, "rates_1d", at, reportBytes, 1, 1)
		in, out := int64(400*mbit), int64(1000*mbit)
		if weeks { // the same weekday has another level, and a usual spread of 100
			in += int64(100*mbit) * (day/7%2*2 - 1)
			out = int64(3000 * mbit)
		}
		if day == 0 {
			in, out = 900*mbit, 3000*mbit
		}
		l.write(traffic.Member, 2, "rates_1d", at, reportBytes, in, out)
		// Always the same, and today a little less: beyond any spread, but tiny.
		l.write(traffic.Member, 5, "rates_1d", at, reportBytes, 200*mbit-map[bool]int64{true: 99 * mbit}[day == 0], 200*mbit)
		l.write(traffic.Member, 7, "rates_1d", at, reportBytes, 200*mbit+map[bool]int64{true: 900 * mbit}[day == 0], 0)
		if day < 28 {
			l.write(traffic.Member, 6, "rates_1d", at, reportBytes, 200*mbit+map[bool]int64{true: 900 * mbit}[day == 0], 0)
		}
	}
	var got reportAnswer[ReportChange]
	l.must(200, "op", "GET", "/reports/changes", nil, &got)
	if got.Found != 1 || got.Young != 1 || got.Until != end || got.From != end-86400 {
		t.Fatalf("%+v", got)
	}
	v := got.Items[0]
	if v.MemberID != 2 || v.Weeks != 12 || !v.In.Unusual || v.Out.Unusual || v.In.Now != 900e6 || v.In.Usual != 400e6 || v.In.Change != 1.25 || v.Out.Usual != 3000e6 {
		t.Errorf("%+v", v)
	}
	var m struct{ Subject, Text string }
	l.must(200, "op", "GET", "/reports/changes/mail", nil, &m)
	if want := "\nExample (AS64500)\n  in: 900 Mbit/s, usually 400 Mbit/s (+125%)\n  https://ixp.example.net/members/2/traffic?period=month\n"; !strings.Contains(m.Text, want) || strings.Contains(m.Text, "out:") || !strings.Contains(m.Text, time.Unix(end-1, 0).UTC().Format(time.DateOnly)) {
		t.Errorf("no %q in\n%s", want, m.Text)
	}
	// A smaller change counts when somebody wants to hear of it, and a larger
	// spread silences what is common.
	l.must(200, "op", "PUT", "/reports/changes", obj{"weekday": "daily", "hour": 8, "spread": 5, "megabits": 98}, nil)
	got = reportAnswer[ReportChange]{}
	if l.must(200, "op", "GET", "/reports/changes", nil, &got); got.Found != 1 || got.Items[0].MemberID != 5 || got.Items[0].In.Change != -0.495 {
		t.Errorf("%+v", got)
	}
	// Once a week, whole weeks are compared.
	l.must(200, "op", "PUT", "/reports/changes", obj{"weekday": "friday", "hour": 8, "spread": 1.5, "megabits": 50}, nil)
	got = reportAnswer[ReportChange]{}
	l.must(200, "op", "GET", "/reports/changes", nil, &got)
	if got.Found != 1 || got.From != end-7*86400 || got.Items[0].MemberID != 2 || math.Abs(float64(got.Items[0].In.Now)-(6*400e6+900e6)/7) > 1 {
		t.Errorf("%+v", got)
	}
}

// Hours that were not measured make an average of the others, and a day that is
// missing must not bring the news of the one before again.
func TestReportChangesWithGaps(t *testing.T) {
	l := newReportLab(t)
	const mbit = 1e6 / 8
	end := l.now - l.now%86400
	day := func(n int64, in int64) {
		l.write(traffic.Exchange, 1, "rates_1d", end-n*86400, reportBytes, 1, 1)
		l.write(traffic.Member, 2, "rates_1d", end-n*86400, reportBytes, in*mbit, 400*mbit)
	}
	for n := range int64(60) {
		day(n+1, 400+n%3)
	}
	show := func() (got reportAnswer[ReportChange]) {
		t.Helper()
		l.must(200, "op", "GET", "/reports/changes", nil, &got)
		return got
	}
	// Only the evening was measured: nobody can say whether that is much.
	day(0, 900)
	l.rowsDo(`UPDATE rates_1d SET samples = 150 WHERE time = ?`, end)
	if got := show(); got.Found != 0 || got.Gaps != 1 || !got.Unmeasured {
		t.Errorf("half a day: %+v", got)
	}
	l.rowsDo(`UPDATE rates_1d SET samples = 270 WHERE time = ?`, end)
	if got := show(); got.Found != 1 || got.Gaps != 0 || got.Unmeasured {
		t.Errorf("nearly the whole day: %+v", got)
	}
	// Two days later the switches are still silent. The page names the day it
	// talks about, and the mail about it does not come a second time.
	l.must(200, "op", "PUT", "/reports/changes", obj{"enabled": true, "weekday": "daily", "hour": 0}, nil)
	l.exec(`UPDATE settings SET value = json_set(value, '$.since', '2020-01-01T00:00:00Z') WHERE key = 'report_changes'`)
	last := func() string {
		return l.text(`SELECT coalesce((SELECT due || ' ' || found || ' ' || mails || ' ' || outcome FROM report_runs ORDER BY id DESC LIMIT 1), '')`)
	}
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	if _, err := l.reportsDue(t.Context(), at(end+2*86400+7200)); err != nil || last() != platformStamp(at(end+2*86400))+" 0 0 unmeasured" {
		t.Errorf("a day without values: %v, %q", err, last())
	}
	// At midnight UTC, which is eight in the morning in China, the day that has
	// just ended is not summed up yet.
	l.exec(`DELETE FROM report_runs`)
	if _, err := l.reportsDue(t.Context(), at(end+86400+10)); err != nil || last() != "" {
		t.Errorf("before the day was summed up: %v, %q", err, last())
	}
	day(-1, 1500)
	if n, err := l.reportsDue(t.Context(), at(end+86400+310)); err != nil || n.mails != 1 || last() != platformStamp(at(end+86400))+" 1 1 sent" {
		t.Errorf("five minutes later: %v, %q", err, last())
	}
}

// Two servers that work out the same report at the same moment send it once.
func TestReportFromTwoServers(t *testing.T) {
	l := newReportLab(t)
	l.write(traffic.Link, 1, "rates_5m", l.now-600, "errors_in", 1_000_000)
	now := time.Now()
	p, err := l.reportPlan(t.Context(), l.DB, "errors")
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.API.report(t.Context(), "errors", p, now)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := l.reportGo(t.Context(), "errors", p, res, platformStamp(now), now); err != nil {
			t.Fatal(err)
		}
	}
	if n := l.text(`SELECT (SELECT count(*) FROM report_runs) || ' ' || (SELECT count(*) FROM outbox_recipients)`); n != "1 1" {
		t.Errorf("runs and mails: %s", n)
	}
}

// A mail about hundreds of ports names the worst and leads to the others.
func TestReportLongMail(t *testing.T) {
	l := newReportLab(t)
	name := strings.Repeat("A long name ", 20)
	l.exec(`WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i + 1 FROM n WHERE i < 499) INSERT INTO switch_ports (id,switch_id,role,name,if_index,speed_mbps) SELECT i, 1, 'peering', 'Et' || i, i, 1000 FROM n;
		INSERT INTO members (id,name,short_name,display_name,kind,asn) SELECT id, '` + name + `' || id, 'm' || id, '` + name + `' || id, 'full', 60000 + id FROM switch_ports WHERE id >= 100;
		INSERT INTO ports (id,member_id) SELECT id, id FROM switch_ports WHERE id >= 100; INSERT INTO port_links (id,port_id,switch_port_id,state) SELECT id, id, id, 'connected' FROM switch_ports WHERE id >= 100`)
	for id := int64(100); id < 500; id++ {
		l.write(traffic.Link, id, "rates_5m", l.now-600, "errors_in,discards_out", id*10_000, 7_000)
	}
	var m struct{ Subject, Text string }
	l.must(200, "op", "GET", "/reports/errors/mail", nil, &m)
	if m.Subject != "Ports with errors or discards: 400" || strings.Count(m.Text, "errors: ") != 100 || !strings.Contains(m.Text, "\nAnd 300 more.\n") || !strings.Contains(m.Text, "sw1 Et499") || strings.Contains(m.Text, "sw1 Et399\n") || len(m.Text) > 100_000 {
		t.Errorf("%s, %d bytes, %d ports\n%.600s", m.Subject, len(m.Text), strings.Count(m.Text, "errors: "), m.Text)
	}
}

// Each mail in both languages, with everything an entry can have.
func TestReportTextsAreComplete(t *testing.T) {
	l := newReportLab(t)
	nan := trafficNumber(math.NaN())
	items := map[string]any{
		"full":    []TrafficUse{{Kind: "core", ID: 1, Side: "b", Name: "Core one", Links: []string{"sw1 Et1", "sw1 Et2", "sw1 Et3", "sw1 Et4"}, Capacity: 4e9, Peak: trafficPair(1e9, 2e9), Percent: 50, Busiest: "sw1 Et3", BusiestUse: 99.5}},
		"errors":  []ReportCount{{Kind: "port", ID: 1, Name: "Example", Port: "sw1 Et1", Errors: trafficPair(1234567, 0), Discards: trafficPair(0, 5), Sum: 1234572, Before: 7}, {Kind: "port", ID: 2, Name: "Other", Port: "sw1 Et2", Errors: TrafficPair{nan, nan}, Discards: trafficPair(8, 0), Sum: 8, Before: nan}},
		"changes": []ReportChange{{MemberID: 2, Name: "Example", ASN: 64500, Weeks: 12, In: ReportShift{Now: 0, Usual: 5e8, Change: -1, Unusual: true}, Out: ReportShift{Now: 2e9, Usual: 0, Change: nan, Unusual: true}}},
	}
	for lang, wants := range map[string]map[string]string{
		"en": {"full": "sw1 Et1, sw1 Et2, sw1 Et3 …\n  50% of 4 Gbit/s, highest 2 Gbit/s out\n  sw1 Et3 alone: 99.5%\n  https://ixp.example.net/network/core-links/1?period=week&side=b\n\nAnd 2 more.\n", "errors": "errors: 1,234,567 in, 0 out\n  discards: 0 in, 5 out\n  in the 7 days before: 7\n", "changes": "from 2026-12-14 to 2026-12-20 (UTC)"},
		"zh": {"full": "容量 4 Gbit/s，已用 50%，流出峰值 2 Gbit/s\n  其中 sw1 Et3 单独达到 99.5%\n", "errors": "错误帧：流入 1,234,567，流出 0\n  丢弃帧：流入 0，流出 5\n  此前 7 天：7\n", "changes": "流入：0 bit/s，通常 500 Mbit/s（-100%）\n  流出：2 Gbit/s，通常 0 bit/s\n"},
	} {
		l.must(200, "op", "PUT", "/settings", obj{"changes": obj{"exchange.language": lang}}, nil)
		for name, list := range items {
			p := reportUsual(name)
			p.Weekday = "monday"
			letter, err := l.reportLetter(t.Context(), l.DB, name, p, &ReportResult{From: 1797206400, Until: 1797811200, Found: 3, Items: list})
			if err != nil {
				t.Fatal(err)
			}
			if name == "full" {
				letter.Data["More"] = 2
			}
			letter.To = "a@example.net"
			if m, err := l.peopleCompose(t.Context(), l.DB, letter); err != nil || m.Validate() != nil || !strings.Contains(m.Text, wants[name]) || strings.Contains(m.Text, "<no value>") || strings.Contains(m.Text, "NaN") {
				t.Errorf("%s in %s: %v, no %q in\n%s\n%s", name, lang, err, wants[name], m.Subject, m.Text)
			}
		}
	}
}

func TestReportTimes(t *testing.T) {
	oslo, _ := time.LoadLocation("Europe/Oslo")
	for _, x := range []struct {
		weekday       string
		hour          int
		zone          *time.Location
		now, was, due string
	}{
		{"daily", 8, time.UTC, "2026-12-25T07:59:59Z", "2026-12-24T08:00:00Z", "2026-12-25T08:00:00Z"},
		{"daily", 8, time.UTC, "2026-12-25T08:00:00Z", "2026-12-25T08:00:00Z", "2026-12-26T08:00:00Z"},
		{"monday", 8, time.UTC, "2026-12-25T12:00:00Z", "2026-12-21T08:00:00Z", "2026-12-28T08:00:00Z"},
		{"friday", 23, time.UTC, "2026-12-25T12:00:00Z", "2026-12-18T23:00:00Z", "2026-12-25T23:00:00Z"},
		{"sunday", 0, oslo, "2026-12-26T23:30:00Z", "2026-12-26T23:00:00Z", "2027-01-02T23:00:00Z"},
		{"daily", 8, oslo, "2026-03-28T12:00:00Z", "2026-03-28T07:00:00Z", "2026-03-29T06:00:00Z"}, // summer time begins that night
	} {
		now, _ := time.Parse(time.RFC3339, x.now)
		if last, next := (reportPlan{Weekday: x.weekday, Hour: x.hour}).times(x.zone, now); platformStamp(last) != x.was || platformStamp(next) != x.due {
			t.Errorf("%s at %d, now %s: %s and %s, want %s and %s", x.weekday, x.hour, x.now, platformStamp(last), platformStamp(next), x.was, x.due)
		}
	}
}

func TestReportsGoOutOnce(t *testing.T) {
	l := newReportLab(t)
	sent := func(what string, now time.Time, want ...string) {
		t.Helper()
		if _, err := l.reportsDue(t.Context(), now); err != nil {
			t.Fatal(what, err)
		}
		// The mail leaves in the background, maybe while this looks.
		for i := 0; l.text(`SELECT count(*) FROM outbox_recipients WHERE status IN ('waiting','sending')`) != "0"; i++ {
			if i > 1000 {
				t.Fatal(what, "the mail does not leave")
			}
			time.Sleep(10 * time.Millisecond)
		}
		got := []string{}
		for _, m := range l.box.Sent() {
			got = append(got, m.To[0]+" "+m.Subject)
		}
		l.box.Reset()
		if slices.Sort(got); !slices.Equal(got, append([]string{}, want...)) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	run := func() string {
		return l.text(`SELECT report || ' ' || found || ' ' || mails || ' ' || outcome || ' ' || (due IS NULL) FROM report_runs ORDER BY id DESC LIMIT 1`)
	}
	now := time.Now().UTC()
	hour := now.Truncate(time.Hour)
	l.write(traffic.Link, 1, "rates_5m", l.now-600, "errors_in", 1_000_000)
	sent("switched off", now)
	plan := obj{"enabled": true, "weekday": "daily", "hour": hour.Hour(), "frames": 1, "counted": "both"}
	l.must(200, "op", "PUT", "/reports/errors", plan, nil)
	sent("switched on after its hour", now)
	var got reportAnswer[ReportCount]
	if l.must(200, "op", "GET", "/reports/errors", nil, &got); got.Next != platformStamp(hour.AddDate(0, 0, 1)) || got.Last != nil || !got.Mail || !slices.Equal(got.Readers, []string{"op@example.net"}) || got.TimeZone != "UTC" {
		t.Errorf("%+v", got)
	}
	l.exec(`UPDATE settings SET value = json_set(value, '$.since', ?) WHERE key = 'report_errors'`, platformStamp(hour.Add(-time.Hour)))
	// Nobody named: every operator, in the language of the exchange.
	sent("due", now, "op@example.net Ports with errors or discards: 1")
	if run() != "errors 1 1 sent 0" {
		t.Error(run())
	}
	sent("a second time", now)
	l.must(200, "op", "PUT", "/settings", obj{"changes": obj{"exchange.language": "zh"}}, nil)
	plan["recipients"] = []string{"noc@example.net", "NOC@example.net", "boss@example.net"}
	l.must(200, "op", "PUT", "/reports/errors", plan, nil)
	sent("the same day with other recipients", now)
	var made obj
	l.must(200, "op", "POST", "/reports/errors/mail", obj{}, &made)
	if made["mails"] != 2.0 || run() != "errors 1 2 sent 1" {
		t.Errorf("by hand: %v, %s", made, run())
	}
	sent("by hand", now, "boss@example.net 出现错误帧或丢弃帧的端口：1 个", "noc@example.net 出现错误帧或丢弃帧的端口：1 个")
	if s := l.text(`SELECT summary || ' ' || changes FROM audit_log WHERE action = 'send'`); s != `errors {"mails":[null,2]}` {
		t.Error(s)
	}
	// Three days later nothing is wrong any more, and nobody gets a mail. What
	// was missed in between is not made up for one by one.
	later := now.AddDate(0, 0, 3)
	l.write(traffic.Link, 1, "rates_5m", later.Unix()-600, "errors_in", 0)
	sent("nothing to say", later)
	if run() != "errors 0 0 nothing 0" || l.text(`SELECT count(*) FROM report_runs`) != "3" {
		t.Error(run(), l.text(`SELECT count(*) FROM report_runs`))
	}
	l.must(200, "op", "GET", "/reports/errors", nil, &got)
	if got.Last == nil || got.Last.Outcome != "nothing" || got.Last.ByHand {
		t.Errorf("%+v", got.Last)
	}
	// Without a mail server old news must not wait for the day there is one.
	l.Mail = nil
	l.must(409, "op", "POST", "/reports/errors/mail", obj{}, nil)
	l.exec(`DELETE FROM report_runs`)
	if n, err := l.reportsDue(t.Context(), now); err != nil || n != (reportCounts{unsent: 1}) || run() != "errors 1 0 mail_off 0" || l.text(`SELECT count(*) FROM outbox_recipients WHERE status = 'waiting'`) != "0" {
		t.Error(err, run())
	}
}

func TestReportPlanIsChecked(t *testing.T) {
	l := newReportLab(t)
	for _, x := range []struct{ report, change, field, code string }{
		{"full", "percent=0", "percent", "range"}, {"full", "percent=101", "percent", "range"}, {"full", "hour=24", "hour", "range"}, {"full", "weekday=someday", "weekday", "choice"}, {"full", "recipients=nobody", "recipients", "email"}, {"full", "recipients=boss@example", "recipients", "email_domain"},
		{"errors", "frames=0", "frames", "range"}, {"errors", "counted=all", "counted", "choice"}, {"changes", "spread=0", "spread", "range"}, {"changes", "megabits=0", "megabits", "range"},
	} {
		in := obj{"weekday": "daily", "hour": 8, "percent": 80, "counted": "both", "frames": 1, "spread": 1.5, "megabits": 100, "recipients": []string{}}
		key, v, _ := strings.Cut(x.change, "=")
		var n int
		if in[key] = v; key == "recipients" {
			in[key] = []string{v}
		} else if _, err := fmt.Sscan(v, &n); err == nil {
			in[key] = n
		}
		l.refused("PUT", "/reports/"+x.report, in, map[string]string{x.field: x.code})
	}
	// Limits of another report are not looked at.
	l.must(200, "op", "PUT", "/reports/full", obj{"weekday": "daily", "hour": 8, "percent": 80, "frames": 0}, nil)
	l.must(404, "op", "GET", "/reports/other", nil, nil)
	l.must(403, "mgr", "GET", "/reports/full", nil, nil)
}

func TestAllMembersOnOnePage(t *testing.T) {
	l := newReportLab(t)
	const mbit = 1e6 / 8
	l.exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn,left_on) VALUES (5,'No Port','noport','No Port','full',64505,NULL),(6,'Left','left','Left','full',64506,'2026-01-01');
		INSERT INTO ports (id,member_id) VALUES (6,6),(7,5); INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (6,6,6,'connected'),(7,7,NULL,'awaitingxconnect');
		INSERT INTO port_vlans (port_id,vlan_id) VALUES (2,1); INSERT INTO infrastructures (id,name,short_name) VALUES (2,'LAN Two','two')`)
	at := l.now - l.now%1800 - 3600
	for i := range int64(6) {
		l.write(traffic.Member, 2, "rates_5m", at-i*300, reportBytes, 100*mbit, 50*mbit)
	}
	l.write(traffic.Member, 2, "rates_5m", l.now, reportBytes, 10*mbit, 20*mbit)
	l.write(traffic.MemberPort, 1, "rates_5m", l.now, reportBytes, 10*mbit, 20*mbit)
	l.write(traffic.MemberPort, 2, "rates_5m", l.now, reportBytes, 7*mbit, 7*mbit)
	type answer struct {
		Items []struct {
			ReportsMember
			In  []*float64 `json:"in"`
			Out []*float64 `json:"out"`
		}
		Moments                []int64
		Total                  int
		Infrastructures, VLANs []TrafficScope
	}
	get := func(user, query string) (a answer) {
		t.Helper()
		l.must(200, user, "GET", "/traffic/members"+query, nil, &a)
		return a
	}
	a := get("op", "")
	if a.Total != 2 || a.Items[0].Name != "Example" || a.Items[0].ID != 2 || a.Items[1].ID != 3 || len(a.Infrastructures) != 2 || len(a.VLANs) != 2 {
		t.Fatalf("%+v", a)
	}
	v, k := a.Items[0], slices.Index(a.Moments, at)
	last, _ := slices.BinarySearch(a.Moments, l.now)
	if k < 0 || len(v.In) != len(a.Moments) || v.In[k] == nil || *v.In[k] != 100e6 || *v.Out[k] != 50e6 || v.In[k-1] != nil || v.In[last] == nil || *v.In[last] != 10e6 {
		t.Errorf("values %v at %v", v.In, a.Moments)
	}
	if v.Now != trafficPair(10e6, 20e6) || v.Highest != trafficPair(100e6, 50e6) || v.Total != trafficPair(100e6/8*1800+10e6/8*300, 50e6/8*1800+20e6/8*300) {
		t.Errorf("%+v", v)
	}
	if a.Items[1].In[0] != nil {
		t.Error("a member without values has some")
	}
	// A part of the exchange shows ports, with the VLANs a switch cannot tell apart.
	a = get("op", "?infrastructure=1")
	if a.Total != 2 || a.Items[0].Detail != "sw1 Et1, sw1 Et2" || a.Items[1].MemberID != 3 || a.Items[1].ID != 2 || a.Items[1].VLANs != 2 || a.Items[1].Now != trafficPair(7e6, 7e6) {
		t.Errorf("%+v", a.Items)
	}
	if a = get("op", "?infrastructure=2"); a.Total != 0 {
		t.Errorf("%+v", a.Items)
	}
	if a = get("op", "?vlan=2&period=year&category=packets"); a.Total != 1 || a.Items[0].ID != 2 || len(a.Moments) != 74 && len(a.Moments) != 73 {
		t.Errorf("%d moments, %+v", len(a.Moments), a.Items)
	}
	l.must(404, "op", "GET", "/traffic/members?vlan=9", nil, nil)
	l.must(422, "op", "GET", "/traffic/members?period=hour", nil, nil)
	// Whoever may see the traffic of all members, and nobody else.
	l.must(403, "mgr", "GET", "/traffic/members", nil, nil)
	l.must(401, "", "GET", "/traffic/members", nil, nil)
	l.audience("members", "manager")
	l.must(403, "view", "GET", "/traffic/members", nil, nil)
	if a = get("mgr", "?vlan=1"); a.Total != 2 || len(a.VLANs) != 1 {
		t.Errorf("%+v", a)
	}
	l.must(404, "mgr", "GET", "/traffic/members?vlan=2", nil, nil) // private
	l.audience("members", "public")
	get("", "?category=errors")
	// Where only this is open, the page that leads to it is in the menu.
	for _, key := range []string{"exchange", "infrastructures", "facilities", "vlans", "switches", "core"} {
		l.audience(key, "operator")
	}
	var closed struct{ Closed []string }
	if l.must(200, "view", "GET", "/functions", nil, &closed); slices.Contains(closed.Closed, "traffic") {
		t.Error("nothing leads to the traffic of the members")
	}
}

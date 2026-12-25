package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/mail"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
)

// Reports about traffic. Each is worked out from the measurements when somebody
// looks at it, and goes out by mail at the time chosen for it. Mail only leaves
// when there is something to say.

// The reports, as people write them on the shell and in addresses.
const (
	reportFull    = "full"    // ports and core links that are nearly full
	reportErrors  = "errors"  // ports that count errors or discards
	reportChanges = "changes" // members whose traffic is not what it usually is
)

var reportNames = []string{reportFull, reportErrors, reportChanges}

// reportDaily is every day; the others are as Go calls them.
const reportDaily = "daily"

var reportDays = []string{reportDaily, "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

const (
	reportWeeks   = 12  // that a day is compared with at most
	reportFewest  = 4   // of them that must have been measured
	reportKnown   = 0.9 // of a day, or its average is only that of its busy or its quiet hours
	reportEntries = 100 // in one mail; the page has them all
)

// reportPlan is when a report goes out by mail and what it lists. Each has a
// row of its own in the settings.
type reportPlan struct {
	Enabled    bool     `json:"enabled"`
	Recipients []string `json:"recipients"` // empty for every operator
	Weekday    string   `json:"weekday"`    // one of reportDays
	Hour       int      `json:"hour"`       // at the exchange
	Percent    int      `json:"percent"`    // full: used that much at least
	Counted    string   `json:"counted"`    // errors: errors, discards or both
	Frames     int      `json:"frames"`     // errors: that many of them at least
	Spread     float64  `json:"spread"`     // changes: more than that many standard deviations
	Megabits   int      `json:"megabits"`   // changes: by that much per second at least
	Version    int64    `json:"version"`
	since      string   // nothing that was due before is sent
}

// reportStored is the row in the settings.
type reportStored struct {
	reportPlan
	Since string `json:"since"`
}

func reportUsual(name string) reportPlan {
	p := reportPlan{Recipients: []string{}, Weekday: reportDaily, Hour: 8, Percent: 80, Counted: "both", Frames: 1, Spread: 1.5, Megabits: 100}
	if name == reportFull {
		p.Weekday = "monday"
	}
	return p
}

// span is what the report covers in seconds: the time since the last one.
func (p reportPlan) span() int64 {
	if p.Weekday == reportDaily {
		return trafficPeriods["day"]
	}
	return trafficPeriods["week"]
}

func (a *API) reportPlan(ctx context.Context, q rowQuerier, name string) (p reportPlan, err error) {
	stored := reportStored{reportPlan: reportUsual(name)}
	var raw string
	err = q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, "report_"+name).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &stored)
	}
	p = stored.reportPlan
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, fmt.Errorf("settings of the report %s: %w", name, err)
	}
	p.since = stored.Since
	p.Version, err = settingVersion(ctx, q, "report_"+name)
	return p, err
}

func (p *reportPlan) check(name string, c check) {
	list := []string{}
	for _, a := range p.Recipients {
		if c.email("recipients", &a); a != "" && c["recipients"] == "" && !settings.FullDomain(a) {
			c["recipients"] = "email_domain"
		}
		if a != "" && !slices.ContainsFunc(list, func(b string) bool { return strings.EqualFold(a, b) }) {
			list = append(list, a)
		}
	}
	if p.Recipients = list; len(list) > 20 {
		c["recipients"] = "too_many"
	}
	routingOneOf(c, "weekday", p.Weekday, reportDays...)
	within := func(field string, v, low, high float64) {
		if !(v >= low && v <= high) {
			c[field] = "range"
		}
	}
	within("hour", float64(p.Hour), 0, 23)
	switch name {
	case reportFull:
		within("percent", float64(p.Percent), 1, 100)
	case reportErrors:
		routingOneOf(c, "counted", p.Counted, "both", "errors", "discards")
		within("frames", float64(p.Frames), 1, 1e9)
	case reportChanges:
		within("spread", p.Spread, 0.5, 10)
		within("megabits", float64(p.Megabits), 1, 1e6)
	}
}

// times are the moment at which the report was due last and the next one.
func (p reportPlan) times(zone *time.Location, now time.Time) (last, next time.Time) {
	now = now.In(zone)
	for d := -7; ; d++ {
		at := time.Date(now.Year(), now.Month(), now.Day()+d, p.Hour, 0, 0, 0, zone)
		if p.Weekday != reportDaily && !strings.EqualFold(at.Weekday().String(), p.Weekday) {
			continue
		}
		if at.After(now) {
			return last.UTC(), at.UTC()
		}
		last = at
	}
}

// ReportResult is what a report says at a moment.
type ReportResult struct {
	From       int64 `json:"from"` // the time it is about
	Until      int64 `json:"until"`
	Found      int   `json:"found"`
	Items      any   `json:"items"`      // []TrafficUse, []ReportCount or []ReportChange, worst first
	Unmeasured bool  `json:"unmeasured"` // there are no values that say anything about it
	Young      int   `json:"young"`      // members without enough earlier weeks to compare with
	Gaps       int   `json:"gaps"`       // members of whom too much of that time is missing
	Speedless  int   `json:"speedless"`  // ports nobody knows the speed of
	late       bool  // the last day has no values, so it is about an earlier one
}

func (a *API) report(ctx context.Context, name string, p reportPlan, now time.Time) (*ReportResult, error) {
	switch name {
	case reportFull:
		return a.reportFull(ctx, p, now)
	case reportErrors:
		return a.reportErrors(ctx, p, now)
	}
	return a.reportChanges(ctx, p, now)
}

// reportFull lists what the page of port utilisation shows from the limit on.
func (a *API) reportFull(ctx context.Context, p reportPlan, now time.Time) (*ReportResult, error) {
	all, err := a.trafficUses(ctx, now, p.span())
	if err != nil {
		return nil, err
	}
	out := &ReportResult{From: now.Unix() - p.span(), Until: now.Unix(), Unmeasured: len(all) == 0}
	for _, v := range all {
		if v.Capacity == 0 {
			out.Speedless++
		}
	}
	all = slices.DeleteFunc(all, func(v TrafficUse) bool { return !v.full(float64(p.Percent)) })
	slices.SortStableFunc(all, func(x, y TrafficUse) int {
		return cmp.Or(-trafficCompare(max(x.Percent, x.BusiestUse), max(y.Percent, y.BusiestUse)), strings.Compare(x.Name, y.Name))
	})
	out.Items, out.Found = all, len(all)
	return out, nil
}

// ReportCount is what one switch port counted that should not be there.
type ReportCount struct {
	Kind     string        `json:"kind"` // port or core
	ID       int64         `json:"id"`   // of the port or the core link
	Side     string        `json:"side"` // a or b, for a core link
	LinkID   int64         `json:"linkId"`
	MemberID int64         `json:"memberId"`
	Name     string        `json:"name"` // member, or title of the core link
	Port     string        `json:"port"` // switch and port
	Errors   TrafficPair   `json:"errors"`
	Discards TrafficPair   `json:"discards"`
	Sum      trafficNumber `json:"sum"`
	Before   trafficNumber `json:"before"` // the same for the time before, null when too little of it was measured
}

func (a *API) reportErrors(ctx context.Context, p reportPlan, now time.Time) (*ReportResult, error) {
	until, span := now.Unix(), p.span()
	step := traffic.StepFor(until-2*span, until, 800, now) // as on the page of the port
	out := &ReportResult{From: until - span, Until: until}
	layout, err := traffic.LoadLayout(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	kinds := []traffic.Category{traffic.Errors, traffic.Discards}
	if p.Counted == "errors" {
		kinds = kinds[:1]
	} else if p.Counted == "discards" {
		kinds = kinds[1:]
	}
	was, is := map[traffic.Category]map[traffic.Subject]*traffic.Stats{}, map[traffic.Category]map[traffic.Subject]*traffic.Stats{}
	for _, c := range kinds {
		if is[c], err = a.Traffic.Compare(ctx, traffic.Link, c, traffic.Window{From: until - span, To: until, Step: step}); err != nil {
			return nil, err
		}
		if was[c], err = a.Traffic.Compare(ctx, traffic.Link, c, traffic.Window{From: until - 2*span, To: until - span, Step: step}); err != nil {
			return nil, err
		}
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT l.id, CASE WHEN c.id IS NULL THEN 'port' ELSE 'core' END, coalesce(c.bundle_id, l.port_id), CASE l.id WHEN c.link_a_id THEN 'a' WHEN c.link_b_id THEN 'b' ELSE '' END,
			CASE WHEN c.id IS NULL THEN m.id ELSE 0 END, coalesce(b.graph_title, m.display_name), s.name || ' ' || sp.name
		FROM port_links l JOIN ports p ON p.id = l.port_id JOIN members m ON m.id = p.member_id JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id
			LEFT JOIN core_links c ON l.id IN (c.link_a_id, c.link_b_id) LEFT JOIN core_bundles b ON b.id = c.bundle_id`)
	links, err := collect(rs, err, func(rs *sql.Rows, v *ReportCount) error {
		return rs.Scan(&v.LinkID, &v.Kind, &v.ID, &v.Side, &v.MemberID, &v.Name, &v.Port)
	})
	if err != nil {
		return nil, err
	}
	known := map[int64]ReportCount{}
	for _, v := range links {
		known[v.LinkID] = v
	}
	items, nan := []ReportCount{}, trafficNumber(math.NaN())
	out.Unmeasured = true
	for _, port := range layout.Ports {
		if !port.Counts() && port.Core == 0 {
			continue
		}
		v, at := known[port.Link], port.LinkSubject()
		v.Errors, v.Discards, v.Before = TrafficPair{nan, nan}, TrafficPair{nan, nan}, nan
		var before trafficNumber
		comparable := true
		for _, c := range kinds {
			st, old := is[c][at], was[c][at]
			if st == nil {
				continue
			}
			out.Unmeasured = false
			pair := trafficPair(math.Round(st.TotalIn), math.Round(st.TotalOut))
			if c == traffic.Errors {
				v.Errors = pair
			} else {
				v.Discards = pair
			}
			v.Sum += trafficKnown(pair.In) + trafficKnown(pair.Out)
			if old == nil || 2*old.Seconds < st.Seconds {
				comparable = false
				continue
			}
			before += trafficKnown(trafficNumber(math.Round(old.TotalIn))) + trafficKnown(trafficNumber(math.Round(old.TotalOut)))
		}
		if v.Sum < trafficNumber(p.Frames) {
			continue
		}
		if comparable {
			v.Before = before
		}
		items = append(items, v)
	}
	slices.SortStableFunc(items, func(x, y ReportCount) int {
		return cmp.Or(-trafficCompare(x.Sum, y.Sum), strings.Compare(x.Name, y.Name), strings.Compare(x.Port, y.Port))
	})
	out.Items, out.Found = items, len(items)
	return out, nil
}

// ReportShift compares the average rate of a day or week, in bits per second,
// with the same days of earlier weeks.
type ReportShift struct {
	Now     trafficNumber `json:"now"`
	Usual   trafficNumber `json:"usual"`
	Change  trafficNumber `json:"change"` // share of the usual, null when there was none
	Unusual bool          `json:"unusual"`
}

type ReportChange struct {
	MemberID int64       `json:"memberId"`
	Name     string      `json:"name"`
	ASN      int64       `json:"asn"`
	Weeks    int         `json:"weeks"` // it was compared with
	In       ReportShift `json:"in"`
	Out      ReportShift `json:"out"`
}

// reportChanges compares the last finished day with the same weekday of the
// weeks before, and a report that comes once a week the last seven days with
// the weeks before them.
func (a *API) reportChanges(ctx context.Context, p reportPlan, now time.Time) (*ReportResult, error) {
	const day, week = int64(86400), int64(7 * 86400)
	items := []ReportChange{}
	out := &ReportResult{Items: items}
	days, err := a.Traffic.Days(ctx, 1, now)
	if err != nil {
		return nil, err
	}
	if len(days) == 0 {
		out.Unmeasured = true
		return out, nil
	}
	span := p.span()
	out.From, out.Until, out.late = days[0]-span, days[0], now.Unix()-days[0] >= day
	history, err := a.Traffic.All(ctx, traffic.Member, traffic.Bits, traffic.Window{From: out.From - reportWeeks*week, To: out.Until, Step: day}, day)
	if err != nil {
		return nil, err
	}
	subjects, err := traffic.ResolveAll(ctx, a.DB, traffic.Member)
	if err != nil {
		return nil, err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT m.id, m.display_name, coalesce(m.asn,0) FROM members m WHERE m.kind NOT IN ('internal','associate') AND `+queueCurrent)
	members, err := collect(rs, err, func(rs *sql.Rows, v *ReportChange) error { return rs.Scan(&v.MemberID, &v.Name, &v.ASN) })
	if err != nil {
		return nil, err
	}
	out.Unmeasured = true
	for _, m := range members {
		// The averages of each stretch, the one in question first.
		var in, sent []float64
		for k := range int64(reportWeeks + 1) {
			var part []traffic.Point
			for _, d := range history[subjects[m.MemberID]] {
				if d.Time > out.From-k*week && d.Time <= out.Until-k*week {
					part = append(part, d)
				}
			}
			st := traffic.Summarise(part)
			if st != nil && float64(st.Seconds) >= reportKnown*float64(span) {
				in, sent = append(in, st.AverageIn), append(sent, st.AverageOut)
			} else if k == 0 {
				if st != nil {
					out.Gaps++
				}
				break
			}
		}
		if len(in) == 0 {
			continue
		}
		if m.Weeks = len(in) - 1; m.Weeks < reportFewest {
			out.Young++
			continue
		}
		out.Unmeasured = false
		m.In, m.Out = p.shift(in), p.shift(sent)
		if m.In.Unusual || m.Out.Unusual {
			items = append(items, m)
		}
	}
	size := func(m ReportChange) (n trafficNumber) {
		for _, s := range []ReportShift{m.In, m.Out} {
			if s.Unusual {
				n = max(n, trafficNumber(math.Abs(float64(s.Now-s.Usual))))
			}
		}
		return n
	}
	slices.SortStableFunc(items, func(x, y ReportChange) int {
		return cmp.Or(-trafficCompare(size(x), size(y)), strings.Compare(x.Name, y.Name))
	})
	out.Items, out.Found = items, len(items)
	return out, nil
}

// shift compares the first value with the others.
func (p reportPlan) shift(v []float64) ReportShift {
	n := float64(len(v) - 1)
	mean, squares := 0.0, 0.0
	for _, x := range v[1:] {
		mean += x / n
	}
	for _, x := range v[1:] {
		squares += (x - mean) * (x - mean)
	}
	by := v[0] - mean
	s := ReportShift{Now: trafficNumber(v[0]), Usual: trafficNumber(mean), Change: trafficNumber(math.NaN())}
	if mean > 0 {
		s.Change = trafficNumber(by / mean)
	}
	s.Unusual = math.Abs(by) > p.Spread*math.Sqrt(squares/(n-1)) && math.Abs(by) >= float64(p.Megabits)*1e6
	return s
}

// ReportRun is what became of a report when it was due or somebody sent it.
type ReportRun struct {
	At      string `json:"at"`
	ByHand  bool   `json:"byHand"`
	Found   int    `json:"found"`
	Mails   int    `json:"mails"`
	Outcome string `json:"outcome"` // sent, nothing, unmeasured or mail_off
}

// Report is a report as its page shows it.
type Report struct {
	Report string     `json:"report"`
	Plan   reportPlan `json:"plan"`
	ReportResult
	TimeZone string     `json:"timeZone"`
	Readers  []string   `json:"readers"` // whom it goes to
	Mail     bool       `json:"mail"`    // a mail server is set up
	Next     string     `json:"next"`    // when it is due, empty while it is off
	Last     *ReportRun `json:"last"`
}

func (a *API) reportsRoutes(operator, public chi.Router) {
	handle(operator, "GET", "/reports/{report}", a.reportShow)
	handle(operator, "PUT", "/reports/{report}", a.reportSave)
	handle(operator, "GET", "/reports/{report}/mail", a.reportPreview)
	handle(operator, "POST", "/reports/{report}/mail", a.reportSend)
	handle(public, "GET", "/traffic/members", a.reportsMembers)
}

func reportParam(r *http.Request) (string, error) {
	name := chi.URLParam(r, "report")
	if !slices.Contains(reportNames, name) {
		return "", httpx.NotFound("Report")
	}
	return name, nil
}

func (a *API) reportShow(w http.ResponseWriter, r *http.Request) error {
	name, err := reportParam(r)
	if err != nil {
		return err
	}
	ctx, now := r.Context(), platformNow()
	out := Report{Report: name}
	if out.Plan, err = a.reportPlan(ctx, a.DB, name); err != nil {
		return err
	}
	res, err := a.report(ctx, name, out.Plan, now)
	if err != nil {
		return err
	}
	out.ReportResult = *res
	zone, err := settings.Zone(ctx, a.DB)
	if err != nil {
		return err
	}
	if out.TimeZone = zone.String(); out.Plan.Enabled {
		_, next := out.Plan.times(zone, now)
		out.Next = platformStamp(next)
	}
	if out.Readers, err = a.reportReaders(ctx, a.DB, out.Plan.Recipients); err != nil {
		return err
	}
	switch err := mail.Ready(ctx, a.DB, a.Mail); {
	case err == nil:
		out.Mail = true
	case !errors.Is(err, mail.ErrNotConfigured):
		return err
	}
	last := ReportRun{}
	switch err := a.DB.QueryRowContext(ctx, `SELECT at, due IS NULL, found, mails, outcome FROM report_runs WHERE report = ? ORDER BY id DESC LIMIT 1`, name).Scan(&last.At, &last.ByHand, &last.Found, &last.Mails, &last.Outcome); {
	case err == nil:
		out.Last = &last
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) reportSave(w http.ResponseWriter, r *http.Request) error {
	name, err := reportParam(r)
	if err != nil {
		return err
	}
	in := reportUsual(name)
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	in.check(name, c)
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		old, err := a.reportPlan(ctx, tx, name)
		if err != nil {
			return err
		}
		if err := freshSetting(ctx, tx, in.Version, old, "report_"+name); err != nil {
			return err
		}
		// A report that is switched on at ten is not the one that was due at eight.
		if in.since = old.since; in.Enabled != old.Enabled || in.Weekday != old.Weekday || in.Hour != old.Hour {
			in.since = platformStamp(platformNow())
		}
		in.Version = 0 // counted beside the value
		raw, err := json.Marshal(reportStored{in, in.since})
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_by) VALUES (?1, ?2, ?3) ON CONFLICT (key) DO UPDATE SET value = ?2, updated_by = ?3, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE value IS NOT ?2`, "report_"+name, string(raw), identity.From(ctx).UserID); err != nil {
			return err
		}
		if in.Version, err = settingVersion(ctx, tx, "report_"+name); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "report", 0, 0, name, old, in)
	}); err != nil {
		return err
	}
	return a.reportShow(w, r)
}

// ReportsJobs send the reports that are due.
func (a *API) ReportsJobs() []jobs.Job {
	return []jobs.Job{{Name: "reports", When: jobs.Clock(5 * time.Minute), Timeout: 10 * time.Minute, Run: func(ctx context.Context) (string, error) {
		n, err := a.reportsDue(ctx, platformNow())
		return jobs.Say("reports_sent", "mails", n.mails, "quiet", n.quiet, "unmeasured", n.unmeasured, "unsent", n.unsent), err
	}}}
}

// reportCounts say what one run of the job did: mails queued, and reports that
// had nothing to say, nothing to go by, or no mail server to leave through.
type reportCounts struct{ mails, quiet, unmeasured, unsent int }

// reportsDue sends what was due since the last run. After a longer pause only
// the newest of several is made up for.
func (a *API) reportsDue(ctx context.Context, now time.Time) (n reportCounts, err error) {
	zone, err := settings.Zone(ctx, a.DB)
	if err != nil {
		return n, err
	}
	for _, name := range reportNames {
		p, e := a.reportPlan(ctx, a.DB, name)
		if e != nil || !p.Enabled {
			err = errors.Join(err, e)
			continue
		}
		last, _ := p.times(zone, now)
		since, _ := time.Parse(time.RFC3339, p.since)
		due := platformStamp(last)
		done := !last.After(since)
		if !done {
			done, e = reportDone(ctx, a.DB, name, due)
		}
		if e != nil || done {
			err = errors.Join(err, e)
			continue
		}
		res, e := a.report(ctx, name, p, now)
		if e != nil {
			err = errors.Join(err, e)
			continue
		}
		if res.late && now.Unix()%86400 < 1800 {
			continue // the day that has just ended is not summed up yet
		}
		run, e := a.reportGo(ctx, name, p, res, due, now)
		if err = errors.Join(err, e); e != nil {
			continue
		}
		n.mails += run.Mails
		switch run.Outcome {
		case "nothing":
			n.quiet++
		case "unmeasured":
			n.unmeasured++
		case "mail_off":
			n.unsent++
		}
	}
	if n.mails > 0 {
		a.post().Soon()
	}
	return n, err
}

// reportDone says whether the report that was due then, or a later one, is out.
func reportDone(ctx context.Context, q rowQuerier, name, due string) (done bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM report_runs WHERE report = ? AND due >= ?)`, name, due).Scan(&done)
	return done, err
}

// reportGo queues the mail about a result and notes both. due is empty when
// somebody asked for it.
func (a *API) reportGo(ctx context.Context, name string, p reportPlan, res *ReportResult, due string, now time.Time) (run ReportRun, err error) {
	run = ReportRun{At: platformStamp(now), ByHand: due == "", Found: res.Found, Outcome: "nothing"}
	if res.Unmeasured || res.late && due != "" { // what an earlier day was like has been told
		run.Found, run.Outcome = 0, "unmeasured"
	}
	err = a.tx(ctx, func(tx *sql.Tx) error {
		if due != "" { // another server may have been faster
			if done, err := reportDone(ctx, tx, name, due); done || err != nil {
				run = ReportRun{}
				return err
			}
		}
		if run.Found > 0 {
			run.Outcome = "sent"
			switch err := mail.Ready(ctx, tx, a.Mail); {
			case errors.Is(err, mail.ErrNotConfigured):
				run.Outcome = "mail_off"
			case err != nil:
				return err
			default:
				letter, err := a.reportLetter(ctx, tx, name, p, res)
				if err != nil {
					return err
				}
				readers, err := a.reportReaders(ctx, tx, p.Recipients)
				if err != nil {
					return err
				}
				for _, to := range readers {
					letter.To = to
					if err := a.peopleTell(ctx, tx, letter); err != nil {
						return err
					}
				}
				run.Mails = len(readers)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO report_runs (report, due, at, found, mails, outcome) VALUES (?1, nullif(?2,''), ?3, ?4, ?5, ?6)`, name, due, run.At, run.Found, run.Mails, run.Outcome); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM report_runs WHERE report = ?1 AND id NOT IN (SELECT id FROM report_runs WHERE report = ?1 ORDER BY id DESC LIMIT 100)`, name); err != nil {
			return err
		}
		if due != "" || identity.From(ctx) == nil { // the job and the shell are nobody
			return nil
		}
		return audit(ctx, tx, "send", "report", 0, 0, name, nil, map[string]any{"mails": run.Mails})
	})
	return run, err
}

// reportReaders are the addresses a report goes to.
func (a *API) reportReaders(ctx context.Context, q platformQuery, to []string) ([]string, error) {
	if len(to) > 0 {
		return to, nil
	}
	rs, err := q.QueryContext(ctx, `SELECT min(u.email) FROM users u WHERE u.disabled = 0 AND u.email <> '' AND EXISTS (SELECT 1 FROM memberships WHERE user_id = u.id AND role = 'operator') GROUP BY lower(u.email) ORDER BY min(u.id)`)
	return collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
}

func (a *API) reportPreview(w http.ResponseWriter, r *http.Request) error {
	name, err := reportParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p, err := a.reportPlan(ctx, a.DB, name)
	if err != nil {
		return err
	}
	res, err := a.report(ctx, name, p, platformNow())
	if err != nil {
		return err
	}
	letter, err := a.reportLetter(ctx, a.DB, name, p, res)
	if err != nil {
		return err
	}
	m, err := a.peopleCompose(ctx, a.DB, letter)
	if err != nil {
		return err
	}
	readers, err := a.reportReaders(ctx, a.DB, p.Recipients)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"subject": m.Subject, "text": m.Text, "readers": readers})
}

func (a *API) reportSend(w http.ResponseWriter, r *http.Request) error {
	name, err := reportParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p, err := a.reportPlan(ctx, a.DB, name)
	if err != nil {
		return err
	}
	if err := mail.Ready(ctx, a.DB, a.Mail); err != nil {
		return peopleMailError(err)
	}
	now := platformNow()
	res, err := a.report(ctx, name, p, now)
	if err != nil {
		return err
	}
	run, err := a.reportGo(ctx, name, p, res, "", now)
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, run)
}

// ShellReport is a report that somebody asks for on the server's shell. What is
// left out is as chosen on the page.
type ShellReport struct {
	Name             string
	To               []string // without an address nothing is sent
	Days             int      // 1 or 7
	Percent, Frames  int
	Megabits         int
	Spread           float64
	Errors, Discards bool
}

// ReportFromShell returns the text of the report, and how many entries it has.
func (a *API) ReportFromShell(ctx context.Context, s ShellReport) (text string, found int, err error) {
	p, err := a.reportPlan(ctx, a.DB, s.Name)
	if err != nil {
		return "", 0, err
	}
	p.Recipients = s.To
	p.Percent, p.Frames, p.Megabits, p.Spread = cmp.Or(s.Percent, p.Percent), cmp.Or(s.Frames, p.Frames), cmp.Or(s.Megabits, p.Megabits), cmp.Or(s.Spread, p.Spread)
	switch s.Days {
	case 0:
	case 1:
		p.Weekday = reportDaily
	case 7:
		p.Weekday = "monday"
	default:
		return "", 0, errors.New("--days is 1 or 7")
	}
	switch {
	case s.Errors && s.Discards:
		p.Counted = "both"
	case s.Errors:
		p.Counted = "errors"
	case s.Discards:
		p.Counted = "discards"
	}
	c := check{}
	if p.check(s.Name, c); len(c) > 0 {
		words := map[string]string{"recipients": "one of the addresses is no mail address", "percent": "--threshold goes from 1 to 100", "frames": "--least goes from 1 to 1000000000", "spread": "--stddev goes from 0.5 to 10", "megabits": "--megabits goes from 1 to 1000000"}
		for field := range c {
			err = errors.Join(err, errors.New(cmp.Or(words[field], field+": "+c[field])))
		}
		return "", 0, err
	}
	now := platformNow()
	res, err := a.report(ctx, s.Name, p, now)
	if err != nil {
		return "", 0, err
	}
	if res.late { // cron would send the news of that day again
		return "", 0, errors.New("the last day (UTC) was not measured, or it is not summed up yet. That takes until ten minutes after midnight UTC")
	}
	if len(s.To) > 0 {
		run, err := a.reportGo(ctx, s.Name, p, res, "", now)
		if err == nil && run.Outcome == "mail_off" {
			err = errors.New("no mail server is set up, so nothing was sent. Enter one under Administration, Mail server")
		}
		return "", run.Found, err
	}
	if res.Found == 0 {
		return "", 0, nil
	}
	letter, err := a.reportLetter(ctx, a.DB, s.Name, p, res)
	if err != nil {
		return "", 0, err
	}
	m, err := a.peopleCompose(ctx, a.DB, letter)
	return m.Subject + "\n\n" + m.Text, res.Found, err
}

// reportLink leads to the port or core link, with the chart the figures are from.
func reportLink(kind string, id int64, side string, weekly bool, category string) string {
	q, path := url.Values{}, "/ports/"
	if kind == "core" {
		path = "/network/core-links/"
	}
	if side == "b" {
		q.Set("side", "b")
	}
	if weekly {
		q.Set("period", "week")
	}
	if category != "" {
		q.Set("category", category)
	}
	if path += strconv.FormatInt(id, 10); len(q) > 0 {
		path += "?" + q.Encode()
	}
	return path
}

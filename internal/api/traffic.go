package api

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
)

// Traffic measurements. Who may see which series is an operator's choice, so
// most addresses are open to anybody and trafficAccess decides.
func (a *API) trafficRoutes(operator, public chi.Router) {
	for path, kind := range map[string]traffic.Kind{
		"/traffic/exchange": traffic.Exchange, "/traffic/infrastructures/{id}": traffic.Infrastructure, "/traffic/facilities/{id}": traffic.Facility,
		"/traffic/switches/{id}": traffic.Switch, "/traffic/vlans/{id}": traffic.VLAN, "/traffic/core-links/{id}": traffic.CoreA,
		"/traffic/members/{id}": traffic.Member, "/traffic/ports/{id}": traffic.MemberPort, "/traffic/links/{id}": traffic.Link,
	} {
		handle(public, "GET", path, a.trafficSeries(kind))
	}
	handle(operator, "GET", "/traffic/switch-ports/{id}", a.trafficSeries(traffic.SwitchPort))
	handle(public, "GET", "/traffic/members/{id}/ports", a.trafficMemberPorts)
	a.flowsRoutes(operator, public)
	handle(public, "GET", "/traffic/scopes", a.trafficScopes)
	handle(public, "GET", "/traffic/ranking", a.trafficRanking)
	handle(operator, "GET", "/traffic/utilisation", a.trafficUtilisation)
	handle(operator, "GET", "/traffic/collection", a.trafficCollection)
}

// TrafficJobs read the switches and tidy the measurements.
func (a *API) TrafficJobs() []jobs.Job {
	return []jobs.Job{
		// At round times, so that the sums of all switches cover the same five
		// minutes. A run has to be over before the next one is due.
		{Name: "traffic-poll", When: jobs.Clock(5 * time.Minute), Timeout: 4*time.Minute + 30*time.Second, Run: func(ctx context.Context) (string, error) {
			sum, err := (&traffic.Poller{DB: a.DB, Box: a.Box, Store: a.Traffic}).Run(ctx)
			if err == nil && sum.Failed > 0 && sum.Read+sum.Already == 0 {
				err = jobs.Fail("no_switch_answered", fmt.Errorf("no switch answered: %d were asked", sum.Failed), "", "asked", sum.Failed)
			}
			if errors.Is(err, traffic.ErrBusy) {
				err = jobs.Fail("switches_busy", err, "")
			}
			return jobs.Say("traffic_measured", "ports", sum.Ports, "switches", sum.Read, "failed", sum.Failed, "already", sum.Already), err
		}},
		{Name: "traffic-days", When: jobs.Daily(0, 15), Run: func(ctx context.Context) (string, error) {
			n, err := a.Traffic.Forget(ctx, a.DB, time.Now())
			if err != nil {
				return "", err
			}
			// Usually nothing is left to add up here, see flowsReport.
			if _, err := a.Traffic.SumFlows(ctx, a.DB); err != nil {
				return "", err
			}
			text, err := a.Traffic.Maintain(ctx, time.Now())
			return trafficDays(text, n), err
		}},
	}
}

// trafficDays reads the numbers in the summary of Maintain. gone is how many
// series of deleted records went.
func trafficDays(text string, gone int) string {
	var series, deleted, megabytes int
	if _, err := fmt.Sscanf(text, "%d series, %d old rows deleted, %d MB", &series, &deleted, &megabytes); err != nil {
		return text
	}
	return jobs.Say("traffic_kept", "series", series, "deleted", deleted, "megabytes", megabytes, "gone", gone)
}

// trafficAudience is the "traffic" row of the settings: for each kind of
// series public, viewer, manager, operator, or own for members.
type trafficAudience struct {
	Exchange, Infrastructures, Facilities, Vlans, Switches, Core, Members, Pairs string
}

func (s trafficAudience) level(kind traffic.Kind) string {
	switch kind {
	case traffic.Exchange:
		return s.Exchange
	case traffic.Infrastructure:
		return s.Infrastructures
	case traffic.Facility:
		return s.Facilities
	case traffic.VLAN:
		return s.Vlans
	case traffic.Switch:
		return s.Switches
	case traffic.CoreA, traffic.CoreB:
		return s.Core
	case traffic.Member, traffic.MemberPort, traffic.Link, traffic.PortVLAN:
		return s.Members
	}
	return "operator"
}

// open says whether the reader reaches a level. Anything unknown, such as
// "own", leaves operators only.
func (s trafficAudience) open(p *identity.Principal, kind traffic.Kind) bool {
	level := s.level(kind)
	switch {
	case level == "public", p != nil && p.Role == identity.Operator:
		return true
	case p == nil:
		return false
	case level == "viewer", level == "manager":
		return p.Role.AtLeast(identity.Role(level))
	}
	return false
}

// trafficCategories is what somebody who is not an operator may choose. Error
// counts of the whole network say something about the exchange, not about a
// member, and stay with the operators.
func trafficCategories(p *identity.Principal, kind traffic.Kind) []string {
	all := []string{"bits", "packets", "broadcasts", "errors", "discards"}
	if p != nil && p.Role == identity.Operator {
		return all
	}
	switch kind {
	case traffic.Exchange, traffic.Infrastructure:
		return all[:3]
	case traffic.CoreA, traffic.CoreB:
		return all[:2]
	}
	return all
}

var errTrafficHidden = &httpx.Error{Status: 403, Code: "forbidden", Message: "You do not have permission to see this traffic"}

// trafficTarget is a series together with what people call it.
type trafficTarget struct {
	subject traffic.Subject
	flows   *flowsSource // for what comes from samples instead of counters
	Kind    string       `json:"kind"`
	ID      int64        `json:"id"`
	Name    string       `json:"name"`   // empty for the whole exchange
	Detail  string       `json:"detail"` // where it is, or what it belongs to
	Member  int64        `json:"memberId"`
	Port    int64        `json:"portId"`
}

var trafficNames = map[traffic.Kind]string{
	traffic.Infrastructure: `SELECT name, '', 0, 0, 0 FROM infrastructures WHERE id = ?`,
	traffic.Facility:       `SELECT name, coalesce(city,''), 0, 0, 0 FROM facilities WHERE id = ?`,
	traffic.Switch:         `SELECT s.name, i.name, 0, 0, 0 FROM switches s JOIN infrastructures i ON i.id = s.infrastructure_id WHERE s.id = ?`,
	traffic.VLAN:           `SELECT v.name, i.name, 0, 0, v.private FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id WHERE v.id = ?`,
	traffic.CoreA:          `SELECT graph_title, description, 0, 0, 0 FROM core_bundles WHERE id = ?`,
	traffic.CoreB:          `SELECT graph_title, description, 0, 0, 0 FROM core_bundles WHERE id = ?`,
	traffic.Member:         `SELECT display_name, coalesce('AS' || asn, ''), id, 0, 0 FROM members WHERE id = ?`,
	traffic.MemberPort: `SELECT coalesce(nullif(p.name,''), (SELECT group_concat(s.name || ' ' || sp.name, ', ') FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = p.id), ''),
		m.display_name, m.id, p.id, 0 FROM ports p JOIN members m ON m.id = p.member_id WHERE p.id = ?`,
	traffic.PortVLAN: `SELECT v.name, m.display_name, m.id, p.id, v.private FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id JOIN vlans v ON v.id = pv.vlan_id WHERE pv.id = ?`,
	traffic.Link: `SELECT coalesce(s.name || ' ' || sp.name, ''), m.display_name, m.id, p.id, 0 FROM port_links l JOIN ports p ON p.id = l.port_id JOIN members m ON m.id = p.member_id
		LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id WHERE l.id = ?`,
	traffic.SwitchPort: `SELECT sp.name, s.name, 0, 0, 0 FROM switch_ports sp JOIN switches s ON s.id = sp.switch_id WHERE sp.id = ?`,
}

// trafficFind names a series and checks that the reader may see it at all.
// p is nil for a visitor. Which categories are open is a second question.
func (a *API) trafficFind(ctx context.Context, p *identity.Principal, kind traffic.Kind, id int64) (*trafficTarget, error) {
	t := &trafficTarget{Kind: string(kind), ID: id}
	var private, missing bool
	if kind == traffic.Exchange {
		t.ID = 1
	} else if err := a.DB.QueryRowContext(ctx, trafficNames[kind], id).Scan(&t.Name, &t.Detail, &t.Member, &t.Port, &private); err != nil {
		if missing = errors.Is(err, sql.ErrNoRows); !missing {
			return nil, err
		}
	}
	var audience trafficAudience
	if err := settings.Read(ctx, a.DB, "traffic", &audience); err != nil {
		return nil, err
	}
	open := audience.open(p, kind)
	// Whoever may not see other members' ports does not learn either which
	// numbers are in use.
	if missing && (open || kind != traffic.MemberPort && kind != traffic.Link && kind != traffic.PortVLAN) {
		return nil, httpx.NotFound("Record")
	}
	own := t.Member != 0 && p.CanSee(t.Member)
	if !own && !open || private && !(own && kind == traffic.PortVLAN) && (p == nil || p.Role != identity.Operator) {
		if p == nil {
			return nil, identity.ErrSignedOut
		}
		return nil, errTrafficHidden
	}
	if kind == traffic.PortVLAN {
		return t, nil // it has a series for each IP version only, see flowsNarrow
	}
	var err error
	t.subject, err = traffic.Resolve(ctx, a.DB, kind, t.ID)
	return t, err
}

// trafficPeriods are the usual views, in seconds.
var trafficPeriods = map[string]int64{"day": 86400, "week": 7 * 86400, "month": 30 * 86400, "year": 365 * 86400}

// trafficWindow reads ?period= or ?start=&end= in Unix seconds.
func trafficWindow(r *http.Request, now time.Time) (w traffic.Window, period string, err error) {
	q := r.URL.Query()
	period = q.Get("period")
	if q.Has("start") || q.Has("end") {
		bad := check{}
		when := func(name string, fallback int64) int64 {
			if q.Get(name) == "" && name == "end" {
				return fallback
			}
			n, err := strconv.ParseInt(q.Get(name), 10, 64)
			if err != nil || n < 0 || n > now.Unix()+366*86400 {
				bad[name] = "time"
			}
			return n
		}
		w.From, w.To = when("start", 0), min(when("end", now.Unix()), now.Unix())
		if len(bad) == 0 && w.To-w.From < 3600 {
			bad["start"] = "range"
		}
		if err := bad.err(); err != nil {
			return w, "", err
		}
		return trafficWhole(w, 800, now), "", nil
	}
	if period == "" {
		period = "day"
	}
	span, ok := trafficPeriods[period]
	if !ok {
		return w, "", httpx.Invalid(map[string]string{"period": "choice"})
	}
	w.To = now.Unix()
	w.From = w.To - span
	w.Step = traffic.StepFor(w.From, w.To, 400, now)
	return w, period, nil
}

// trafficWhole picks the resolution of a free range and widens the range to
// full periods. Otherwise an hour that lies months back, where values stand for
// two hours, would look as if nothing had been measured.
func trafficWhole(w traffic.Window, points int, now time.Time) traffic.Window {
	w.Step = traffic.StepFor(w.From, w.To, points, now)
	w.From -= w.From % w.Step
	w.To = min(w.To+(w.Step-w.To%w.Step)%w.Step, now.Unix())
	return w
}

func trafficCategory(r *http.Request, allowed []string) (traffic.Category, error) {
	name := r.URL.Query().Get("category")
	if name == "" {
		return traffic.Bits, nil
	}
	c, ok := traffic.ParseCategory(name)
	if !ok {
		return c, httpx.Invalid(map[string]string{"category": "choice"})
	}
	if !slices.Contains(allowed, name) {
		return c, errTrafficHidden
	}
	return c, nil
}

// trafficNumber is a measured value; unknown becomes null.
type trafficNumber float64

func (n trafficNumber) MarshalJSON() ([]byte, error) {
	v := float64(n)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return []byte("null"), nil
	}
	if math.Abs(v) >= 1000 {
		return strconv.AppendFloat(nil, v, 'f', 0, 64), nil // never 1e+12
	}
	if v != 0 && math.Abs(v) < 1 { // one faulty frame in an hour is 0.00028 a second
		return strconv.AppendFloat(nil, math.Round(v*1e6)/1e6, 'f', -1, 64), nil
	}
	return strconv.AppendFloat(nil, math.Round(v*1000)/1000, 'f', -1, 64), nil
}

// TrafficPair is received and sent, seen from the switch.
type TrafficPair struct {
	In  trafficNumber `json:"in"`
	Out trafficNumber `json:"out"`
}

// TrafficStats sums up what a chart shows. Rates are bits, packets or frames
// per second. Totals are bytes when the rates are bits.
type TrafficStats struct {
	Current      TrafficPair   `json:"current"`
	Average      TrafficPair   `json:"average"`
	Peak         TrafficPair   `json:"peak"`
	PeakInAt     int64         `json:"peakInAt"`
	PeakOutAt    int64         `json:"peakOutAt"`
	Percentile95 TrafficPair   `json:"percentile95"`
	PercentileOf int64         `json:"percentileStep"` // seconds each value behind it stands for
	Total        TrafficPair   `json:"total"`
	Measured     trafficNumber `json:"measured"` // share of the time with values, 0 to 1
}

// TrafficSeries is one chart. A point is time, in, out, highest in, highest
// out, and the share of ports that were measured. Time is the end of its
// period. A period without values is left out.
type TrafficSeries struct {
	Subject    *trafficTarget     `json:"subject"`
	Category   string             `json:"category"`
	Categories []string           `json:"categories"` // open to this reader
	Period     string             `json:"period"`     // empty for a free range
	Start      int64              `json:"start"`
	End        int64              `json:"end"`
	Step       int64              `json:"step"`
	Points     [][6]trafficNumber `json:"points"`
	Stats      *TrafficStats      `json:"stats"`
	Ports      int                `json:"ports"`    // counted now
	Capacity   trafficNumber      `json:"capacity"` // bit/s of those ports, 0 when unknown
	LeftOut    int                `json:"leftOut"`  // connected ports in several VLANs, for a VLAN
	LastAt     int64              `json:"lastAt"`   // newest value of all, 0 for none
	Older      int64              `json:"older"`    // up to then the values shown come from the older system, 0 for none
	Stale      bool               `json:"stale"`
	Empty      string             `json:"empty"` // why there is nothing: "", waiting or nothing
	Now        int64              `json:"now"`

	Protocol  string         `json:"protocol"`  // all, ipv4 or ipv6
	Protocols []string       `json:"protocols"` // that can be chosen besides all
	Sampled   bool           `json:"sampled"`   // estimated from samples
	Samples   int64          `json:"samples"`
	Error     trafficNumber  `json:"error"`   // likely error of the total, as a share; null when it is not known
	AtLeast   bool           `json:"atLeast"` // there may have been higher values than the highest shown
	VLANs     []TrafficScope `json:"vlans,omitempty"`
}

const trafficStale = 15 * 60 // seconds

func trafficPair(in, out float64) TrafficPair {
	return TrafficPair{trafficNumber(in), trafficNumber(out)}
}

func trafficStats(st *traffic.Stats, c traffic.Category, w traffic.Window) *TrafficStats {
	unit := 1.0
	if c == traffic.Bits {
		unit = 8
	}
	return &TrafficStats{
		Current: trafficPair(st.CurrentIn, st.CurrentOut), Average: trafficPair(st.AverageIn, st.AverageOut), Peak: trafficPair(st.MaxIn, st.MaxOut), PeakInAt: st.MaxInAt, PeakOutAt: st.MaxOutAt,
		Percentile95: trafficPair(math.NaN(), math.NaN()), Total: trafficPair(st.TotalIn/unit, st.TotalOut/unit), Measured: trafficNumber(min(1, float64(st.Seconds)/float64(w.To-w.From))),
	}
}

func (a *API) trafficSeries(kind traffic.Kind) httpx.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, kind := int64(1), kind
		var err error
		if kind != traffic.Exchange {
			if id, err = idParam(r); err != nil {
				return err
			}
		}
		if kind == traffic.CoreA && r.URL.Query().Get("side") == "b" {
			kind = traffic.CoreB
		}
		p := platformUser(r)
		target, err := a.trafficFind(r.Context(), p, kind, id)
		if err != nil {
			return err
		}
		allowed := trafficCategories(p, kind)
		c, err := trafficCategory(r, allowed)
		if err != nil {
			return err
		}
		family, err := flowsFamily(r)
		if err != nil {
			return err
		}
		if family != 0 {
			allowed = allowed[:2] // samples say nothing about the rest
			if c, err = trafficCategory(r, allowed); err != nil {
				return err
			}
			if err := a.flowsNarrow(r.Context(), p, target, family, portsInt(r, "vlan")); err != nil {
				return err
			}
		}
		if link := portsInt(r, "link"); link != 0 && (kind == traffic.CoreA || kind == traffic.CoreB) {
			if err := a.trafficCoreLink(r.Context(), target, kind, link); err != nil {
				return err
			}
		}
		now := platformNow()
		window, period, err := trafficWindow(r, now)
		if err != nil {
			return err
		}
		if window, err = a.historyWindow(r.Context(), target, window, period == "", now); err != nil {
			return err
		}
		out, err := a.trafficLoad(r.Context(), target, c, window, now)
		if err != nil {
			return err
		}
		if out.Protocols, err = a.flowsOffered(r.Context(), kind); err != nil {
			return err
		}
		out.Period, out.Categories = period, allowed
		return trafficAnswer(w, r, out, c)
	}
}

// trafficAnswer sends a chart, or its values with ?format=csv.
func trafficAnswer(w http.ResponseWriter, r *http.Request, out *TrafficSeries, c traffic.Category) error {
	if r.URL.Query().Get("format") != "csv" {
		return httpx.JSON(w, 200, out)
	}
	name := fmt.Sprintf("traffic-%s-%d-%s.csv", out.Subject.Kind, out.Subject.ID, c)
	if out.Protocol != "all" {
		name = strings.Replace(name, ".csv", "-"+out.Protocol+".csv", 1)
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	return trafficCSV(w, c, out.Points, out.Subject.ways())
}

// trafficCoreLink narrows a side of a core link down to one of its links. The
// reader may see the whole side, so also a part of it.
func (a *API) trafficCoreLink(ctx context.Context, t *trafficTarget, kind traffic.Kind, link int64) error {
	column := "link_a_id"
	if kind == traffic.CoreB {
		column = "link_b_id"
	}
	var end int64
	err := a.DB.QueryRowContext(ctx, `SELECT l.id, s.name || ' ' || sp.name FROM core_links c JOIN port_links l ON l.id = c.`+column+` JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE c.id = ? AND c.bundle_id = ?`, link, t.ID).Scan(&end, &t.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound("Link")
	}
	if err != nil {
		return err
	}
	// Not the switch port as such: a member may have had it before.
	t.subject = traffic.CoreEnd(end)
	return nil
}

// trafficReader brings the values of one series in any resolution.
type trafficReader func(traffic.Window) ([]traffic.Point, error)

func (a *API) trafficRead(ctx context.Context, t *trafficTarget, c traffic.Category) trafficReader {
	if t.flows != nil {
		return func(w traffic.Window) ([]traffic.Point, error) { return a.flowsRead(ctx, t.flows, c, w) }
	}
	return func(w traffic.Window) ([]traffic.Point, error) { return a.Traffic.Read(ctx, t.subject, c, w) }
}

// fine is for how long there are values of five minutes.
func (t *trafficTarget) fine() time.Duration {
	if t.flows != nil && t.flows.view != nil {
		return traffic.FlowSteps[0].Keep
	}
	return traffic.Steps[0].Keep
}

// trafficFigures sums up the points of a chart, nil when there are none.
func (a *API) trafficFigures(ctx context.Context, t *trafficTarget, c traffic.Category, w traffic.Window, points []traffic.Point, last int64, now time.Time) (*TrafficStats, error) {
	read := a.trafficRead(ctx, t, c)
	st := traffic.Summarise(points)
	if st == nil {
		return nil, nil
	}
	out := trafficStats(st, c, w)
	in, o, step, err := traffic.Percentile(read, t.fine(), w, points, 95, now)
	if err != nil {
		return nil, err
	}
	out.Percentile95, out.PercentileOf = trafficPair(in, o), step
	if w.Step > traffic.Steps[0].Seconds && last > w.From && last <= w.To {
		// The latest value is the newest five minutes, however long the steps
		// of the chart are.
		newest, err := read(traffic.Window{From: last - traffic.Steps[0].Seconds, To: last, Step: traffic.Steps[0].Seconds})
		if err != nil {
			return nil, err
		}
		if len(newest) > 0 {
			p := newest[len(newest)-1]
			out.Current = trafficPair(p.In, p.Out)
		}
	}
	return out, nil
}

func (a *API) trafficLoad(ctx context.Context, t *trafficTarget, c traffic.Category, window traffic.Window, now time.Time) (*TrafficSeries, error) {
	points, err := a.trafficRead(ctx, t, c)(window)
	if err != nil {
		return nil, err
	}
	out := &TrafficSeries{Protocol: "all", Protocols: []string{}, Subject: t, Category: c.String(), Start: window.From, End: window.To, Step: window.Step, Points: make([][6]trafficNumber, 0, len(points)), Now: now.Unix()}
	for _, p := range points {
		if p.Older {
			out.Older = p.Time
		}
		out.Points = append(out.Points, [6]trafficNumber{trafficNumber(p.Time), trafficNumber(p.In), trafficNumber(p.Out), trafficNumber(p.MaxIn), trafficNumber(p.MaxOut), trafficNumber(p.Whole)})
	}
	if t.flows != nil {
		out.LastAt, err = a.flowsLast(ctx, t.flows, now)
	} else {
		out.LastAt, err = a.Traffic.Last(ctx, t.subject, now)
	}
	if err != nil {
		return nil, err
	}
	if out.Stats, err = a.trafficFigures(ctx, t, c, window, points, out.LastAt, now); err != nil {
		return nil, err
	}
	if t.flows != nil {
		return out, a.flowsDescribe(ctx, t, c, window, out)
	}
	layout, err := traffic.LoadLayout(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	ports := layout.Of(t.subject)
	out.Ports = len(ports)
	for _, p := range ports {
		out.Capacity += trafficNumber(p.CapacityMbps() * 1e6)
	}
	if t.subject.Kind == traffic.VLAN {
		out.LeftOut = layout.Shared(t.ID)
	}
	out.Stale = out.LastAt > 0 && len(ports) > 0 && now.Unix()-out.LastAt > trafficStale
	if out.LastAt == 0 {
		out.Empty = "nothing"
		if len(ports) > 0 {
			out.Empty = "waiting"
		}
	}
	return out, nil
}

// ways are the two directions in the head of a table. A chart about two members
// is seen from one of them, every other one from the exchange.
func (t *trafficTarget) ways() [2]string {
	if t.flows != nil && t.flows.view != nil {
		return [2]string{"received", "sent"}
	}
	return [2]string{"in", "out"}
}

// trafficCSV writes one line for each period. Unknown values are empty.
func trafficCSV(w io.Writer, c traffic.Category, points [][6]trafficNumber, way [2]string) error {
	unit := strings.TrimSuffix(c.String(), "s") + "s_per_second"
	out := csv.NewWriter(w)
	out.Write([]string{"time", "unix_time", way[0] + "_average_" + unit, way[1] + "_average_" + unit, way[0] + "_highest_" + unit, way[1] + "_highest_" + unit})
	for _, p := range points {
		row := []string{time.Unix(int64(p[0]), 0).UTC().Format(time.RFC3339)}
		for _, v := range p[:5] {
			b, _ := v.MarshalJSON()
			row = append(row, strings.Replace(string(b), "null", "", 1))
		}
		out.Write(row)
	}
	out.Flush()
	return out.Error()
}

// trafficHeld says since when there is a history of a member's traffic. The
// numbers live in a file of their own. With the member they can no longer be
// opened, and Forget deletes them later. A damaged file keeps nobody from
// closing a membership.
func (a *API) trafficHeld(ctx context.Context, member int64) ([]MemberHolding, error) {
	s, err := traffic.Resolve(ctx, a.DB, traffic.Member, member)
	if err != nil {
		return nil, err
	}
	since, err := a.Traffic.First(ctx, s)
	if err == nil {
		var pairs int64
		if pairs, err = a.Traffic.FlowFirst(ctx, member); pairs != 0 && (since == 0 || pairs < since) {
			since = pairs
		}
	}
	if err != nil {
		slog.WarnContext(ctx, "reading the traffic history of a member", "member", member, "err", err)
	}
	if err != nil || since == 0 {
		return nil, nil
	}
	return []MemberHolding{{Kind: "traffic", Total: 1, Items: []MemberHoldingItem{{ID: 1, Label: time.Unix(since, 0).UTC().Format("2006-01-02"), State: "since"}}}}, nil
}

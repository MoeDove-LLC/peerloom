package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/latency"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
)

// Latency: how long the addresses of members take to answer. A machine in the
// peering LAN measures it, see internal/latency and docs/latency.md. Where it
// has no values, the pages show the pictures of a Smokeping, if there is one.
// Times are milliseconds here and microseconds in the store.
func (a *API) latencyRoutes(operator, public chi.Router) {
	handle(public, "GET", "/latency/ports/{id}", a.latencyPort)
	handle(public, "GET", "/latency/addresses/{id}/{family}", a.latencySeries)
	handle(public, "GET", "/latency/addresses/{id}/{family}/picture", a.latencyPicture)
	handle(operator, "GET", "/latency/addresses", a.latencyList)
	handle(operator, "GET", "/latency/probes", a.latencyProbes)
}

// LatencyMachine registers what the measuring machine and Smokeping fetch.
func (a *API) LatencyMachine(r chi.Router) {
	handle(r, "GET", "/latency/targets", a.latencyTargets)
	handle(r, "POST", "/latency/results", a.latencyReport)
}

// latencySettings are the parts of the "traffic" row that are read here.
type latencySettings struct{ Latency, SmokepingURL string }

func (a *API) latencySettings(ctx context.Context) (s latencySettings, err error) {
	return s, settings.Read(ctx, a.DB, "traffic", &s)
}

// open is for the addresses of other members; the own ones are always open.
func (s latencySettings) open(p *identity.Principal) bool {
	return trafficAudience{Members: s.Latency}.open(p, traffic.Member)
}

// latencyLink checks the address of a Smokeping. More is added to it, so it
// ends with a path.
func latencyLink(c check, field string, v *string) {
	*v = strings.TrimRight(strings.TrimSpace(*v), "/")
	if c.text(field, v, false, 255); *v == "" || c[field] != "" {
		return
	}
	if !strings.Contains(*v, "://") {
		*v = "https://" + *v
	}
	if u, err := url.Parse(*v); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		c[field] = "url"
	}
}

// LatencyAddress is one address of a member's port, and how it answers now.
type LatencyAddress struct {
	ID       int64         `json:"id"` // of the VLAN of the port
	Family   int           `json:"family"`
	Address  string        `json:"address"`
	VLANID   int64         `json:"vlanId"`
	VLAN     string        `json:"vlan"`
	PortID   int64         `json:"portId"`
	MemberID int64         `json:"memberId"`
	Member   string        `json:"member"`
	Why      string        `json:"why"`     // why it is not measured: private, no_ping, not_in_service, or empty when it should be
	State    string        `json:"state"`   // ok, loss, silent, or unmeasured when there is nothing recent
	LastAt   int64         `json:"lastAt"`  // end of the last period with values, 0 for none
	Lost     trafficNumber `json:"lost"`    // these four are of that period, and unknown when it is over for long; share, 0 to 1
	Lowest   trafficNumber `json:"lowest"`  // milliseconds
	Median   trafficNumber `json:"median"`  // the same
	Highest  trafficNumber `json:"highest"` // the same
	Picture  bool          `json:"picture"` // a Smokeping may have it

	private        bool
	infrastructure int64
	smokeping      string
	mark           string
}

func (x *LatencyAddress) series() traffic.Address {
	return traffic.Address{PortVLAN: x.ID, Family: x.Family, Mark: x.mark}
}

// source is where the picture of a period is.
func (x *LatencyAddress) source(period string) string {
	return latency.Picture(x.smokeping, x.infrastructure, x.VLANID, x.ID, x.Family, period)
}

// latencyPlaces finds the addresses in use. Those without a reason in why are
// measured: enabled, open to pings and in service, as Smokeping had them. The
// infrastructure is that of the first switch, because the files of Smokeping
// were named by it.
var latencyPlaces = `SELECT pv.id, pv.family, ip.address, ip.sort_key, ip.held_since AS since, v.id AS vlan_id, v.name AS vlan, p.id AS port_id, m.id AS member_id, m.display_name AS member, v.private,
	CASE WHEN v.private = 1 THEN 'private' WHEN pv.ping = 0 THEN 'no_ping' WHEN NOT (` + latencyInService + `) THEN 'not_in_service' ELSE '' END AS why,
	coalesce((SELECT s.infrastructure_id FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = p.id ORDER BY l.id LIMIT 1), v.infrastructure_id) AS infrastructure,
	coalesce(v.smokeping_url, '') AS smokeping, ` + traffic.AddressMark + ` AS mark
	FROM (SELECT id, port_id, vlan_id, 4 AS family, ipv4_id AS address_id, ipv4_ping AS ping FROM port_vlans WHERE ipv4_enabled = 1
		UNION ALL SELECT id, port_id, vlan_id, 6, ipv6_id, ipv6_ping FROM port_vlans WHERE ipv6_enabled = 1) pv
	JOIN ip_addresses ip ON ip.id = pv.address_id JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id JOIN vlans v ON v.id = pv.vlan_id`

var latencyInService = `m.kind <> 'associate' AND m.status <> 'suspended' AND (m.joined_on IS NULL OR m.joined_on <= ` + settings.Today + `) AND (m.left_on IS NULL OR m.left_on >= ` + settings.Today + `)
	AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = 'connected')`

// latencyAddresses reads latencyPlaces, with a condition or an order, and fills
// in how each address answers now.
func (a *API) latencyAddresses(ctx context.Context, set latencySettings, which string, args ...any) ([]LatencyAddress, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT id, family, address, vlan_id, vlan, port_id, member_id, member, private, why, infrastructure, smokeping, mark FROM (`+latencyPlaces+`) `+which, args...)
	list, err := collect(rs, err, func(rs *sql.Rows, x *LatencyAddress) error {
		return rs.Scan(&x.ID, &x.Family, &x.Address, &x.VLANID, &x.VLAN, &x.PortID, &x.MemberID, &x.Member, &x.private, &x.Why, &x.infrastructure, &x.smokeping, &x.mark)
	})
	if err != nil || len(list) == 0 {
		return list, err
	}
	latest, err := a.Traffic.LatestLatency(ctx)
	if err != nil {
		return nil, err
	}
	now, unknown := platformNow().Unix(), trafficNumber(math.NaN())
	for i := range list {
		x := &list[i]
		x.smokeping = cmp.Or(x.smokeping, set.SmokepingURL)
		x.Picture = x.smokeping != "" && x.Why == ""
		x.State, x.Lost, x.Lowest, x.Median, x.Highest = "unmeasured", unknown, unknown, unknown, unknown
		r, ok := latest[x.series()]
		if !ok {
			continue
		}
		x.LastAt = min(r.Time, now) // a report comes a few seconds before its period ends
		if x.Why != "" || now-r.Time > trafficStale {
			continue
		}
		x.Lost, x.Lowest, x.Median, x.Highest = trafficNumber(r.Lost()), trafficNumber(r.Low/1e3), trafficNumber(r.Median/1e3), trafficNumber(r.High/1e3)
		switch {
		case r.Received == 0:
			x.State = "silent"
		case r.Received < r.Sent:
			x.State = "loss"
		default:
			x.State = "ok"
		}
	}
	return list, nil
}

func latencyFamily(r *http.Request) (int, error) {
	switch chi.URLParam(r, "family") {
	case "ipv4":
		return 4, nil
	case "ipv6":
		return 6, nil
	}
	return 0, httpx.NotFound("Protocol")
}

// latencyFind finds one address and checks that the reader may see it. As with
// ports, somebody who may not does not learn which numbers are in use.
func (a *API) latencyFind(ctx context.Context, p *identity.Principal, id int64, family int) (*LatencyAddress, latencySettings, error) {
	set, err := a.latencySettings(ctx)
	if err != nil {
		return nil, set, err
	}
	list, err := a.latencyAddresses(ctx, set, `WHERE id = ? AND family = ?`, id, family)
	if err != nil {
		return nil, set, err
	}
	open := set.open(p)
	switch {
	case len(list) > 0 && (p.CanSee(list[0].MemberID) || open && !list[0].private):
		return &list[0], set, nil
	case open:
		return nil, set, httpx.NotFound("Address")
	}
	return nil, set, latencyHidden(p)
}

func latencyHidden(p *identity.Principal) error {
	if p == nil {
		return identity.ErrSignedOut
	}
	return &httpx.Error{Status: 403, Code: "forbidden", Message: "You do not have permission to see this latency"}
}

// latencyPort lists the addresses of a port. It is empty where nothing measures
// latency at all, so that the page does not speak of it.
func (a *API) latencyPort(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx, p := r.Context(), platformUser(r)
	set, err := a.latencySettings(ctx)
	if err != nil {
		return err
	}
	var member int64
	if err := a.DB.QueryRowContext(ctx, `SELECT member_id FROM ports WHERE id = ?`, id).Scan(&member); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	own, open := member != 0 && p.CanSee(member), set.open(p)
	if !own && !open {
		return latencyHidden(p)
	}
	if member == 0 {
		return httpx.NotFound("Port")
	}
	list, err := a.latencyAddresses(ctx, set, `WHERE port_id = ? ORDER BY vlan_id, id, family`, id)
	if err != nil {
		return err
	}
	probes, err := a.Traffic.Probes(ctx)
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(x LatencyAddress) bool {
		return x.private && !own || len(probes) == 0 && x.LastAt == 0 && x.smokeping == ""
	})
	return httpx.JSON(w, 200, map[string]any{"items": list, "now": platformNow().Unix()})
}

// LatencyStats sums up what a chart shows.
type LatencyStats struct {
	Lowest   trafficNumber `json:"lowest"`
	Median   trafficNumber `json:"median"`
	Highest  trafficNumber `json:"highest"`
	Lost     trafficNumber `json:"lost"`     // share of all requests
	Measured trafficNumber `json:"measured"` // share of the time with values, 0 to 1
}

// LatencySeries is one chart. A point is the end of its period, lowest, median
// and highest time in milliseconds, and the share of requests that were lost. A
// period that was not measured is left out; one without any answer has no times.
type LatencySeries struct {
	Address *LatencyAddress    `json:"address"`
	Period  string             `json:"period"` // empty for a free range
	Start   int64              `json:"start"`
	End     int64              `json:"end"`
	Step    int64              `json:"step"`
	Points  [][5]trafficNumber `json:"points"`
	Stats   *LatencyStats      `json:"stats"`
	LastAt  int64              `json:"lastAt"`
	Stale   bool               `json:"stale"`
	Picture bool               `json:"picture"` // there are no values, but Smokeping may have a picture
	Source  string             `json:"source"`  // where that picture comes from, for operators
	Now     int64              `json:"now"`
}

func latencyPoints(list []traffic.Answers) [][5]trafficNumber {
	out := make([][5]trafficNumber, 0, len(list))
	for _, x := range list {
		out = append(out, [5]trafficNumber{trafficNumber(x.Time), trafficNumber(x.Low / 1e3), trafficNumber(x.Median / 1e3), trafficNumber(x.High / 1e3), trafficNumber(x.Lost())})
	}
	return out
}

func latencyStats(list []traffic.Answers, w traffic.Window) *LatencyStats {
	if len(list) == 0 {
		return nil
	}
	all := traffic.Together(list)
	return &LatencyStats{trafficNumber(all.Low / 1e3), trafficNumber(all.Median / 1e3), trafficNumber(all.High / 1e3), trafficNumber(all.Lost()),
		trafficNumber(min(1, float64(all.Rounds*traffic.Steps[0].Seconds)/float64(w.To-w.From)))}
}

func (a *API) latencySeries(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	family, err := latencyFamily(r)
	if err != nil {
		return err
	}
	ctx, p, now := r.Context(), platformUser(r), platformNow()
	x, _, err := a.latencyFind(ctx, p, id, family)
	if err != nil {
		return err
	}
	window, period, err := trafficWindow(r, now)
	if err != nil {
		return err
	}
	list, err := a.Traffic.ReadLatency(ctx, x.series(), window)
	if err != nil {
		return err
	}
	if r.URL.Query().Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="latency-%d-ipv%d.csv"`, id, family))
		w.Header().Set("Cache-Control", "no-store")
		return latencyCSV(w, list)
	}
	last, err := a.Traffic.LastLatency(ctx, x.series())
	if err != nil {
		return err
	}
	out := &LatencySeries{Address: x, Period: period, Start: window.From, End: window.To, Step: window.Step, Points: latencyPoints(list), Stats: latencyStats(list, window), LastAt: min(last, now.Unix()), Now: now.Unix()}
	out.Stale = last > 0 && x.Why == "" && now.Unix()-last > trafficStale
	out.Picture = len(list) == 0 && x.Picture
	if out.Picture && p != nil && p.Role == identity.Operator {
		out.Source = x.source(latencySpan(period))
	}
	return httpx.JSON(w, 200, out)
}

// latencyCSV writes one line for each period. Times are empty where nothing
// came back.
func latencyCSV(w io.Writer, list []traffic.Answers) error {
	out := csv.NewWriter(w)
	out.Write([]string{"time", "unix_time", "lowest_ms", "median_ms", "highest_ms", "sent", "received"})
	for _, x := range list {
		row := []string{time.Unix(x.Time, 0).UTC().Format(time.RFC3339), fmt.Sprint(x.Time)}
		for _, v := range []float64{x.Low, x.Median, x.High} {
			b, _ := trafficNumber(v / 1e3).MarshalJSON()
			row = append(row, strings.Replace(string(b), "null", "", 1))
		}
		out.Write(append(row, fmt.Sprint(x.Sent), fmt.Sprint(x.Received)))
	}
	out.Flush()
	return out.Error()
}

// latencySpan is what Smokeping is asked for in place of a period of the pages.
// It does not know free ranges.
func latencySpan(period string) string {
	return cmp.Or(map[string]string{"week": "10days", "month": "30days", "year": "1year"}[period], "30hours")
}

// latencyPictures remembers for a while what Smokeping drew.
var latencyPictures = &latency.Smokeping{}

func (a *API) latencyPicture(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	family, err := latencyFamily(r)
	if err != nil {
		return err
	}
	x, _, err := a.latencyFind(r.Context(), platformUser(r), id, family)
	if err != nil {
		return err
	}
	if !x.Picture {
		return httpx.NotFound("Picture")
	}
	png, err := a.latencyDrawn(r.Context(), x, latencySpan(r.URL.Query().Get("period")))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, err = w.Write(png)
	return err
}

func (a *API) latencyDrawn(ctx context.Context, x *LatencyAddress, span string) ([]byte, error) {
	png, err := latencyPictures.Get(ctx, x.source(span))
	if err != nil {
		return nil, &httpx.Error{Status: 502, Code: "smokeping", Message: "Smokeping gave no picture"}
	}
	return png, nil
}

// latencyRank orders the states, the worst last.
var latencyRank = map[string]int{"unmeasured": 0, "ok": 1, "loss": 2, "silent": 3}

// latencyList is every address that should answer, the worst first.
func (a *API) latencyList(w http.ResponseWriter, r *http.Request) error {
	set, err := a.latencySettings(r.Context())
	if err != nil {
		return err
	}
	list, err := a.latencyAddresses(r.Context(), set, `ORDER BY member COLLATE NOCASE, id, family`)
	if err != nil {
		return err
	}
	q, states := r.URL.Query(), map[string]int{}
	vlan, family := portsInt(r, "vlan"), map[string]int{"ipv4": 4, "ipv6": 6}[q.Get("protocol")]
	list = slices.DeleteFunc(list, func(x LatencyAddress) bool {
		if x.Why != "" || vlan != 0 && x.VLANID != vlan || family != 0 && x.Family != family {
			return true
		}
		states[x.State]++
		return q.Get("state") != "" && x.State != q.Get("state")
	})
	fold := func(get func(LatencyAddress) string) func(a, b LatencyAddress) int {
		return func(a, b LatencyAddress) int {
			return strings.Compare(strings.ToLower(get(a)), strings.ToLower(get(b)))
		}
	}
	number := func(get func(LatencyAddress) trafficNumber) func(a, b LatencyAddress) int {
		return func(a, b LatencyAddress) int { return trafficCompare(get(a), get(b)) }
	}
	page := trafficPage(r, list, func(x LatencyAddress) string { return x.Member + " " + x.Address + " " + x.VLAN }, map[string]func(a, b LatencyAddress) int{
		"state": func(a, b LatencyAddress) int {
			return cmp.Or(latencyRank[a.State]-latencyRank[b.State], trafficCompare(a.Lost, b.Lost), trafficCompare(a.Median, b.Median))
		},
		"member":  fold(func(x LatencyAddress) string { return x.Member }),
		"vlan":    fold(func(x LatencyAddress) string { return x.VLAN }),
		"lost":    number(func(x LatencyAddress) trafficNumber { return x.Lost }),
		"median":  number(func(x LatencyAddress) trafficNumber { return x.Median }),
		"highest": number(func(x LatencyAddress) trafficNumber { return x.Highest }),
	}, "-state")
	return httpx.JSON(w, 200, map[string]any{"items": page.Items, "total": page.Total, "states": states})
}

// LatencyProbe is a machine that measures.
type LatencyProbe struct {
	Source    string `json:"source"` // the address it reports from
	Host      string `json:"host"`
	Username  string `json:"username"` // whose key it uses
	LastAt    int64  `json:"lastAt"`
	Targets   int64  `json:"targets"` // measured in its last round
	Answered  int64  `json:"answered"`
	Elsewhere int64  `json:"elsewhere"` // targets in networks it has no address in
	Ignored   int64  `json:"ignored"`   // results that could not be used
	Silent    bool   `json:"silent"`
}

func (a *API) latencyProbes(w http.ResponseWriter, r *http.Request) error {
	probes, err := a.Traffic.Probes(r.Context())
	if err != nil {
		return err
	}
	set, err := a.latencySettings(r.Context())
	if err != nil {
		return err
	}
	var own int
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM vlans WHERE coalesce(smokeping_url, '') <> ''`).Scan(&own); err != nil {
		return err
	}
	out, now := []LatencyProbe{}, platformNow().Unix()
	for _, p := range probes { // the one heard of last comes first
		silent := now-p.LastAt > trafficStale
		if silent && p.Host != "" && slices.ContainsFunc(out, func(x LatencyProbe) bool { return x.Host == p.Host }) {
			continue // it reports from another address by now, such as its IPv4 one
		}
		out = append(out, LatencyProbe{p.Source, p.Host, p.Username, p.LastAt, p.Targets, p.Answered, p.Elsewhere, p.Ignored, silent})
	}
	return httpx.JSON(w, 200, map[string]any{"items": out, "server": strings.TrimSuffix(a.BaseURL, "/"), "smokeping": set.SmokepingURL != "" || own > 0})
}

// latencyHeld says since when the latency of a member's addresses is known, in
// the way of trafficHeld.
func (a *API) latencyHeld(ctx context.Context, member int64) ([]MemberHolding, error) {
	since, err := a.Traffic.FirstLatency(ctx, member)
	if err != nil {
		slog.WarnContext(ctx, "reading the latency history of a member", "member", member, "err", err)
	}
	if err != nil || since == 0 {
		return nil, nil
	}
	return []MemberHolding{{Kind: "latency", Total: 1, Items: []MemberHoldingItem{{ID: 1, Label: time.Unix(since, 0).UTC().Format(time.DateOnly), State: "since"}}}}, nil
}

package api

import (
	"cmp"
	"context"
	"database/sql"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
)

type TrafficScope struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Detail string `json:"detail"`
}

// TrafficScopes is what the reader can choose from on the traffic page.
type TrafficScopes struct {
	Exchange        bool           `json:"exchange"`
	Infrastructures []TrafficScope `json:"infrastructures"`
	Facilities      []TrafficScope `json:"facilities"`
	Switches        []TrafficScope `json:"switches"`
	VLANs           []TrafficScope `json:"vlans"`
	CoreLinks       []TrafficScope `json:"coreLinks"`
	Ranking         bool           `json:"ranking"`
	Member          int64          `json:"memberId"` // the reader's own, 0 when it has no traffic
	Unread          int            `json:"unread"`   // switches without recent values, for operators
	Pairs           bool           `json:"pairs"`    // the traffic between all members, where there is any
}

func (a *API) trafficScopes(w http.ResponseWriter, r *http.Request) error {
	ctx, p := r.Context(), platformUser(r)
	operator := p != nil && p.Role == identity.Operator
	var audience trafficAudience
	if err := settings.Read(ctx, a.DB, "traffic", &audience); err != nil {
		return err
	}
	out := TrafficScopes{Exchange: audience.open(p, traffic.Exchange), Ranking: audience.open(p, traffic.Member), Infrastructures: []TrafficScope{}, Facilities: []TrafficScope{}, Switches: []TrafficScope{}, VLANs: []TrafficScope{}, CoreLinks: []TrafficScope{}}
	for _, s := range []struct {
		kind  traffic.Kind
		into  *[]TrafficScope
		query string
	}{
		{traffic.Infrastructure, &out.Infrastructures, `SELECT id, name, '' FROM infrastructures ORDER BY is_primary DESC, name COLLATE NOCASE`},
		{traffic.Facility, &out.Facilities, `SELECT id, name, coalesce(city,'') FROM facilities f WHERE EXISTS (SELECT 1 FROM racks r JOIN switches s ON s.rack_id = r.id WHERE r.facility_id = f.id AND s.active = 1) ORDER BY name COLLATE NOCASE`},
		{traffic.Switch, &out.Switches, `SELECT s.id, s.name, i.name FROM switches s JOIN infrastructures i ON i.id = s.infrastructure_id WHERE s.active = 1 ORDER BY s.name COLLATE NOCASE`},
		{traffic.VLAN, &out.VLANs, `SELECT v.id, v.name, i.name FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id WHERE v.private = 0 OR ?1 ORDER BY i.is_primary DESC, i.name COLLATE NOCASE, v.name COLLATE NOCASE`},
		{traffic.CoreA, &out.CoreLinks, `SELECT id, graph_title, description FROM core_bundles WHERE enabled = 1 ORDER BY graph_title COLLATE NOCASE`},
	} {
		if !audience.open(p, s.kind) {
			continue
		}
		args := []any{}
		if s.kind == traffic.VLAN {
			args = append(args, operator)
		}
		rs, err := a.DB.QueryContext(ctx, s.query, args...)
		if *s.into, err = collect(rs, err, func(rs *sql.Rows, v *TrafficScope) error { return rs.Scan(&v.ID, &v.Name, &v.Detail) }); err != nil {
			return err
		}
	}
	pairs, err := a.flowsOpen(ctx, p)
	if err != nil {
		return err
	}
	out.Pairs = pairs && a.flowsHave(ctx)
	if p != nil && !operator {
		var member int64
		if err := a.DB.QueryRowContext(ctx, `SELECT count(*) FROM ports p WHERE p.member_id = ?`, p.MemberID).Scan(&member); err != nil {
			return err
		}
		if member > 0 {
			out.Member = p.MemberID
		}
	}
	if operator {
		all, err := a.trafficSwitches(r)
		if err != nil {
			return err
		}
		for _, s := range all {
			if s.State == "stale" || s.State == "failing" {
				out.Unread++
			}
		}
	}
	return httpx.JSON(w, 200, out)
}

// TrafficPort is a member's port with its links and what they did.
type TrafficPort struct {
	ID       int64         `json:"id"`
	Name     string        `json:"name"`
	LAG      bool          `json:"lag"`
	Ports    int           `json:"ports"` // links counted now
	Capacity trafficNumber `json:"capacity"`
	Stats    *TrafficStats `json:"stats"`
	Links    []TrafficLink `json:"links"`
}

type TrafficLink struct {
	ID         int64         `json:"id"`
	Switch     string        `json:"switch"`
	SwitchPort string        `json:"switchPort"`
	Facility   string        `json:"facility"`
	State      string        `json:"state"`
	Role       string        `json:"role"`      // reseller and fanout ports carry other members' traffic
	FanoutFor  string        `json:"fanoutFor"` // the member behind a fan-out port
	SpeedMbps  int64         `json:"speedMbps"`
	LimitMbps  int64         `json:"limitMbps"`
	Polled     bool          `json:"polled"`
	Stats      *TrafficStats `json:"stats"`
	port       int64
}

func (a *API) trafficMemberPorts(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx, p, member := r.Context(), platformUser(r), id
	if _, err := a.trafficFind(ctx, p, traffic.Member, id); err != nil {
		return err
	}
	c, err := trafficCategory(r, trafficCategories(p, traffic.Member))
	if err != nil {
		return err
	}
	family, err := flowsFamily(r)
	if err != nil {
		return err
	}
	if family != 0 {
		if c, err = trafficCategory(r, []string{"bits", "packets"}); err != nil {
			return err
		}
	}
	own := p != nil && (p.Role == identity.Operator || p.MemberID == id)
	now := platformNow()
	window, period, err := trafficWindow(r, now)
	if err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, coalesce(name,''), lag FROM ports p WHERE member_id = ? AND NOT EXISTS (SELECT 1 FROM port_links l JOIN core_links c ON l.id IN (c.link_a_id, c.link_b_id) WHERE l.port_id = p.id) ORDER BY id`, id)
	ports, err := collect(rs, err, func(rs *sql.Rows, v *TrafficPort) error {
		v.Links = []TrafficLink{}
		return rs.Scan(&v.ID, &v.Name, &v.LAG)
	})
	if err != nil {
		return err
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT l.port_id, l.id, coalesce(s.name,''), coalesce(sp.name,''), coalesce(f.name,''), l.state, coalesce(sp.role,''), coalesce(m.display_name,''),
			coalesce(nullif(sp.speed_mbps,0), l.speed_mbps, 0), coalesce(l.rate_limit_mbps,0), coalesce(s.active AND s.poll AND coalesce(s.snmp_community_enc,'') <> '', 0)
		FROM port_links l JOIN ports p ON p.id = l.port_id LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id LEFT JOIN racks k ON k.id = s.rack_id LEFT JOIN facilities f ON f.id = k.facility_id
			LEFT JOIN port_links b ON b.fanout_link_id = l.id LEFT JOIN ports bp ON bp.id = b.port_id LEFT JOIN members m ON m.id = bp.member_id
		WHERE p.member_id = ? ORDER BY l.id`, id)
	links, err := collect(rs, err, func(rs *sql.Rows, v *TrafficLink) error {
		return rs.Scan(&v.port, &v.ID, &v.Switch, &v.SwitchPort, &v.Facility, &v.State, &v.Role, &v.FanoutFor, &v.SpeedMbps, &v.LimitMbps, &v.Polled)
	})
	if err != nil {
		return err
	}
	stats := func(kind traffic.Kind, id int64) (*TrafficStats, error) {
		s, err := traffic.Resolve(ctx, a.DB, kind, id)
		if err != nil {
			return nil, err
		}
		t := &trafficTarget{subject: s, Kind: string(kind), ID: id, Member: member}
		if family != 0 {
			if err := a.flowsNarrow(ctx, p, t, family, 0); err != nil {
				return nil, err
			}
		}
		window, err := a.historyWindow(ctx, t, window, period == "", now)
		if err != nil {
			return nil, err
		}
		points, err := a.trafficRead(ctx, t, c)(window)
		if err != nil {
			return nil, err
		}
		last, err := a.Traffic.Last(ctx, s, now)
		if family != 0 {
			last, err = a.flowsLast(ctx, t.flows, now)
		}
		if err != nil {
			return nil, err
		}
		return a.trafficFigures(ctx, t, c, window, points, last, now)
	}
	for i := range ports {
		port := &ports[i]
		if port.Stats, err = stats(traffic.MemberPort, port.ID); err != nil {
			return err
		}
		for _, l := range links {
			if l.port != port.ID {
				continue
			}
			if !own {
				l.FanoutFor = "" // who buys from whom is not part of the figures
			}
			// Samples say which VLAN of a port they belong to, not which link.
			if family == 0 {
				if l.Stats, err = stats(traffic.Link, l.ID); err != nil {
					return err
				}
			}
			if counts := l.Polled && (l.State == "connected" || l.State == "quarantine"); counts {
				port.Ports++
				port.Capacity += trafficNumber((traffic.Port{SpeedMbps: l.SpeedMbps, LimitMbps: l.LimitMbps}).CapacityMbps() * 1e6)
			}
			port.Links = append(port.Links, l)
		}
	}
	return httpx.JSON(w, 200, map[string]any{"items": ports, "start": window.From, "end": window.To})
}

// trafficSorted searches and sorts a list that was put together in memory.
// ?sort= is one of the columns, with "-" for the largest first.
func trafficSorted[T any](r *http.Request, items []T, text func(T) string, columns map[string]func(a, b T) int, fallback string) []T {
	q := r.URL.Query()
	if words := strings.ToLower(strings.TrimSpace(q.Get("q"))); words != "" {
		items = slices.DeleteFunc(items, func(v T) bool { return !strings.Contains(strings.ToLower(text(v)), words) })
	}
	sort := q.Get("sort")
	if columns[strings.TrimPrefix(sort, "-")] == nil {
		sort = fallback
	}
	key, down := strings.CutPrefix(sort, "-")
	slices.SortStableFunc(items, func(x, y T) int {
		if down {
			x, y = y, x
		}
		return columns[key](x, y)
	})
	return items
}

// trafficPage does the same and cuts out one page.
func trafficPage[T any](r *http.Request, items []T, text func(T) string, columns map[string]func(a, b T) int, fallback string) Page[T] {
	items = trafficSorted(r, items, text, columns, fallback)
	at := parseList(r, map[string]string{"": ""}, "")
	total := len(items)
	items = items[min(at.Offset, total):min(at.Offset+at.Limit, total)]
	return Page[T]{Items: append([]T{}, items...), Total: total}
}

func trafficCompare(a, b trafficNumber) int {
	// Unknown sorts below zero.
	value := func(n trafficNumber) float64 {
		if math.IsNaN(float64(n)) {
			return -1
		}
		return float64(n)
	}
	return cmp.Compare(value(a), value(b))
}

func trafficKnown(n trafficNumber) trafficNumber {
	if math.IsNaN(float64(n)) {
		return 0
	}
	return n
}

type TrafficRank struct {
	Rank     int           `json:"rank"` // by total, whatever the sorting
	MemberID int64         `json:"memberId"`
	Name     string        `json:"name"`
	ASN      int64         `json:"asn"`
	Total    TrafficPair   `json:"total"` // bytes for bits
	Sum      trafficNumber `json:"sum"`
	Before   trafficNumber `json:"before"` // the same for the period before, null when too little of it was measured
	Average  TrafficPair   `json:"average"`
	Peak     TrafficPair   `json:"peak"`
	Share    trafficNumber `json:"share"` // of the sum of all members
	Measured trafficNumber `json:"measured"`
	kind     string
}

// trafficRanking compares members over full UTC days, from the daily values.
func (a *API) trafficRanking(w http.ResponseWriter, r *http.Request) error {
	ctx, p := r.Context(), platformUser(r)
	var audience trafficAudience
	if err := settings.Read(ctx, a.DB, "traffic", &audience); err != nil {
		return err
	}
	if !audience.open(p, traffic.Member) {
		if p == nil {
			return identity.ErrSignedOut
		}
		return errTrafficHidden
	}
	c, err := trafficCategory(r, trafficCategories(p, traffic.Member))
	if err != nil {
		return err
	}
	period := cmp.Or(r.URL.Query().Get("period"), "day")
	span, ok := trafficPeriods[period]
	if !ok {
		return httpx.Invalid(map[string]string{"period": "choice"})
	}
	days, err := a.Traffic.Days(ctx, 400, platformNow())
	if err != nil {
		return err
	}
	out := struct {
		Page[TrafficRank]
		Days  []string    `json:"days"` // with values, newest first
		Day   string      `json:"day"`  // last day of the period
		First string      `json:"first"`
		Sum   TrafficPair `json:"sum"`   // of all members
		Twice bool        `json:"twice"` // what goes through a reseller counts for both members
	}{Page: Page[TrafficRank]{Items: []TrafficRank{}}, Days: []string{}}
	const layout, oneDay = "2006-01-02", int64(86400)
	name := func(end int64) string { return time.Unix(end-oneDay, 0).UTC().Format(layout) }
	for _, d := range days {
		out.Days = append(out.Days, name(d))
	}
	var end int64
	if day := r.URL.Query().Get("day"); day != "" {
		t, err := time.Parse(layout, day)
		if err != nil {
			return httpx.Invalid(map[string]string{"day": "date"})
		}
		end = t.Unix() + oneDay
	} else if len(days) > 0 {
		end = days[0]
	} else {
		return httpx.JSON(w, 200, out)
	}
	out.Day, out.First = name(end), name(end-span+oneDay)
	now, err := a.Traffic.Compare(ctx, traffic.Member, c, traffic.Window{From: end - span, To: end, Step: oneDay})
	if err != nil {
		return err
	}
	before, err := a.Traffic.Compare(ctx, traffic.Member, c, traffic.Window{From: end - 2*span, To: end - span, Step: oneDay})
	if err != nil {
		return err
	}
	subjects, err := traffic.ResolveAll(ctx, a.DB, traffic.Member)
	if err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT id, display_name, coalesce(asn,0), kind FROM members WHERE kind NOT IN ('internal','associate')`)
	all, err := collect(rs, err, func(rs *sql.Rows, v *TrafficRank) error { return rs.Scan(&v.MemberID, &v.Name, &v.ASN, &v.kind) })
	if err != nil {
		return err
	}
	if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id WHERE sp.role IN ('reseller','fanout') AND l.state IN ('connected','quarantine'))`).Scan(&out.Twice); err != nil {
		return err
	}
	window := traffic.Window{From: end - span, To: end}
	all = slices.DeleteFunc(all, func(v TrafficRank) bool { return now[subjects[v.MemberID]] == nil })
	for i := range all {
		v := &all[i]
		st := trafficStats(now[subjects[v.MemberID]], c, window)
		v.Total, v.Average, v.Peak, v.Measured, v.Sum, v.Before = st.Total, st.Average, st.Peak, st.Measured, st.Total.In+st.Total.Out, trafficNumber(math.NaN())
		// For as long as was measured now: more or fewer readings are not growth.
		// Much less than that says nothing.
		if old, cur := before[subjects[v.MemberID]], now[subjects[v.MemberID]]; old != nil && 2*old.Seconds >= cur.Seconds {
			st := trafficStats(old, c, window)
			v.Before = (st.Total.In + st.Total.Out) * trafficNumber(float64(cur.Seconds)/float64(old.Seconds))
		}
		out.Sum.In += trafficKnown(v.Total.In)
		out.Sum.Out += trafficKnown(v.Total.Out)
	}
	slices.SortStableFunc(all, func(x, y TrafficRank) int {
		return cmp.Or(-trafficCompare(x.Sum, y.Sum), strings.Compare(x.Name, y.Name))
	})
	for i := range all {
		all[i].Rank = i + 1
		if sum := out.Sum.In + out.Sum.Out; sum > 0 {
			all[i].Share = trafficNumber(math.Round(float64(all[i].Sum/sum)*1e5) / 1e5)
		}
	}
	out.Page = trafficPage(r, all, func(v TrafficRank) string { return v.Name + " as" + strconv.FormatInt(v.ASN, 10) }, map[string]func(a, b TrafficRank) int{
		"member": func(a, b TrafficRank) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) },
		"sum":    func(a, b TrafficRank) int { return trafficCompare(a.Sum, b.Sum) },
		"in":     func(a, b TrafficRank) int { return trafficCompare(a.Total.In, b.Total.In) },
		"out":    func(a, b TrafficRank) int { return trafficCompare(a.Total.Out, b.Total.Out) },
		"average": func(a, b TrafficRank) int {
			return trafficCompare(a.Average.In+a.Average.Out, b.Average.In+b.Average.Out)
		},
		"peak": func(a, b TrafficRank) int {
			return trafficCompare(max(a.Peak.In, a.Peak.Out), max(b.Peak.In, b.Peak.Out))
		},
	}, "-sum")
	return httpx.JSON(w, 200, out)
}

// TrafficUse is how full a port or one side of a core link was. Percentages
// compare the traffic of all its links together, at the busiest five minutes,
// with what they can carry together.
type TrafficUse struct {
	Kind       string        `json:"kind"` // port or core
	ID         int64         `json:"id"`   // of the port or the core link
	Side       string        `json:"side"` // a or b, for a core link
	MemberID   int64         `json:"memberId"`
	Name       string        `json:"name"` // member, or title of the core link
	Links      []string      `json:"links"`
	Facility   string        `json:"facility"`
	Capacity   trafficNumber `json:"capacity"`
	Peak       TrafficPair   `json:"peak"`
	Average    TrafficPair   `json:"average"`
	Current    TrafficPair   `json:"current"`
	Percent    trafficNumber `json:"percent"`    // the busier direction at its peak, null without a known capacity
	AverageUse trafficNumber `json:"averageUse"` // the same for the average
	Busiest    string        `json:"busiest"`    // the fullest link of several
	BusiestUse trafficNumber `json:"busiestUse"`
}

func (a *API) trafficUtilisation(w http.ResponseWriter, r *http.Request) error {
	ctx, q := r.Context(), r.URL.Query()
	period := cmp.Or(q.Get("period"), "month")
	span, ok := trafficPeriods[period]
	bad := check{}
	if !ok {
		bad["period"] = "choice"
	}
	if k := q.Get("kind"); k != "" && k != "port" && k != "core" {
		bad["kind"] = "choice"
	}
	least, err := strconv.ParseFloat(cmp.Or(q.Get("least"), "0"), 64)
	if err != nil || !(least >= 0 && least <= 1000) {
		bad["least"] = "range"
	}
	if err := bad.err(); err != nil {
		return err
	}
	items, err := a.trafficUses(ctx, platformNow(), span)
	if err != nil {
		return err
	}
	items = slices.DeleteFunc(items, func(v TrafficUse) bool {
		return q.Get("kind") != "" && v.Kind != q.Get("kind") || least > 0 && !v.full(least)
	})
	return httpx.JSON(w, 200, trafficPage(r, items, func(v TrafficUse) string { return v.Name + " " + strings.Join(v.Links, " ") + " " + v.Facility }, map[string]func(a, b TrafficUse) int{
		"name":    func(a, b TrafficUse) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) },
		"percent": func(a, b TrafficUse) int { return trafficCompare(a.Percent, b.Percent) },
		"average": func(a, b TrafficUse) int { return trafficCompare(a.AverageUse, b.AverageUse) },
		"busiest": func(a, b TrafficUse) int {
			return trafficCompare(max(a.BusiestUse, a.Percent), max(b.BusiestUse, b.Percent))
		},
		"capacity": func(a, b TrafficUse) int { return trafficCompare(a.Capacity, b.Capacity) },
		"peak": func(a, b TrafficUse) int {
			return trafficCompare(max(a.Peak.In, a.Peak.Out), max(b.Peak.In, b.Peak.Out))
		},
	}, "-busiest"))
}

// full says whether the port, or one link of it, was used that much.
func (v TrafficUse) full(least float64) bool {
	return float64(v.Percent) >= least || float64(v.BusiestUse) >= least
}

// trafficUses works that out for every port with values, for the time before now.
func (a *API) trafficUses(ctx context.Context, now time.Time, span int64) ([]TrafficUse, error) {
	window := traffic.Window{From: now.Unix() - span, To: now.Unix(), Step: traffic.StepFor(now.Unix()-span, now.Unix(), 400, now)}
	layout, err := traffic.LoadLayout(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	stats, current := map[traffic.Subject]*traffic.Stats{}, map[traffic.Subject]traffic.Point{}
	for _, kind := range []traffic.Kind{traffic.MemberPort, traffic.Link, traffic.CoreA, traffic.CoreB} {
		some, err := a.Traffic.Compare(ctx, kind, traffic.Bits, window)
		if err != nil {
			return nil, err
		}
		for k, v := range some {
			stats[k] = v
		}
		if kind == traffic.Link {
			continue
		}
		latest, err := a.Traffic.Current(ctx, kind, traffic.Bits, now, trafficStale*time.Second)
		if err != nil {
			return nil, err
		}
		for k, v := range latest {
			current[k] = v
		}
	}
	names := map[int64]string{}
	facilities := map[int64]string{}
	titles := map[int64]string{}
	for query, into := range map[string]map[int64]string{
		`SELECT id, display_name FROM members`: names, `SELECT id, graph_title FROM core_bundles`: titles,
		`SELECT s.id, f.name FROM switches s JOIN racks r ON r.id = s.rack_id JOIN facilities f ON f.id = r.facility_id`: facilities,
	} {
		rs, err := a.DB.QueryContext(ctx, query)
		if _, err := collect(rs, err, func(rs *sql.Rows, _ *struct{}) error {
			var id int64
			var name string
			err := rs.Scan(&id, &name)
			into[id] = name
			return err
		}); err != nil {
			return nil, err
		}
	}
	switches := map[int64]string{}
	for _, s := range layout.Agents {
		switches[s.ID] = s.Name
	}
	use := func(part TrafficPair, capacity trafficNumber) trafficNumber {
		if capacity <= 0 {
			return trafficNumber(math.NaN())
		}
		return trafficNumber(math.Round(1000*max(float64(part.In), float64(part.Out))/float64(capacity)) / 10)
	}
	all := map[traffic.Subject]*TrafficUse{}
	var order []traffic.Subject
	for _, p := range layout.Ports {
		for _, s := range p.Subjects() {
			if s.Kind != traffic.MemberPort && s.Kind != traffic.CoreA && s.Kind != traffic.CoreB {
				continue
			}
			v := all[s]
			if v == nil {
				v = &TrafficUse{Kind: "port", ID: s.Ref, MemberID: p.MemberID, Name: names[p.MemberID], Facility: facilities[p.SwitchID]}
				if s.Kind != traffic.MemberPort {
					v.Kind, v.Side, v.MemberID, v.Name = "core", strings.TrimPrefix(string(s.Kind), "core-"), 0, titles[s.Ref]
				}
				all[s] = v
				order = append(order, s)
			}
			label := switches[p.SwitchID] + " " + p.Name
			v.Links = append(v.Links, label)
			capacity := trafficNumber(p.CapacityMbps() * 1e6)
			v.Capacity += capacity
			// A single full link drops frames even when the others are idle.
			if one := stats[p.LinkSubject()]; one != nil {
				if percent := use(trafficPair(one.MaxIn, one.MaxOut), capacity); v.Busiest == "" || trafficCompare(percent, v.BusiestUse) > 0 {
					v.Busiest, v.BusiestUse = label, percent
				}
			}
		}
	}
	items := []TrafficUse{}
	for _, s := range order {
		v, st := all[s], stats[s]
		if st == nil {
			continue
		}
		v.Peak, v.Average, v.Current = trafficPair(st.MaxIn, st.MaxOut), trafficPair(st.AverageIn, st.AverageOut), trafficPair(math.NaN(), math.NaN())
		if c, ok := current[s]; ok {
			v.Current = trafficPair(c.In, c.Out)
		}
		v.Percent, v.AverageUse = use(v.Peak, v.Capacity), use(v.Average, v.Capacity)
		if len(v.Links) == 1 {
			v.Busiest, v.BusiestUse = "", 0
		}
		items = append(items, *v)
	}
	return items, nil
}

// TrafficSwitch is how reading the counters of one switch goes.
type TrafficSwitch struct {
	ID       int64          `json:"id"`
	Name     string         `json:"name"`
	State    string         `json:"state"`  // ok, waiting, stale, failing, off or unset
	LastAt   int64          `json:"lastAt"` // newest period with values, 0 for none
	TriedAt  int64          `json:"triedAt"`
	TookMs   int64          `json:"tookMs"`
	Failures int            `json:"failures"` // in a row
	Error    string         `json:"error"`    // code
	Ports    int            `json:"ports"`
	Silent   map[string]int `json:"silent"` // ports without a value, by reason
}

func (a *API) trafficSwitches(r *http.Request) ([]TrafficSwitch, error) {
	health, err := a.Traffic.Health(r.Context())
	if err != nil {
		return nil, err
	}
	now := platformNow().Unix()
	rs, err := a.DB.QueryContext(r.Context(), `SELECT id, name, CASE WHEN poll = 0 THEN 'off' WHEN coalesce(snmp_community_enc,'') = '' THEN 'unset' ELSE '' END FROM switches WHERE active = 1 ORDER BY name COLLATE NOCASE`)
	return collect(rs, err, func(rs *sql.Rows, v *TrafficSwitch) error {
		if err := rs.Scan(&v.ID, &v.Name, &v.State); err != nil {
			return err
		}
		h := health[v.ID]
		v.LastAt, v.TriedAt, v.TookMs, v.Failures, v.Error, v.Ports, v.Silent = h.Slot, h.Tried, h.Took.Milliseconds(), h.Failures, h.Error, h.Ports, h.Silent
		if v.Silent == nil {
			v.Silent = map[string]int{}
		}
		if v.State == "" {
			switch {
			case h.Failures > 0:
				v.State = "failing"
			case h.Slot == 0:
				v.State = "waiting"
			case now-h.Slot > trafficStale:
				v.State = "stale"
			default:
				v.State = "ok"
			}
		}
		return nil
	})
}

func (a *API) trafficCollection(w http.ResponseWriter, r *http.Request) error {
	items, err := a.trafficSwitches(r)
	if err != nil {
		return err
	}
	size, err := a.Traffic.Size(r.Context())
	if err != nil {
		return err
	}
	history, err := a.historyState(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"items": items, "total": len(items), "bytes": size, "history": history, "now": platformNow().Unix()})
}

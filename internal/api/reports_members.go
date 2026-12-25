package api

import (
	"cmp"
	"database/sql"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/traffic"
)

// ReportsMember is one small chart: all the traffic of a member, or that of one
// of its ports when the reader looks at a part of the exchange.
type ReportsMember struct {
	ID       int64          `json:"id"` // of the member or the port
	MemberID int64          `json:"memberId"`
	Name     string         `json:"name"`
	ASN      int64          `json:"asn"`
	Detail   string         `json:"detail"` // switch and port
	VLANs    int            `json:"vlans"`  // that the port carries together, 0 where samples tell them apart
	Now      TrafficPair    `json:"now"`
	Highest  TrafficPair    `json:"highest"`
	Total    TrafficPair    `json:"total"` // bytes for bits
	In       []reportsRough `json:"in"`    // a value for each of the moments, null for none
	Out      []reportsRough `json:"out"`
}

// reportsRough is a value for a small chart, where three digits are plenty.
type reportsRough float64

func (n reportsRough) MarshalJSON() ([]byte, error) {
	if math.IsNaN(float64(n)) {
		return []byte("null"), nil
	}
	return strconv.AppendFloat(nil, float64(n), 'g', 3, 64), nil
}

// reportsShapes are the step that is read and the seconds of one point, so that
// each chart has 50 to 90 of them. The step is that of the member's own page: a
// longer one would reach further back and add up to more.
var reportsShapes = map[string][2]int64{"day": {300, 1800}, "week": {1800, 7200}, "month": {7200, 43200}, "year": {86400, 5 * 86400}}

// reportsMembers answers with the charts of all members at once. Whoever may
// see the traffic of all members may see it. With ?protocol= the values come from
// samples, which also tell the VLANs of a port apart.
func (a *API) reportsMembers(w http.ResponseWriter, r *http.Request) error {
	ctx, p, q := r.Context(), platformUser(r), r.URL.Query()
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
	family, err := flowsFamily(r)
	if err != nil {
		return err
	}
	if family != 0 {
		if c, err = trafficCategory(r, []string{"bits", "packets"}); err != nil {
			return err
		}
	}
	period := cmp.Or(q.Get("period"), "day")
	shape, ok := reportsShapes[period]
	if !ok {
		return httpx.Invalid(map[string]string{"period": "choice"})
	}
	operator := p != nil && p.Role == identity.Operator
	out := struct {
		Page[ReportsMember]
		Moments         []int64        `json:"moments"`
		Start           int64          `json:"start"`
		End             int64          `json:"end"`
		Step            int64          `json:"step"`
		Infrastructures []TrafficScope `json:"infrastructures"` // to choose from
		VLANs           []TrafficScope `json:"vlans"`
		Protocols       []string       `json:"protocols"` // that can be chosen besides all
		Pairs           bool           `json:"pairs"`     // the reader may see whom each of them exchanges traffic with
		AtLeast         bool           `json:"atLeast"`   // some port may have had more than its highest value here
		Unread          int            `json:"unread"`    // switches without recent values, for operators
	}{}
	scope := func(rs *sql.Rows, v *TrafficScope) error { return rs.Scan(&v.ID, &v.Name, &v.Detail) }
	rs, err := a.DB.QueryContext(ctx, `SELECT id, name, '' FROM infrastructures ORDER BY is_primary DESC, name COLLATE NOCASE`)
	if out.Infrastructures, err = collect(rs, err, scope); err != nil {
		return err
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT v.id, v.name, i.name FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id WHERE v.private = 0 OR ?1 ORDER BY i.is_primary DESC, i.name COLLATE NOCASE, v.name COLLATE NOCASE`, operator)
	if out.VLANs, err = collect(rs, err, scope); err != nil {
		return err
	}
	if out.Protocols, err = a.flowsOffered(ctx, traffic.Member); err != nil {
		return err
	}
	if out.Pairs, err = a.flowsOpen(ctx, p); err != nil {
		return err
	}
	out.Pairs = out.Pairs && a.flowsHave(ctx)
	kind, vlans := traffic.Member, "?1 = 0" // which VLANs of a port count in samples
	query := `SELECT m.id, m.id, m.display_name, coalesce(m.asn,0), '', 0 FROM members m WHERE EXISTS (SELECT 1 FROM ports p JOIN port_links l ON l.port_id = p.id WHERE p.member_id = m.id AND l.state IN ('connected','quarantine'))`
	args, chosen := []any{}, int64(0) // the number of the part of the exchange
	for name, part := range map[string]struct {
		list  []TrafficScope
		where string
	}{
		"infrastructure": {out.Infrastructures, `EXISTS (SELECT 1 FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = p.id AND l.state IN ('connected','quarantine') AND s.infrastructure_id = ?1) AND EXISTS (SELECT 1 FROM port_vlans WHERE port_id = p.id)`},
		"vlan":           {out.VLANs, `EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state IN ('connected','quarantine')) AND p.id IN (SELECT port_id FROM port_vlans WHERE vlan_id = ?1)`},
	} {
		if !q.Has(name) {
			continue
		}
		id, _ := strconv.ParseInt(q.Get(name), 10, 64)
		if !slices.ContainsFunc(part.list, func(v TrafficScope) bool { return v.ID == id }) {
			return httpx.NotFound("Record") // also for a private VLAN
		}
		kind, args, chosen = traffic.MemberPort, []any{id}, id
		vlans = map[string]string{"infrastructure": "v.infrastructure_id", "vlan": "v.id"}[name] + " = ?1"
		query = `SELECT p.id, m.id, m.display_name, coalesce(m.asn,0), coalesce((SELECT group_concat(s.name || ' ' || sp.name, ', ') FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = p.id), ''), (SELECT count(*) FROM port_vlans WHERE port_id = p.id)
			FROM ports p JOIN members m ON m.id = p.member_id WHERE ` + part.where
	}
	rs, err = a.DB.QueryContext(ctx, query+` AND m.kind NOT IN ('internal','associate') AND `+queueCurrent+` ORDER BY m.display_name COLLATE NOCASE, 1`, args...)
	if out.Items, err = collect(rs, err, func(rs *sql.Rows, v *ReportsMember) error {
		return rs.Scan(&v.ID, &v.MemberID, &v.Name, &v.ASN, &v.Detail, &v.VLANs)
	}); err != nil {
		return err
	}
	// Of one IP version there are only those who use it here. Each port has a
	// series for every VLAN, and so has a member for others: what goes over a
	// private VLAN is for the member itself and the exchange.
	var parts map[int64][]int64
	if family != 0 {
		uses, whose := map[int64]bool{}, "p.id"
		if kind == traffic.Member {
			whose = "p.member_id"
		}
		if kind != traffic.Member || !operator {
			kind, parts = traffic.PortVLAN, map[int64][]int64{}
		}
		var own int64
		if p != nil {
			own = p.MemberID
		}
		rs, err = a.DB.QueryContext(ctx, `SELECT pv.id, `+whose+` FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id
			WHERE `+vlans+` AND (v.private = 0 OR ?2 OR p.member_id = ?3) AND iif(?4 = 4, pv.ipv4_enabled, pv.ipv6_enabled) = 1 ORDER BY pv.id`, chosen, operator, own, family)
		if _, err = collect(rs, err, func(rs *sql.Rows, x *[2]int64) error {
			err := rs.Scan(&x[0], &x[1])
			if uses[x[1]] = true; parts != nil {
				parts[x[1]] = append(parts[x[1]], x[0])
			}
			return err
		}); err != nil {
			return err
		}
		out.Items = slices.DeleteFunc(out.Items, func(v ReportsMember) bool { return !uses[v.ID] })
		kind = kind.InFamily(family)
	}
	subjects, err := traffic.ResolveAll(ctx, a.DB, kind)
	if err != nil {
		return err
	}
	now := platformNow()
	window := traffic.Window{From: now.Unix() - trafficPeriods[period], To: now.Unix(), Step: shape[0]}
	all, err := a.Traffic.All(ctx, kind, c, window, shape[1])
	if err != nil {
		return err
	}
	latest, err := a.Traffic.Current(ctx, kind, c, now, trafficStale*time.Second)
	if err != nil {
		return err
	}
	out.Start, out.End, out.Step, out.Moments, out.Total = window.From, window.To, shape[1], traffic.Moments(window, shape[1]), len(out.Items)
	none := math.NaN()
	for i := range out.Items {
		v := &out.Items[i]
		refs := []int64{v.ID}
		if family != 0 {
			v.VLANs = 0
		}
		if parts != nil {
			refs = parts[v.ID]
		}
		v.Now, v.Highest, v.Total = trafficPair(none, none), trafficPair(none, none), trafficPair(none, none)
		var points []traffic.Point
		for k, ref := range refs {
			subject := subjects[ref]
			if n, ok := latest[subject]; ok {
				v.Now = trafficPair(float64(trafficKnown(v.Now.In))+n.In, float64(trafficKnown(v.Now.Out))+n.Out)
			}
			if k == 0 {
				points = all[subject]
				continue
			}
			var sure bool
			points, sure = traffic.Join(shape[1], points, all[subject])
			out.AtLeast = out.AtLeast || !sure
		}
		if st := traffic.Summarise(points); st != nil {
			sums := trafficStats(st, c, window)
			v.Highest, v.Total = sums.Peak, sums.Total
		}
		v.In, v.Out = make([]reportsRough, len(out.Moments)), make([]reportsRough, len(out.Moments))
		for k := range out.Moments {
			v.In[k], v.Out[k] = reportsRough(none), reportsRough(none)
		}
		for _, x := range points {
			if k, ok := slices.BinarySearch(out.Moments, x.Time); ok {
				v.In[k], v.Out[k] = reportsRough(x.In), reportsRough(x.Out)
			}
		}
	}
	if operator && family == 0 { // samples do not depend on them
		switches, err := a.trafficSwitches(r)
		if err != nil {
			return err
		}
		for _, s := range switches {
			if s.State == "stale" || s.State == "failing" {
				out.Unread++
			}
		}
	}
	return httpx.JSON(w, 200, out)
}

// reportsOldView is what the older page of all members was asked to show, in
// the address of the present one. The usual choice needs no words there.
func reportsOldView(old url.Values) string {
	q := url.Values{}
	for _, x := range [][2]string{{"infra", "infrastructure"}, {"vlan", "vlan"}} {
		if !old.Has(x[0]) {
			continue
		}
		if id, err := strconv.ParseInt(old.Get(x[0]), 10, 64); err == nil && id > 0 {
			q.Set(x[1], strconv.FormatInt(id, 10))
		}
		break // it looked at the first alone, whatever it said
	}
	c, ok := trafficGraphCategories[old.Get("category")]
	if ok && c != traffic.Bits {
		q.Set("category", c.String())
	}
	// Only a VLAN could be seen by IP version there, and samples know no more.
	if p := old.Get("protocol"); q.Has("vlan") && (p == "ipv4" || p == "ipv6") && (!ok || c == traffic.Bits || c == traffic.Packets) {
		q.Set("protocol", p)
	}
	if p := old.Get("period"); p != "day" && trafficPeriods[p] > 0 {
		q.Set("period", p)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

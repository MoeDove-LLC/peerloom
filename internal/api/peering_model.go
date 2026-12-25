package api

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"time"
)

// peeringEnd is one address of a member on a VLAN, with its family enabled.
type peeringEnd struct {
	member    int64
	vlan      int64
	family    int
	address   string
	rs        bool // the attachment takes part in the route servers
	connected bool // a link of the port is in service
}

// peeringPlace is one address family on one VLAN. VLANs are told apart by id:
// two infrastructures may use the same tag.
type peeringPlace struct {
	vlan   int64
	family int
}

type peeringVLAN struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Families []int  `json:"families"` // those the member itself uses there
}

// peeringSource says how far the detected sessions can be trusted.
type peeringSource struct {
	State        string `json:"state"` // none, silent or current
	LookbackDays int    `json:"lookbackDays"`
	AsOf         string `json:"asOf"` // the last report, or the newest session after an import
}

const peeringSilence = 24 * time.Hour

func peeringSince(set peeringSettings) string {
	return platformStamp(platformNow().AddDate(0, 0, -set.LookbackDays))
}

// peeringLoadSource looks at the collectors. "No session seen" means nothing
// while nobody is watching, so every page has to know this first. A collector
// whose reports were never of any use is not watching either.
func peeringLoadSource(ctx context.Context, q peeringQuerier, set peeringSettings) (peeringSource, error) {
	s := peeringSource{State: "none", LookbackDays: set.LookbackDays}
	var call, seen string
	if err := q.QueryRowContext(ctx, `SELECT coalesce((SELECT max(last_call_at) FROM bgp_collectors WHERE last_accepted_at IS NOT NULL),''), coalesce((SELECT max(last_seen) FROM bgp_sessions),'')`).Scan(&call, &seen); err != nil {
		return s, err
	}
	switch {
	case call >= platformStamp(platformNow().Add(-peeringSilence)):
		s.State, s.AsOf = "current", call
	case call != "" || seen >= peeringSince(set):
		s.State, s.AsOf = "silent", max(call, seen)
	}
	return s, nil
}

// peeringPresent is the condition for being offered as a partner.
var peeringPresent = `m.kind NOT IN ('associate','internal') AND m.asn IS NOT NULL AND ` + membersListed

// peeringWorld is what both sides look like from one member.
type peeringWorld struct {
	vlans []peeringVLAN
	mine  map[peeringPlace][]peeringEnd
	other map[int64]map[peeringPlace][]peeringEnd
	seen  map[int64]map[peeringPlace]string // partner, then the newest sighting
}

// peeringLoadWorld reads every address on the VLANs that self uses and that
// belong to the peering list. With partner set it reads only that member.
func peeringLoadWorld(ctx context.Context, q peeringQuerier, set peeringSettings, self, partner int64) (*peeringWorld, error) {
	w := &peeringWorld{vlans: []peeringVLAN{}, mine: map[peeringPlace][]peeringEnd{}, other: map[int64]map[peeringPlace][]peeringEnd{}, seen: map[int64]map[peeringPlace]string{}}
	const ends = ` FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id AND v.in_peering_tool = 1
		JOIN (SELECT 4 AS family UNION ALL SELECT 6) f ON CASE f.family WHEN 4 THEN pv.ipv4_enabled ELSE pv.ipv6_enabled END = 1
		JOIN ip_addresses ip ON ip.id = CASE f.family WHEN 4 THEN pv.ipv4_id ELSE pv.ipv6_id END`
	rs, err := q.QueryContext(ctx, `SELECT p.member_id, v.id, f.family, ip.address, pv.rs_client, EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = 'connected')`+ends+`
		WHERE v.id IN (SELECT a.vlan_id FROM port_vlans a JOIN ports b ON b.id = a.port_id WHERE b.member_id = ?1) AND (?2 = 0 OR p.member_id IN (?1, ?2)) ORDER BY v.id, f.family, ip.sort_key`, self, partner)
	all, err := collect(rs, err, func(rs *sql.Rows, e *peeringEnd) error {
		return rs.Scan(&e.member, &e.vlan, &e.family, &e.address, &e.rs, &e.connected)
	})
	if err != nil {
		return nil, err
	}
	for _, e := range all {
		at := peeringPlace{e.vlan, e.family}
		if e.member == self {
			w.mine[at] = append(w.mine[at], e)
			continue
		}
		if w.other[e.member] == nil {
			w.other[e.member] = map[peeringPlace][]peeringEnd{}
		}
		w.other[e.member][at] = append(w.other[e.member][at], e)
	}
	rs, err = q.QueryContext(ctx, `SELECT DISTINCT v.id, v.name FROM vlans v JOIN port_vlans pv ON pv.vlan_id = v.id JOIN ports p ON p.id = pv.port_id WHERE v.in_peering_tool = 1 AND p.member_id = ? ORDER BY v.name COLLATE network_natural, v.id`, self)
	named, err := collect(rs, err, func(rs *sql.Rows, v *peeringVLAN) error { return rs.Scan(&v.ID, &v.Name) })
	if err != nil {
		return nil, err
	}
	for _, v := range named {
		for _, family := range []int{4, 6} {
			if len(w.mine[peeringPlace{v.ID, family}]) > 0 {
				v.Families = append(v.Families, family)
			}
		}
		if len(v.Families) > 0 {
			w.vlans = append(w.vlans, v)
		}
	}
	// Each family looks up its own addresses, so an IPv4 session never counts
	// for IPv6. Any address of the member counts, not only the first one, while
	// its family is switched on: the matrix goes by the same rule.
	for family, column := range map[int]string{4: "ipv4_id", 6: "ipv6_id"} {
		on := "ipv" + strconv.Itoa(family) + "_enabled = 1"
		type sighting struct {
			vlan, a, b int64
			at         string
		}
		rs, err := q.QueryContext(ctx, `SELECT s.vlan_id, pa.member_id, pb.member_id, max(s.last_seen) FROM bgp_sessions s JOIN port_vlans a ON a.`+column+` = s.low_id AND a.`+on+` JOIN ports pa ON pa.id = a.port_id
			JOIN port_vlans b ON b.`+column+` = s.high_id AND b.`+on+` JOIN ports pb ON pb.id = b.port_id
			WHERE s.last_seen >= ?2 AND (pa.member_id = ?1) <> (pb.member_id = ?1) AND s.vlan_id IN (SELECT value FROM json_each(?3)) GROUP BY s.vlan_id, pa.member_id, pb.member_id`, self, peeringSince(set), w.vlanList())
		found, err := collect(rs, err, func(rs *sql.Rows, x *sighting) error { return rs.Scan(&x.vlan, &x.a, &x.b, &x.at) })
		if err != nil {
			return nil, err
		}
		for _, x := range found {
			who, at := x.a+x.b-self, peeringPlace{x.vlan, family}
			if w.seen[who] == nil {
				w.seen[who] = map[peeringPlace]string{}
			}
			w.seen[who][at] = max(w.seen[who][at], x.at)
		}
	}
	return w, nil
}

func (w *peeringWorld) vlanList() string {
	ids := make([]int64, 0, len(w.vlans))
	for _, v := range w.vlans {
		ids = append(ids, v.ID)
	}
	return peeringJSON(ids)
}

// PeeringCell is the relation with one partner for one family on one VLAN.
type PeeringCell struct {
	Session         bool   `json:"session"`         // a direct session was seen
	RouteServer     bool   `json:"routeServer"`     // both sides use the route servers on a port in service
	RouteServerIdle bool   `json:"routeServerIdle"` // both are set up for them, but a side has no such port in service
	Blocked         bool   `json:"blocked"`         // the member's own route-server rules leave the partner out
	LastSeen        string `json:"lastSeen"`
}

type PeeringNetwork struct {
	VLANID int64        `json:"vlanId"`
	IPv4   *PeeringCell `json:"ipv4"` // null unless both sides use the family there
	IPv6   *PeeringCell `json:"ipv6"`
}

// networks compares self with a partner. rules are the member's own; what the
// partner's rules do is the partner's business.
func (w *peeringWorld) networks(partner int64, asn *int64, rules []routingRule) (out []PeeringNetwork, cells []*PeeringCell, connected bool) {
	out = []PeeringNetwork{}
	rs := func(e peeringEnd) bool { return e.rs }
	works := func(e peeringEnd) bool { return e.rs && e.connected }
	for _, v := range w.vlans {
		n := PeeringNetwork{VLANID: v.ID}
		for family, into := range map[int]**PeeringCell{4: &n.IPv4, 6: &n.IPv6} {
			at := peeringPlace{v.ID, family}
			ours, theirs := w.mine[at], w.other[partner][at]
			if len(ours) == 0 || len(theirs) == 0 {
				continue
			}
			c := &PeeringCell{LastSeen: w.seen[partner][at], Session: w.seen[partner][at] != "", RouteServer: slices.ContainsFunc(ours, works) && slices.ContainsFunc(theirs, works)}
			c.RouteServerIdle = !c.RouteServer && slices.ContainsFunc(ours, rs) && slices.ContainsFunc(theirs, rs)
			if (c.RouteServer || c.RouteServerIdle) && asn != nil {
				where := routingContext{VLANID: v.ID, Family: family}
				c.Blocked = routingDecide(rules, routingAdvertise, where, *asn, "") == "deny" || routingDecide(rules, routingReceive, where, *asn, "") == "deny"
			}
			connected = connected || slices.ContainsFunc(theirs, func(e peeringEnd) bool { return e.connected })
			*into = c
			cells = append(cells, c)
		}
		if n.IPv4 != nil || n.IPv6 != nil {
			out = append(out, n)
		}
	}
	return out, cells, connected
}

// peeringStatus sums the cells up. What people decided by hand comes first.
func peeringStatus(mark string, cells []*PeeringCell, source peeringSource) string {
	if mark != "auto" {
		return mark
	}
	sessions, servers, idle := 0, 0, 0
	for _, c := range cells {
		if c.Session {
			sessions++
		}
		if c.RouteServer && !c.Blocked {
			servers++
		}
		if c.RouteServerIdle && !c.Blocked {
			idle++
		}
	}
	switch {
	case len(cells) == 0:
		return "apart"
	case sessions == len(cells):
		return "peered"
	case sessions > 0:
		return "partial"
	case servers > 0:
		return "route_server"
	case idle > 0:
		return "route_server_idle"
	case source.State == "none":
		return "unknown"
	}
	return "possible"
}

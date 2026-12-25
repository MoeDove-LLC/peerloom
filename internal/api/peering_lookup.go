package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/registry"
)

// PeeringLookup is what this server knows about an AS number, an address or a
// prefix. Nothing is asked elsewhere: whois has a button of its own.
type PeeringLookup struct {
	Kind    string              `json:"kind"`  // asn or prefix
	Value   string              `json:"value"` // as understood, in canonical form
	Special string              `json:"special"`
	Members []PeeringFound      `json:"members"` // whose number or address it is
	Routers []PeeringFoundOther `json:"routers"`
	LAN     *PeeringFoundLAN    `json:"lan"`   // the peering LAN an address is part of
	Listed  []PeeringListed     `json:"irr"`   // members whose registry data contains it
	More    int                 `json:"more"`  // further members with it, not shown
	Named   *registry.Name      `json:"named"` // from the list of AS numbers, null without an entry
	Whois   bool                `json:"whois"` // whether the reader can ask a whois server about it
}

type PeeringFoundOther struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	VLAN    string `json:"vlan"`
	Address string `json:"address"`
	ASN     int64  `json:"asn"`
}

type PeeringFoundLAN struct {
	VLAN   string `json:"vlan"`
	Prefix string `json:"prefix"`
}

type PeeringFound struct {
	ID          int64              `json:"id"`
	Name        string             `json:"name"`
	ShortName   string             `json:"shortName"`
	ASN         *int64             `json:"asn"`
	Kind        string             `json:"kind"`
	State       string             `json:"state"`
	Status      string             `json:"status"`
	Policy      string             `json:"policy"`
	Listed      bool               `json:"listed"` // has a page in the directory
	AsSetV4     string             `json:"asSetV4"`
	AsSetV6     string             `json:"asSetV6"`
	Attachments []PeeringFoundPort `json:"attachments"`
	IRR         []PeeringFoundIRR  `json:"irr"`
}

type PeeringFoundPort struct {
	PortID      int64    `json:"portId"` // 0 unless the reader may open it
	VLAN        string   `json:"vlan"`
	IPv4        string   `json:"ipv4"`
	IPv6        string   `json:"ipv6"`
	RouteServer bool     `json:"routeServer"`
	IRRFilter   bool     `json:"irrFilter"`
	State       string   `json:"state"`
	Facilities  []string `json:"facilities"`
	SwitchPorts []string `json:"switchPorts"` // empty unless the reader may open the port
}

type PeeringFoundIRR struct {
	Family      int    `json:"family"`
	Kind        string `json:"kind"`
	Wanted      bool   `json:"wanted"`
	Entries     int    `json:"entries"`
	SucceededAt string `json:"succeededAt"`
	Stale       bool   `json:"stale"`
}

type PeeringListed struct {
	MemberID  int64  `json:"memberId"`
	Name      string `json:"name"`
	ShortName string `json:"shortName"`
	ASN       *int64 `json:"asn"`
	Family    int    `json:"family"`
	Entry     string `json:"entry"`
	Since     string `json:"since"`
	Verdict   string `json:"verdict"` // what the route servers' registry check says
	bits      int
	rs        bool
	filter    bool
	longer    bool
}

var peeringLookupASN = regexp.MustCompile(`(?i)^(?:asn?)?\s*([0-9]{1,10})$`)

const peeringLookupRows = 100

func (a *API) peeringLookup(w http.ResponseWriter, r *http.Request) error {
	text := strings.TrimSpace(r.URL.Query().Get("q"))
	out := PeeringLookup{Members: []PeeringFound{}, Routers: []PeeringFoundOther{}, Listed: []PeeringListed{}}
	bad := func(code string) error { return httpx.Invalid(map[string]string{"q": code}) }
	if text == "" {
		return bad("required")
	}
	ctx := r.Context()
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	l := peeringSearch{ctx: ctx, q: tx, who: identity.From(ctx), out: &out}
	if m := peeringLookupASN.FindStringSubmatch(text); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		if n < 1 || n > 4294967295 {
			return bad("asn")
		}
		err = l.asn(n)
	} else {
		var p netip.Prefix
		if addr, bad1 := netip.ParseAddr(text); bad1 == nil {
			addr = addr.Unmap()
			p = netip.PrefixFrom(addr.WithZone(""), addr.BitLen())
		} else if p, bad1 = netip.ParsePrefix(text); bad1 != nil || p.Addr().Is4In6() {
			return bad("lookup")
		}
		err = l.prefix(p.Masked())
	}
	if err != nil {
		return err
	}
	if out.Kind == "asn" {
		n, _ := strconv.ParseInt(out.Value, 10, 64)
		out.Named, err = registryName(ctx, tx, n)
	} else {
		var set registryLookups
		set, err = registryLoadLookups(ctx, tx)
		out.Whois = set.Whois
	}
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

type peeringSearch struct {
	ctx context.Context
	q   peeringQuerier
	who *identity.Principal
	out *PeeringLookup
}

func (l *peeringSearch) asn(n int64) error {
	l.out.Kind, l.out.Value = "asn", strconv.FormatInt(n, 10)
	switch {
	case n >= 64512 && n <= 65534 || n >= 4200000000 && n <= 4294967294:
		l.out.Special = "private"
	case n >= 64496 && n <= 64511 || n >= 65536 && n <= 65551:
		l.out.Special = "documentation"
	case n == 23456 || n == 65535 || n >= 65552 && n <= 131071 || n == 4294967295:
		l.out.Special = "reserved"
	}
	if err := l.members(`m.asn = ?1`, n); err != nil {
		return err
	}
	if err := l.routers(`r.asn = ?1`, n); err != nil {
		return err
	}
	return l.listed(`SELECT i.member_id, i.family, 'AS' || i.asn, i.first_seen FROM irr_asns i WHERE i.asn = ?1`, []any{n}, 0)
}

func (l *peeringSearch) prefix(p netip.Prefix) error {
	single := p.Bits() == p.Addr().BitLen()
	l.out.Kind, l.out.Value = "prefix", p.String()
	if single {
		address := p.Addr().String()
		if err := l.members(`m.id IN (SELECT x.member_id FROM ports x JOIN port_vlans pv ON pv.port_id = x.id JOIN vlans v ON v.id = pv.vlan_id JOIN ip_addresses ip ON ip.id IN (pv.ipv4_id, pv.ipv6_id)
			WHERE ip.address = ?1 AND (v.private = 0 OR `+l.mine()+`))`, address); err != nil {
			return err
		}
		if err := l.routers(`r.peering_ip = ?1`, address); err != nil {
			return err
		}
	}
	if err := l.lan(p); err != nil {
		return err
	}
	// Every prefix that contains this one. Asking for each length by name
	// uses the index, which a comparison of text could not.
	family, up := 4, []string{}
	if p.Addr().Is6() {
		family = 6
	}
	for bits := p.Bits(); bits >= 0; bits-- {
		x, _ := p.Addr().Prefix(bits)
		up = append(up, x.String())
	}
	bits := p.Bits()
	if single {
		bits = 0 // nobody announces one address; the question is about the entry around it
	}
	return l.listed(`SELECT i.member_id, i.family, i.prefix, i.first_seen FROM members m CROSS JOIN json_each(?1) w CROSS JOIN irr_prefixes i ON i.member_id = m.id AND i.family = ?2 AND i.prefix = w.value`, []any{peeringJSON(up), family}, bits)
}

func (l *peeringSearch) operator() bool { return l.who.Role == identity.Operator }

// mine is true in SQL where the reader may see private details of port x.
func (l *peeringSearch) mine() string {
	if l.operator() {
		return "1"
	}
	return "x.member_id = " + strconv.FormatInt(l.who.MemberID, 10)
}

// visible keeps former and suspended members to the exchange and themselves.
func (l *peeringSearch) visible() string {
	if l.operator() {
		return "1"
	}
	return `(m.id = ` + strconv.FormatInt(l.who.MemberID, 10) + ` OR ` + membersListed + `)`
}

func (l *peeringSearch) members(where string, arg any) error {
	rs, err := l.q.QueryContext(l.ctx, `SELECT m.id, m.display_name, m.short_name, m.asn, m.kind, `+membersState("m")+`, m.status, m.peering_policy, `+membersListed+`, coalesce(m.as_set_v4,''), coalesce(m.as_set_v6,'')
		FROM members m WHERE `+where+` AND `+l.visible()+` ORDER BY m.display_name COLLATE NOCASE, m.id LIMIT 20`, arg)
	found, err := collect(rs, err, func(rs *sql.Rows, m *PeeringFound) error {
		return rs.Scan(&m.ID, &m.Name, &m.ShortName, &m.ASN, &m.Kind, &m.State, &m.Status, &m.Policy, &m.Listed, &m.AsSetV4, &m.AsSetV6)
	})
	if err != nil {
		return err
	}
	for i := range found {
		m := &found[i]
		if m.Kind == "associate" {
			m.Policy = ""
		}
		open := l.who.CanSee(m.ID)
		rs, err := l.q.QueryContext(l.ctx, `SELECT x.id, v.name, iif(pv.ipv4_enabled, coalesce(a4.address,''), ''), iif(pv.ipv6_enabled, coalesce(a6.address,''), ''), pv.rs_client, pv.irr_filter,
				(SELECT CASE WHEN count(*) = 0 THEN '' WHEN sum(l.state = 'connected') > 0 THEN 'connected' ELSE min(l.state) END FROM port_links l WHERE l.port_id = x.id),
				(SELECT json_group_array(DISTINCT f.name) FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id JOIN racks k ON k.id = s.rack_id JOIN facilities f ON f.id = k.facility_id WHERE l.port_id = x.id),
				(SELECT json_group_array(s.name || ' ' || sp.name) FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = x.id)
			FROM ports x JOIN port_vlans pv ON pv.port_id = x.id JOIN vlans v ON v.id = pv.vlan_id LEFT JOIN ip_addresses a4 ON a4.id = pv.ipv4_id LEFT JOIN ip_addresses a6 ON a6.id = pv.ipv6_id
			WHERE x.member_id = ? AND (v.private = 0 OR `+l.mine()+`) ORDER BY v.name COLLATE network_natural, pv.id`, m.ID)
		m.Attachments, err = collect(rs, err, func(rs *sql.Rows, p *PeeringFoundPort) error {
			var facilities, ports string
			if err := rs.Scan(&p.PortID, &p.VLAN, &p.IPv4, &p.IPv6, &p.RouteServer, &p.IRRFilter, &p.State, &facilities, &ports); err != nil {
				return err
			}
			p.SwitchPorts = []string{}
			if err := json.Unmarshal([]byte(facilities), &p.Facilities); err != nil {
				return err
			}
			if !open {
				p.PortID = 0
				// Why a port is out of service stays between its member and the exchange.
				if p.State != "connected" {
					p.State = ""
				}
				return nil
			}
			return json.Unmarshal([]byte(ports), &p.SwitchPorts)
		})
		if err != nil {
			return err
		}
		lists, err := routingLists(l.ctx, l.q, m.ID)
		if err != nil {
			return err
		}
		m.IRR = []PeeringFoundIRR{}
		for _, x := range lists[m.ID] { // error texts stay with the member and the exchange
			m.IRR = append(m.IRR, PeeringFoundIRR{x.Family, x.Kind, x.Wanted, x.Entries, x.SucceededAt, x.Stale})
		}
	}
	l.out.Members = append(l.out.Members, found...)
	return nil
}

func (l *peeringSearch) routers(where string, arg any) error {
	private := ` AND v.private = 0`
	if l.operator() {
		private = ``
	}
	rs, err := l.q.QueryContext(l.ctx, `SELECT r.name, r.kind, v.name, r.peering_ip, r.asn FROM routers r JOIN vlans v ON v.id = r.vlan_id WHERE `+where+private+` ORDER BY r.name COLLATE network_natural, r.id LIMIT 50`, arg)
	var err2 error
	l.out.Routers, err2 = collect(rs, err, func(rs *sql.Rows, x *PeeringFoundOther) error {
		return rs.Scan(&x.Name, &x.Kind, &x.VLAN, &x.Address, &x.ASN)
	})
	return err2
}

func (l *peeringSearch) lan(p netip.Prefix) error {
	private := `v.private = 0`
	if l.operator() {
		private = `1`
	}
	rs, err := l.q.QueryContext(l.ctx, `SELECT v.name, s.prefix FROM subnets s JOIN vlans v ON v.id = s.vlan_id WHERE `+private+` ORDER BY v.id`)
	all, err := collect(rs, err, func(rs *sql.Rows, x *PeeringFoundLAN) error { return rs.Scan(&x.VLAN, &x.Prefix) })
	for _, x := range all {
		if n, bad := netip.ParsePrefix(x.Prefix); bad == nil && n.Bits() <= p.Bits() && n.Contains(p.Addr()) {
			l.out.LAN = &x
			break
		}
	}
	return err
}

// listed finds the members in whose registry data something appears, and what
// the route servers make of an announcement of that length. With bits 0 it is
// the entry itself that is judged.
func (l *peeringSearch) listed(entries string, args []any, bits int) error {
	rs, err := l.q.QueryContext(l.ctx, `SELECT m.id, m.display_name, m.short_name, m.asn, e.family, e.entry, e.since,
			coalesce(max(CASE e.family WHEN 4 THEN pv.ipv4_enabled ELSE pv.ipv6_enabled END AND pv.rs_client), 0), coalesce(max(pv.rs_client AND pv.irr_filter), 0), coalesce(max(pv.rs_client AND pv.allow_more_specifics), 0)
		FROM (WITH found(member_id, family, entry, since) AS (`+entries+`) SELECT * FROM found) e JOIN members m ON m.id = e.member_id LEFT JOIN ports p ON p.member_id = m.id
		LEFT JOIN port_vlans pv ON pv.port_id = p.id AND CASE e.family WHEN 4 THEN pv.ipv4_enabled ELSE pv.ipv6_enabled END = 1
		WHERE `+l.visible()+` GROUP BY m.id, e.family, e.entry`, args...)
	all, err := collect(rs, err, func(rs *sql.Rows, x *PeeringListed) error {
		if err := rs.Scan(&x.MemberID, &x.Name, &x.ShortName, &x.ASN, &x.Family, &x.Entry, &x.Since, &x.rs, &x.filter, &x.longer); err != nil {
			return err
		}
		if p, err := netip.ParsePrefix(x.Entry); err == nil {
			x.bits = p.Bits()
		}
		return nil
	})
	if err != nil {
		return err
	}
	set, err := routingLoadSettings(l.ctx, l.q)
	if err != nil {
		return err
	}
	for i := range all {
		x := &all[i]
		longest := set.MaxLen4
		if x.Family == 6 {
			longest = set.MaxLen6
		}
		switch {
		case !x.rs:
			x.Verdict = "no_route_servers"
		case max(bits, x.bits) > longest:
			x.Verdict = "too_long"
		case !x.filter:
			x.Verdict = "not_checked"
		case bits == 0 || x.bits == bits || x.longer:
			x.Verdict = "passes"
		default:
			x.Verdict = "not_exact"
		}
	}
	slices.SortFunc(all, func(a, b PeeringListed) int {
		return cmp.Or(cmp.Compare(b.bits, a.bits), cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.MemberID, b.MemberID), cmp.Compare(a.Family, b.Family))
	})
	if len(all) > peeringLookupRows {
		l.out.More = len(all) - peeringLookupRows
		all = all[:peeringLookupRows]
	}
	l.out.Listed = append(l.out.Listed, all...)
	return nil
}

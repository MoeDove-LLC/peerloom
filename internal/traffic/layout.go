package traffic

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// Kind is what a series is about.
type Kind string

const (
	Exchange       Kind = "exchange" // the only one; its id is 1
	Infrastructure Kind = "infrastructure"
	Facility       Kind = "facility"
	Switch         Kind = "switch"
	VLAN           Kind = "vlan"
	Member         Kind = "member"
	MemberPort     Kind = "port" // all links of a port together
	Link           Kind = "link" // one of them
	SwitchPort     Kind = "switchport"
	CoreA          Kind = "core-a" // one side of a core link
	CoreB          Kind = "core-b"

	// Measured from samples, by IP version; see flows.go.
	PortVLAN4 Kind = "portvlan-4" // one VLAN of a port
	PortVLAN6 Kind = "portvlan-6"
	VLAN4     Kind = "vlan-4"
	VLAN6     Kind = "vlan-6"
	Member4   Kind = "member-4"
	Member6   Kind = "member-6"
)

// Subject names one series. See the subjects table for Mark. Buildings,
// switches, VLANs and the like need none: their numbers are not used twice.
type Subject struct {
	Kind Kind
	Ref  int64
	Mark string
}

// Marks as SQL, for the queries that read them. A link that moves to another
// port of the same member keeps its history; one that is given out again to
// another member does not. p is ports, m its member, sp a switch port.
const (
	memberMark     = `m.created_at`
	portMark       = `p.member_id || ' ' || p.created_at`
	linkMark       = `p.member_id || ' ' || m.created_at`
	switchPortMark = `CAST(sp.switch_id AS TEXT)`
	portVLANMark   = `p.member_id || ' ' || p.created_at || ' ' || pv.vlan_id` // read again by Holder
)

// records says where a kind is found: the tables, its id and its mark.
var records = map[Kind][3]string{
	Infrastructure: {`infrastructures i`, `i.id`, `''`},
	Facility:       {`facilities f`, `f.id`, `''`},
	Switch:         {`switches s`, `s.id`, `''`},
	VLAN:           {`vlans v`, `v.id`, `''`},
	CoreA:          {`core_bundles b`, `b.id`, `''`},
	CoreB:          {`core_bundles b`, `b.id`, `''`},
	Member:         {`members m`, `m.id`, memberMark},
	MemberPort:     {`ports p`, `p.id`, portMark},
	Link:           {`port_links l JOIN ports p ON p.id = l.port_id JOIN members m ON m.id = p.member_id`, `l.id`, linkMark},
	SwitchPort:     {`switch_ports sp`, `sp.id`, switchPortMark},

	PortVLAN4: {`port_vlans pv JOIN ports p ON p.id = pv.port_id`, `pv.id`, portVLANMark},
	PortVLAN6: {`port_vlans pv JOIN ports p ON p.id = pv.port_id`, `pv.id`, portVLANMark},
	VLAN4:     {`vlans v`, `v.id`, `''`},
	VLAN6:     {`vlans v`, `v.id`, `''`},
	Member4:   {`members m`, `m.id`, memberMark},
	Member6:   {`members m`, `m.id`, memberMark},
}

// Queryer is the main database or a transaction on it.
type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Resolve turns a record into the name of its series. It returns
// sql.ErrNoRows when there is no such record.
func Resolve(ctx context.Context, q Queryer, kind Kind, id int64) (Subject, error) {
	s := Subject{Kind: kind, Ref: id}
	if kind == Exchange {
		s.Ref = 1
		return s, nil
	}
	r, ok := records[kind]
	if !ok {
		return s, fmt.Errorf("traffic: unknown kind %q", kind)
	}
	err := q.QueryRowContext(ctx, `SELECT `+r[2]+` FROM `+r[0]+` WHERE `+r[1]+` = ?`, id).Scan(&s.Mark)
	return s, err
}

// CoreEnd names the series of one end of a core link, by the number of its
// link. The switch port has a series of its own, but a member may have used
// that port before.
func CoreEnd(link int64) Subject { return Subject{Link, link, "core"} }

// ResolveAll names the series of every record of a kind, by record.
func ResolveAll(ctx context.Context, q Queryer, kind Kind) (map[int64]Subject, error) {
	r, ok := records[kind]
	if !ok {
		return nil, fmt.Errorf("traffic: unknown kind %q", kind)
	}
	rs, err := q.QueryContext(ctx, `SELECT `+r[1]+`, `+r[2]+` FROM `+r[0])
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[int64]Subject{}
	for rs.Next() {
		s := Subject{Kind: kind}
		if err := rs.Scan(&s.Ref, &s.Mark); err != nil {
			return nil, err
		}
		out[s.Ref] = s
	}
	return out, rs.Err()
}

// polled is the condition on switches for being asked at all.
const polled = `active = 1 AND poll = 1 AND snmp_community_enc <> ''`

// Agent is a switch that is asked for its counters.
type Agent struct {
	ID     int64
	Name   string
	Host   string
	Port   uint16
	Sealed string // community, see snmp.CommunityPlace
}

func (a Agent) address() string { return fmt.Sprintf("%s:%d", a.Host, a.Port) }

// Port is a switch port and everything whose traffic it is part of.
type Port struct {
	ID        int64
	SwitchID  int64
	Name      string
	IfName    string
	Index     int64
	Role      string
	SpeedMbps int64 // as detected, otherwise as configured, otherwise 0
	LimitMbps int64 // agreed limit below the speed, 0 for none
	Link      int64 // the member's link on it, 0 when free
	State     string
	PortID    int64 // the member's port
	MemberID  int64
	Core      int64 // core link bundle, 0 for other ports

	side                          string
	infrastructure, facility      int64
	vlan                          int64  // the only VLAN of the port, 0 when it carries several or none
	vlans                         string // all of them, as ",1,2,"
	portMark, linkMark, ownerMark string
}

// Layout is which port counts where at this moment.
type Layout struct {
	Agents []Agent
	Ports  []Port // of polled switches only
}

// CapacityMbps is what the port may carry: its speed or a lower limit.
func (p Port) CapacityMbps() int64 {
	if p.LimitMbps > 0 && (p.SpeedMbps == 0 || p.LimitMbps < p.SpeedMbps) {
		return p.LimitMbps
	}
	return p.SpeedMbps
}

// Counts says whether the port carries a member's traffic now.
func (p Port) Counts() bool {
	return p.Link != 0 && p.Core == 0 && (p.State == "connected" || p.State == "quarantine")
}

// exchanged says whether that is traffic of the exchange. A port in quarantine
// is being tested, and one of a reseller has been counted at the member behind it.
func (p Port) exchanged() bool { return p.Counts() && p.State == "connected" && !p.again() }

// again is true for ports whose traffic has already been counted on the
// port of the member behind them.
func (p Port) again() bool { return p.Role == "reseller" || p.Role == "fanout" }

// Subjects lists every series that this port is part of, each once.
func (p Port) Subjects() []Subject {
	out := []Subject{{SwitchPort, p.ID, fmt.Sprint(p.SwitchID)}}
	if p.Core != 0 {
		out = append(out, Subject{Kind("core-" + p.side), p.Core, ""}, p.LinkSubject())
	}
	member := p.Counts()
	if member {
		out = append(out, p.LinkSubject(), Subject{MemberPort, p.PortID, p.portMark}, Subject{Member, p.MemberID, p.ownerMark})
	}
	if p.exchanged() {
		out = append(out, Subject{Exchange, 1, ""}, Subject{Infrastructure, p.infrastructure, ""}, Subject{Facility, p.facility, ""})
		if p.vlan != 0 {
			out = append(out, Subject{VLAN, p.vlan, ""})
		}
	}
	// A switch also passes on what comes in on its uplinks.
	if member && !p.again() || p.Role == "core" || p.again() {
		out = append(out, Subject{Switch, p.SwitchID, ""})
	}
	return out
}

// LinkSubject names the series of what is connected to the port.
func (p Port) LinkSubject() Subject {
	if p.Core != 0 {
		return CoreEnd(p.Link)
	}
	return Subject{Link, p.Link, p.linkMark}
}

// Of returns the ports that make up a series now.
func (l *Layout) Of(s Subject) []Port {
	var out []Port
	for _, p := range l.Ports {
		if slices.Contains(p.Subjects(), s) {
			out = append(out, p)
		}
	}
	return out
}

// Shared counts the connected ports that a VLAN has in common with others. A
// switch port counts all its VLANs together, so these cannot be divided.
func (l *Layout) Shared(vlan int64) (n int) {
	for _, p := range l.Ports {
		if p.exchanged() && p.vlan == 0 && strings.Contains(p.vlans, fmt.Sprintf(",%d,", vlan)) {
			n++
		}
	}
	return n
}

// LoadLayout reads the main database. Use a transaction where the answer has
// to fit other queries.
func LoadLayout(ctx context.Context, q Queryer) (*Layout, error) {
	l := &Layout{}
	rs, err := q.QueryContext(ctx, `SELECT id, name, hostname, snmp_port, snmp_community_enc FROM switches WHERE `+polled+` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var a Agent
		if err := rs.Scan(&a.ID, &a.Name, &a.Host, &a.Port, &a.Sealed); err != nil {
			return nil, err
		}
		l.Agents = append(l.Agents, a)
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	rs, err = q.QueryContext(ctx, `SELECT sp.id, sp.switch_id, sp.name, coalesce(sp.if_name,''), sp.if_index, sp.role, coalesce(nullif(sp.speed_mbps,0), l.speed_mbps, 0), coalesce(l.rate_limit_mbps,0),
			s.infrastructure_id, r.facility_id, coalesce(l.id,0), coalesce(l.state,''), coalesce(p.id,0), coalesce(`+portMark+`,''), coalesce(`+linkMark+`,''), coalesce(m.id,0), coalesce(`+memberMark+`,''),
			coalesce(c.bundle_id,0), CASE WHEN c.link_a_id = l.id THEN 'a' ELSE 'b' END,
			coalesce((SELECT min(v.vlan_id) FROM port_vlans v WHERE v.port_id = p.id HAVING count(DISTINCT v.vlan_id) = 1),0),
			coalesce((SELECT ',' || group_concat(v.vlan_id) || ',' FROM port_vlans v WHERE v.port_id = p.id),'')
		FROM switch_ports sp JOIN switches s ON s.id = sp.switch_id JOIN racks r ON r.id = s.rack_id
		LEFT JOIN port_links l ON l.switch_port_id = sp.id LEFT JOIN ports p ON p.id = l.port_id LEFT JOIN members m ON m.id = p.member_id
		LEFT JOIN core_links c ON c.link_a_id = l.id OR c.link_b_id = l.id
		WHERE s.id IN (SELECT id FROM switches WHERE `+polled+`) AND sp.if_index IS NOT NULL ORDER BY sp.id`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var p Port
		if err := rs.Scan(&p.ID, &p.SwitchID, &p.Name, &p.IfName, &p.Index, &p.Role, &p.SpeedMbps, &p.LimitMbps, &p.infrastructure, &p.facility, &p.Link, &p.State, &p.PortID, &p.portMark, &p.linkMark,
			&p.MemberID, &p.ownerMark, &p.Core, &p.side, &p.vlan, &p.vlans); err != nil {
			return nil, err
		}
		l.Ports = append(l.Ports, p)
	}
	return l, rs.Err()
}

package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/ipam"
	"peerloom/internal/settings"
)

// Port is what a member connects: one or more links to a switch, and the VLANs
// that run over them.
type Port struct {
	ID          int64         `json:"id"`
	MemberID    int64         `json:"memberId"`
	Member      string        `json:"member"`
	MemberShort string        `json:"memberShort"`
	ASN         *int64        `json:"asn"`
	Description string        `json:"description"`
	Tagged      bool          `json:"tagged"`
	MTU         *int          `json:"mtu"`
	LAG         bool          `json:"lag"`
	LAGName     string        `json:"lagName"` // the part before the number; trailing spaces matter
	LAGNumber   *int          `json:"lagNumber"`
	LACPFast    bool          `json:"lacpFast"`
	State       string        `json:"state"` // of all links together, see portsState
	NextState   string        `json:"nextState"`
	SpeedMbps   int64         `json:"speedMbps"` // all links together
	Links       []PortLink    `json:"links"`
	VLANs       []PortVLAN    `json:"vlans"`
	Sflow       []SflowTarget `json:"sflowTargets"`
	CoreBundle  *Blocker      `json:"coreBundle"`
	CreatedAt   string        `json:"createdAt"`
	Warnings    []PortWarning `json:"warnings"`
	// What the reader may do with MAC addresses here.
	EditMACs bool `json:"editMacs"`
	MinMACs  int  `json:"minMacs"`
	MaxMACs  int  `json:"maxMacs"`
	// A resold member's links can be handed to its reseller.
	Resold     bool  `json:"resold"`
	Version    int64 `json:"version"` // of the port with its links, VLANs, MAC addresses and sFlow targets, see fresh
	resellerID *int64
}

// Bundle is the name of the aggregate interface on the switch.
func (p *Port) Bundle() string { return portsBundle(p.LAGName, p.LAGNumber) }

func portsBundle(name string, number *int) string {
	if name == "" || number == nil {
		return ""
	}
	return name + strconv.Itoa(*number)
}

type PortLink struct {
	ID             int64   `json:"id"`
	SwitchPortID   *int64  `json:"switchPortId"`
	SwitchID       *int64  `json:"switchId"`
	Switch         string  `json:"switch"`
	Infrastructure *int64  `json:"infrastructureId"`
	Name           string  `json:"name"`
	Facility       string  `json:"facility"`
	State          string  `json:"state"`
	PreviousState  string  `json:"previousState"`
	StateSince     *string `json:"stateSince"`
	SpeedMbps      *int64  `json:"speedMbps"`
	RateLimitMbps  *int64  `json:"rateLimitMbps"`
	Duplex         string  `json:"duplex"`
	Autoneg        bool    `json:"autoneg"`
	Notes          string  `json:"notes,omitempty"`
	// What the switch reported at the last poll.
	Up           *bool   `json:"up"`
	DetectedMbps *int64  `json:"detectedMbps"`
	PolledAt     *string `json:"polledAt"`
	// The cross-connect behind the switch port, when one is recorded.
	Cross *PortCross `json:"crossConnect"`
	// A resold member's link is handed to the reseller on a fanout link.
	FanoutSwitchPortID *int64 `json:"fanoutSwitchPortId"`
	Fanout             string `json:"fanout"`
	FanoutFor          *int64 `json:"fanoutFor"` // the member port this fanout link serves
	role               string
	fanoutLink         *int64
	fanoutPort         *int64
}

type PortCross struct {
	ID     int64  `json:"id"`
	Panel  string `json:"panel"`
	Number int    `json:"number"`
	Name   string `json:"name"` // as on the page of the panel, such as F1/F2
	State  string `json:"state"`
}

type PortAddress struct {
	Enabled     bool   `json:"enabled"`
	Address     string `json:"address"`
	Subnet      string `json:"subnet"`
	Hostname    string `json:"hostname"`
	HasMD5      bool   `json:"hasMd5"`
	MaxPrefixes *int   `json:"maxPrefixes"`
	Ping        bool   `json:"ping"`
	MonitorBGP  bool   `json:"monitorBgp"`
}

type PortVLAN struct {
	ID                 int64        `json:"id"`
	VLANID             int64        `json:"vlanId"`
	VLAN               string       `json:"vlan"`
	Tag                int          `json:"tag"`
	Private            bool         `json:"private"`
	IPv4               PortAddress  `json:"ipv4"`
	IPv6               PortAddress  `json:"ipv6"`
	RSClient           bool         `json:"rsClient"`
	IRRFilter          bool         `json:"irrFilter"`
	AllowMoreSpecifics bool         `json:"allowMoreSpecifics"`
	AS112Client        bool         `json:"as112Client"`
	Multicast          bool         `json:"multicast"`
	BusyHost           bool         `json:"busyHost"`
	Notes              string       `json:"notes,omitempty"`
	MACs               []PortMAC    `json:"macs"`
	Learned            []LearnedMAC `json:"learnedMacs"`
	Routers            []PortRouter `json:"routers"`
	open               bool         // shown to all members, see portsVLANUse
	infrastructure     int64
}

type PortMAC struct {
	ID     int64  `json:"id"`
	MAC    string `json:"mac"`
	Vendor string `json:"vendor"`
	Seen   bool   `json:"seen"`
}

type LearnedMAC struct {
	MAC        string `json:"mac"`
	Vendor     string `json:"vendor"`
	FirstSeen  string `json:"firstSeen"`
	LastSeen   string `json:"lastSeen"`
	Configured bool   `json:"configured"`
}

type SflowTarget struct {
	ID      int64  `json:"id"`
	PortID  int64  `json:"portId"`
	Member  string `json:"member"`
	IP      string `json:"ip"`
	UDPPort int    `json:"udpPort"`
}

const (
	portsConnected  = "connected"
	portsDisabled   = "disabled"
	portsIdle       = "notconnected"
	portsAwaiting   = "awaitingxconnect"
	portsQuarantine = "quarantine"
	portsMixed      = "mixed"
)

// portsState sums up the links: their common state, "mixed", or "" for none.
func portsState(links []PortLink) string {
	state := ""
	for i, l := range links {
		if i > 0 && l.State != state {
			return portsMixed
		}
		state = l.State
	}
	return state
}

// portsVendor names the maker of a MAC address held in the given column.
func portsVendor(mac string) string {
	return `CASE WHEN instr('2367abef', substr(` + mac + `,2,1)) > 0 THEN 'local' ELSE coalesce((SELECT organisation FROM oui WHERE prefix = substr(` + mac + `,1,6)),'') END`
}

// portsCrossName is what patchName makes of a patch port pp of panel pa: both
// strands of a pair, such as F1/F2.
const portsCrossName = `pa.port_prefix || pp.number || coalesce((SELECT '/' || pa.port_prefix || second.number FROM patch_ports second WHERE second.pair_of_id = pp.id),'')`

// portsUp says whether the switch sees light on switch port sp of switch s, or
// NULL when nobody has asked the switch for a day.
const portsUp = `CASE WHEN sp.last_polled_at >= strftime('%Y-%m-%dT%H:%M:%SZ','now','-1 day') THEN sp.oper_state = 1 END`

// portsDown is true for a link l that is in use while its switch port sp is
// down. What a state says was set up here; whether it works is another matter.
const portsDown = `(l.state IN ('connected','quarantine') AND ` + portsUp + ` = 0)`

const portsLinkQuery = `SELECT l.id, l.port_id, l.switch_port_id, s.id, coalesce(s.name,''), s.infrastructure_id, coalesce(nullif(sp.if_name,''), sp.name, ''), coalesce(f.name,''), l.state, coalesce(l.previous_state,''), l.state_changed_at,
	l.speed_mbps, l.rate_limit_mbps, l.duplex, l.autoneg, coalesce(l.notes,''), ` + portsUp + `, nullif(sp.speed_mbps,0), sp.last_polled_at, coalesce(sp.role,''),
	pp.id, pa.name, pp.number, ` + portsCrossName + `, pp.state, l.fanout_link_id, fl.switch_port_id, coalesce(fs.name || ' ' || coalesce(nullif(fp.if_name,''), fp.name), ''), fl.port_id, pl.port_id
	FROM port_links l LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id LEFT JOIN racks r ON r.id = s.rack_id LEFT JOIN facilities f ON f.id = r.facility_id
	LEFT JOIN patch_ports pp ON pp.switch_port_id = sp.id LEFT JOIN patch_panels pa ON pa.id = pp.panel_id
	LEFT JOIN port_links fl ON fl.id = l.fanout_link_id LEFT JOIN switch_ports fp ON fp.id = fl.switch_port_id LEFT JOIN switches fs ON fs.id = fp.switch_id
	LEFT JOIN port_links pl ON pl.fanout_link_id = l.id `

func portsLinks(ctx context.Context, q portsQuerier, port int64) ([]PortLink, error) {
	rs, err := q.QueryContext(ctx, portsLinkQuery+`WHERE l.port_id = ? ORDER BY l.id`, port)
	return collect(rs, err, func(rs *sql.Rows, l *PortLink) error {
		var owner int64
		var up sql.NullBool
		var cross struct {
			id, number         sql.NullInt64
			panel, name, state sql.NullString
		}
		err := rs.Scan(&l.ID, &owner, &l.SwitchPortID, &l.SwitchID, &l.Switch, &l.Infrastructure, &l.Name, &l.Facility, &l.State, &l.PreviousState, &l.StateSince,
			&l.SpeedMbps, &l.RateLimitMbps, &l.Duplex, &l.Autoneg, &l.Notes, &up, &l.DetectedMbps, &l.PolledAt, &l.role,
			&cross.id, &cross.panel, &cross.number, &cross.name, &cross.state, &l.fanoutLink, &l.FanoutSwitchPortID, &l.Fanout, &l.fanoutPort, &l.FanoutFor)
		if up.Valid {
			l.Up = &up.Bool
		}
		if cross.id.Valid {
			l.Cross = &PortCross{cross.id.Int64, cross.panel.String, int(cross.number.Int64), cross.name.String, cross.state.String}
		}
		return err
	})
}

const portsVLANQuery = `SELECT pv.id, pv.vlan_id, v.name, v.tag, v.private, v.infrastructure_id, ` + portsVLANUse + ` = 'peering',
	pv.ipv4_enabled, coalesce(a4.address,''), coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 4),''), coalesce(pv.ipv4_hostname,''), coalesce(pv.ipv4_md5_enc,'') <> '', pv.ipv4_max_prefixes, pv.ipv4_ping, pv.ipv4_monitor_bgp,
	pv.ipv6_enabled, coalesce(a6.address,''), coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 6),''), coalesce(pv.ipv6_hostname,''), coalesce(pv.ipv6_md5_enc,'') <> '', pv.ipv6_max_prefixes, pv.ipv6_ping, pv.ipv6_monitor_bgp,
	pv.rs_client, pv.irr_filter, pv.allow_more_specifics, pv.as112_client, pv.multicast, pv.busy_host, coalesce(pv.notes,'')
	FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id LEFT JOIN ip_addresses a4 ON a4.id = pv.ipv4_id LEFT JOIN ip_addresses a6 ON a6.id = pv.ipv6_id `

func portsVLANs(ctx context.Context, q portsQuerier, port int64) ([]PortVLAN, error) {
	rs, err := q.QueryContext(ctx, portsVLANQuery+`WHERE pv.port_id = ? ORDER BY v.tag, pv.id`, port)
	out, err := collect(rs, err, func(rs *sql.Rows, v *PortVLAN) error {
		return rs.Scan(&v.ID, &v.VLANID, &v.VLAN, &v.Tag, &v.Private, &v.infrastructure, &v.open,
			&v.IPv4.Enabled, &v.IPv4.Address, &v.IPv4.Subnet, &v.IPv4.Hostname, &v.IPv4.HasMD5, &v.IPv4.MaxPrefixes, &v.IPv4.Ping, &v.IPv4.MonitorBGP,
			&v.IPv6.Enabled, &v.IPv6.Address, &v.IPv6.Subnet, &v.IPv6.Hostname, &v.IPv6.HasMD5, &v.IPv6.MaxPrefixes, &v.IPv6.Ping, &v.IPv6.MonitorBGP,
			&v.RSClient, &v.IRRFilter, &v.AllowMoreSpecifics, &v.AS112Client, &v.Multicast, &v.BusyHost, &v.Notes)
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		v := &out[i]
		rs, err := q.QueryContext(ctx, `SELECT pm.id, pm.mac, `+portsVendor("pm.mac")+`, EXISTS (SELECT 1 FROM learned_macs lm WHERE lm.port_id = ?2 AND lm.vlan_id = pm.vlan_id AND lm.mac = pm.mac) FROM port_macs pm WHERE pm.port_vlan_id = ?1 ORDER BY pm.id`, v.ID, port)
		if v.MACs, err = collect(rs, err, func(rs *sql.Rows, m *PortMAC) error { return rs.Scan(&m.ID, &m.MAC, &m.Vendor, &m.Seen) }); err != nil {
			return nil, err
		}
		// With two attachments in one VLAN a learned address cannot be told apart,
		// so it counts as configured when either of them holds it.
		rs, err = q.QueryContext(ctx, `SELECT lm.mac, `+portsVendor("lm.mac")+`, lm.first_seen, lm.last_seen, EXISTS (SELECT 1 FROM port_macs pm JOIN port_vlans pv ON pv.id = pm.port_vlan_id WHERE pv.port_id = lm.port_id AND pm.vlan_id = lm.vlan_id AND pm.mac = lm.mac)
			FROM learned_macs lm WHERE lm.port_id = ? AND lm.vlan_id = ? ORDER BY lm.last_seen DESC, lm.mac LIMIT 50`, port, v.VLANID)
		if v.Learned, err = collect(rs, err, func(rs *sql.Rows, m *LearnedMAC) error {
			return rs.Scan(&m.MAC, &m.Vendor, &m.FirstSeen, &m.LastSeen, &m.Configured)
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// portsLoad reads a port as an operator sees it.
func portsLoad(ctx context.Context, q portsQuerier, id int64) (Port, error) {
	p := Port{ID: id}
	var bundle sql.NullInt64
	var bundleName sql.NullString
	var gone bool
	err := q.QueryRowContext(ctx, `SELECT p.member_id, m.display_name, m.short_name, m.asn, coalesce(p.description,''), p.tagged, p.mtu, p.lag, coalesce(p.name,''), p.lag_number, p.lacp_fast, p.created_at, b.id, b.description,
		m.left_on < `+settings.Today+`, m.reseller_id, p.version
		FROM ports p JOIN members m ON m.id = p.member_id LEFT JOIN core_bundles b ON b.id = (SELECT c.bundle_id FROM core_links c JOIN port_links l ON l.id IN (c.link_a_id, c.link_b_id) WHERE l.port_id = p.id LIMIT 1) WHERE p.id = ?1`, id).
		Scan(&p.MemberID, &p.Member, &p.MemberShort, &p.ASN, &p.Description, &p.Tagged, &p.MTU, &p.LAG, &p.LAGName, &p.LAGNumber, &p.LACPFast, &p.CreatedAt, &bundle, &bundleName, &portsBool{&gone}, &p.resellerID, &p.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return p, httpx.NotFound("Port")
	}
	if err != nil {
		return p, err
	}
	if bundle.Valid {
		p.CoreBundle = &Blocker{Kind: "core_bundle", ID: bundle.Int64, Label: bundleName.String}
	}
	if p.Links, err = portsLinks(ctx, q, id); err != nil {
		return p, err
	}
	if p.VLANs, err = portsVLANs(ctx, q, id); err != nil {
		return p, err
	}
	routers, err := portRouters(ctx, q, p.MemberID, id)
	if err != nil {
		return p, err
	}
	for i := range p.VLANs {
		p.VLANs[i].Routers = portRoutersOf(routers, p.VLANs[i].ID)
	}
	if p.Sflow, err = portsSflow(ctx, q, `WHERE t.port_id = ?`, id); err != nil {
		return p, err
	}
	p.State, p.Resold = portsState(p.Links), p.resellerID != nil
	for _, l := range p.Links {
		if l.SpeedMbps != nil {
			p.SpeedMbps += *l.SpeedMbps
		}
	}
	if p.NextState, err = portsNext(ctx, q, &p); err != nil {
		return p, err
	}
	set, err := portsSettings(ctx, q)
	if err != nil {
		return p, err
	}
	p.EditMACs, p.MinMACs, p.MaxMACs = p.CoreBundle == nil, set.MinMACs, set.MaxMACs
	p.Warnings, err = portsWarnings(ctx, q, &p, gone)
	return p, err
}

// portsBool reads NULL as false.
type portsBool struct{ into *bool }

func (n *portsBool) Scan(v any) error {
	var b sql.NullBool
	err := b.Scan(v)
	*n.into = b.Bool
	return err
}

// portsNext is the usual next step in the life of a port, or "" when there is
// none. Other changes stay possible and ask for a reason.
func portsNext(ctx context.Context, q portsQuerier, p *Port) (string, error) {
	switch p.State {
	case portsQuarantine:
		return portsConnected, nil
	case portsDisabled:
		return p.Links[0].PreviousState, nil
	case portsIdle:
		return portsAwaiting, nil
	case portsAwaiting:
		// Without a quarantine collector there is nothing to test against.
		var n int
		err := q.QueryRowContext(ctx, `SELECT count(*) FROM routers r JOIN port_vlans pv ON pv.vlan_id = r.vlan_id WHERE pv.port_id = ? AND r.quarantine = 1`, p.ID).Scan(&n)
		if n > 0 {
			return portsQuarantine, err
		}
		return portsConnected, err
	}
	return "", nil
}

func portsWarnings(ctx context.Context, q portsQuerier, p *Port, gone bool) ([]PortWarning, error) {
	out := []PortWarning{}
	add := func(when bool, code string, params ...string) {
		if when {
			out = append(out, portsWarn(code, params...))
		}
	}
	add(gone, "member_left")
	switches, speeds := map[int64]bool{}, map[int64]bool{}
	testing := false
	for _, l := range p.Links {
		testing = testing || l.State == portsQuarantine
		add((l.State == portsConnected || l.State == portsQuarantine) && l.Up != nil && !*l.Up, "link_down", "port", l.Switch+" "+l.Name)
		if l.SwitchID != nil {
			switches[*l.SwitchID] = true
		}
		if l.SpeedMbps != nil {
			speeds[*l.SpeedMbps] = true
			live := l.State == portsConnected || l.State == portsQuarantine
			add(live && l.Up != nil && *l.Up && l.DetectedMbps != nil && *l.DetectedMbps != *l.SpeedMbps, "speed_differs", "port", l.Switch+" "+l.Name)
		}
		add(l.SwitchPortID == nil, "link_without_port")
	}
	add(len(p.Links) == 0, "no_links")
	add(len(p.Links) > 1 && !p.LAG, "lag_off")
	add(len(switches) > 1, "many_switches")
	add(len(speeds) > 1, "mixed_speeds")
	add(p.LAG && p.LAGName == "" && len(p.Links) > 0, "no_lag_name")
	if p.CoreBundle != nil {
		return out, nil
	}
	add(len(p.VLANs) == 0, "no_vlans")
	add(len(p.VLANs) > 1 && !p.Tagged, "untagged_many_vlans")
	seen := map[int64]bool{}
	for _, v := range p.VLANs {
		add(seen[v.VLANID], "vlan_twice", "vlan", v.VLAN)
		seen[v.VLANID] = true
		// The state alone keeps a port off the route servers and nothing else.
		tested := slices.ContainsFunc(v.Routers, func(x PortRouter) bool { return x.Quarantine })
		add(testing && v.open && !tested, "not_isolated", "vlan", v.VLAN)
		add(v.RSClient && !v.IRRFilter, "not_filtered", "vlan", v.VLAN)
		for i, f := range []*PortAddress{&v.IPv4, &v.IPv6} {
			family := 4 + 2*i
			addr, err := netip.ParseAddr(f.Address)
			if err != nil {
				continue
			}
			if f.Subnet == "" {
				add(true, "no_subnet", "vlan", v.VLAN, "address", f.Address)
			} else if sub, err := netip.ParsePrefix(f.Subnet); err == nil {
				add(!sub.Contains(addr) || ipam.Edge(sub, addr), "outside_subnet", "address", f.Address, "subnet", f.Subnet)
			}
			var other sql.NullString
			if err := q.QueryRowContext(ctx, `SELECT group_concat(v.name, ', ') FROM ip_addresses a JOIN vlans v ON v.id = a.vlan_id JOIN port_vlans pv ON a.id IN (pv.ipv4_id, pv.ipv6_id) WHERE a.sort_key = ? AND a.vlan_id <> ?`, ipam.Key(addr), v.VLANID).Scan(&other); err != nil {
				return nil, err
			}
			add(other.Valid, "address_elsewhere", "address", f.Address, "vlan", other.String)
			var long bool
			if err := q.QueryRowContext(ctx, fmt.Sprintf(`SELECT %s FROM port_vlans WHERE id = ?`, portsKeyTooLong(fmt.Sprintf("ipv%d_md5_enc", family))), v.ID).Scan(&long); err != nil {
				return nil, err
			}
			add(long, "md5_too_long", "vlan", v.VLAN, "family", strconv.Itoa(family))
			if v.RSClient && v.IRRFilter && f.Enabled {
				var n int
				if err := q.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM irr_prefixes WHERE member_id = ? AND family = ? LIMIT 1)`, p.MemberID, family).Scan(&n); err != nil {
					return nil, err
				}
				add(n == 0, "no_irr", "family", strconv.Itoa(family))
			}
		}
	}
	return out, nil
}

// portsHide removes what only operators may read, and settles what the reader
// may do with MAC addresses.
func portsHide(p *Port, who *identity.Principal, set PortSettings) {
	if who.Role == identity.Operator {
		return
	}
	p.EditMACs = p.EditMACs && set.memberMACs(who.Role)
	p.Warnings = []PortWarning{}
	for i := range p.Links {
		p.Links[i].Notes, p.Links[i].FanoutFor = "", nil
	}
	for i := range p.VLANs {
		p.VLANs[i].Notes = ""
	}
}

func (a *API) portsGet(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if _, err := portsOwn(ctx, a.DB, id); err != nil {
		return err
	}
	p, err := portsLoad(ctx, a.DB, id)
	if err != nil {
		return err
	}
	set, err := portsSettings(ctx, a.DB)
	if err != nil {
		return err
	}
	portsHide(&p, identity.From(ctx), set)
	return httpx.JSON(w, 200, p)
}

// PortRow is one line of the port list.
type PortRow struct {
	ID        int64    `json:"id"`
	MemberID  int64    `json:"memberId"`
	Member    string   `json:"member"`
	ASN       *int64   `json:"asn"`
	State     string   `json:"state"`
	Connected int      `json:"connected"` // links in service, for a mixed port
	Down      int      `json:"down"`      // links in use that the switch reports as down
	SpeedMbps int64    `json:"speedMbps"`
	Limited   bool     `json:"limited"`
	LAG       string   `json:"lag"`
	Links     []string `json:"links"`    // "switch port"
	SwitchID  int64    `json:"switchId"` // of the first link, 0 without one
	Facility  []string `json:"facilities"`
	VLANs     []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
		Tag  int    `json:"tag"`
		IPv4 string `json:"ipv4"`
		IPv6 string `json:"ipv6"`
		RS   int    `json:"rs"`
		IRR  int    `json:"irr"` // the route servers check its routes
	} `json:"vlans"`
	MACs int `json:"macs"`
}

var portsSort = map[string]string{
	"member": "m.display_name COLLATE NOCASE", "created": "p.created_at",
	"speed": "(SELECT coalesce(sum(l.speed_mbps),0) FROM port_links l WHERE l.port_id = p.id)",
	"port":  "(SELECT min(s.name || printf('%08d', coalesce(sp.if_index, sp.id))) FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = p.id)",
}

// portsUnfiltered finds ports p whose routes the route servers take without a
// look at the registries.
const portsUnfiltered = `EXISTS (SELECT 1 FROM port_vlans pv WHERE pv.port_id = p.id AND pv.rs_client = 1 AND pv.irr_filter = 0 AND pv.ipv4_enabled + pv.ipv6_enabled > 0)`

// portsList serves operators and members. A member is always limited to its own
// ports, whatever it asks for.
func (a *API) portsList(w http.ResponseWriter, r *http.Request) error {
	ctx, v := r.Context(), r.URL.Query()
	who := identity.From(ctx)
	list := parseList(r, portsSort, "member")
	var where []string
	var args []any
	cond := func(sql string, value ...any) { where = append(where, sql); args = append(args, value...) }

	isCore := `EXISTS (SELECT 1 FROM port_links l JOIN core_links c ON l.id IN (c.link_a_id, c.link_b_id) WHERE l.port_id = p.id)`
	switch v.Get("view") {
	case "core":
		cond(isCore)
	case "incomplete":
		cond(`NOT ` + isCore + ` AND (NOT EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.switch_port_id IS NOT NULL) OR NOT EXISTS (SELECT 1 FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id WHERE pv.port_id = p.id AND (v.private = 1 OR pv.ipv4_enabled = 1 OR pv.ipv6_enabled = 1)))`)
	case "members": // as the page of figures counts them
		cond(`NOT ` + isCore + ` AND ` + figuresMember)
	case "down":
		cond(`EXISTS (SELECT 1 FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id WHERE l.port_id = p.id AND ` + portsDown + `)`)
	case "unfiltered":
		cond(portsUnfiltered)
	case "orphaned":
		cond(`(m.kind = 'associate' OR m.status <> 'normal' OR m.left_on < ` + settings.Today + `)`)
	default:
		cond(`NOT ` + isCore)
	}
	if who.Role != identity.Operator {
		cond(`p.member_id = ?`, who.MemberID)
	} else if id := portsInt(r, "member"); id > 0 {
		cond(`p.member_id = ?`, id)
	}
	// All of these are about the same link: what is in service at one place and
	// waits at another is not in service at both.
	link, of := ``, []any{}
	if s := v.Get("state"); s != "" {
		link, of = link+` AND l.state = ?`, append(of, s)
	}
	for name, column := range map[string]string{"switch": `sp.switch_id`, "facility": `k.facility_id`, "infrastructure": `s.infrastructure_id`, "speed": `coalesce(l.speed_mbps, sp.speed_mbps, 0)`} {
		if id := portsInt(r, name); id > 0 {
			link, of = link+` AND `+column+` = ?`, append(of, id)
		}
	}
	if link != "" {
		cond(`EXISTS (SELECT 1 FROM port_links l LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id LEFT JOIN racks k ON k.id = s.rack_id WHERE l.port_id = p.id`+link+`)`, of...)
	}
	if id := portsInt(r, "vlan"); id > 0 {
		cond(`p.id IN (SELECT port_id FROM port_vlans WHERE vlan_id = ?)`, id)
	}
	if text := strings.TrimSpace(v.Get("q")); text != "" {
		if ip, err := netip.ParseAddr(text); err == nil {
			cond(`EXISTS (SELECT 1 FROM port_vlans pv JOIN ip_addresses a ON a.id IN (pv.ipv4_id, pv.ipv6_id) WHERE pv.port_id = p.id AND a.sort_key = ?)`, ipam.Key(ip))
		} else if mac := portsHex(text); len(mac) == 12 || (len(mac) >= 6 && strings.ContainsAny(text, ":.-")) {
			cond(`(EXISTS (SELECT 1 FROM port_macs pm JOIN port_vlans pv ON pv.id = pm.port_vlan_id WHERE pv.port_id = p.id AND pm.mac LIKE ?) OR EXISTS (SELECT 1 FROM learned_macs lm WHERE lm.port_id = p.id AND lm.mac LIKE ?))`, mac+"%", mac+"%")
		} else {
			asn := strings.TrimSpace(strings.TrimPrefix(strings.ToUpper(text), "AS"))
			cond(`(m.display_name LIKE ? ESCAPE '\' OR m.name LIKE ? ESCAPE '\' OR m.short_name LIKE ? ESCAPE '\' OR p.description LIKE ? ESCAPE '\' OR cast(m.asn AS TEXT) = ? OR
				EXISTS (SELECT 1 FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = p.id AND (s.name || ' ' || sp.name LIKE ? ESCAPE '\' OR s.name || ' ' || coalesce(sp.if_name,'') LIKE ? ESCAPE '\')) OR
				EXISTS (SELECT 1 FROM port_vlans pv JOIN ip_addresses a ON a.id IN (pv.ipv4_id, pv.ipv6_id) WHERE pv.port_id = p.id AND a.address LIKE ? ESCAPE '\'))`,
				list.Search, list.Search, list.Search, list.Search, asn, list.Search, list.Search, list.Search)
		}
	}
	from := ` FROM ports p JOIN members m ON m.id = p.member_id WHERE ` + strings.Join(where, " AND ")
	page := Page[PortRow]{}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*)`+from, args...).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT p.id, p.member_id, m.display_name, m.asn, CASE WHEN p.lag = 1 THEN coalesce(p.name,'') || coalesce(p.lag_number,'') ELSE '' END,
		(SELECT json_group_array(json_object('state', l.state, 'down', coalesce(`+portsDown+`, 0), 'speed', l.speed_mbps, 'limit', l.rate_limit_mbps, 'name', s.name || ' ' || coalesce(nullif(sp.if_name,''), sp.name), 'switch', coalesce(s.id, 0), 'facility', f.name) ORDER BY l.id)
			FROM port_links l LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id LEFT JOIN racks k ON k.id = s.rack_id LEFT JOIN facilities f ON f.id = k.facility_id WHERE l.port_id = p.id),
		(SELECT json_group_array(json_object('id', v.id, 'name', v.name, 'tag', v.tag, 'ipv4', CASE WHEN pv.ipv4_enabled THEN a4.address ELSE '' END, 'ipv6', CASE WHEN pv.ipv6_enabled THEN a6.address ELSE '' END, 'rs', pv.rs_client, 'irr', pv.irr_filter) ORDER BY v.tag, pv.id)
			FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id LEFT JOIN ip_addresses a4 ON a4.id = pv.ipv4_id LEFT JOIN ip_addresses a6 ON a6.id = pv.ipv6_id WHERE pv.port_id = p.id),
		(SELECT count(DISTINCT pm.mac) FROM port_macs pm JOIN port_vlans pv ON pv.id = pm.port_vlan_id WHERE pv.port_id = p.id)`+from+` ORDER BY `+list.Order+`, p.id LIMIT ? OFFSET ?`, append(args, list.Limit, list.Offset)...)
	page.Items, err = collect(rs, err, func(rs *sql.Rows, p *PortRow) error {
		var links, vlans string
		if err := rs.Scan(&p.ID, &p.MemberID, &p.Member, &p.ASN, &p.LAG, &links, &vlans, &p.MACs); err != nil {
			return err
		}
		var raw []struct {
			State, Name, Facility string
			Speed, Limit, Switch  int64
			Down                  int
		}
		if err := errors.Join(json.Unmarshal([]byte(links), &raw), json.Unmarshal([]byte(vlans), &p.VLANs)); err != nil {
			return err
		}
		p.Links, p.Facility = []string{}, []string{}
		facilities := map[string]bool{"": true}
		var states []PortLink
		for _, l := range raw {
			states = append(states, PortLink{State: l.State})
			p.SpeedMbps += l.Speed
			p.Limited = p.Limited || l.Limit > 0
			p.Down += l.Down
			if l.State == portsConnected {
				p.Connected++
			}
			if l.Name != "" {
				p.Links = append(p.Links, l.Name)
			}
			if p.SwitchID == 0 {
				p.SwitchID = l.Switch
			}
			if !facilities[l.Facility] {
				facilities[l.Facility] = true
				p.Facility = append(p.Facility, l.Facility)
			}
		}
		p.State = portsState(states)
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, page)
}

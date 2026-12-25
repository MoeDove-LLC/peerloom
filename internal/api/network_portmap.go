package api

import (
	"database/sql"
	"net/http"
	"strings"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/settings"
	"peerloom/internal/snmp"
)

// networkConnection is one VLAN on one port of a member. Members see their own
// rows in full. Of others they see only what the member export publishes, and
// only while the "membersSeePorts" network setting is on.
type networkConnection struct {
	ID             int64    `json:"id"`
	MemberID       int64    `json:"memberId"`
	Member         string   `json:"member"`
	MemberShort    string   `json:"memberShort"`
	PortID         int64    `json:"portId"` // own ports, or all for operators
	ASN            *int64   `json:"asn"`
	Infrastructure string   `json:"infrastructure"`
	Facility       string   `json:"facility"`
	SwitchID       int64    `json:"switchId"`
	Switch         string   `json:"switch"`
	SwitchPorts    []string `json:"switchPorts"` // own ports, or all for operators
	SpeedMbps      int64    `json:"speedMbps"`   // sum over the links
	RateLimitMbps  *int64   `json:"rateLimitMbps"`
	State          string   `json:"state"`
	VLANID         int64    `json:"vlanId"`
	VLAN           string   `json:"vlan"`
	RouteServer    bool     `json:"routeServer"`
	IPv4           string   `json:"ipv4"`
	IPv6           string   `json:"ipv6"`
}

// A limit is reported only when every link has one: a bundle with one
// unlimited link is not limited to the sum of the others.
const networkMapFrom = `SELECT t.id, m.id, m.display_name, m.short_name, o.id, m.asn, i.name, f.name, s.id, s.name, k.names, k.speed, k.rate, k.state, v.id, v.name || ' (VLAN ' || v.tag || ')', t.rs_client,
	CASE WHEN t.ipv4_enabled = 1 THEN coalesce(a4.address,'') ELSE '' END, CASE WHEN t.ipv6_enabled = 1 THEN coalesce(a6.address,'') ELSE '' END` + networkMapTables

const networkMapTables = ` FROM port_vlans t JOIN ports o ON o.id = t.port_id JOIN members m ON m.id = o.member_id JOIN vlans v ON v.id = t.vlan_id JOIN infrastructures i ON i.id = v.infrastructure_id
	JOIN (SELECT l.port_id, min(p.switch_id) AS switch_id, group_concat(coalesce(p.if_name, p.name), char(10) ORDER BY coalesce(p.if_name, p.name) COLLATE network_natural) AS names, coalesce(sum(coalesce(l.speed_mbps, p.speed_mbps)), 0) AS speed,
		CASE WHEN count(l.rate_limit_mbps) = count(*) THEN sum(l.rate_limit_mbps) END AS rate, CASE WHEN count(DISTINCT l.state) = 1 THEN min(l.state) ELSE 'mixed' END AS state, max(l.state = 'connected') AS connected
		FROM port_links l JOIN switch_ports p ON p.id = l.switch_port_id GROUP BY l.port_id) k ON k.port_id = o.id
	JOIN switches s ON s.id = k.switch_id JOIN racks r ON r.id = s.rack_id JOIN facilities f ON f.id = r.facility_id
	LEFT JOIN ip_addresses a4 ON a4.id = t.ipv4_id LEFT JOIN ip_addresses a6 ON a6.id = t.ipv6_id`

// networkMapVisible returns the condition for rows the principal may see, and
// whether that leaves out everybody else. ?1 is the search text.
func (a *API) networkMapVisible(r *http.Request, search string) (string, []any, bool, error) {
	me := identity.From(r.Context())
	args := []any{search, platformStamp(time.Now())}
	where := `(m.display_name LIKE ?1 ESCAPE '\' OR s.name LIKE ?1 ESCAPE '\' OR 'AS' || m.asn LIKE ?1 ESCAPE '\' OR a4.address LIKE ?1 ESCAPE '\' OR a6.address LIKE ?1 ESCAPE '\')
		AND s.active = 1 AND m.kind <> 'internal' AND m.status <> 'suspended' AND (m.joined_on IS NULL OR m.joined_on <= ` + settings.DayAt(`?2`) + `) AND (m.left_on IS NULL OR m.left_on >= ` + settings.DayAt(`?2`) + `)`
	if me.Role == identity.Operator {
		return where, args, false, nil
	}
	cfg, err := snmp.LoadConfig(r.Context(), a.DB)
	if err != nil {
		return "", nil, false, err
	}
	args = append(args, me.MemberID)
	if cfg.MembersSeePorts != nil && !*cfg.MembersSeePorts {
		return where + ` AND v.private = 0 AND m.id = ?3`, args, true, nil
	}
	return where + ` AND v.private = 0 AND (m.id = ?3 OR (k.connected = 1 AND v.export_ixf = 1 AND i.hide_from_ixf = 0))`, args, false, nil
}

// networkPortMapOptions lists the filter values that occur in visible rows.
func (a *API) networkPortMapOptions(w http.ResponseWriter, r *http.Request) error {
	where, args, _, err := a.networkMapVisible(r, "%")
	if err != nil {
		return err
	}
	type option struct {
		ID    int64  `json:"id"`
		Label string `json:"label"`
	}
	out := map[string][]option{}
	for name, columns := range map[string]string{
		"infrastructures": "i.id, i.name", "facilities": "f.id, f.name", "switches": "s.id, s.name", "vlans": "v.id, v.name || ' (VLAN ' || v.tag || ')'", "speeds": "k.speed, ''",
	} {
		order := "2 COLLATE network_natural"
		if name == "speeds" {
			order = "1"
		}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT DISTINCT `+columns+networkMapTables+` WHERE `+where+` ORDER BY `+order, args...)
		if out[name], err = collect(rs, err, func(rs *sql.Rows, o *option) error { return rs.Scan(&o.ID, &o.Label) }); err != nil {
			return err
		}
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) networkPortMap(w http.ResponseWriter, r *http.Request) error {
	me := identity.From(r.Context())
	q := parseList(r, map[string]string{"member": "m.display_name COLLATE NOCASE", "switch": "s.name COLLATE network_natural, k.names COLLATE network_natural", "speed": "k.speed"}, "member")
	where, args, ownOnly, err := a.networkMapVisible(r, q.Search)
	if err != nil {
		return err
	}
	where, args = networkWhere(r, where, args, map[string]string{
		"infrastructure": "i.id = ?", "facility": "f.id = ?", "switch": "s.id = ?", "vlan": "v.id = ?", "speed": "k.speed = ?", "member": "m.id = ?",
	})
	v := r.URL.Query()
	if v.Get("rs") != "" {
		where += " AND t.rs_client = 1"
	}
	if v.Get("ipv6") != "" {
		where += " AND t.ipv6_enabled = 1"
	}
	if v.Get("vlan") == "" {
		where += " AND v.private = 0" // operators see a private VLAN by choosing it
	}
	page, err := networkList(r.Context(), a.DB, networkMapFrom, where, q.Order, args, q.Limit, q.Offset, func(rs *sql.Rows, c *networkConnection) error {
		var names string
		if err := rs.Scan(&c.ID, &c.MemberID, &c.Member, &c.MemberShort, &c.PortID, &c.ASN, &c.Infrastructure, &c.Facility, &c.SwitchID, &c.Switch, &names, &c.SpeedMbps, &c.RateLimitMbps, &c.State, &c.VLANID, &c.VLAN, &c.RouteServer, &c.IPv4, &c.IPv6); err != nil {
			return err
		}
		c.SwitchPorts = strings.Split(names, "\n")
		if !me.CanSee(c.MemberID) {
			c.PortID, c.SwitchPorts, c.RateLimitMbps, c.State = 0, []string{}, nil, ""
		}
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, struct {
		Page[networkConnection]
		OwnOnly bool `json:"ownOnly"` // the exchange shows members no others
	}{page, ownOnly})
}

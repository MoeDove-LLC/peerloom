package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/ipam"
	"peerloom/internal/settings"
)

// portsUnicast returns the canonical form of an address something can be sent to.
func portsUnicast(text string) (string, error) {
	a, err := netip.ParseAddr(strings.TrimSpace(text))
	if err != nil {
		return "", err
	}
	a = a.Unmap()
	if a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return "", errors.New("not a unicast address")
	}
	return a.String(), nil
}

type portsMemberOption struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Short      string `json:"short"`
	ASN        *int64 `json:"asn"`
	Internal   bool   `json:"internal"`
	Resold     bool   `json:"resold"`
	Prefixes4  *int   `json:"maxPrefixes4"`
	Prefixes6  *int   `json:"maxPrefixes6"`
	Ports      int    `json:"ports"`
	HasIRRData bool   `json:"hasIrr"`
}

type portsSwitchOption struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Facility         string `json:"facility"`
	FacilityID       int64  `json:"facilityId"`
	InfrastructureID int64  `json:"infrastructureId"`
	Active           bool   `json:"active"`
	Free             int    `json:"free"`
	LAGPrefix        string `json:"lagPrefix"`
}

type portsVLANOption struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Tag              int    `json:"tag"`
	InfrastructureID int64  `json:"infrastructureId"`
	Private          bool   `json:"private"`
	IPv4             string `json:"ipv4"`
	IPv6             string `json:"ipv6"`
	RouteServer      bool   `json:"routeServer"`
	Quarantine       bool   `json:"quarantine"`
	AS112            bool   `json:"as112"`
}

// portsOptions holds everything the forms choose from.
func (a *API) portsOptions(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var out struct {
		Members         []portsMemberOption `json:"members"`
		Switches        []portsSwitchOption `json:"switches"`
		VLANs           []portsVLANOption   `json:"vlans"`
		Infrastructures []Blocker           `json:"infrastructures"`
		Settings        PortSettings        `json:"settings"`
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT m.id, m.display_name, m.short_name, m.asn, m.kind = 'internal', m.reseller_id IS NOT NULL, m.max_prefixes_v4, m.max_prefixes_v6, (SELECT count(*) FROM ports p WHERE p.member_id = m.id), EXISTS (SELECT 1 FROM irr_prefixes i WHERE i.member_id = m.id)
		FROM members m WHERE m.kind <> 'associate' AND (m.left_on IS NULL OR m.left_on >= `+settings.Today+`) ORDER BY m.display_name COLLATE NOCASE, m.id`)
	if out.Members, err = collect(rs, err, func(rs *sql.Rows, m *portsMemberOption) error {
		return rs.Scan(&m.ID, &m.Name, &m.Short, &m.ASN, &m.Internal, &m.Resold, &m.Prefixes4, &m.Prefixes6, &m.Ports, &m.HasIRRData)
	}); err != nil {
		return err
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT s.id, s.name, f.name, f.id, s.infrastructure_id, s.active, (SELECT count(*) FROM switch_ports sp WHERE sp.switch_id = s.id AND sp.active = 1 AND sp.role IN ('unset','peering','reseller') AND NOT EXISTS (SELECT 1 FROM port_links l WHERE l.switch_port_id = sp.id)), coalesce(v.lag_prefix,'')
		FROM switches s JOIN racks k ON k.id = s.rack_id JOIN facilities f ON f.id = k.facility_id JOIN vendors v ON v.id = s.vendor_id ORDER BY f.name COLLATE NOCASE, s.name COLLATE NOCASE`)
	if out.Switches, err = collect(rs, err, func(rs *sql.Rows, s *portsSwitchOption) error {
		return rs.Scan(&s.ID, &s.Name, &s.Facility, &s.FacilityID, &s.InfrastructureID, &s.Active, &s.Free, &s.LAGPrefix)
	}); err != nil {
		return err
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT v.id, v.name, v.tag, v.infrastructure_id, v.private, coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 4),''), coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 6),''),
		EXISTS (SELECT 1 FROM routers r WHERE r.vlan_id = v.id AND r.kind = 'server'), EXISTS (SELECT 1 FROM routers r WHERE r.vlan_id = v.id AND r.quarantine = 1), EXISTS (SELECT 1 FROM routers r WHERE r.vlan_id = v.id AND r.kind = 'as112') FROM vlans v ORDER BY v.private, v.name COLLATE NOCASE`)
	if out.VLANs, err = collect(rs, err, func(rs *sql.Rows, v *portsVLANOption) error {
		return rs.Scan(&v.ID, &v.Name, &v.Tag, &v.InfrastructureID, &v.Private, &v.IPv4, &v.IPv6, &v.RouteServer, &v.Quarantine, &v.AS112)
	}); err != nil {
		return err
	}
	rs, err = a.DB.QueryContext(ctx, `SELECT 'infrastructure', id, name FROM infrastructures ORDER BY is_primary DESC, name COLLATE NOCASE`)
	if out.Infrastructures, err = collect(rs, err, func(rs *sql.Rows, b *Blocker) error { return rs.Scan(&b.Kind, &b.ID, &b.Label) }); err != nil {
		return err
	}
	if out.Settings, err = portsSettings(ctx, a.DB); err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

type portsSwitchPortOption struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Alias      string `json:"alias"`
	Role       string `json:"role"`
	SpeedMbps  *int64 `json:"speedMbps"`
	Up         *bool  `json:"up"`
	Optic      string `json:"optic"`
	Holder     string `json:"holder"` // the member whose port is here
	PortID     *int64 `json:"portId"`
	State      string `json:"state"`
	Cross      string `json:"crossConnect"` // patch panel position behind the port
	CrossFor   string `json:"crossConnectFor"`
	CrossID    *int64 `json:"crossConnectId"`
	CrossState string `json:"crossConnectState"`
	Available  bool   `json:"available"`
}

// portsSwitchPorts lists the ports of one switch, taken ones included, and
// says which may be chosen for the given use.
func (a *API) portsSwitchPorts(w http.ResponseWriter, r *http.Request) error {
	allowed := map[string]string{"": "'unset','peering','reseller'", "core": "'unset','core'", "fanout": "'unset','fanout'"}[r.URL.Query().Get("use")]
	if allowed == "" {
		return portsField("use", "choice")
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT sp.id, coalesce(nullif(sp.if_name,''), sp.name), coalesce(sp.if_alias,''), sp.role, nullif(sp.speed_mbps,0), sp.oper_state = 1, coalesce(nullif(json_extract(sp.mau,'$.type'),'(empty)'),''), coalesce(m.display_name,''), l.port_id, coalesce(l.state,''),
		coalesce(pa.name || ' ' || `+portsCrossName+`,''), coalesce(pm.display_name,''), pp.id, coalesce(pp.state,''), l.id IS NULL AND sp.role IN (`+allowed+`)
		FROM switch_ports sp LEFT JOIN port_links l ON l.switch_port_id = sp.id LEFT JOIN ports p ON p.id = l.port_id LEFT JOIN members m ON m.id = p.member_id LEFT JOIN patch_ports pp ON pp.switch_port_id = sp.id LEFT JOIN patch_panels pa ON pa.id = pp.panel_id LEFT JOIN members pm ON pm.id = pp.member_id
		WHERE sp.switch_id = ? AND sp.active = 1 ORDER BY coalesce(sp.if_index, sp.id), sp.id`, portsInt(r, "switch"))
	out, err := collect(rs, err, func(rs *sql.Rows, p *portsSwitchPortOption) error {
		return rs.Scan(&p.ID, &p.Name, &p.Alias, &p.Role, &p.SpeedMbps, &p.Up, &p.Optic, &p.Holder, &p.PortID, &p.State, &p.Cross, &p.CrossFor, &p.CrossID, &p.CrossState, &p.Available)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// PortSuggestion is the next free address of each family on a VLAN.
type PortSuggestion struct {
	IPv4     string `json:"ipv4"`
	IPv6     string `json:"ipv6"`
	Matching bool   `json:"matching"` // both end in the same number
	Hostname string `json:"hostname"`
}

func portsSuggestion(ctx context.Context, q portsQuerier, vlan int64, member string) (out PortSuggestion, err error) {
	v, err := portsFindVLAN(ctx, q, vlan)
	if errors.Is(err, sql.ErrNoRows) {
		return out, httpx.NotFound("VLAN")
	}
	if err != nil {
		return out, err
	}
	if out.Hostname = portsLabelFor(member); out.Hostname != "" {
		set, err := portsSettings(ctx, q)
		if err != nil {
			return out, err
		}
		if set.HostnameDomain != "" {
			out.Hostname += "." + set.HostnameDomain
		}
	}
	// Every address of the VLAN with whether something holds it, in order.
	rs, err := q.QueryContext(ctx, `SELECT a.address, a.reserved_for IS NOT NULL OR EXISTS (SELECT 1 FROM port_vlans pv WHERE a.id IN (pv.ipv4_id, pv.ipv6_id)) OR EXISTS (SELECT 1 FROM routers r WHERE r.vlan_id = a.vlan_id AND r.peering_ip = a.address)
		FROM ip_addresses a WHERE a.vlan_id = ?1 UNION ALL SELECT peering_ip, 1 FROM routers WHERE vlan_id = ?1`, vlan)
	type row struct {
		text string
		used bool
	}
	rows, err := collect(rs, err, func(rs *sql.Rows, x *row) error { return rs.Scan(&x.text, &x.used) })
	if err != nil {
		return out, err
	}
	used, free := map[netip.Addr]bool{}, map[int][]netip.Addr{}
	for _, x := range rows {
		if a, err := netip.ParseAddr(x.text); err == nil {
			used[a] = used[a] || x.used
		}
	}
	for _, x := range rows {
		a, err := netip.ParseAddr(x.text)
		if err != nil || used[a] {
			continue
		}
		f := ipam.Family(a)
		if sub, ok := v.subnet[f]; ok && (!sub.Contains(a) || ipam.Edge(sub, a)) {
			continue
		}
		free[f] = append(free[f], a)
	}
	for f := range free {
		slices.SortFunc(free[f], netip.Addr.Compare)
	}
	if v4, v6 := v.subnet[4], v.subnet[6]; v4.IsValid() && v6.IsValid() {
		for _, a := range free[4] {
			if b, err := ipam.Mirror(v6, v4, a); err == nil && !used[b] {
				out.IPv4, out.IPv6, out.Matching = a.String(), b.String(), true
				return out, nil
			}
		}
	}
	if len(free[4]) > 0 {
		out.IPv4 = free[4][0].String()
	}
	if len(free[6]) > 0 {
		out.IPv6 = free[6][0].String()
	} else if v6 := v.subnet[6]; v6.IsValid() {
		// No IPv6 pool is stored; count up from the start of the subnet.
		for a, n := v6.Addr().Next(), 0; n < ipam.MaxBlock && v6.Contains(a); a, n = a.Next(), n+1 {
			if !used[a] {
				out.IPv6 = a.String()
				break
			}
		}
	}
	return out, nil
}

// portsLabelFor turns a short name into something a hostname may contain.
func portsLabelFor(name string) string {
	s := strings.Map(func(c rune) rune {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			return c
		case c == '-' || c == '_' || c == ' ' || c == '.':
			return '-'
		}
		return -1
	}, strings.ToLower(name))
	return strings.Trim(s, "-")
}

func (a *API) portsSuggest(w http.ResponseWriter, r *http.Request) error {
	var short sql.NullString
	if id := portsInt(r, "member"); id > 0 {
		if err := a.DB.QueryRowContext(r.Context(), `SELECT short_name FROM members WHERE id = ?`, id).Scan(&short); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	out, err := portsSuggestion(r.Context(), a.DB, portsInt(r, "vlan"), short.String)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

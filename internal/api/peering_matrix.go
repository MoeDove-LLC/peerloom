package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// PeeringMatrix answers "who exchanges routes with whom" for one VLAN and one
// address family. Sessions holds pairs of positions in Members, each pair
// once: with 300 members the page would not want objects.
type PeeringMatrix struct {
	VLANs    []peeringMatrixVLAN   `json:"vlans"`
	VLANID   int64                 `json:"vlanId"` // 0 when no VLAN takes part
	Family   int                   `json:"family"`
	Members  []PeeringMatrixMember `json:"members"`
	Sessions []int                 `json:"sessions"`
	Source   peeringSource         `json:"source"`
	Hidden   bool                  `json:"hidden"` // the caller's own member is left out by choice
}

type peeringMatrixVLAN struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Infrastructure string `json:"infrastructure"`
	Families       []int  `json:"families"`
}

type PeeringMatrixMember struct {
	ShortName       string `json:"shortName"`
	Name            string `json:"name"`
	ASN             int64  `json:"asn"`
	Policy          string `json:"policy"`
	RouteServer     bool   `json:"routeServer"`               // on a port in service
	RouteServerIdle bool   `json:"routeServerIdle,omitempty"` // only set up so far
	Own             bool   `json:"own,omitempty"`
	id              int64
}

// peeringMatrixOpen applies the visibility chosen in the settings.
func peeringMatrixOpen(p *identity.Principal, set peeringSettings) error {
	switch {
	case set.MatrixAccess == "public" || p != nil && p.Role.AtLeast(set.MatrixAccess):
		return nil
	case p == nil:
		return identity.ErrSignedOut
	}
	return peeringFail(403, "forbidden", "You do not have permission to do that", nil)
}

const peeringMatrixPresent = `m.kind NOT IN ('associate','internal') AND m.asn IS NOT NULL`

func (a *API) peeringLoadMatrix(r *http.Request) (m PeeringMatrix, vlan peeringMatrixVLAN, err error) {
	ctx, who := r.Context(), platformUser(r)
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return m, vlan, err
	}
	defer tx.Rollback()
	set, err := peeringLoadSettings(ctx, tx)
	if err != nil {
		return m, vlan, err
	}
	if err := peeringMatrixOpen(who, set); err != nil {
		return m, vlan, err
	}
	m = PeeringMatrix{VLANs: []peeringMatrixVLAN{}, Members: []PeeringMatrixMember{}, Sessions: []int{}}
	if m.Source, err = peeringLoadSource(ctx, tx, set); err != nil {
		return m, vlan, err
	}
	var own int64
	operator := false
	if who != nil {
		own, operator = who.MemberID, who.Role == identity.Operator
	}
	// A private VLAN concerns only those on it.
	rs, err := tx.QueryContext(ctx, `SELECT v.id, v.name, i.name FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id WHERE v.in_matrix = 1
		AND (v.private = 0 OR ?1 OR EXISTS (SELECT 1 FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE pv.vlan_id = v.id AND p.member_id = ?2)) ORDER BY i.is_primary DESC, i.name COLLATE NOCASE, v.name COLLATE network_natural, v.id`, operator, own)
	m.VLANs, err = collect(rs, err, func(rs *sql.Rows, v *peeringMatrixVLAN) error {
		v.Families = []int{}
		return rs.Scan(&v.ID, &v.Name, &v.Infrastructure)
	})
	if err != nil {
		return m, vlan, err
	}
	for i := range m.VLANs {
		v := &m.VLANs[i]
		var four, six bool
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(ipv4_enabled),0), coalesce(max(ipv6_enabled),0) FROM port_vlans WHERE vlan_id = ?`, v.ID).Scan(&four, &six); err != nil {
			return m, vlan, err
		}
		if four {
			v.Families = append(v.Families, 4)
		}
		if six {
			v.Families = append(v.Families, 6)
		}
	}
	q := r.URL.Query()
	at := max(slices.IndexFunc(m.VLANs, func(v peeringMatrixVLAN) bool { return len(v.Families) > 0 }), 0) // the first one in use
	if wanted := q.Get("vlan"); wanted != "" {
		id, _ := strconv.ParseInt(wanted, 10, 64)
		if at = slices.IndexFunc(m.VLANs, func(v peeringMatrixVLAN) bool { return v.ID == id }); at < 0 {
			return m, vlan, httpx.NotFound("VLAN")
		}
	}
	if len(m.VLANs) == 0 {
		return m, vlan, nil
	}
	vlan = m.VLANs[at]
	m.VLANID, m.Family = vlan.ID, 4
	if q.Get("proto") == "6" || q.Get("proto") != "4" && !slices.Contains(vlan.Families, 4) && len(vlan.Families) > 0 {
		m.Family = 6
	}
	err = m.fill(ctx, tx, set, own)
	return m, vlan, err
}

func (m *PeeringMatrix) fill(ctx context.Context, q peeringQuerier, set peeringSettings, own int64) error {
	on, id := "ipv4_enabled", "ipv4_id"
	if m.Family == 6 {
		on, id = "ipv6_enabled", "ipv6_id"
	}
	// A member with several ports uses the route servers when any of those in
	// service does.
	const works = `max(pv.rs_client AND EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = 'connected'))`
	rs, err := q.QueryContext(ctx, `SELECT m.id, m.short_name, m.display_name, m.asn, m.peering_policy, `+works+`, max(pv.rs_client) > `+works+`, m.id = ?2 FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id
		WHERE pv.vlan_id = ?1 AND pv.`+on+` = 1 AND m.in_matrix = 1 AND `+peeringMatrixPresent+` AND `+membersListed+` GROUP BY m.id ORDER BY m.asn, m.id`, m.VLANID, own)
	m.Members, err = collect(rs, err, func(rs *sql.Rows, x *PeeringMatrixMember) error {
		return rs.Scan(&x.id, &x.ShortName, &x.Name, &x.ASN, &x.Policy, &x.RouteServer, &x.RouteServerIdle, &x.Own)
	})
	if err != nil {
		return err
	}
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members m WHERE m.id = ? AND m.in_matrix = 0 AND `+peeringMatrixPresent+`)`, own).Scan(&m.Hidden); err != nil {
		return err
	}
	// Positions, not numbers: two members may share an ASN.
	place := map[int64]int{}
	for i, x := range m.Members {
		place[x.id] = i
	}
	type pair struct{ a, b int64 }
	rs, err = q.QueryContext(ctx, `SELECT DISTINCT min(pa.member_id, pb.member_id), max(pa.member_id, pb.member_id) FROM bgp_sessions s JOIN port_vlans a ON a.`+id+` = s.low_id AND a.`+on+` = 1 JOIN ports pa ON pa.id = a.port_id
		JOIN port_vlans b ON b.`+id+` = s.high_id AND b.`+on+` = 1 JOIN ports pb ON pb.id = b.port_id WHERE s.vlan_id = ? AND s.last_seen >= ? AND pa.member_id <> pb.member_id`, m.VLANID, peeringSince(set))
	pairs, err := collect(rs, err, func(rs *sql.Rows, x *pair) error { return rs.Scan(&x.a, &x.b) })
	if err != nil {
		return err
	}
	for _, x := range pairs {
		a, ok := place[x.a]
		b, also := place[x.b]
		if ok && also {
			m.Sessions = append(m.Sessions, min(a, b), max(a, b))
		}
	}
	return nil
}

func (a *API) peeringMatrix(w http.ResponseWriter, r *http.Request) error {
	m, _, err := a.peeringLoadMatrix(r)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, m)
}

// peeringMatrixCSV writes one line per pair that exchanges routes.
func (a *API) peeringMatrixCSV(w http.ResponseWriter, r *http.Request) error {
	m, vlan, err := a.peeringLoadMatrix(r)
	if err != nil {
		return err
	}
	direct := map[[2]int]bool{}
	for i := 0; i+1 < len(m.Sessions); i += 2 {
		direct[[2]int{m.Sessions[i], m.Sessions[i+1]}] = true
	}
	rows := [][]string{{"vlan", "protocol", "asn_a", "member_a", "asn_b", "member_b", "direct_session", "route_servers"}}
	protocol := "IPv" + strconv.Itoa(m.Family)
	for i, x := range m.Members {
		for j := i + 1; j < len(m.Members); j++ {
			y := m.Members[j]
			d, s := direct[[2]int{i, j}], x.RouteServer && y.RouteServer
			if d || s {
				rows = append(rows, []string{vlan.Name, protocol, strconv.FormatInt(x.ASN, 10), x.Name, strconv.FormatInt(y.ASN, 10), y.Name, strconv.FormatBool(d), strconv.FormatBool(s)})
			}
		}
	}
	return membersSendCSV(w, fmt.Sprintf("peering-matrix-%d-ipv%d.csv", m.VLANID, m.Family), rows)
}

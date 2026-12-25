package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/ipam"
)

// CoreBundle is a set of parallel links between two switches of the exchange.
type CoreBundle struct {
	ID          int64      `json:"id"`
	Kind        string     `json:"kind"` // ecmp, l2-lag or l3-lag
	Description string     `json:"description"`
	GraphTitle  string     `json:"graphTitle"`
	Enabled     bool       `json:"enabled"`
	BFD         bool       `json:"bfd"`
	STP         bool       `json:"stp"`
	Cost        *int64     `json:"cost"`
	Preference  *int64     `json:"preference"`
	Subnet      string     `json:"subnet"`
	MemberID    int64      `json:"memberId"`
	A           CoreSide   `json:"a"`
	B           CoreSide   `json:"b"`
	SpeedMbps   int64      `json:"speedMbps"` // of one link
	Duplex      string     `json:"duplex"`
	Autoneg     bool       `json:"autoneg"`
	Links       []CoreLink `json:"links"`
	Active      int        `json:"active"`  // links that are switched on
	Up          int        `json:"up"`      // and that both switches report as up
	Version     int64      `json:"version"` // of the bundle with its links, see fresh
}

type CoreSide struct {
	PortID    int64  `json:"portId"`
	SwitchID  int64  `json:"switchId"`
	Switch    string `json:"switch"`
	LAGName   string `json:"lagName"`
	LAGNumber *int   `json:"lagNumber"`
	MTU       *int   `json:"mtu"`
}

type CoreLink struct {
	ID       int64  `json:"id"`
	PortA    int64  `json:"portA"` // switch port ids
	PortB    int64  `json:"portB"`
	NameA    string `json:"nameA"`
	NameB    string `json:"nameB"`
	StateA   string `json:"stateA"`
	StateB   string `json:"stateB"`
	UpA      *bool  `json:"upA"`
	UpB      *bool  `json:"upB"`
	Enabled  bool   `json:"enabled"`
	BFD      bool   `json:"bfd"`
	Subnet   string `json:"subnet"`
	AddressA string `json:"addressA"`
	AddressB string `json:"addressB"`
}

type portsCoreLinkInput struct {
	ID      int64  `json:"id"` // when editing
	PortA   int64  `json:"portA"`
	PortB   int64  `json:"portB"`
	Enabled bool   `json:"enabled"`
	BFD     bool   `json:"bfd"`
	Subnet  string `json:"subnet"`
}

type portsCoreInput struct {
	Kind        string               `json:"kind"`
	MemberID    int64                `json:"memberId"` // default: the exchange itself
	Description string               `json:"description"`
	GraphTitle  string               `json:"graphTitle"`
	Enabled     bool                 `json:"enabled"`
	BFD         bool                 `json:"bfd"`
	STP         bool                 `json:"stp"`
	Cost        *int64               `json:"cost"`
	Preference  *int64               `json:"preference"`
	Subnet      string               `json:"subnet"`
	MTU         *int                 `json:"mtu"`
	Tagged      bool                 `json:"tagged"`
	LACPFast    bool                 `json:"lacpFast"`
	LAGNameA    string               `json:"lagNameA"` // default: what the vendor uses
	LAGNameB    string               `json:"lagNameB"`
	LAGNumberA  *int                 `json:"lagNumberA"` // default: the next free one
	LAGNumberB  *int                 `json:"lagNumberB"`
	SpeedMbps   int64                `json:"speedMbps"`
	Duplex      string               `json:"duplex"`
	Autoneg     *bool                `json:"autoneg"`
	Links       []portsCoreLinkInput `json:"links"`
	Version     int64                `json:"version"` // when editing, see fresh
}

func portsLoadCore(ctx context.Context, q portsQuerier, id int64) (b CoreBundle, err error) {
	b.ID = id
	err = q.QueryRowContext(ctx, `SELECT kind, description, graph_title, enabled, bfd, stp, cost, preference, coalesce(subnet,''), version FROM core_bundles WHERE id = ?`, id).
		Scan(&b.Kind, &b.Description, &b.GraphTitle, &b.Enabled, &b.BFD, &b.STP, &b.Cost, &b.Preference, &b.Subnet, &b.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return b, httpx.NotFound("Core link")
	}
	if err != nil {
		return b, err
	}
	rs, err := q.QueryContext(ctx, `SELECT c.id, coalesce(la.switch_port_id,0), coalesce(lb.switch_port_id,0), coalesce(nullif(sa.if_name,''),sa.name,''), coalesce(nullif(sb.if_name,''),sb.name,''), la.state, lb.state, sa.oper_state = 1, sb.oper_state = 1, c.enabled, c.bfd, coalesce(c.subnet,''),
		la.port_id, lb.port_id, coalesce(la.speed_mbps,0), la.duplex, la.autoneg FROM core_links c JOIN port_links la ON la.id = c.link_a_id JOIN port_links lb ON lb.id = c.link_b_id LEFT JOIN switch_ports sa ON sa.id = la.switch_port_id LEFT JOIN switch_ports sb ON sb.id = lb.switch_port_id WHERE c.bundle_id = ? ORDER BY c.id`, id)
	first := true
	b.Links, err = collect(rs, err, func(rs *sql.Rows, l *CoreLink) error {
		var upA, upB sql.NullBool
		var a, z, speed int64
		var duplex string
		var autoneg bool
		if err := rs.Scan(&l.ID, &l.PortA, &l.PortB, &l.NameA, &l.NameB, &l.StateA, &l.StateB, &upA, &upB, &l.Enabled, &l.BFD, &l.Subnet, &a, &z, &speed, &duplex, &autoneg); err != nil {
			return err
		}
		if upA.Valid {
			l.UpA = &upA.Bool
		}
		if upB.Valid {
			l.UpB = &upB.Bool
		}
		if first {
			b.A.PortID, b.B.PortID, b.SpeedMbps, b.Duplex, b.Autoneg, first = a, z, speed, duplex, autoneg, false
		}
		if p, err := netip.ParsePrefix(l.Subnet); err == nil {
			x, y := ipam.Ends(p)
			l.AddressA, l.AddressB = x.Addr().String(), y.Addr().String()
		}
		if l.Enabled {
			b.Active++
			if portsOr(l.UpA, false) && portsOr(l.UpB, false) {
				b.Up++
			}
		}
		return nil
	})
	if err != nil {
		return b, err
	}
	for _, s := range []*CoreSide{&b.A, &b.B} {
		if s.PortID == 0 {
			continue
		}
		if err := q.QueryRowContext(ctx, `SELECT p.member_id, coalesce(p.name,''), p.lag_number, p.mtu, coalesce(s.id,0), coalesce(s.name,'') FROM ports p LEFT JOIN port_links l ON l.port_id = p.id LEFT JOIN switch_ports sp ON sp.id = l.switch_port_id LEFT JOIN switches s ON s.id = sp.switch_id WHERE p.id = ? ORDER BY l.id LIMIT 1`, s.PortID).
			Scan(&b.MemberID, &s.LAGName, &s.LAGNumber, &s.MTU, &s.SwitchID, &s.Switch); err != nil {
			return b, err
		}
	}
	return b, nil
}

// portsCoreSubnet checks the point-to-point subnet of a link or a bundle.
func portsCoreSubnet(prob *portsProblems, field string, text *string, taken map[netip.Prefix]string) {
	prob.text(field, text, true, 64)
	if *text == "" {
		return
	}
	p, err := ipam.ParseBlock(*text)
	var host ipam.HostBits
	switch {
	case errors.As(err, &host):
		prob.add(field, "host_bits", Blocker{"subnet", 0, host.Want.String()})
	case err != nil || !p.Addr().Is4():
		prob.add(field, "prefix4")
	case p.Bits() != 30 && p.Bits() != 31:
		prob.add(field, "point_to_point")
	default:
		for other, name := range taken {
			if !other.Overlaps(p) {
				continue
			}
			if name == "" { // another link of the same form
				prob.add(field, "twice")
			} else {
				prob.add(field, "taken", Blocker{"core_bundle", 0, name})
			}
			return
		}
		*text, taken[p] = p.String(), ""
	}
}

// portsCoreSubnets lists the subnets of other core links.
func portsCoreSubnets(ctx context.Context, q portsQuerier, except int64) (map[netip.Prefix]string, error) {
	rs, err := q.QueryContext(ctx, `SELECT subnet, description FROM core_bundles WHERE id <> ?1 AND subnet <> '' UNION ALL SELECT c.subnet, b.description FROM core_links c JOIN core_bundles b ON b.id = c.bundle_id WHERE b.id <> ?1 AND c.subnet <> ''`, except)
	all, err := collect(rs, err, func(rs *sql.Rows, x *[2]string) error { return rs.Scan(&x[0], &x[1]) })
	out := map[netip.Prefix]string{}
	for _, x := range all {
		if p, err := netip.ParsePrefix(x[0]); err == nil {
			out[p.Masked()] = x[1]
		}
	}
	return out, err
}

func (in *portsCoreInput) validate(ctx context.Context, q portsQuerier, prob *portsProblems, id int64) error {
	prob.line("description", &in.Description, true, 255)
	prob.line("graphTitle", &in.GraphTitle, false, 255)
	if in.GraphTitle == "" {
		in.GraphTitle = in.Description
	}
	for field, v := range map[string]*int64{"cost": in.Cost, "preference": in.Preference} {
		if v != nil && (*v < 0 || *v > 4294967295) {
			prob.add(field, "range")
		}
	}
	prob.speed("speedMbps", in.SpeedMbps)
	if in.Duplex == "" {
		in.Duplex = "full"
	}
	if in.Duplex != "full" && in.Duplex != "half" {
		prob.add("duplex", "choice")
	}
	used, err := portsCoreSubnets(ctx, q, id)
	if err != nil {
		return err
	}
	// Settings that mean nothing for the kind are not stored.
	if in.Kind == "l3-lag" {
		portsCoreSubnet(prob, "subnet", &in.Subnet, used)
	} else {
		in.Subnet, in.BFD = "", false
	}
	in.STP = in.STP && in.Kind == "l2-lag"
	for i := range in.Links {
		if l := &in.Links[i]; in.Kind == "ecmp" {
			portsCoreSubnet(prob, fmt.Sprintf("links.%d.subnet", i), &l.Subnet, used)
		} else {
			l.Subnet, l.BFD = "", false
		}
	}
	return nil
}

// portsAddCoreLink joins one switch port on each side. a and b are the ports
// that own all links of their side.
func portsAddCoreLink(ctx context.Context, tx *sql.Tx, bundle, a, b int64, l *portsCoreLinkInput, speed int64, duplex string, autoneg bool) error {
	var ends [2]int64
	for i, side := range [][2]int64{{a, l.PortA}, {b, l.PortB}} {
		if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET role = 'core' WHERE id = ?`, side[1]); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO port_links (port_id, switch_port_id, state, speed_mbps, duplex, autoneg) VALUES (?,?,'connected',?,?,?) RETURNING id`, side[0], side[1], speed, duplex, autoneg).Scan(&ends[i]); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO core_links (bundle_id, link_a_id, link_b_id, enabled, bfd, subnet) VALUES (?,?,?,?,?,?)`, bundle, ends[0], ends[1], l.Enabled, l.BFD, portsNull(l.Subnet))
	return err
}

// portsCorePorts checks the switch ports of new links: free, and each side on
// one switch of its own. The switches of an existing bundle are passed in.
func portsCorePorts(ctx context.Context, tx *sql.Tx, prob *portsProblems, links []portsCoreLinkInput, switchA, switchB int64, at func(int) string) error {
	picked := map[int64]bool{}
	for i, l := range links {
		for side, id := range []int64{l.PortA, l.PortB} {
			field := at(i) + []string{"portA", "portB"}[side]
			sp, ok, err := portsEligible(ctx, tx, id, []string{"unset", "core"}, prob, field)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if picked[id] {
				prob.add(field, "twice")
			}
			picked[id] = true
			mine, other := &switchA, &switchB
			if side == 1 {
				mine, other = &switchB, &switchA
			}
			if *mine == 0 {
				*mine = sp.switchID
			}
			if *mine != sp.switchID {
				prob.add(field, "other_switch")
			} else if *other == sp.switchID {
				prob.add(field, "same_switch")
			}
		}
	}
	return nil
}

func (a *API) portsCoreRoutes(r chi.Router) {
	handle(r, "GET", "/core-bundles", func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		q := parseList(r, map[string]string{"description": "description COLLATE NOCASE", "kind": "kind, description COLLATE NOCASE"}, "description")
		const where = ` FROM core_bundles b WHERE description LIKE ?1 ESCAPE '\' OR EXISTS (SELECT 1 FROM core_links c JOIN port_links l ON l.id IN (c.link_a_id, c.link_b_id) JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE c.bundle_id = b.id AND s.name LIKE ?1 ESCAPE '\')`
		page := Page[CoreBundle]{Items: []CoreBundle{}}
		if err := a.DB.QueryRowContext(ctx, `SELECT count(*)`+where, q.Search).Scan(&page.Total); err != nil {
			return err
		}
		rs, err := a.DB.QueryContext(ctx, `SELECT id`+where+` ORDER BY `+q.Order+`, id LIMIT ?2 OFFSET ?3`, q.Search, q.Limit, q.Offset)
		ids, err := collect(rs, err, func(rs *sql.Rows, id *int64) error { return rs.Scan(id) })
		if err != nil {
			return err
		}
		for _, id := range ids {
			b, err := portsLoadCore(ctx, a.DB, id)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, b)
		}
		return httpx.JSON(w, 200, page)
	})
	handle(r, "GET", "/core-bundles/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		b, err := portsLoadCore(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, b)
	})
	handle(r, "POST", "/core-bundles", a.portsCreateCore)
	handle(r, "PUT", "/core-bundles/{id}", a.portsEditCore)
	handle(r, "DELETE", "/core-bundles/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		err = a.tx(ctx, func(tx *sql.Tx) error {
			b, err := portsLoadCore(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := portsFreeCorePorts(ctx, tx, b.Links); err != nil {
				return err
			}
			ports, err := portsOfCore(ctx, tx, id)
			if err != nil {
				return err
			}
			// Links first: they still point at the links of both ports.
			if _, err := tx.ExecContext(ctx, `DELETE FROM core_bundles WHERE id = ?`, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM ports WHERE id IN (SELECT value FROM json_each(?))`, ports); err != nil {
				return err
			}
			return audit(ctx, tx, "delete", "core_bundle", id, b.MemberID, b.Description, b, nil)
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	handle(r, "POST", "/core-bundles/{id}/links", a.portsAddCore)
	handle(r, "DELETE", "/core-bundles/{id}/links/{sub}", a.portsDropCore)
}

// portsOfCore lists the ports that hold the links of a bundle, as a JSON array.
// Peerloom puts all links of a side on one port; imported data may not.
func portsOfCore(ctx context.Context, q portsQuerier, id int64) (list string, err error) {
	err = q.QueryRowContext(ctx, `SELECT json_group_array(DISTINCT l.port_id) FROM core_links c JOIN port_links l ON l.id IN (c.link_a_id, c.link_b_id) WHERE c.bundle_id = ?`, id).Scan(&list)
	return list, err
}

func portsFreeCorePorts(ctx context.Context, tx *sql.Tx, links []CoreLink) error {
	for _, l := range links {
		if _, err := tx.ExecContext(ctx, `UPDATE switch_ports SET role = 'unset' WHERE id IN (?,?)`, l.PortA, l.PortB); err != nil {
			return err
		}
	}
	return nil
}

func (a *API) portsCreateCore(w http.ResponseWriter, r *http.Request) error {
	var in portsCoreInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out CoreBundle
	err := a.tx(ctx, func(tx *sql.Tx) error {
		prob := &portsProblems{check: check{}}
		if !slices.Contains([]string{"ecmp", "l2-lag", "l3-lag"}, in.Kind) {
			prob.add("kind", "choice")
		}
		if err := in.validate(ctx, tx, prob, 0); err != nil {
			return err
		}
		if in.MTU == nil {
			mtu := 9000
			in.MTU = &mtu
		}
		if in.MemberID == 0 {
			if err := tx.QueryRowContext(ctx, `SELECT id FROM members WHERE kind = 'internal' ORDER BY id LIMIT 1`).Scan(&in.MemberID); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		var internal bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE id = ? AND kind = 'internal')`, in.MemberID).Scan(&internal); err != nil {
			return err
		}
		if !internal {
			prob.add("memberId", "internal_member")
		}
		if len(in.Links) == 0 {
			prob.add("links", "required")
		}
		if err := portsCorePorts(ctx, tx, prob, in.Links, 0, 0, func(i int) string { return fmt.Sprintf("links.%d.", i) }); err != nil {
			return err
		}
		if err := prob.err(); err != nil {
			return err
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO core_bundles (kind, description, graph_title, enabled, bfd, stp, cost, preference, subnet) VALUES (?,?,?,?,?,?,?,?,?) RETURNING id`,
			in.Kind, in.Description, in.GraphTitle, in.Enabled, in.BFD, in.STP, in.Cost, in.Preference, portsNull(in.Subnet)).Scan(&id); err != nil {
			return err
		}
		var side [2]int64
		for i := range side {
			if err := tx.QueryRowContext(ctx, `INSERT INTO ports (member_id) VALUES (?) RETURNING id`, in.MemberID).Scan(&side[i]); err != nil {
				return err
			}
		}
		for i := range in.Links {
			if err := portsAddCoreLink(ctx, tx, id, side[0], side[1], &in.Links[i], in.SpeedMbps, in.Duplex, portsOr(in.Autoneg, true)); err != nil {
				return err
			}
		}
		// Both kinds of LAG aggregate their links; equal-cost links stay apart.
		lag := in.Kind != "ecmp"
		for i, x := range []struct {
			name   *string
			number *int
			field  string
		}{{&in.LAGNameA, in.LAGNumberA, "A"}, {&in.LAGNameB, in.LAGNumberB, "B"}} {
			sub := &portsProblems{check: check{}}
			if err := portsPutPort(ctx, tx, side[i], &portsPortInput{Description: in.Description, Tagged: in.Tagged, MTU: in.MTU, LAG: &lag, LAGName: x.name, LAGNumber: x.number, LACPFast: in.LACPFast}, sub); err != nil {
				return err
			}
			for field, code := range sub.check {
				if field == "lagName" || field == "lagNumber" {
					field += x.field
				}
				prob.add(field, code)
			}
			prob.holders = append(prob.holders, sub.holders...)
			var name sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT name FROM ports WHERE id = ?`, side[i]).Scan(&name); err != nil {
				return err
			}
			if lag && name.String == "" { // the vendor has no usual name
				prob.add("lagName"+x.field, "required")
			}
		}
		if err := prob.err(); err != nil {
			return err
		}
		var err error
		if out, err = portsLoadCore(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "create", "core_bundle", id, in.MemberID, out.Description, nil, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 201, out)
}

// portsEditCore changes the bundle and all its links together. The kind stays,
// because the other kinds keep their subnets in different places.
func (a *API) portsEditCore(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in portsCoreInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out CoreBundle
	err = a.tx(ctx, func(tx *sql.Tx) error {
		before, err := portsLoadCore(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := fresh(ctx, tx, "core_bundle", id, in.Version, before.Version, before); err != nil {
			return err
		}
		prob, known := &portsProblems{check: check{}}, &portsProblems{check: check{}}
		if in.Kind != "" && in.Kind != before.Kind {
			prob.add("kind", "readonly")
		}
		in.Kind = before.Kind
		if err := in.validate(ctx, tx, prob, id); err != nil {
			return err
		}
		was := portsCoreInput{Kind: before.Kind, Description: before.Description, GraphTitle: before.GraphTitle, BFD: before.BFD, Cost: before.Cost, Preference: before.Preference, Subnet: before.Subnet, SpeedMbps: before.SpeedMbps, Duplex: before.Duplex}
		for _, l := range in.Links { // in the order of the form
			x := portsCoreLinkInput{ID: l.ID}
			if i := slices.IndexFunc(before.Links, func(x CoreLink) bool { return x.ID == l.ID }); i >= 0 {
				x.Subnet = before.Links[i].Subnet
			}
			was.Links = append(was.Links, x)
		}
		if err := was.validate(ctx, tx, known, id); err != nil {
			return err
		}
		for i, l := range in.Links {
			if !slices.ContainsFunc(before.Links, func(x CoreLink) bool { return x.ID == l.ID }) {
				prob.add(fmt.Sprintf("links.%d.id", i), "missing")
			}
		}
		if len(in.Links) != len(before.Links) {
			prob.add("links", "incomplete")
		}
		if in.MemberID != 0 && in.MemberID != before.MemberID {
			var internal bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE id = ? AND kind = 'internal')`, in.MemberID).Scan(&internal); err != nil {
				return err
			}
			if !internal {
				prob.add("memberId", "internal_member")
			}
		} else {
			in.MemberID = before.MemberID
		}
		if err := prob.keep(known, was, in); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE core_bundles SET description = ?, graph_title = ?, enabled = ?, bfd = ?, stp = ?, cost = ?, preference = ?, subnet = ? WHERE id = ?`,
			in.Description, in.GraphTitle, in.Enabled, in.BFD, in.STP, in.Cost, in.Preference, portsNull(in.Subnet), id); err != nil {
			return err
		}
		for _, l := range in.Links {
			if _, err := tx.ExecContext(ctx, `UPDATE core_links SET enabled = ?, bfd = ?, subnet = ? WHERE id = ?`, l.Enabled, l.BFD, portsNull(l.Subnet), l.ID); err != nil {
				return err
			}
		}
		// Speed, duplex and negotiation are set for both ends at once.
		if _, err := tx.ExecContext(ctx, `UPDATE port_links SET speed_mbps = nullif(?1,0), duplex = ?2, autoneg = ?3 WHERE id IN (SELECT link_a_id FROM core_links WHERE bundle_id = ?4 UNION ALL SELECT link_b_id FROM core_links WHERE bundle_id = ?4)`,
			in.SpeedMbps, in.Duplex, portsOr(in.Autoneg, true), id); err != nil {
			return err
		}
		ports, err := portsOfCore(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ports SET member_id = ? WHERE id IN (SELECT value FROM json_each(?))`, in.MemberID, ports); err != nil {
			return err
		}
		if out, err = portsLoadCore(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "core_bundle", id, out.MemberID, out.Description, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) portsAddCore(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in portsCoreLinkInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out CoreBundle
	err = a.tx(ctx, func(tx *sql.Tx) error {
		before, err := portsLoadCore(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(before.Links) == 0 {
			return portsRefuse("no_links", "This core link has lost its ports. Delete it and create it again")
		}
		prob := &portsProblems{check: check{}}
		if before.Kind == "ecmp" {
			used, err := portsCoreSubnets(ctx, tx, 0)
			if err != nil {
				return err
			}
			portsCoreSubnet(prob, "subnet", &in.Subnet, used)
		} else {
			in.Subnet, in.BFD = "", false
		}
		if err := portsCorePorts(ctx, tx, prob, []portsCoreLinkInput{in}, before.A.SwitchID, before.B.SwitchID, func(int) string { return "" }); err != nil {
			return err
		}
		if err := prob.err(); err != nil {
			return err
		}
		if err := portsAddCoreLink(ctx, tx, id, before.A.PortID, before.B.PortID, &in, before.SpeedMbps, before.Duplex, before.Autoneg); err != nil {
			return err
		}
		if out, err = portsLoadCore(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "core_bundle", id, out.MemberID, out.Description, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

func (a *API) portsDropCore(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	sub, err := portsParam(r, "sub")
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out CoreBundle
	err = a.tx(ctx, func(tx *sql.Tx) error {
		before, err := portsLoadCore(ctx, tx, id)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(before.Links, func(l CoreLink) bool { return l.ID == sub })
		if i < 0 {
			return httpx.NotFound("Link")
		}
		if len(before.Links) == 1 {
			return portsRefuse("last_link", "This is the last link. Delete the whole core link instead")
		}
		var ends [2]int64
		if err := tx.QueryRowContext(ctx, `DELETE FROM core_links WHERE id = ? RETURNING link_a_id, link_b_id`, sub).Scan(&ends[0], &ends[1]); err != nil {
			return err
		}
		var ports string
		if err := tx.QueryRowContext(ctx, `SELECT json_group_array(DISTINCT port_id) FROM port_links WHERE id IN (?,?)`, ends[0], ends[1]).Scan(&ports); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM port_links WHERE id IN (?,?)`, ends[0], ends[1]); err != nil {
			return err
		}
		// A port of its own, which imported data can have, goes with its last link.
		if _, err := tx.ExecContext(ctx, `DELETE FROM ports WHERE id IN (SELECT value FROM json_each(?)) AND id NOT IN (SELECT port_id FROM port_links) AND id NOT IN (SELECT port_id FROM port_vlans)`, ports); err != nil {
			return err
		}
		if err := portsFreeCorePorts(ctx, tx, before.Links[i:i+1]); err != nil {
			return err
		}
		if out, err = portsLoadCore(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, "update", "core_bundle", id, out.MemberID, out.Description, before, out)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

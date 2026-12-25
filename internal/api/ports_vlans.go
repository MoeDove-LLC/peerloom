package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/ipam"
)

// VLAN is one broadcast domain together with its subnets.
type VLAN struct {
	ID               int64  `json:"id"`
	InfrastructureID int64  `json:"infrastructureId"`
	Infrastructure   string `json:"infrastructure"` // read only
	Name             string `json:"name"`
	Tag              int    `json:"tag"`
	ConfigName       string `json:"configName"`
	Private          bool   `json:"private"`
	InMatrix         bool   `json:"inMatrix"`
	InPeeringTool    bool   `json:"inPeeringTool"`
	ExportIXF        bool   `json:"exportIxf"`
	Notes            string `json:"notes"`
	IPv4             string `json:"ipv4"`
	IPv6             string `json:"ipv6"`
	Version          int64  `json:"version"` // see fresh
	// Where this LAN has a Smokeping of its own. Empty for the one in the settings.
	SmokepingURL string `json:"smokepingUrl"`
	// Read only, for the list and the detail page.
	Ports   int       `json:"ports"`
	Routers int       `json:"routers"`
	Pool4   PoolCount `json:"pool4"`
	Pool6   PoolCount `json:"pool6"`
}

type PoolCount struct {
	Total int `json:"total"`
	Free  int `json:"free"`
}

// portsPoolInput says which addresses a new VLAN starts with.
type portsPoolInput struct {
	IPv4         bool   `json:"ipv4"` // every usable address of the subnet
	IPv6         string `json:"ipv6"` // mirror, count or none
	IPv6Count    int    `json:"ipv6Count"`
	ReserveFirst int    `json:"reserveFirst"` // kept back for the exchange's own equipment
	ReservedFor  string `json:"reservedFor"`
}

type portsVLANCreate struct {
	VLAN
	Pool portsPoolInput `json:"pool"`
}

// portsVLANUse sums up the switches of VLAN v: a peering VLAN is shown to all
// members somewhere, a private one belongs to a few, and a hidden one, such as
// the VLAN for testing new ports, is shown nowhere.
const portsVLANUse = `CASE WHEN v.private = 1 THEN 'private' WHEN v.in_matrix = 1 OR v.in_peering_tool = 1 OR v.export_ixf = 1 THEN 'peering' ELSE 'hidden' END`

const portsVLANColumns = `v.id, v.infrastructure_id, i.name, v.name, v.tag, v.config_name, v.private, v.in_matrix, v.in_peering_tool, v.export_ixf, coalesce(v.notes,''),
	coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 4),''), coalesce((SELECT prefix FROM subnets WHERE vlan_id = v.id AND family = 6),''),
	(SELECT count(DISTINCT port_id) FROM port_vlans WHERE vlan_id = v.id), (SELECT count(*) FROM routers WHERE vlan_id = v.id), v.version, coalesce(v.smokeping_url,'')`

// portsFree is true for a pool row that nothing holds.
const portsFree = `(a.reserved_for IS NULL AND NOT EXISTS (SELECT 1 FROM port_vlans pv WHERE pv.ipv4_id = a.id) AND NOT EXISTS (SELECT 1 FROM port_vlans pv WHERE pv.ipv6_id = a.id) AND NOT EXISTS (SELECT 1 FROM routers r WHERE r.vlan_id = a.vlan_id AND r.peering_ip = a.address))`

func (v *VLAN) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&v.ID, &v.InfrastructureID, &v.Infrastructure, &v.Name, &v.Tag, &v.ConfigName, &v.Private, &v.InMatrix, &v.InPeeringTool, &v.ExportIXF, &v.Notes, &v.IPv4, &v.IPv6, &v.Ports, &v.Routers, &v.Version, &v.SmokepingURL)
}

func portsGetVLAN(ctx context.Context, q portsQuerier, id int64) (v VLAN, err error) {
	err = v.scan(q.QueryRowContext(ctx, `SELECT `+portsVLANColumns+` FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id WHERE v.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return v, httpx.NotFound("VLAN")
	}
	if err != nil {
		return v, err
	}
	return v, portsCountPool(ctx, q, &v)
}

func portsCountPool(ctx context.Context, q portsQuerier, v *VLAN) error {
	return q.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE family = 4), count(*) FILTER (WHERE family = 4 AND free), count(*) FILTER (WHERE family = 6), count(*) FILTER (WHERE family = 6 AND free) FROM (SELECT a.family, `+portsFree+` AS free FROM ip_addresses a WHERE a.vlan_id = ?)`, v.ID).
		Scan(&v.Pool4.Total, &v.Pool4.Free, &v.Pool6.Total, &v.Pool6.Free)
}

var portsConfigName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// portsSubnet checks one subnet field. Host bits are an error that names the
// right prefix, never a silent correction.
func portsSubnet(prob *portsProblems, field string, text *string, family int) netip.Prefix {
	prob.text(field, text, false, 64)
	if *text == "" {
		return netip.Prefix{}
	}
	p, err := ipam.ParseBlock(*text)
	var host ipam.HostBits
	low, high := 16, 31
	if family == 6 {
		low, high = 32, 127
	}
	switch {
	case errors.As(err, &host):
		prob.add(field, "host_bits", Blocker{"subnet", 0, host.Want.String()})
	case err != nil || ipam.Family(p.Addr()) != family:
		prob.add(field, "prefix"+strconv.Itoa(family))
	case p.Addr().IsMulticast() || p.Addr().IsLoopback():
		prob.add(field, "prefix"+strconv.Itoa(family))
	case p.Bits() < low || p.Bits() > high:
		prob.add(field, "prefix_length"+strconv.Itoa(family))
	default:
		*text = p.String()
		return p
	}
	return netip.Prefix{}
}

func (v *VLAN) validate(prob *portsProblems) (v4, v6 netip.Prefix) {
	prob.line("name", &v.Name, true, 255)
	prob.text("configName", &v.ConfigName, true, 32)
	if v.ConfigName != "" && !portsConfigName.MatchString(v.ConfigName) {
		prob.add("configName", "config_name")
	}
	prob.text("notes", &v.Notes, false, 65535)
	latencyLink(prob.check, "smokepingUrl", &v.SmokepingURL)
	if v.Tag < 1 || v.Tag > 4094 {
		prob.add("tag", "vlan_tag")
	}
	if v.Private {
		v.ExportIXF = false // a private VLAN is never published
	}
	return portsSubnet(prob, "ipv4", &v.IPv4, 4), portsSubnet(prob, "ipv6", &v.IPv6, 6)
}

// PoolPlan describes one subnet before it is created.
type PoolPlan struct {
	Prefix    string `json:"prefix"`
	Usable    string `json:"usable"`
	First     string `json:"first"`
	Last      string `json:"last"`
	Network   string `json:"network"`
	Broadcast string `json:"broadcast"`
	Addresses int    `json:"addresses"` // rows the pool starts with
	Reserved  int    `json:"reserved"`
	PoolFirst string `json:"poolFirst"`
	PoolLast  string `json:"poolLast"`
}

func portsPoolPlan(p netip.Prefix, pool []netip.Addr, reserved int) *PoolPlan {
	if !p.IsValid() {
		return nil
	}
	first, last := p.Addr(), ipam.Last(p)
	out := &PoolPlan{Prefix: p.String(), Usable: ipam.Capacity(p), Addresses: len(pool), Reserved: min(reserved, len(pool))}
	if ipam.Edge(p, first) {
		out.Network, out.Broadcast = first.String(), last.String()
		first, last = first.Next(), last.Prev()
	}
	out.First, out.Last = first.String(), last.String()
	if len(pool) > 0 {
		out.PoolFirst, out.PoolLast = pool[0].String(), pool[len(pool)-1].String()
	}
	return out
}

// portsNewPool works out the addresses a new VLAN starts with.
func portsNewPool(in *portsPoolInput, v4, v6 netip.Prefix, prob *portsProblems) (a4, a6 []netip.Addr) {
	var usable []netip.Addr
	if v4.IsValid() {
		var err error
		if usable, err = ipam.Usable(v4); err != nil {
			prob.add("ipv4", "too_many")
		}
		if in.IPv4 {
			a4 = usable
		}
	}
	switch in.IPv6 {
	case "", "none":
	case "mirror":
		if !v4.IsValid() || !v6.IsValid() {
			// A subnet that was refused is not missing: it has a message of its own.
			if !v4.IsValid() && prob.check["ipv4"] == "" || !v6.IsValid() && prob.check["ipv6"] == "" {
				prob.add("pool.ipv6", "needs_both")
			}
			break
		}
		for _, a := range usable {
			b, err := ipam.Mirror(v6, v4, a)
			if err != nil {
				prob.add("ipv6", "mirror_too_small")
				return nil, nil
			}
			a6 = append(a6, b)
		}
	case "count":
		if in.IPv6Count < 1 || in.IPv6Count > ipam.MaxBlock {
			prob.add("pool.ipv6Count", "range")
			break
		}
		if v6.IsValid() {
			for a := v6.Addr().Next(); len(a6) < in.IPv6Count && v6.Contains(a); a = a.Next() {
				a6 = append(a6, a)
			}
		}
	default:
		prob.add("pool.ipv6", "choice")
	}
	if in.ReserveFirst < 0 || in.ReserveFirst > 1024 {
		prob.add("pool.reserveFirst", "range")
	}
	prob.line("pool.reservedFor", &in.ReservedFor, in.ReserveFirst > 0, 255)
	return a4, a6
}

func portsInsertPool(ctx context.Context, tx *sql.Tx, vlan int64, all []netip.Addr, reserve int, label string) (added int, err error) {
	st, err := tx.PrepareContext(ctx, `INSERT INTO ip_addresses (vlan_id, family, address, sort_key, reserved_for) VALUES (?,?,?,?,?) ON CONFLICT (vlan_id, sort_key) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer st.Close()
	for i, a := range all {
		var reserved any
		if i < reserve {
			reserved = label
		}
		res, err := st.ExecContext(ctx, vlan, ipam.Family(a), a.String(), ipam.Key(a), reserved)
		if err != nil {
			return added, err
		}
		n, _ := res.RowsAffected()
		added += int(n)
	}
	return added, nil
}

// portsVLANWarnings points at settings that are legal but often a mistake.
func portsVLANWarnings(ctx context.Context, q portsQuerier, v *VLAN, v4, v6 netip.Prefix) ([]PortWarning, error) {
	out := []PortWarning{}
	var same sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT group_concat(name, ', ') FROM vlans WHERE infrastructure_id = ? AND tag = ? AND id <> ?`, v.InfrastructureID, v.Tag, v.ID).Scan(&same); err != nil {
		return nil, err
	}
	if same.Valid {
		out = append(out, portsWarn("same_tag", "tag", strconv.Itoa(v.Tag), "vlan", same.String))
	}
	rs, err := q.QueryContext(ctx, `SELECT v.name, s.prefix FROM subnets s JOIN vlans v ON v.id = s.vlan_id WHERE v.id <> ? ORDER BY v.name`, v.ID)
	others, err := collect(rs, err, func(rs *sql.Rows, x *[2]string) error { return rs.Scan(&x[0], &x[1]) })
	if err != nil {
		return nil, err
	}
	for _, x := range others {
		p, err := netip.ParsePrefix(x[1])
		if err != nil {
			continue
		}
		for _, mine := range []netip.Prefix{v4, v6} {
			if mine.IsValid() && mine.Overlaps(p) {
				out = append(out, portsWarn("overlap", "subnet", mine.String(), "vlan", x[0], "other", x[1]))
			}
		}
	}
	if v.ID != 0 {
		var outside int
		rs, err := q.QueryContext(ctx, `SELECT a.address FROM ip_addresses a WHERE a.vlan_id = ? AND NOT `+portsFree, v.ID)
		used, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
		if err != nil {
			return nil, err
		}
		for _, s := range used {
			a, err := netip.ParseAddr(s)
			sub := v4
			if err == nil && a.Is6() {
				sub = v6
			}
			if err == nil && (!sub.IsValid() || !sub.Contains(a)) {
				outside++
			}
		}
		if outside > 0 {
			out = append(out, portsWarn("addresses_outside", "count", strconv.Itoa(outside)))
		}
	}
	return out, nil
}

func portsPutSubnets(ctx context.Context, tx *sql.Tx, vlan int64, v4, v6 netip.Prefix) error {
	for family, p := range map[int]netip.Prefix{4: v4, 6: v6} {
		var err error
		if p.IsValid() {
			_, err = tx.ExecContext(ctx, `INSERT INTO subnets (vlan_id, family, prefix) VALUES (?1,?2,?3) ON CONFLICT (vlan_id, family) DO UPDATE SET prefix = ?3`, vlan, family, p.String())
		} else {
			_, err = tx.ExecContext(ctx, `DELETE FROM subnets WHERE vlan_id = ? AND family = ?`, vlan, family)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *API) portsVLANRoutes(r chi.Router) {
	handle(r, "GET", "/vlans", func(w http.ResponseWriter, r *http.Request) error {
		q := parseList(r, map[string]string{"name": "v.name COLLATE NOCASE", "tag": "v.tag", "ports": "14"}, "name")
		where := ` FROM vlans v JOIN infrastructures i ON i.id = v.infrastructure_id WHERE (v.name LIKE ?1 ESCAPE '\' OR v.config_name LIKE ?1 ESCAPE '\' OR cast(v.tag AS TEXT) LIKE ?1 ESCAPE '\' OR EXISTS (SELECT 1 FROM subnets s WHERE s.vlan_id = v.id AND s.prefix LIKE ?1 ESCAPE '\')) AND (?2 = 0 OR v.infrastructure_id = ?2) AND (?3 = '' OR ` + portsVLANUse + ` = ?3)`
		args := []any{q.Search, portsInt(r, "infrastructure"), r.URL.Query().Get("use")}
		page := Page[VLAN]{}
		if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*)`+where, args...).Scan(&page.Total); err != nil {
			return err
		}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT `+portsVLANColumns+where+` ORDER BY `+q.Order+`, v.id LIMIT ?4 OFFSET ?5`, append(args, q.Limit, q.Offset)...)
		if page.Items, err = collect(rs, err, func(rs *sql.Rows, v *VLAN) error { return v.scan(rs) }); err != nil {
			return err
		}
		for i := range page.Items {
			if err := portsCountPool(r.Context(), a.DB, &page.Items[i]); err != nil {
				return err
			}
		}
		return httpx.JSON(w, 200, page)
	})
	handle(r, "GET", "/vlans/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := idParam(r)
		if err != nil {
			return err
		}
		v, err := portsGetVLAN(r.Context(), a.DB, id)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, v)
	})
	handle(r, "POST", "/vlans", func(w http.ResponseWriter, r *http.Request) error { return a.portsCreateVLAN(w, r, false) })
	handle(r, "POST", "/vlans/plan", func(w http.ResponseWriter, r *http.Request) error { return a.portsCreateVLAN(w, r, true) })
	handle(r, "PUT", "/vlans/{id}", a.portsEditVLAN)
	handle(r, "GET", "/vlans/{id}/removal", func(w http.ResponseWriter, r *http.Request) error { return a.portsRemoveVLAN(w, r, true) })
	handle(r, "DELETE", "/vlans/{id}", func(w http.ResponseWriter, r *http.Request) error { return a.portsRemoveVLAN(w, r, false) })
	handle(r, "GET", "/vlans/{id}/occupancy", a.portsOccupancy)
	handle(r, "GET", "/vlans/{id}/addresses", a.portsAddresses)
	handle(r, "POST", "/vlans/{id}/addresses/add", a.portsAddAddresses)
	handle(r, "POST", "/vlans/{id}/addresses/remove", a.portsRemoveAddresses)
	handle(r, "POST", "/vlans/{id}/addresses/reserve", a.portsReserve)
}

// portsCreateVLAN creates a VLAN, its subnets and its address pool together.
func (a *API) portsCreateVLAN(w http.ResponseWriter, r *http.Request, plan bool) error {
	var in portsVLANCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	in.ID = 0
	out := map[string]any{}
	err := a.portsStep(ctx, plan, func(tx *sql.Tx) error {
		prob := &portsProblems{check: check{}}
		v4, v6 := in.VLAN.validate(prob)
		a4, a6 := portsNewPool(&in.Pool, v4, v6, prob)
		if err := tx.QueryRowContext(ctx, `SELECT name FROM infrastructures WHERE id = ?`, in.InfrastructureID).Scan(&in.Infrastructure); errors.Is(err, sql.ErrNoRows) {
			prob.add("infrastructureId", "required")
		} else if err != nil {
			return err
		}
		var holder Blocker
		err := tx.QueryRowContext(ctx, `SELECT 'vlan', id, name FROM vlans WHERE infrastructure_id = ? AND config_name = ?`, in.InfrastructureID, in.ConfigName).Scan(&holder.Kind, &holder.ID, &holder.Label)
		if err == nil {
			prob.add("configName", "taken", holder)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := prob.err(); err != nil {
			return err
		}
		tell := func(v VLAN) error {
			warnings, err := portsVLANWarnings(ctx, tx, &v, v4, v6)
			out = map[string]any{"vlan": v, "warnings": warnings, "ipv4": portsPoolPlan(v4, a4, in.Pool.ReserveFirst), "ipv6": portsPoolPlan(v6, a6, in.Pool.ReserveFirst)}
			return err
		}
		if plan {
			v, count := in.VLAN, func(pool []netip.Addr) PoolCount { return PoolCount{len(pool), max(0, len(pool)-in.Pool.ReserveFirst)} }
			v.Ports, v.Routers, v.Pool4, v.Pool6 = 0, 0, count(a4), count(a6)
			return tell(v)
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO vlans (infrastructure_id, name, tag, config_name, private, in_matrix, in_peering_tool, export_ixf, notes, smokeping_url) VALUES (?,?,?,?,?,?,?,?,?,?) RETURNING id`,
			in.InfrastructureID, in.Name, in.Tag, in.ConfigName, in.Private, in.InMatrix, in.InPeeringTool, in.ExportIXF, portsNull(in.Notes), portsNull(in.SmokepingURL)).Scan(&id); err != nil {
			return taken(err, "vlans.infrastructure_id, vlans.config_name", "configName")
		}
		if err := portsPutSubnets(ctx, tx, id, v4, v6); err != nil {
			return err
		}
		for _, pool := range [][]netip.Addr{a4, a6} {
			if _, err := portsInsertPool(ctx, tx, id, pool, in.Pool.ReserveFirst, in.Pool.ReservedFor); err != nil {
				return err
			}
		}
		v, err := portsGetVLAN(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := tell(v); err != nil {
			return err
		}
		return audit(ctx, tx, "create", "vlan", id, 0, v.Name, nil, v)
	})
	if err != nil {
		return err
	}
	if plan {
		return httpx.JSON(w, 200, out)
	}
	return httpx.JSON(w, 201, out)
}

func (a *API) portsEditVLAN(w http.ResponseWriter, r *http.Request) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in VLAN
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	out := map[string]any{}
	err = a.tx(ctx, func(tx *sql.Tx) error {
		before, err := portsGetVLAN(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := fresh(ctx, tx, "vlan", id, in.Version, before.Version, before); err != nil {
			return err
		}
		prob, known, was := &portsProblems{check: check{}}, &portsProblems{check: check{}}, before
		was.validate(known)
		v4, v6 := in.validate(prob)
		if in.InfrastructureID != before.InfrastructureID {
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM infrastructures WHERE id = ?)`, in.InfrastructureID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				prob.add("infrastructureId", "required")
			} else if before.Ports+before.Routers > 0 {
				// Its ports are on switches of the old infrastructure.
				prob.add("infrastructureId", "locked")
			}
		}
		if err := prob.keep(known, was, in); err != nil {
			return err
		}
		// An old subnet of a size that is no longer offered stays what it is.
		for text, p := range map[string]*netip.Prefix{in.IPv4: &v4, in.IPv6: &v6} {
			if text != "" && !p.IsValid() {
				if *p, err = netip.ParsePrefix(text); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE vlans SET infrastructure_id = ?, name = ?, tag = ?, config_name = ?, private = ?, in_matrix = ?, in_peering_tool = ?, export_ixf = ?, notes = ?, smokeping_url = ? WHERE id = ?`,
			in.InfrastructureID, in.Name, in.Tag, in.ConfigName, in.Private, in.InMatrix, in.InPeeringTool, in.ExportIXF, portsNull(in.Notes), portsNull(in.SmokepingURL), id); err != nil {
			return taken(err, "vlans.infrastructure_id, vlans.config_name", "configName")
		}
		if err := portsPutSubnets(ctx, tx, id, v4, v6); err != nil {
			return err
		}
		v, err := portsGetVLAN(ctx, tx, id)
		if err != nil {
			return err
		}
		warnings, err := portsVLANWarnings(ctx, tx, &v, v4, v6)
		if err != nil {
			return err
		}
		out = map[string]any{"vlan": v, "warnings": warnings}
		return audit(ctx, tx, "update", "vlan", id, 0, v.Name, before, v)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// portsRemoveVLAN refuses while ports or routers use the VLAN. The preview
// counts what a deletion would take along.
func (a *API) portsRemoveVLAN(w http.ResponseWriter, r *http.Request, plan bool) error {
	id, err := idParam(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	gone := struct {
		Addresses int `json:"addresses"`
		Reserved  int `json:"reserved"`
		Rules     int `json:"routeServerRules"`
		Learned   int `json:"learnedMacs"`
	}{}
	err = a.portsStep(ctx, plan, func(tx *sql.Tx) error {
		v, err := portsGetVLAN(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := refuseIfUsed(ctx, tx, id, `SELECT DISTINCT 'port', p.id, m.display_name FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id WHERE pv.vlan_id = ?`,
			`SELECT 'router', id, name FROM routers WHERE vlan_id = ?`, `SELECT 'atlas_run', id, substr(scheduled_at, 1, 10) FROM atlas_runs WHERE finished_at IS NULL AND vlan_id = ?`, `SELECT 'template', id, name FROM templates WHERE vlan_id = ?`); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*), count(reserved_for), (SELECT count(*) FROM rs_rules WHERE vlan_id = ?1), (SELECT count(*) FROM learned_macs WHERE vlan_id = ?1) FROM ip_addresses WHERE vlan_id = ?1`, id).
			Scan(&gone.Addresses, &gone.Reserved, &gone.Rules, &gone.Learned); err != nil || plan {
			return err
		}
		for _, q := range []string{`DELETE FROM ip_addresses WHERE vlan_id = ?`, `DELETE FROM vlans WHERE id = ?`} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		return audit(ctx, tx, "delete", "vlan", id, 0, fmt.Sprintf("%s (%d addresses, %d route server rules)", v.Name, gone.Addresses, gone.Rules), v, nil)
	})
	if err != nil {
		return err
	}
	if plan {
		return httpx.JSON(w, 200, gone)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

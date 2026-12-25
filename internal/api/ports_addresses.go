package api

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/ipam"
)

// AddressRow is one address of a VLAN's pool and what holds it.
type AddressRow struct {
	ID          int64  `json:"id"`
	Address     string `json:"address"`
	Family      int    `json:"family"`
	State       string `json:"state"` // free, assigned, reserved or router
	Label       string `json:"label"` // the member, the reservation or the router
	PortID      *int64 `json:"portId"`
	Hostname    string `json:"hostname"`
	Enabled     bool   `json:"enabled"` // the protocol is switched on
	Outside     bool   `json:"outside"` // not in the VLAN's subnet
	sortKey     []byte
	reservedFor sql.NullString
}

// portsPoolQuery yields one row for each address. An address that a port
// holds counts as assigned even when an import also marked it as reserved.
const portsPoolQuery = `SELECT a.id, a.address, a.family, a.sort_key, CASE WHEN pv.id IS NOT NULL THEN 'assigned' WHEN r.id IS NOT NULL THEN 'router' WHEN a.reserved_for IS NOT NULL THEN 'reserved' ELSE 'free' END AS state,
	coalesce(m.display_name, r.name, a.reserved_for, '') AS label, pv.port_id, coalesce(CASE a.family WHEN 4 THEN pv.ipv4_hostname ELSE pv.ipv6_hostname END, '') AS hostname, coalesce(CASE a.family WHEN 4 THEN pv.ipv4_enabled ELSE pv.ipv6_enabled END, 0) AS enabled, a.reserved_for
	FROM ip_addresses a LEFT JOIN port_vlans pv ON pv.id = coalesce((SELECT id FROM port_vlans WHERE ipv4_id = a.id), (SELECT id FROM port_vlans WHERE ipv6_id = a.id)) LEFT JOIN ports p ON p.id = pv.port_id LEFT JOIN members m ON m.id = p.member_id
	LEFT JOIN routers r ON r.id = (SELECT min(id) FROM routers WHERE vlan_id = a.vlan_id AND peering_ip = a.address) WHERE a.vlan_id = ?1`

func (x *AddressRow) scan(rs *sql.Rows) error {
	return rs.Scan(&x.ID, &x.Address, &x.Family, &x.sortKey, &x.State, &x.Label, &x.PortID, &x.Hostname, &x.Enabled, &x.reservedFor)
}

func (a *API) portsVLANOf(ctx context.Context, q portsQuerier, r *http.Request) (portsPool, error) {
	id, err := idParam(r)
	if err != nil {
		return portsPool{}, err
	}
	v, err := portsFindVLAN(ctx, q, id)
	if errors.Is(err, sql.ErrNoRows) {
		return v, httpx.NotFound("VLAN")
	}
	return v, err
}

func (a *API) portsAddresses(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	v, err := a.portsVLANOf(ctx, a.DB, r)
	if err != nil {
		return err
	}
	list := parseList(r, map[string]string{"address": "sort_key"}, "address")
	family := portsInt(r, "family")
	if family != 6 {
		family = 4
	}
	args := []any{v.id, family, r.URL.Query().Get("state"), list.Search}
	where := ` FROM (` + portsPoolQuery + `) WHERE family = ?2 AND (?3 = '' OR state = ?3) AND (address LIKE ?4 ESCAPE '\' OR label LIKE ?4 ESCAPE '\' OR hostname LIKE ?4 ESCAPE '\')`
	if addr, err := netip.ParseAddr(strings.TrimSpace(r.URL.Query().Get("q"))); err == nil {
		where = ` FROM (` + portsPoolQuery + `) WHERE family = ?2 AND (?3 = '' OR state = ?3) AND sort_key = ?4`
		args[3] = ipam.Key(addr)
	}
	page := Page[AddressRow]{}
	if err := a.DB.QueryRowContext(ctx, `SELECT count(*)`+where, args...).Scan(&page.Total); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT *`+where+` ORDER BY `+list.Order+` LIMIT ?5 OFFSET ?6`, append(args, list.Limit, list.Offset)...)
	if page.Items, err = collect(rs, err, func(rs *sql.Rows, x *AddressRow) error { return x.scan(rs) }); err != nil {
		return err
	}
	for i := range page.Items {
		page.Items[i].Outside = portsOutside(v, page.Items[i].Address)
	}
	return httpx.JSON(w, 200, page)
}

func portsOutside(v portsPool, text string) bool {
	addr, err := netip.ParseAddr(text)
	if err != nil {
		return true
	}
	sub, ok := v.subnet[ipam.Family(addr)]
	return ok && !sub.Contains(addr)
}

// AddressRange is a run of neighbouring addresses in the same state.
type AddressRange struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count"`
	State string `json:"state"`
}

// Occupancy sums up one family of a VLAN's pool.
type Occupancy struct {
	Family   int            `json:"family"`
	Subnet   string         `json:"subnet"`
	Usable   string         `json:"usable"`
	Total    int            `json:"total"`
	Free     int            `json:"free"`
	Assigned int            `json:"assigned"`
	Reserved int            `json:"reserved"`
	Routers  int            `json:"routers"`
	Outside  int            `json:"outside"`
	Missing  *int           `json:"missing"` // usable IPv4 addresses that are not in the pool
	Ranges   []AddressRange `json:"ranges"`
}

func (a *API) portsOccupancy(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	v, err := a.portsVLANOf(ctx, a.DB, r)
	if err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, portsPoolQuery+` ORDER BY a.family, a.sort_key`, v.id)
	rows, err := collect(rs, err, func(rs *sql.Rows, x *AddressRow) error { return x.scan(rs) })
	if err != nil {
		return err
	}
	out := []Occupancy{}
	for _, family := range []int{4, 6} {
		o := Occupancy{Family: family, Ranges: []AddressRange{}}
		sub, known := v.subnet[family]
		if known {
			o.Subnet, o.Usable = sub.String(), ipam.Capacity(sub)
		}
		inside := 0
		var last netip.Addr
		for _, x := range rows {
			if x.Family != family {
				continue
			}
			addr, err := netip.ParseAddr(x.Address)
			if err != nil {
				return fmt.Errorf("address %d: %w", x.ID, err)
			}
			o.Total++
			*map[string]*int{"free": &o.Free, "assigned": &o.Assigned, "reserved": &o.Reserved, "router": &o.Routers}[x.State]++
			if known && !sub.Contains(addr) {
				o.Outside++
			} else if !ipam.Edge(sub, addr) {
				inside++
			}
			if n := len(o.Ranges); n > 0 && o.Ranges[n-1].State == x.State && ipam.Follows(last, addr) {
				o.Ranges[n-1].To = x.Address
				o.Ranges[n-1].Count++
			} else {
				o.Ranges = append(o.Ranges, AddressRange{x.Address, x.Address, 1, x.State})
			}
			last = addr
		}
		if known && family == 4 {
			if usable, err := ipam.Usable(sub); err == nil {
				n := max(len(usable)-inside, 0)
				o.Missing = &n
			}
		}
		if known || o.Total > 0 {
			out = append(out, o)
		}
	}
	return httpx.JSON(w, 200, out)
}

type portsBlockInput struct {
	Network string `json:"network"`
	Preview bool   `json:"preview"`
	// Adding only.
	Mode         string `json:"mode"`         // "" for every address, "decimal" for IPv6 groups with digits only
	Overflow     bool   `json:"overflow"`     // decimal: go past the end of the block
	Edges        bool   `json:"edges"`        // include the subnet's network and broadcast address
	SkipExisting bool   `json:"skipExisting"` // add the missing ones instead of refusing
}

// AddressPlan is the result of a bulk change, or what it would be.
type AddressPlan struct {
	Preview bool     `json:"preview"`
	Changed int      `json:"changed"`
	Skipped int      `json:"skipped"` // already there, or in use
	Sample  []string `json:"sample"`  // the first and last addresses that change
	Held    []string `json:"held"`    // some of those that were skipped
}

func portsSample(all []string) []string {
	if len(all) > 6 {
		return append(append([]string{}, all[:3]...), all[len(all)-3:]...)
	}
	return append([]string{}, all...)
}

// portsBlock reads the block of a bulk request.
func portsBlock(text string, low4, low6 int) (netip.Prefix, error) {
	p, err := ipam.ParseBlock(strings.TrimSpace(text))
	var host ipam.HostBits
	switch {
	case strings.TrimSpace(text) == "":
		return p, portsField("network", "required")
	case errors.As(err, &host):
		return p, portsField("network", "host_bits", Blocker{"subnet", 0, host.Want.String()})
	case err != nil:
		return p, portsField("network", "prefix")
	case p.Addr().Is4() && p.Bits() < low4, p.Addr().Is6() && p.Bits() < low6:
		return p, portsField("network", "too_many")
	}
	return p, nil
}

// portsAddAddresses fills the pool with a block of addresses.
func (a *API) portsAddAddresses(w http.ResponseWriter, r *http.Request) error {
	var in portsBlockInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	block, err := portsBlock(in.Network, 16, 112)
	if err != nil {
		return err
	}
	ctx := r.Context()
	out := AddressPlan{Preview: in.Preview, Held: []string{}, Sample: []string{}}
	err = a.portsStep(ctx, in.Preview, func(tx *sql.Tx) error {
		v, err := a.portsVLANOf(ctx, tx, r)
		if err != nil {
			return err
		}
		family := ipam.Family(block.Addr())
		sub, known := v.subnet[family]
		if known && !sub.Overlaps(block) || known && block.Bits() < sub.Bits() {
			return portsField("network", "outside", Blocker{"subnet", v.id, sub.String()})
		}
		var all []netip.Addr
		switch {
		case in.Mode == "decimal" && family == 6:
			all, err = ipam.Decimal(block, in.Overflow)
		case in.Mode == "" || in.Mode == "all":
			all, err = ipam.All(block)
		default:
			return portsField("mode", "choice")
		}
		if err != nil {
			return portsField("network", "too_many")
		}
		if n := len(all); known && n > 0 && !sub.Contains(all[n-1]) { // a decimal block may run past its end
			return portsField("network", "outside", Blocker{"subnet", v.id, sub.String()})
		}
		rs, err := tx.QueryContext(ctx, `SELECT sort_key FROM ip_addresses WHERE vlan_id = ? AND family = ?`, v.id, family)
		keys, err := collect(rs, err, func(rs *sql.Rows, k *[]byte) error { return rs.Scan(k) })
		if err != nil {
			return err
		}
		there := make(map[string]bool, len(keys))
		for _, k := range keys {
			there[string(k)] = true
		}
		var add []netip.Addr
		var names, held []string
		for _, x := range all {
			switch {
			case !in.Edges && ipam.Edge(sub, x):
			case there[string(ipam.Key(x))]:
				held = append(held, x.String())
			default:
				add, names = append(add, x), append(names, x.String())
			}
		}
		if len(held) > 0 && !in.SkipExisting {
			var list []Blocker
			for _, x := range held[:min(len(held), 20)] {
				list = append(list, Blocker{"address", 0, x})
			}
			return portsField("network", "already_there", list...)
		}
		out.Changed, out.Skipped, out.Sample, out.Held = len(add), len(held), portsSample(names), portsSample(held)
		if in.Preview {
			return nil
		}
		if _, err := portsInsertPool(ctx, tx, v.id, add, 0, ""); err != nil {
			return err
		}
		if len(add) == 0 {
			return nil
		}
		return audit(ctx, tx, "create", "ip_address", v.id, 0, fmt.Sprintf("%s: %d addresses added in %s, %d already there", v.name, len(add), block, len(held)), nil, nil)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// portsRemoveAddresses takes the free addresses of a block out of the pool.
// Whatever is in use or reserved at that moment stays.
func (a *API) portsRemoveAddresses(w http.ResponseWriter, r *http.Request) error {
	var in portsBlockInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	// Removing looks only at stored rows, so the block may be any size.
	block, err := portsBlock(in.Network, 0, 0)
	if err != nil {
		return err
	}
	ctx := r.Context()
	out := AddressPlan{Preview: in.Preview, Held: []string{}, Sample: []string{}}
	err = a.portsStep(ctx, in.Preview, func(tx *sql.Tx) error {
		v, err := a.portsVLANOf(ctx, tx, r)
		if err != nil {
			return err
		}
		rs, err := tx.QueryContext(ctx, `SELECT * FROM (`+portsPoolQuery+`) WHERE family = ?2 AND sort_key BETWEEN ?3 AND ?4 ORDER BY sort_key`, v.id, ipam.Family(block.Addr()), ipam.Key(block.Addr()), ipam.Key(ipam.Last(block)))
		rows, err := collect(rs, err, func(rs *sql.Rows, x *AddressRow) error { return x.scan(rs) })
		if err != nil {
			return err
		}
		var names, held []string
		for _, x := range rows {
			if x.State != "free" {
				held = append(held, x.Address)
				continue
			}
			names = append(names, x.Address)
			if in.Preview {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM ip_addresses WHERE id = ?`, x.ID); err != nil {
				return err
			}
		}
		out.Changed, out.Skipped, out.Sample, out.Held = len(names), len(held), portsSample(names), portsSample(held)
		if len(names) == 0 || in.Preview {
			return nil
		}
		return audit(ctx, tx, "delete", "ip_address", v.id, 0, fmt.Sprintf("%s: %d free addresses removed in %s, %d kept", v.name, len(names), block, len(held)), nil, nil)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

// portsReserve keeps a range of addresses back, or releases it when the label
// is empty. Addresses that ports or routers hold are left alone.
func (a *API) portsReserve(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		From        string `json:"from"`
		To          string `json:"to"` // default: the same address
		ReservedFor string `json:"reservedFor"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	prob := &portsProblems{check: check{}}
	prob.line("reservedFor", &in.ReservedFor, false, 255)
	from, err := netip.ParseAddr(strings.TrimSpace(in.From))
	if err != nil {
		prob.add("from", "ip")
	}
	to := from
	if strings.TrimSpace(in.To) != "" {
		if to, err = netip.ParseAddr(strings.TrimSpace(in.To)); err != nil || to.Is4() != from.Is4() || bytes.Compare(ipam.Key(to), ipam.Key(from)) < 0 {
			prob.add("to", "range_end")
		}
	}
	if err := prob.err(); err != nil {
		return err
	}
	ctx := r.Context()
	out := AddressPlan{Held: []string{}, Sample: []string{}}
	err = a.tx(ctx, func(tx *sql.Tx) error {
		v, err := a.portsVLANOf(ctx, tx, r)
		if err != nil {
			return err
		}
		rs, err := tx.QueryContext(ctx, `SELECT * FROM (`+portsPoolQuery+`) WHERE family = ?2 AND sort_key BETWEEN ?3 AND ?4 ORDER BY sort_key`, v.id, ipam.Family(from), ipam.Key(from), ipam.Key(to))
		rows, err := collect(rs, err, func(rs *sql.Rows, x *AddressRow) error { return x.scan(rs) })
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return portsField("from", "not_in_pool")
		}
		var names, held []string
		for _, x := range rows {
			if x.State != "free" && x.State != "reserved" {
				held = append(held, x.Address)
				continue
			}
			if x.reservedFor.String == in.ReservedFor {
				continue
			}
			names = append(names, x.Address)
			if _, err := tx.ExecContext(ctx, `UPDATE ip_addresses SET reserved_for = ? WHERE id = ?`, portsNull(in.ReservedFor), x.ID); err != nil {
				return err
			}
		}
		out.Changed, out.Skipped, out.Sample, out.Held = len(names), len(held), portsSample(names), portsSample(held)
		if len(names) == 0 && len(held) > 0 {
			return portsRefuse("in_use", "These addresses are in use", Blocker{"address", 0, held[0]})
		}
		if len(names) == 0 {
			return nil
		}
		verb := "reserved for " + in.ReservedFor
		if in.ReservedFor == "" {
			verb = "released"
		}
		return audit(ctx, tx, "update", "ip_address", v.id, 0, fmt.Sprintf("%s: %d addresses %s (%s - %s)", v.name, len(names), verb, from, to), nil, nil)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

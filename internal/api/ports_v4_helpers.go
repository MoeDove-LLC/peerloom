package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"peerloom/internal/httpx"
	"peerloom/internal/ipam"
)

// Number codes and names of the outside contract.
var portsRoleCode = map[string]int{"unset": 0, "peering": 1, "monitor": 2, "core": 3, "other": 4, "management": 5, "fanout": 6, "reseller": 7}
var portsRoleName = map[string]string{"unset": "Unset / Unknown", "peering": "Peering", "monitor": "Monitor", "core": "Core", "other": "Other", "management": "Management", "fanout": "Fanout", "reseller": "Reseller"}
var portsStateCode = map[string]int{portsConnected: 1, portsDisabled: 2, portsIdle: 3, portsAwaiting: 4, portsQuarantine: 5}
var portsStateName = map[string]string{portsConnected: "Connected", portsDisabled: "Disabled", portsIdle: "Not Connected", portsAwaiting: "Awaiting X-Connect", portsQuarantine: "Quarantine"}

// portsExists answers 404 for an unknown id.
func (a *API) portsExists(r *http.Request, table, what string) (int64, error) {
	id, err := idParam(r)
	if err != nil {
		return 0, err
	}
	var n int
	if err := a.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM `+table+` WHERE id = ?`, id).Scan(&n); err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, &httpx.Error{Status: 404, Code: "not_found", Message: "Unknown " + what}
	}
	return id, nil
}

func portsNumbers(values []string) map[int64]bool {
	out := map[int64]bool{}
	for _, s := range values {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			out[n] = true
		}
	}
	return out
}

func (a *API) portsV4SwitchPorts(w http.ResponseWriter, r *http.Request) error {
	id, err := a.portsExists(r, "switches", "switch")
	if err != nil {
		return err
	}
	v := r.URL.Query()
	list := func(name string) map[int64]bool { return portsNumbers(append(v[name+"[]"], v[name]...)) }
	flag := func(name string) bool { s := v.Get(name); return s != "" && s != "0" && s != "false" }
	types, excluded := list("types"), list("spIdsExcluded")
	rs, err := a.DB.QueryContext(r.Context(), `SELECT sp.id, sp.name, sp.role, l.id FROM switch_ports sp LEFT JOIN port_links l ON l.switch_port_id = sp.id WHERE sp.switch_id = ? ORDER BY sp.id`, id)
	out := portsObject{}
	_, err = collect(rs, err, func(rs *sql.Rows, _ *struct{}) error {
		var sp int64
		var name, role string
		var link *int64
		if err := rs.Scan(&sp, &name, &role, &link); err != nil {
			return err
		}
		if (len(types) > 0 && !types[int64(portsRoleCode[role])]) || excluded[sp] || (flag("piNull") && link != nil) {
			return nil
		}
		o := portsObj("name", name, "porttype", portsRoleCode[role], "id", sp)
		if flag("notAssignToPI") {
			o = append(o, portsPair{"pi_id", link})
		}
		out = append(out, portsPair{strconv.FormatInt(sp, 10), o.with("type", portsRoleName[role], "spname-sptype", name+" ("+portsRoleName[role]+")")})
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, portsObj("ports", portsOrList(out)))
}

func (a *API) portsV4BundleStatus(w http.ResponseWriter, r *http.Request) error {
	id, err := a.portsExists(r, "switches", "switch")
	if err != nil {
		return err
	}
	ctx := r.Context()
	var name string
	if err := a.DB.QueryRowContext(ctx, `SELECT name FROM switches WHERE id = ?`, id).Scan(&name); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT DISTINCT c.bundle_id FROM core_links c JOIN port_links l ON l.id IN (c.link_a_id, c.link_b_id) JOIN switch_ports sp ON sp.id = l.switch_port_id WHERE sp.switch_id = ? ORDER BY c.bundle_id`, id)
	ids, err := collect(rs, err, func(rs *sql.Rows, id *int64) error { return rs.Scan(id) })
	if err != nil {
		return err
	}
	ok, msgs := true, []string{}
	for _, id := range ids {
		b, err := portsLoadCore(ctx, a.DB, id)
		if err != nil {
			return err
		}
		pair := b.A.Switch + " - " + b.B.Switch
		switch {
		case !b.Enabled:
			msgs = append(msgs, "Ignoring "+pair+" as core bundle disabled")
		case b.Up == b.Active:
			msgs = append(msgs, fmt.Sprintf("%s OK - %d/%d links up", pair, b.Up, b.Active))
		default:
			ok, msgs = false, append(msgs, fmt.Sprintf("ISSUE: %s has %d/%d links up", pair, b.Up, b.Active))
		}
	}
	if len(ids) == 0 {
		msgs = append(msgs, "No core bundles configured for this switch")
	}
	return httpx.JSON(w, 200, portsObj("status", ok, "switchname", name, "msgs", msgs))
}

func (a *API) portsV4PortList(w http.ResponseWriter, r *http.Request, query string, args ...any) error {
	rs, err := a.DB.QueryContext(r.Context(), `SELECT sp.name, sp.role, sp.id FROM switch_ports sp WHERE `+query+` ORDER BY sp.id`, args...)
	out, err := collect(rs, err, func(rs *sql.Rows, o *portsObject) error {
		var name, role string
		var id int64
		err := rs.Scan(&name, &role, &id)
		*o = portsObj("name", name, "type", portsRoleCode[role], "id", id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, portsObj("listPorts", out))
}

// portsV4Body reads the small bodies of these endpoints. An empty body stands
// for "no choice".
func portsV4Body(w http.ResponseWriter, r *http.Request, v any) error {
	if r.ContentLength == 0 {
		return nil
	}
	return httpx.Decode(w, r, v)
}

func (a *API) portsV4ForPatching(w http.ResponseWriter, r *http.Request) error {
	id, err := a.portsExists(r, "switches", "switch")
	if err != nil {
		return err
	}
	var in struct {
		CustID int64 `json:"custId"`
		SpID   int64 `json:"spId"` // the port already chosen stays in the list
	}
	if err := portsV4Body(w, r, &in); err != nil {
		return err
	}
	if in.CustID > 0 {
		return a.portsV4PortList(w, r, `sp.switch_id = ? AND EXISTS (SELECT 1 FROM port_links l JOIN ports p ON p.id = l.port_id WHERE l.switch_port_id = sp.id AND p.member_id = ?)`, id, in.CustID)
	}
	return a.portsV4PortList(w, r, `sp.switch_id = ? AND (sp.id = ? OR NOT EXISTS (SELECT 1 FROM patch_ports pp WHERE pp.switch_port_id = sp.id))`, id, in.SpID)
}

func (a *API) portsV4Prewired(w http.ResponseWriter, r *http.Request) error {
	id, err := a.portsExists(r, "switches", "switch")
	if err != nil {
		return err
	}
	var in struct {
		SpID int64 `json:"spId"`
	}
	if err := portsV4Body(w, r, &in); err != nil {
		return err
	}
	return a.portsV4PortList(w, r, `sp.switch_id = ? AND (sp.id = ? OR (sp.role IN ('unset','peering') AND NOT EXISTS (SELECT 1 FROM port_links l WHERE l.switch_port_id = sp.id) AND NOT EXISTS (SELECT 1 FROM patch_ports pp WHERE pp.switch_port_id = sp.id)))`, id, in.SpID)
}

func (a *API) portsV4PortMember(w http.ResponseWriter, r *http.Request) error {
	id, err := a.portsExists(r, "switch_ports", "switch port")
	if err != nil {
		return err
	}
	var member *int64
	var name *string
	err = a.DB.QueryRowContext(r.Context(), `SELECT m.id, m.name FROM port_links l JOIN ports p ON p.id = l.port_id JOIN members m ON m.id = p.member_id WHERE l.switch_port_id = ?`, id).Scan(&member, &name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	n := 0
	if member != nil {
		n = 1
	}
	return httpx.JSON(w, 200, portsObj("customer", portsObj("nb", n, "id", member, "name", name)))
}

func (a *API) portsV4PortLink(w http.ResponseWriter, r *http.Request) error {
	id, err := a.portsExists(r, "switch_ports", "switch port")
	if err != nil {
		return err
	}
	var link int64
	var state string
	err = a.DB.QueryRowContext(r.Context(), `SELECT id, state FROM port_links WHERE switch_port_id = ?`, id).Scan(&link, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.JSON(w, 200, []any{})
	}
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, portsObj("pi", portsObj("id", link, "status", portsStateCode[state], "statusText", portsStateName[state])))
}

// portsV4MemberSwitches lists the member's switches in the building of a patch
// panel.
func (a *API) portsV4MemberSwitches(w http.ResponseWriter, r *http.Request) error {
	id, err := a.portsExists(r, "members", "member")
	if err != nil {
		return err
	}
	var in struct {
		Panel int64 `json:"patch_panel_id"`
	}
	if err := portsV4Body(w, r, &in); err != nil {
		return err
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT DISTINCT s.id, s.name FROM ports p JOIN port_links l ON l.port_id = p.id JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id JOIN racks k ON k.id = s.rack_id
		WHERE p.member_id = ? AND k.facility_id = (SELECT pk.facility_id FROM patch_panels pa JOIN racks pk ON pk.id = pa.rack_id WHERE pa.id = ?) ORDER BY s.id`, id, in.Panel)
	out := portsObject{}
	_, err = collect(rs, err, func(rs *sql.Rows, _ *struct{}) error {
		var id int64
		var name string
		err := rs.Scan(&id, &name)
		out = append(out, portsPair{strconv.FormatInt(id, 10), portsObj("id", id, "name", name)})
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, portsObj("hasSwitches", len(out) > 0, "switches", portsOrList(out)))
}

func (a *API) portsV4Addresses(w http.ResponseWriter, r *http.Request) error {
	id, err := a.portsExists(r, "vlans", "VLAN")
	if err != nil {
		return err
	}
	lists := map[int][]portsObject{4: {}, 6: {}}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT a.family, a.id, a.address, a.vlan_id, pv.id FROM ip_addresses a LEFT JOIN port_vlans pv ON a.id IN (pv.ipv4_id, pv.ipv6_id) WHERE a.vlan_id = ? ORDER BY a.sort_key`, id)
	_, err = collect(rs, err, func(rs *sql.Rows, _ *struct{}) error {
		var family int
		var id, vlan int64
		var address string
		var holder *int64
		err := rs.Scan(&family, &id, &address, &vlan, &holder)
		lists[family] = append(lists[family], portsObj("id", id, "address", address, "vid", vlan, "vliid", holder))
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, portsObj("ipv4", lists[4], "ipv6", lists[6]))
}

func (a *API) portsV4UsedAcross(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		IP string `json:"ip"`
	}
	if err := portsV4Body(w, r, &in); err != nil {
		return err
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(in.IP))
	if err != nil {
		return portsField("ip", "ip")
	}
	rs, err := a.DB.QueryContext(r.Context(), `SELECT m.id, m.name, m.asn, m.display_name, p.id, pv.id, v.id, v.name, v.tag FROM ip_addresses a JOIN port_vlans pv ON a.id IN (pv.ipv4_id, pv.ipv6_id) JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id JOIN vlans v ON v.id = pv.vlan_id WHERE a.sort_key = ? ORDER BY pv.id`, ipam.Key(addr.Unmap()))
	out, err := collect(rs, err, func(rs *sql.Rows, o *portsObject) error {
		var member, port, attachment, vlan int64
		var asn *int64
		var name, short, vname string
		var tag int
		err := rs.Scan(&member, &name, &asn, &short, &port, &attachment, &vlan, &vname, &tag)
		*o = portsObj("cid", member, "cname", name, "cautsys", asn, "cabbreviatedname", short, "viid", port, "vliid", attachment, "vid", vlan, "vname", vname, "vnumber", tag)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, out)
}

package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/ipam"
	"peerloom/internal/yamljson"
)

// The endpoints in this file are read by switch automation, sFlow collectors
// and monitoring outside this program. Their paths, keys and number codes
// are a contract; the names differ from the rest of this API on purpose:
// a "virtual interface" is a port, a "physical interface" one of its links and
// a "VLAN interface" the use of a VLAN on a port.

// MountPortsV4 registers the endpoints below /admin/api/v4. The caller limits
// them to operators, by session or API key.
func (a *API) MountPortsV4(r chi.Router) {
	for path, build := range map[string]func(context.Context, *portsDevice) (any, error){
		"/provisioner/layer2interfaces/switch/{file}":      a.portsLayer2,
		"/provisioner/layer2interfaces/switch-name/{file}": a.portsLayer2,
		"/provisioner/vlans/switch-id/{file}":              a.portsV4VLANs,
		"/provisioner/vlans/switch-name/{file}":            a.portsV4VLANs,
		"/provisioner/switch/switch-id/{file}":             a.portsV4Switch,
		"/provisioner/switch/switch-name/{file}":           a.portsV4Switch,
		"/provisioner/layer3interfaces/switch-id/{file}":   a.portsLayer3,
		"/provisioner/layer3interfaces/switch-name/{file}": a.portsLayer3,
		"/provisioner/routing/switch-id/{file}":            a.portsRouting,
		"/provisioner/routing/switch-name/{file}":          a.portsRouting,
	} {
		handle(r, "GET", path, func(w http.ResponseWriter, r *http.Request) error {
			name, format, err := portsFormat(chi.URLParam(r, "file"))
			if err != nil {
				return err
			}
			d, err := a.portsDeviceFor(r.Context(), name, strings.Contains(path, "/switch-name/"))
			if err != nil {
				return err
			}
			body, err := build(r.Context(), d)
			if err != nil {
				return err
			}
			return portsWriteAs(w, format, body)
		})
	}
	handle(r, "GET", "/provisioner/switch/{file}", a.portsV4Lists("list", a.portsV4Switches))
	handle(r, "GET", "/provisioner/corebundle/{file}", a.portsV4Lists("list", a.portsV4Bundles))

	handle(r, "GET", "/switch/{id}/ports", a.portsV4SwitchPorts)
	handle(r, "GET", "/switch/{id}/core-bundles-status", a.portsV4BundleStatus)
	handle(r, "POST", "/switch/{id}/switch-port-for-ppp", a.portsV4ForPatching)
	handle(r, "POST", "/switch/{id}/switch-port-prewired", a.portsV4Prewired)
	handle(r, "GET", "/switch-port/{id}/customer", a.portsV4PortMember)
	handle(r, "GET", "/switch-port/{id}/physical-interface", a.portsV4PortLink)
	handle(r, "POST", "/customer/{id}/switches", a.portsV4MemberSwitches)
	handle(r, "GET", "/vlan/{id}/ip-addresses", a.portsV4Addresses)
	handle(r, "POST", "/vlan/ip-address/used-across-vlans", a.portsV4UsedAcross)
}

// portsMACsV4 registers the MAC address endpoints below /api/v4 that scripts of
// members use. The caller loads the user or the API key; the rules for members
// are the same as in the interface.
func (a *API) portsMACsV4(r chi.Router) {
	viewer := r.With(identity.Require(identity.Viewer))
	attachment := func(r *http.Request) (port, id int64, err error) {
		if id, err = idParam(r); err != nil {
			return 0, 0, err
		}
		var member int64
		err = a.DB.QueryRowContext(r.Context(), `SELECT p.id, p.member_id FROM port_vlans pv JOIN ports p ON p.id = pv.port_id WHERE pv.id = ?`, id).Scan(&port, &member)
		if errors.Is(err, sql.ErrNoRows) {
			err = httpx.NotFound("VLAN interface")
		} else if err == nil && !identity.From(r.Context()).CanSee(member) {
			err = errPortsForbidden // scripts of members have always got 403 here
		}
		return port, id, err
	}
	handle(viewer, "GET", "/v4/vlan-interfaces/{id}/l2-addresses", func(w http.ResponseWriter, r *http.Request) error {
		_, id, err := attachment(r)
		if err != nil {
			return err
		}
		rs, err := a.DB.QueryContext(r.Context(), `SELECT id, mac FROM port_macs WHERE port_vlan_id = ? ORDER BY id`, id)
		out, err := collect(rs, err, func(rs *sql.Rows, m *portsV4MAC) error { return rs.Scan(&m.ID, &m.MAC) })
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, map[string]any{"l2_addresses": out})
	})
	handle(viewer, "POST", "/v4/vlan-interfaces/{id}/l2-addresses", func(w http.ResponseWriter, r *http.Request) error {
		port, id, err := attachment(r)
		if err != nil {
			return err
		}
		var in struct {
			MAC string `json:"mac"`
		}
		if err := httpx.Decode(w, r, &in); err != nil {
			return err
		}
		p, mac, err := a.portsAddMAC(r.Context(), port, id, in.MAC)
		if err != nil {
			return err
		}
		out := portsV4MAC{MAC: mac}
		for _, v := range p.VLANs {
			for _, m := range v.MACs {
				if v.ID == id && m.MAC == mac {
					out.ID = m.ID
				}
			}
		}
		return httpx.JSON(w, 201, out)
	})
	handle(viewer, "DELETE", "/v4/vlan-interfaces/{id}/l2-addresses/{mac}", func(w http.ResponseWriter, r *http.Request) error {
		port, id, err := attachment(r)
		if err != nil {
			return err
		}
		mac, err := portsParam(r, "mac")
		if err != nil {
			return err
		}
		if _, err := a.portsDropMAC(r.Context(), port, id, mac); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

type portsV4MAC struct {
	ID  int64  `json:"id"`
	MAC string `json:"mac"`
}

// portsObject is a JSON object that keeps the order of its keys and can leave
// some out, which the readers of these files distinguish from null.
type portsObject []portsPair
type portsPair struct {
	key   string
	value any
}

func portsObj(pairs ...any) portsObject {
	o := make(portsObject, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		o = append(o, portsPair{pairs[i].(string), pairs[i+1]})
	}
	return o
}

func (o portsObject) with(pairs ...any) portsObject {
	return append(slices.Clone(o), portsObj(pairs...)...)
}

func (o portsObject) MarshalJSON() ([]byte, error) {
	b := &bytes.Buffer{}
	e := json.NewEncoder(b)
	e.SetEscapeHTML(false)
	b.WriteByte('{')
	for i, p := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := e.Encode(p.key); err != nil {
			return nil, err
		}
		b.WriteByte(':')
		if err := e.Encode(p.value); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// portsOrList writes an empty object as [], which the readers expect.
func portsOrList(o portsObject) any {
	if len(o) == 0 {
		return []any{}
	}
	return o
}

func portsFormat(file string) (name, format string, err error) {
	i := strings.LastIndexByte(file, '.')
	if i < 1 || (file[i+1:] != "json" && file[i+1:] != "yaml") {
		return "", "", httpx.NotFound("Endpoint")
	}
	return file[:i], file[i+1:], nil
}

func portsWriteAs(w http.ResponseWriter, format string, v any) error {
	b := &bytes.Buffer{}
	e := json.NewEncoder(b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "    ")
	if err := e.Encode(v); err != nil {
		return err
	}
	out, kind := b.Bytes(), "application/json"
	if format == "yaml" {
		var err error
		if out, err = yamljson.Convert(out); err != nil {
			return err
		}
		kind = "text/plain; charset=utf-8"
	}
	return portsWrite(w, kind, out)
}

func portsWrite(w http.ResponseWriter, kind string, body []byte) error {
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	_, err := w.Write(body)
	return err
}

func (a *API) portsV4Lists(name string, build func(context.Context) (any, error)) httpx.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		got, format, err := portsFormat(chi.URLParam(r, "file"))
		if err != nil {
			return err
		}
		if got != name {
			return httpx.NotFound("Endpoint")
		}
		body, err := build(r.Context())
		if err != nil {
			return err
		}
		return portsWriteAs(w, format, body)
	}
}

// portsDevice is the switch a provisioner file is for.
type portsDevice struct {
	id, infrastructure         int64
	name, hostname             string
	asn                        *int64
	loopback, loopbackName     string
	ipv4, ipv6, model, os      string
	mac, serial, polled, osVer string
	sealed                     string
	active                     bool
	uptime, engine             sql.NullInt64
}

func (a *API) portsDeviceFor(ctx context.Context, key string, byName bool) (*portsDevice, error) {
	where, arg := `id = ?`, any(key)
	if byName {
		where = `name = ?`
	} else if n, err := strconv.ParseInt(key, 10, 64); err == nil {
		arg = n
	}
	d := &portsDevice{}
	err := a.DB.QueryRowContext(ctx, `SELECT id, infrastructure_id, name, hostname, asn, coalesce(loopback_ip,''), coalesce(loopback_name,''), coalesce(mgmt_ipv4,''), coalesce(mgmt_ipv6,''), coalesce(model,''), coalesce(os,''), coalesce(mgmt_mac,''), coalesce(serial,''), coalesce(last_polled_at,''), coalesce(os_version,''), coalesce(snmp_community_enc,''), active, uptime_ticks, engine_time FROM switches WHERE `+where, arg).
		Scan(&d.id, &d.infrastructure, &d.name, &d.hostname, &d.asn, &d.loopback, &d.loopbackName, &d.ipv4, &d.ipv6, &d.model, &d.os, &d.mac, &d.serial, &d.polled, &d.osVer, &d.sealed, &d.active, &d.uptime, &d.engine)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &httpx.Error{Status: 404, Code: "not_found", Message: "Unknown switch"}
	}
	return d, err
}

func portsColons(mac string) string {
	mac = portsHex(mac)
	if len(mac) != 12 {
		return ""
	}
	return strings.Join([]string{mac[0:2], mac[2:4], mac[4:6], mac[6:8], mac[8:10], mac[10:12]}, ":")
}

func portsLive(state string) bool { return state == portsConnected || state == portsQuarantine }

// portsLayer2 describes the member and core interfaces of one switch.
func (a *API) portsLayer2(ctx context.Context, d *portsDevice) (any, error) {
	out := []portsObject{}
	rs, err := a.DB.QueryContext(ctx, `SELECT l.id, l.port_id, sp.role, l.state, EXISTS (SELECT 1 FROM core_links c WHERE l.id IN (c.link_a_id, c.link_b_id)) FROM switch_ports sp JOIN port_links l ON l.switch_port_id = sp.id WHERE sp.switch_id = ? ORDER BY sp.id`, d.id)
	type row struct {
		link, port  int64
		role, state string
		core        bool
	}
	rows, err := collect(rs, err, func(rs *sql.Rows, x *row) error { return rs.Scan(&x.link, &x.port, &x.role, &x.state, &x.core) })
	if err != nil {
		return nil, err
	}
	done := map[int64]bool{}
	for _, x := range rows {
		if done[x.port] || x.state == portsAwaiting {
			continue
		}
		var entries []portsObject
		switch {
		case x.role == "core" && x.core:
			entries, err = a.portsLayer2Core(ctx, d, x.port)
		case (x.role == "unset" || x.role == "peering") && !x.core:
			entries, err = a.portsLayer2Member(ctx, d, x.port)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		done[x.port] = true
		out = append(out, entries...)
	}
	return portsObj("layer2interfaces", out), nil
}

// portsHere keeps the links on this switch. An aggregate cannot span switches,
// so links elsewhere are left out and reported.
func portsHere(ctx context.Context, d *portsDevice, p *Port) []PortLink {
	var here []PortLink
	for _, l := range p.Links {
		if l.SwitchID != nil && *l.SwitchID == d.id {
			here = append(here, l)
		}
	}
	if p.LAG && len(here) != len(p.Links) {
		slog.WarnContext(ctx, "LAG has links on other switches", "port", p.ID, "switch", d.name)
	}
	return here
}

func portsNames(links []PortLink) []string {
	out := make([]string, len(links))
	for i, l := range links {
		out[i] = l.Name
	}
	return out
}

func portsLAGIndex(o portsObject, p *Port) portsObject {
	if p.LAGNumber != nil && *p.LAGNumber != 0 {
		return append(o, portsPair{"lagindex", *p.LAGNumber})
	}
	return o
}

func (a *API) portsLayer2Member(ctx context.Context, d *portsDevice, port int64) ([]portsObject, error) {
	p, err := portsLoad(ctx, a.DB, port)
	if err != nil || len(p.VLANs) == 0 {
		return nil, err
	}
	vlans := []portsObject{}
	for _, v := range p.VLANs {
		macs, ips := []string{}, portsObject{}
		for _, m := range v.MACs {
			macs = append(macs, portsColons(m.MAC))
		}
		if v.IPv4.Enabled && v.IPv4.Address != "" {
			ips = append(ips, portsPair{"ipv4", v.IPv4.Address})
		}
		if v.IPv6.Enabled && v.IPv6.Address != "" {
			ips = append(ips, portsPair{"ipv6", v.IPv6.Address})
		}
		vlans = append(vlans, portsObj("number", v.Tag, "vlaninterfaceid", v.ID, "macaddresses", macs, "ipaddresses", portsOrList(ips)))
	}
	base := portsLAGIndex(portsObj("type", "edge", "description", p.Member, "dot1q", p.Tagged, "virtualinterfaceid", p.ID, "lagframing", p.LAG), &p).with("vlans", vlans)
	here := portsHere(ctx, d, &p)
	link := func(l PortLink) []any {
		return []any{"shutdown", !portsLive(l.State), "status", l.State, "name", l.Name, "speed", l.SpeedMbps, "rate_limit", l.RateLimitMbps, "autoneg", l.Autoneg}
	}
	var out []portsObject
	if !p.LAG {
		for _, l := range here {
			if l.State != portsAwaiting {
				out = append(out, base.with(link(l)...))
			}
		}
		return out, nil
	}
	status, shut, all := portsIdle, true, true
	for _, l := range here {
		if l.State == portsConnected {
			status = portsConnected
		}
		shut, all = shut && !portsLive(l.State), all && l.State == portsQuarantine
	}
	if all {
		status = portsQuarantine
	}
	out = append(out, base.with("shutdown", shut, "status", status, "name", p.Bundle(), "lagmaster", true, "fastlacp", p.LACPFast, "lagmembers", portsNames(here)))
	for _, l := range here {
		out = append(out, base.with(link(l)...).with("lagmaster", false, "fastlacp", p.LACPFast))
	}
	return out, nil
}

// portsLayer2Core describes layer 2 LAGs between switches. The other kinds of
// core link carry addresses and appear in layer3interfaces.
func (a *API) portsLayer2Core(ctx context.Context, d *portsDevice, port int64) ([]portsObject, error) {
	p, err := portsLoad(ctx, a.DB, port)
	if err != nil || p.CoreBundle == nil {
		return nil, err
	}
	b, err := portsLoadCore(ctx, a.DB, p.CoreBundle.ID)
	if err != nil || b.Kind != "l2-lag" {
		return nil, err
	}
	rs, err := a.DB.QueryContext(ctx, `SELECT tag FROM vlans WHERE infrastructure_id = ? ORDER BY tag, id`, d.infrastructure)
	tags, err := collect(rs, err, func(rs *sql.Rows, n *int) error { return rs.Scan(n) })
	if err != nil {
		return nil, err
	}
	vlans := []portsObject{}
	for _, t := range tags {
		vlans = append(vlans, portsObj("number", t, "macaddresses", []string{}))
	}
	base := portsLAGIndex(portsObj("type", "core", "description", b.Description, "dot1q", p.Tagged, "stp", b.STP, "cost", b.Cost, "preference", b.Preference, "virtualinterfaceid", p.ID, "corebundleid", b.ID, "lagframing", p.LAG), &p).with("vlans", vlans)
	here := portsHere(ctx, d, &p)
	on := map[int64]bool{} // by switch port
	for _, l := range b.Links {
		on[l.PortA], on[l.PortB] = l.Enabled, l.Enabled
	}
	shut := true
	var members []portsObject
	for _, l := range here {
		// A member is shut when the bundle, its link or its own state says so.
		down := !(b.Enabled && l.SwitchPortID != nil && on[*l.SwitchPortID] && portsLive(l.State))
		shut = shut && down
		members = append(members, base.with("shutdown", down, "name", l.Name, "lagmaster", false, "fastlacp", p.LACPFast, "autoneg", l.Autoneg, "speed", l.SpeedMbps))
	}
	return append([]portsObject{base.with("shutdown", shut, "name", p.Bundle(), "lagmaster", true, "fastlacp", p.LACPFast, "lagmembers", portsNames(here))}, members...), nil
}

func (a *API) portsV4VLANs(ctx context.Context, d *portsDevice) (any, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT name, tag, private, config_name FROM vlans WHERE infrastructure_id = ? ORDER BY config_name`, d.infrastructure)
	out, err := collect(rs, err, func(rs *sql.Rows, o *portsObject) error {
		var name, config string
		var tag int
		var private bool
		err := rs.Scan(&name, &tag, &private, &config)
		*o = portsObj("name", name, "tag", tag, "private", private, "config_name", config)
		return err
	})
	return portsObj("vlans", out), err
}

func (a *API) portsV4Switches(ctx context.Context) (any, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT s.name, s.id, i.name, s.active FROM switches s JOIN infrastructures i ON i.id = s.infrastructure_id ORDER BY i.id, s.id`)
	out, err := collect(rs, err, func(rs *sql.Rows, o *portsObject) error {
		var name, infrastructure string
		var id int64
		var active bool
		err := rs.Scan(&name, &id, &infrastructure, &active)
		*o = portsObj("name", name, "id", id, "infrastructure", infrastructure, "active", active)
		return err
	})
	return portsObj("switches", out), err
}

func (a *API) portsV4Switch(ctx context.Context, d *portsDevice) (any, error) {
	o := portsObject{}
	put := func(key, value string) {
		if value != "" {
			o = append(o, portsPair{key, value})
		}
	}
	put("name", d.name)
	if d.asn != nil {
		o = append(o, portsPair{"asn", *d.asn})
	}
	put("hostname", d.hostname)
	put("loopback_ip", d.loopback)
	put("loopback_name", d.loopbackName)
	put("ipv4addr", d.ipv4)
	put("ipv6addr", d.ipv6)
	put("model", d.model)
	o = append(o, portsPair{"active", d.active})
	put("os", d.os)
	o = append(o, portsPair{"id", d.id})
	put("macaddress", portsColons(d.mac))
	put("serial", d.serial)
	if t, err := time.Parse(time.RFC3339, d.polled); err == nil {
		put("lastpolled", t.Format("2006-01-02T15:04:05-07:00"))
	}
	put("osversion", d.osVer)
	community, err := a.Box.Open(fmt.Sprintf("switch:%d:snmp", d.id), d.sealed)
	if err != nil {
		return nil, err
	}
	put("snmpcommunity", community)
	return portsObj("switch", o), nil
}

// portsCoreEnd is one end of a core link as seen from a switch.
type portsCoreEnd struct {
	bundle       CoreBundle
	link         *CoreLink // nil for the aggregate of a layer 3 LAG
	local        netip.Prefix
	remote       netip.Addr
	remoteSwitch int64
	port         int64 // the port that owns this side
	names        []string
}

// portsCoreEnds lists the addressed core links of a switch, first where it is
// side A, then where it is side B.
func (a *API) portsCoreEnds(ctx context.Context, d *portsDevice) ([]portsCoreEnd, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT DISTINCT c.bundle_id FROM core_links c JOIN core_bundles b ON b.id = c.bundle_id JOIN port_links l ON l.id IN (c.link_a_id, c.link_b_id) JOIN switch_ports sp ON sp.id = l.switch_port_id WHERE sp.switch_id = ? AND b.kind <> 'l2-lag' ORDER BY c.bundle_id`, d.id)
	ids, err := collect(rs, err, func(rs *sql.Rows, id *int64) error { return rs.Scan(id) })
	if err != nil {
		return nil, err
	}
	var bundles []CoreBundle
	for _, id := range ids {
		b, err := portsLoadCore(ctx, a.DB, id)
		if err != nil {
			return nil, err
		}
		bundles = append(bundles, b)
	}
	var out []portsCoreEnd
	for side := range 2 {
		for _, b := range bundles {
			mine, other := b.A, b.B
			if side == 1 {
				mine, other = b.B, b.A
			}
			if mine.SwitchID != d.id {
				continue
			}
			add := func(subnet string, link *CoreLink, names []string) {
				p, err := netip.ParsePrefix(subnet)
				if err != nil {
					return // no address, nothing to configure
				}
				x, y := ipam.Ends(p)
				if side == 1 {
					x, y = y, x
				}
				out = append(out, portsCoreEnd{b, link, x, y.Addr(), other.SwitchID, mine.PortID, names})
			}
			// The names are what the device calls its interfaces.
			rs, err := a.DB.QueryContext(ctx, `SELECT sp.id, sp.name FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id WHERE l.port_id = ? ORDER BY l.id`, mine.PortID)
			names := map[int64]string{}
			all, err := collect(rs, err, func(rs *sql.Rows, s *string) error {
				var id int64
				err := rs.Scan(&id, s)
				names[id] = *s
				return err
			})
			if err != nil {
				return nil, err
			}
			if b.Kind == "l3-lag" {
				add(b.Subnet, nil, all)
				continue
			}
			for i := range b.Links {
				l := &b.Links[i]
				id := l.PortA
				if side == 1 {
					id = l.PortB
				}
				add(l.Subnet, l, []string{names[id]})
			}
		}
	}
	return out, nil
}

func (a *API) portsLayer3(ctx context.Context, d *portsDevice) (any, error) {
	ends, err := a.portsCoreEnds(ctx, d)
	if err != nil {
		return nil, err
	}
	out := []portsObject{}
	for _, e := range ends {
		b := e.bundle
		if e.link != nil {
			out = append(out, portsObj("ipv4", e.local.String(), "description", b.Description, "bfd", e.link.BFD, "speed", b.SpeedMbps, "name", e.names[0], "autoneg", b.Autoneg, "shutdown", !(b.Enabled && e.link.Enabled)))
			continue
		}
		side := b.A
		if e.port == b.B.PortID {
			side = b.B
		}
		// The address belongs to the aggregate, so it is written once.
		out = append(out, portsObj("ipv4", e.local.String(), "description", b.Description, "bfd", b.BFD, "speed", b.SpeedMbps, "name", portsBundle(side.LAGName, side.LAGNumber), "autoneg", b.Autoneg, "shutdown", !(b.Enabled && b.Active > 0), "lagmembers", e.names))
	}
	if d.loopback != "" && d.loopbackName != "" {
		out = append(out, portsObj("description", "Loopback interface", "loopback", true, "ipv4", d.loopback+"/32", "name", d.loopbackName, "shutdown", false))
	}
	return portsObj("layer3interfaces", out), nil
}

func (a *API) portsRouting(ctx context.Context, d *portsDevice) (any, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT loopback_ip FROM switches WHERE infrastructure_id = ? AND id <> ? AND active = 1 AND coalesce(loopback_ip,'') <> '' ORDER BY id`, d.infrastructure, d.id)
	flood, err := collect(rs, err, func(rs *sql.Rows, s *string) error { return rs.Scan(s) })
	if err != nil {
		return nil, err
	}
	ends, err := a.portsCoreEnds(ctx, d)
	if err != nil {
		return nil, err
	}
	var neighbors, adjacent portsObject
	put := func(o *portsObject, key string, value any) {
		for i := range *o {
			if (*o)[i].key == key {
				(*o)[i].value = value
				return
			}
		}
		*o = append(*o, portsPair{key, value})
	}
	for _, e := range ends {
		var name string
		var asn *int64
		if err := a.DB.QueryRowContext(ctx, `SELECT name, asn FROM switches WHERE id = ?`, e.remoteSwitch).Scan(&name, &asn); err != nil {
			return nil, err
		}
		b := e.bundle
		on := b.Enabled && ((e.link == nil && b.Active > 0) || (e.link != nil && e.link.Enabled))
		put(&neighbors, e.remote.String(), portsObj("description", name, "remote_as", asn, "cost", b.Cost, "preference", b.Preference, "enabled", on))
		if asn != nil {
			put(&adjacent, strconv.FormatInt(*asn, 10), portsObj("description", name, "asn", *asn, "cost", b.Cost, "preference", b.Preference))
		}
	}
	var peers any
	if len(neighbors) > 0 {
		peers = neighbors
	}
	var routerID any
	if d.loopback != "" {
		routerID = d.loopback
	}
	return portsObj("bgp", portsObj("floodlist", flood, "adjacentasns", portsOrList(adjacent), "routerid", routerID, "local_as", d.asn, "out", portsObj("pg-ebgp-ipv4-ixp", portsObj("neighbors", peers)))), nil
}

var portsKindCode = map[string]int{"ecmp": 1, "l2-lag": 2, "l3-lag": 3}

func portsPrettyBits(bits int64) string {
	v, i := float64(bits), 0
	for v >= 1000 && i < 4 {
		v, i = v/1000, i+1
	}
	return strconv.FormatFloat(math.Round(v), 'f', -1, 64) + []string{"bits", "K", "M", "G", "T"}[i]
}

func (a *API) portsV4Bundles(ctx context.Context) (any, error) {
	rs, err := a.DB.QueryContext(ctx, `SELECT id FROM core_bundles ORDER BY id`)
	ids, err := collect(rs, err, func(rs *sql.Rows, id *int64) error { return rs.Scan(id) })
	if err != nil {
		return nil, err
	}
	out := []portsObject{}
	for _, id := range ids {
		b, err := portsLoadCore(ctx, a.DB, id)
		if err != nil {
			return nil, err
		}
		bits := int64(len(b.Links)) * b.SpeedMbps * 1_000_000
		links := []int64{}
		for _, l := range b.Links {
			links = append(links, l.ID)
		}
		name := func(s CoreSide) any {
			if s.Switch == "" {
				return nil
			}
			return s.Switch
		}
		o := portsObj("id", b.ID, "description", b.Description, "graphtitle", b.GraphTitle, "cost", b.Cost, "preference", b.Preference, "enabled", b.Enabled, "type", portsKindCode[b.Kind],
			"switchsidea", name(b.A), "switchsideb", name(b.B), "bandwidth", bits, "prettybandwidth", portsPrettyBits(bits))
		if b.A.SwitchID != 0 {
			var infrastructure int64
			if err := a.DB.QueryRowContext(ctx, `SELECT infrastructure_id FROM switches WHERE id = ?`, b.A.SwitchID).Scan(&infrastructure); err != nil {
				return nil, err
			}
			o = append(o, portsPair{"infrastructure", infrastructure})
		}
		out = append(out, append(o, portsPair{"corelinks", links}))
	}
	return portsObj("corebundles", out), nil
}

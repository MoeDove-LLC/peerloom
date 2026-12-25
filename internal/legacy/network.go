package legacy

import (
	"database/sql"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

func (im *importer) places() error {
	primary := false
	if err := im.each("infrastructure", "infrastructures", func(r *row) error {
		main := r.bool("isPrimary")
		if main && primary {
			main = false
			r.warn("was a second primary infrastructure; no longer marked as primary")
		}
		primary = primary || main
		name := first(r.text("name"), r.text("shortname"), "Infrastructure "+r.key)
		return im.put("infrastructures", cols{"id": r.int("id"), "name": im.unique(r, "infrastructures", name), "short_name": im.unique(r, "infrastructures.short", first(r.text("shortname"), name)), "is_primary": main,
			"country": r.country("country"), "peeringdb_id": r.positive("peeringdb_ix_id"), "ixf_id": r.positive("ixf_ix_id"), "hide_from_ixf": r.bool("exclude_from_ixf_export"), "notes": r.opt("notes")})
	}); err != nil {
		return err
	}
	if err := im.each("location", "facilities", func(r *row) error {
		name := first(r.text("name"), r.text("shortname"), "Facility "+r.key)
		short := im.unique(r, "facilities", first(r.text("shortname"), name))
		return im.put("facilities", cols{"id": r.int("id"), "name": name, "short_name": short, "tag": first(r.text("tag"), short), "address": r.opt("address"), "city": r.opt("city"), "country": r.country("country"),
			"noc_phone": r.opt("nocphone"), "noc_email": r.email("nocemail"), "office_phone": r.opt("officephone"), "office_email": r.email("officeemail"), "peeringdb_id": r.positive("pdb_facility_id"), "notes": r.opt("notes")})
	}); err != nil {
		return err
	}
	if err := im.each("cabinet", "racks", func(r *row) error {
		facility, err := im.parent(r, "locationid", "location", "facilities")
		if err != nil {
			return err
		}
		from := r.code("u_counts_from", map[int64]string{0: "", 1: "top", 2: "bottom"}, "", "")
		return im.put("racks", cols{"id": r.int("id"), "facility_id": facility, "name": im.unique(r, fmt.Sprint("racks", facility), first(r.text("name"), "Rack "+r.key)),
			"colo_reference": r.opt("colocation", "cololocation"), "height": r.positive("height"), "kind": r.opt("type"), "u_from": orNil(from), "notes": r.opt("notes")})
	}); err != nil {
		return err
	}
	return im.each("vendor", "vendors", func(r *row) error {
		// The prefix is not trimmed: some platforms need "Port-channel 1".
		return im.put("vendors", cols{"id": r.int("id"), "name": im.unique(r, "vendors", first(r.text("name"), r.text("shortname"), "Vendor "+r.key)), "short_name": r.opt("shortname"), "lag_prefix": orNil(r.raw("bundle_name"))})
	})
}

func (im *importer) switches() error {
	loopbacks := map[string]bool{}
	if err := im.each("switch", "switches", func(r *row) error {
		id := r.int("id")
		rack, err := im.parent(r, "cabinetid", "cabinet", "racks")
		if err != nil {
			return err
		}
		vendor, err := im.parent(r, "vendorid", "vendor", "vendors")
		if err != nil {
			return err
		}
		infra, err := im.parent(r, "infrastructure", "infrastructure", "infrastructures")
		if err != nil {
			return err
		}
		active := r.bool("active")
		if r.isNull("active") {
			active = true
			r.warn("did not say whether it is in use; stored as active")
		}
		loop := r.addr(0, "loopback_ip")
		if s := str(loop); s != "" && loopbacks[s] {
			loop = nil
			r.warn("loopback address is already used by another switch; left empty")
		} else {
			loopbacks[s] = true
		}
		var ticks any // hundredths of a second, as switches count
		if n := r.int("snmp_system_uptime"); n > 0 {
			ticks = n * 100
		}
		community := r.raw("snmppasswd")
		name := im.unique(r, "switches", first(r.text("name"), r.text("hostname"), "Switch "+r.key))
		four := r.addr(4, "ipv4addr")
		return im.put("switches", cols{"id": id, "infrastructure_id": infra, "rack_id": rack, "vendor_id": vendor, "name": name, "hostname": first(r.text("hostname"), str(four), name),
			"mgmt_ipv4": four, "mgmt_ipv6": r.addr(6, "ipv6addr"), "mgmt_mac": r.mac("mgmt_mac_address"), "snmp_community_enc": orNil(im.box.Seal(fmt.Sprintf(switchPlace, id), community)),
			"model": r.opt("model"), "serial": r.opt("serialNumber"), "os": r.opt("os"), "os_version": r.opt("osVersion"), "os_date": r.at("osDate"), "active": active, "poll": !r.has("poll") || r.bool("poll"),
			"last_polled_at": r.at("lastPolled"), "supports_mau": r.tri("mauSupported"), "uptime_ticks": ticks, "engine_time": r.positive("snmp_engine_time"), "engine_boots": r.positive("snmp_engine_boots"),
			"asn": r.asn("asn"), "loopback_ip": loop, "loopback_name": r.opt("loopback_name"), "notes": r.opt("notes")})
	}); err != nil {
		return err
	}

	// Two rows for one interface index happen after a port was renumbered. The
	// one polled last is the real one.
	type slot struct{ sw, index int64 }
	best, polled := map[slot]int64{}, map[int64]string{}
	if err := im.preview("switchport", func(r *row) {
		k := slot{r.int("switchid"), r.int("ifIndex")}
		if k.index <= 0 {
			return
		}
		at := str(r.at("lastSnmpPoll"))
		if old, ok := best[k]; !ok || at >= polled[old] {
			best[k] = r.int("id")
		}
		polled[r.int("id")] = at
	}); err != nil {
		return err
	}
	return im.each("switchport", "switch_ports", func(r *row) error {
		id, sw := r.int("id"), r.int("switchid")
		if !im.known("switch", sw) {
			return r.skip("belongs to no switch")
		}
		index := r.positive("ifIndex")
		if n, ok := index.(int64); ok && best[slot{sw, n}] != id {
			index = nil
			r.warn("shares its interface index with a port polled more recently; index removed")
		}
		var changed any
		if n := r.int("ifLastChange"); n > 0 {
			changed = stamp(time.Unix(n, 0))
		}
		optic := map[string]any{"type": r.optic("mauType"), "state": r.optic("mauState"), "availability": r.optic("mauAvailability"), "jack": r.optic("mauJacktype"),
			"autonegSupported": r.tri("mauAutoNegSupported"), "autonegEnabled": r.tri("mauAutoNegAdminState")}
		return im.put("switch_ports", cols{"id": id, "switch_id": sw, "name": first(r.text("name"), r.text("ifName"), "Port "+r.key), "if_name": r.opt("ifName"), "if_alias": r.opt("ifAlias"), "if_index": index,
			"role":   first(r.code("type", map[int64]string{0: "unset", 1: "peering", 2: "monitor", 3: "core", 4: "other", 5: "management", 6: "fanout", 7: "reseller"}, "unset", "unset")),
			"active": r.bool("active"), "speed_mbps": r.positive("ifHighSpeed"), "mtu": r.positive("ifMtu"), "mac": r.mac("ifPhysAddress"), "admin_state": r.positive("ifAdminStatus"), "oper_state": r.positive("ifOperStatus"),
			"last_change_at": changed, "last_polled_at": r.at("lastSnmpPoll"), "lag_if_index": r.positive("lagIfIndex"), "mau": object(optic)})
	})
}

// switchPlace must match where the switch pages open the credential.
const switchPlace = "switch:%d:snmp"

// tri keeps the difference between "no" and "not known".
func (r *row) tri(name string) any {
	if r.text(name) == "" {
		return nil
	}
	return r.bool(name)
}

func (r *row) optic(name string) string {
	if s := r.text(name); s != "(empty)" {
		return s
	}
	return ""
}

var notConfigName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func (im *importer) vlans() error {
	named := map[string]bool{}
	config := func(infra int64, name string) bool {
		k := fmt.Sprint(infra, "/", name)
		if named[k] {
			return false
		}
		named[k] = true
		return true
	}
	// Names chosen by a person come first, so a derived one never takes them.
	if err := im.preview("vlan", func(r *row) {
		if s := r.text("config_name"); s != "" {
			config(r.int("infrastructureid"), s)
		}
	}); err != nil {
		return err
	}
	if err := im.each("vlan", "vlans", func(r *row) error {
		id, tag := r.int("id"), r.int("number")
		if tag < 1 || tag > 4094 {
			im.block("VLAN %d (%s) has the tag %q; a tag is a number from 1 to 4094", id, r.text("name"), r.text("number"))
			return r.skip("has no valid tag")
		}
		infra, err := im.parent(r, "infrastructureid", "infrastructure", "infrastructures")
		if err != nil {
			return err
		}
		name := first(r.text("name"), fmt.Sprint("VLAN ", tag))
		code := r.text("config_name")
		if code == "" {
			base := strings.Trim(notConfigName.ReplaceAllString(strings.ToLower(name), "-"), "-_")
			base = first(cut(base, 24), fmt.Sprint("vlan", tag))
			for n := 0; code == "" || !config(infra, code); n++ {
				code = base
				if n == 1 {
					code = fmt.Sprint(base, "-", id)
				} else if n > 1 {
					code = fmt.Sprint(base, "-", id, "-", n)
				}
			}
			r.warn("had no name for generated files; one was made from its label")
		}
		private := r.bool("private")
		export := !private && (!r.has("export_to_ixf") || r.bool("export_to_ixf"))
		im.vlanName[id] = name
		return im.put("vlans", cols{"id": id, "infrastructure_id": infra, "name": name, "tag": tag, "config_name": code, "private": private, "in_matrix": r.bool("peering_matrix"), "in_peering_tool": r.bool("peering_manager"),
			"export_ixf": export, "notes": r.opt("notes")})
	}); err != nil {
		return err
	}
	seen := map[string]bool{}
	return im.each("networkinfo", "subnets", func(r *row) error {
		vlan, family := r.int("vlanid"), r.int("protocol")
		if !im.known("vlan", vlan) {
			return r.skip("belongs to no VLAN")
		}
		p, moved, ok := subnet(r.text("network") + "/" + r.text("masklen"))
		if !ok || (family != 4 && family != 6) || p.Addr().Is4() != (family == 4) {
			return r.skip("is not a valid subnet of its family")
		}
		k := fmt.Sprint(vlan, "/", family)
		if seen[k] {
			return r.skip("repeats the family of its VLAN; the first subnet was used, as before")
		}
		seen[k] = true
		if moved {
			r.warn("network address had host bits set; they were cleared")
		}
		return im.put("subnets", cols{"vlan_id": vlan, "family": family, "prefix": p.String()})
	})
}

// preview reads a table without accounting for it, to decide something that
// depends on all of its rows.
func (im *importer) preview(table string, fn func(*row)) error {
	cols, ok := im.src.tables()[table]
	if !ok {
		return nil
	}
	cur := newCursor(cols)
	return im.src.each(im.ctx, table, func(v []sql.NullString) error {
		r := &row{cursor: cur, im: im, t: &Table{}, v: v}
		fn(r)
		return im.ctx.Err()
	})
}

// addressFact is one pool entry. The two source tables number independently,
// so IPv6 entries move behind the IPv4 ones.
type addressFact struct {
	id, vlan int64
	addr     netip.Addr
	usedBy   int64
}

func sortKey(a netip.Addr) []byte { b := a.As16(); return b[:] }

type spot struct {
	vlan int64
	addr netip.Addr
}

func (im *importer) addresses() error {
	var offset, last int64
	for _, family := range []int{4, 6} {
		err := im.each(fmt.Sprintf("ipv%daddress", family), "ip_addresses", func(r *row) error {
			old, vlan := r.int("id"), r.int("vlanid")
			a, ok := parseAddr(r.text("address"))
			if !ok || a.Is4() != (family == 4) {
				return r.skip("is not a valid address")
			}
			f := &addressFact{id: old + offset, vlan: vlan, addr: a}
			last = max(last, f.id)
			if !im.known("vlan", vlan) {
				// An interface may still use it, and then names the VLAN.
				im.address[family][old] = f
				f.id = 0
				return r.skip("belongs to no VLAN")
			}
			if other := im.pool[spot{vlan, a}]; other != nil {
				im.address[family][old] = other
				return r.skip("is the same address as another entry, only written differently")
			}
			im.address[family][old] = f
			im.pool[spot{vlan, a}] = f
			return im.put("ip_addresses", cols{"id": f.id, "vlan_id": vlan, "family": family, "address": a.String(), "sort_key": sortKey(a)})
		})
		if err != nil {
			return err
		}
		if family == 4 {
			offset = last
			if offset > 0 && im.rep.table("ipv6address") == nil {
				im.rep.Notes = append(im.rep.Notes, fmt.Sprintf("IPv4 and IPv6 addresses share one table now. IPv4 entries kept their numbers; %d was added to the numbers of IPv6 entries.", offset))
			}
		}
	}
	im.lastAddress = last
	return nil
}

// assign finds the pool entry for an interface on a VLAN. The older system let
// an interface use an entry of another VLAN; here both must agree.
func (im *importer) assign(r *row, family int, vlan int64) (any, error) {
	column := fmt.Sprintf("ipv%daddressid", family)
	old := r.int(column)
	if old == 0 {
		return nil, nil
	}
	f := im.address[family][old]
	if f == nil {
		r.warn(column + " names a missing address; left empty")
		return nil, nil
	}
	if f.vlan != vlan || f.id == 0 {
		at := spot{vlan, f.addr}
		if im.pool[at] == nil {
			im.lastAddress++
			im.pool[at] = &addressFact{id: im.lastAddress, vlan: vlan, addr: f.addr}
			if err := im.put("ip_addresses", cols{"id": im.lastAddress, "vlan_id": vlan, "family": family, "address": f.addr.String(), "sort_key": sortKey(f.addr)}); err != nil {
				return nil, err
			}
		}
		f = im.pool[at]
		r.warn("used an address listed under another VLAN; the address was added to its own VLAN")
	}
	if f.usedBy != 0 {
		im.block("%s is used by the VLAN interfaces %d and %s; keep it on one of them", f.addr, f.usedBy, r.key)
		return nil, nil
	}
	f.usedBy = r.int("id")
	return f.id, nil
}

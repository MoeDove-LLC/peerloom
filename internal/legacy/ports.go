package legacy

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

func (im *importer) ports() error {
	return im.each("virtualinterface", "ports", func(r *row) error {
		id, member := r.int("id"), r.int("custid")
		if !im.known("cust", member) {
			return r.skip("belongs to no member")
		}
		im.portMember[id] = member
		return im.put("ports", cols{"id": id, "member_id": member, "name": orNil(r.raw("name")), "description": r.opt("description"), "mtu": r.positive("mtu"), "tagged": r.bool("trunk"),
			"lag_number": r.positive("channelgroup"), "lag": r.bool("lag_framing"), "lacp_fast": r.bool("fastlacp"), "created_at": r.created("created_at")})
	})
}

func (im *importer) links() error {
	fanout := map[int64]int64{}
	if err := im.each("physicalinterface", "port_links", func(r *row) error {
		id, port := r.int("id"), r.int("virtualinterfaceid")
		if !im.known("virtualinterface", port) {
			return r.skip("belongs to no port")
		}
		if n := r.int("fanout_physical_interface_id"); n != 0 {
			fanout[id] = n
		}
		state := r.code("status", map[int64]string{1: "connected", 2: "disabled", 3: "notconnected", 4: "awaitingxconnect", 5: "quarantine"}, "", "notconnected")
		if state == "" {
			state = "notconnected"
			r.warn("had no state; stored as not connected")
		}
		duplex := strings.ToLower(r.text("duplex"))
		if duplex != "half" {
			duplex = "full"
		}
		return im.put("port_links", cols{"id": id, "port_id": port, "switch_port_id": im.link(r, "switchportid", "switchport"), "state": state, "speed_mbps": r.positive("speed"), "rate_limit_mbps": r.positive("rate_limit"),
			"duplex": duplex, "autoneg": !r.has("autoneg") || r.bool("autoneg"), "notes": r.opt("notes")})
	}); err != nil {
		return err
	}
	t := im.rep.table("physicalinterface")
	for id, other := range fanout {
		if !im.known("physicalinterface", other) || other == id || !im.known("physicalinterface", id) {
			t.Warn.add("fan-out link names no other link; removed", fmt.Sprint(id))
			continue
		}
		if _, err := im.tx.ExecContext(im.ctx, `UPDATE port_links SET fanout_link_id = ? WHERE id = ?`, other, id); err != nil {
			return err
		}
	}
	return im.sameLAG()
}

// sameLAG names ports that share a LAG number on a switch. Either one may be
// right, so both are kept as they were.
func (im *importer) sameLAG() error {
	rs, err := im.tx.QueryContext(im.ctx, `SELECT s.name, p.lag_number, p.id, m.display_name FROM ports p JOIN members m ON m.id = p.member_id JOIN port_links l ON l.port_id = p.id JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id
		WHERE p.lag_number IS NOT NULL GROUP BY s.id, p.lag_number, p.id ORDER BY s.name, s.id, p.lag_number, p.id`)
	if err != nil {
		return err
	}
	defer rs.Close()
	var place string
	var same []string
	flush := func() {
		if len(same) > 1 {
			many := "Two ports use"
			if len(same) > 2 {
				many = fmt.Sprint(len(same), " ports use")
			}
			im.todo("%s the same LAG number on one switch, which the switch cannot do. Change one of them: %s: %s.", many, place, strings.Join(same, " and "))
		}
		same = nil
	}
	for rs.Next() {
		var sw, member string
		var number, id int64
		if err := rs.Scan(&sw, &number, &id, &member); err != nil {
			return err
		}
		if at := fmt.Sprintf("%s, LAG %d", sw, number); at != place {
			flush()
			place = at
		}
		same = append(same, fmt.Sprintf("port %d (%s)", id, member))
	}
	flush()
	return rs.Err()
}

func (im *importer) attachments() error {
	return im.each("vlaninterface", "port_vlans", func(r *row) error {
		id, port, vlan := r.int("id"), r.int("virtualinterfaceid"), r.int("vlanid")
		if !im.known("virtualinterface", port) {
			return r.skip("belongs to no port")
		}
		if !im.known("vlan", vlan) {
			return r.skip("names a missing VLAN")
		}
		im.attached[id] = vlan
		if !slices.Contains(im.portVLANs[port], vlan) {
			im.portVLANs[port] = append(im.portVLANs[port], vlan)
		}
		// Keep a client that the routers did not filter as it was, but say it,
		// because it lets any prefix through.
		if r.bool("rsclient") && !r.bool("irrdbfilter") {
			if r.isNull("irrdbfilter") {
				r.warn("route-server client without a decision on IRR filtering; it stays unfiltered, as before")
			} else {
				r.warn("route-server client with IRR filtering switched off; it stays unfiltered, as before")
			}
		}
		v := cols{"id": id, "port_id": port, "vlan_id": vlan, "rs_client": r.bool("rsclient"), "irr_filter": r.bool("irrdbfilter"), "allow_more_specifics": r.bool("rsmorespecifics"), "as112_client": r.bool("as112client"),
			"multicast": r.bool("mcastenabled"), "busy_host": r.bool("busyhost"), "notes": r.opt("notes")}
		for _, family := range []int{4, 6} {
			f := fmt.Sprintf("ipv%d", family)
			address, err := im.assign(r, family, vlan)
			if err != nil {
				return err
			}
			on := r.bool(f + "enabled")
			if on && address == nil {
				on = false
				r.warn("IPv" + f[3:] + " was on without an address, so it had no session; stored as off")
			}
			limit := r.positive(f + "maxbgpprefix")
			if !r.has(f + "maxbgpprefix") {
				limit = r.positive("maxbgpprefix") // one limit for both families, until the older system split it
			}
			secret := r.raw(f + "bgpmd5secret")
			switch {
			case strings.ContainsFunc(secret, func(c rune) bool { return c == '"' || unicode.IsControl(c) || c == unicode.ReplacementChar }):
				r.warn("IPv" + f[3:] + " MD5 key holds a character BIRD cannot read; no configuration can be generated until it is changed")
			case len(secret) > 80:
				// Linux takes 80 bytes. BIRD 2 only fails to open the session,
				// but BIRD 3 stops with a crash and takes every session along.
				r.warn("IPv" + f[3:] + " MD5 key is longer than 80 bytes, which crashes BIRD 3. The session is left out of the router configuration until the key is changed")
			}
			v[f+"_enabled"], v[f+"_id"], v[f+"_hostname"], v[f+"_max_prefixes"] = on, address, r.opt(f+"hostname"), limit
			v[f+"_md5_enc"] = orNil(im.box.Seal(fmt.Sprintf("port_vlan:%d:%s_md5", id, f), secret))
			v[f+"_ping"], v[f+"_monitor_bgp"] = r.bool(f+"canping"), r.bool(f+"monitorrcbgp")
		}
		return im.put("port_vlans", v)
	})
}

func (im *importer) macs() error {
	owner := map[string]string{}
	if err := im.each("l2address", "port_macs", func(r *row) error {
		at := r.int("vlan_interface_id")
		vlan, ok := im.attached[at]
		if !ok {
			return r.skip("belongs to no VLAN interface")
		}
		mac, ok := parseMAC(r.text("mac"))
		if !ok {
			return r.skip("is not a MAC address")
		}
		k := fmt.Sprint(vlan, mac)
		if owner[k] != "" {
			return r.skip("repeats a MAC address that is already configured on the same VLAN")
		}
		owner[k] = r.key
		return im.put("port_macs", cols{"id": r.int("id"), "port_vlan_id": at, "vlan_id": vlan, "mac": mac, "created_at": r.created("created_at", "created", "firstseen")})
	}); err != nil {
		return err
	}
	seen := map[string]bool{}
	if err := im.each("macaddress", "learned_macs", func(r *row) error {
		port := r.int("virtualinterfaceid")
		vlans := im.portVLANs[port]
		if len(vlans) != 1 {
			// The older system did not record on which VLAN it saw the address.
			return r.skip("does not say on which VLAN it was seen; the next collection finds it again")
		}
		mac, ok := parseMAC(r.text("mac"))
		if !ok {
			return r.skip("is not a MAC address")
		}
		k := fmt.Sprint(port, "/", mac)
		if seen[k] {
			return r.skip("repeats another row")
		}
		seen[k] = true
		firstSeen := r.created("firstseen", "created_at", "lastseen")
		return im.put("learned_macs", cols{"port_id": port, "vlan_id": vlans[0], "mac": mac, "first_seen": firstSeen, "last_seen": first(str(r.at("lastseen")), firstSeen)})
	}); err != nil {
		return err
	}
	known := map[string]bool{}
	if err := im.each("oui", "oui", func(r *row) error {
		prefix := strings.ToLower(r.text("oui"))
		if len(prefix) != 6 || strings.Trim(prefix, "0123456789abcdef") != "" || known[prefix] {
			return r.skip("is not a vendor prefix")
		}
		known[prefix] = true
		return im.put("oui", cols{"prefix": prefix, "organisation": r.text("organisation")})
	}); err != nil {
		return err
	}
	targets := map[string]bool{}
	return im.each("sflow_receiver", "sflow_targets", func(r *row) error {
		port, udp := r.int("virtual_interface_id"), r.int("dst_port")
		ip, ok := parseAddr(r.text("dst_ip"))
		if !im.known("virtualinterface", port) {
			return r.skip("belongs to no port")
		}
		if !ok || udp < 1 || udp > 65535 {
			return r.skip("has no valid address and UDP port")
		}
		k := fmt.Sprint(port, ip, udp)
		if targets[k] {
			return r.skip("repeats another receiver")
		}
		targets[k] = true
		return im.put("sflow_targets", cols{"id": r.int("id"), "port_id": port, "ip": ip.String(), "udp_port": udp})
	})
}

// network returns a core subnet with its host bits cleared.
func (r *row) network(name string) any {
	s := r.text(name)
	if s == "" {
		return nil
	}
	p, moved, ok := subnet(s)
	if !ok {
		r.warn("subnet in " + name + " is not valid; left empty")
		return nil
	}
	if moved {
		r.warn("subnet in " + name + " had host bits set; they were cleared")
	}
	return p.String()
}

func (im *importer) core() error {
	if err := im.each("corebundles", "core_bundles", func(r *row) error {
		kind := r.code("type", map[int64]string{1: "ecmp", 2: "l2-lag", 3: "l3-lag"}, "ecmp", "ecmp")
		description := first(r.text("description"), "Core bundle "+r.key)
		return im.put("core_bundles", cols{"id": r.int("id"), "kind": kind, "description": description, "graph_title": first(r.text("graph_title"), description), "enabled": r.bool("enabled"), "bfd": r.bool("bfd"), "stp": r.bool("stp"),
			"cost": r.positive("cost"), "preference": r.positive("preference"), "subnet": r.network("ipv4_subnet")})
	}); err != nil {
		return err
	}
	if err := im.each("coreinterfaces", "core_links", func(r *row) error {
		link := r.int("physical_interface_id")
		if !im.known("physicalinterface", link) {
			return r.skip("names a missing link")
		}
		im.coreSide[r.int("id")] = link
		return nil
	}); err != nil {
		return err
	}
	return im.each("corelinks", "core_links", func(r *row) error {
		bundle := r.int("core_bundle_id")
		a, b := im.coreSide[r.int("core_interface_sidea_id")], im.coreSide[r.int("core_interface_sideb_id")]
		if !im.known("corebundles", bundle) || a == 0 || b == 0 || a == b {
			return r.skip("does not join two known links of a known bundle")
		}
		return im.put("core_links", cols{"id": r.int("id"), "bundle_id": bundle, "link_a_id": a, "link_b_id": b, "enabled": r.bool("enabled"), "bfd": r.bool("bfd"), "subnet": r.network("ipv4_subnet")})
	})
}

func (im *importer) consoles() error {
	if err := im.each("console_server", "console_servers", func(r *row) error {
		rack, err := im.parent(r, "cabinet_id", "cabinet", "racks")
		if err != nil {
			return err
		}
		vendor, err := im.parent(r, "vendor_id", "vendor", "vendors")
		if err != nil {
			return err
		}
		return im.put("console_servers", cols{"id": r.int("id"), "name": im.unique(r, "console_servers", first(r.text("name"), r.text("hostname"), "Console server "+r.key)), "hostname": r.opt("hostname"), "vendor_id": vendor, "rack_id": rack,
			"model": r.opt("model"), "serial": r.opt("serialNumber"), "active": r.isNull("active") || r.bool("active"), "notes": r.opt("notes")})
	}); err != nil {
		return err
	}
	return im.each("consoleserverconnection", "console_connections", func(r *row) error {
		server, member := r.int("console_server_id"), r.int("custid")
		if !im.known("console_server", server) || !im.known("cust", member) {
			return r.skip("names a missing console server or member")
		}
		serial := map[string]any{"speed": r.positive("speed"), "stopBits": r.positive("stopbits"), "autobaud": r.bool("autobaud"),
			"parity": r.code("parity", map[int64]string{1: "even", 2: "odd", 3: "none"}, "", ""), "flowControl": r.code("flowcontrol", map[int64]string{1: "none", 2: "rts/cts", 3: "xon/xoff"}, "", "")}
		return im.put("console_connections", cols{"id": r.int("id"), "console_server_id": server, "member_id": member, "port": im.unique(r, fmt.Sprint("console", server), first(r.text("port"), unrecorded)),
			"description": first(r.text("description"), "Connection "+r.key), "serial_settings": object(serial), "notes": r.opt("notes")})
	})
}

func (im *importer) equipment() error {
	return im.each("custkit", "equipment", func(r *row) error {
		member := r.int("custid")
		if !im.known("cust", member) {
			return r.skip("belongs to no member")
		}
		rack, err := im.parent(r, "cabinetid", "cabinet", "racks")
		if err != nil {
			return err
		}
		return im.put("equipment", cols{"id": r.int("id"), "member_id": member, "rack_id": rack, "name": first(r.text("name"), "Equipment "+r.key), "description": r.opt("descr")})
	})
}

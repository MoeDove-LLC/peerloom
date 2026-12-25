package legacy

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type irrKey struct {
	member int64
	family int
	kind   string
}

func (im *importer) irrData() error {
	last := map[irrKey]string{}
	for _, kind := range []string{"prefix", "asn"} {
		seen := map[string]bool{}
		if err := im.each("irrdb_"+kind, map[string]string{"prefix": "irr_prefixes", "asn": "irr_asns"}[kind], func(r *row) error {
			member, family := r.int("customer_id"), int(r.int("protocol"))
			if !im.known("cust", member) || (family != 4 && family != 6) {
				return r.skip("names a missing member or family")
			}
			v := cols{"member_id": member, "family": family, "first_seen": r.created("first_seen", "created_at", "last_seen")}
			var name string
			if kind == "prefix" {
				p, _, ok := subnet(r.text("prefix"))
				if !ok || p.Addr().Is4() != (family == 4) {
					return r.skip("is not a valid prefix of its family")
				}
				name = p.String()
				v["prefix"] = name
			} else {
				n := r.asn("asn")
				if n == nil {
					return r.skip("is not a valid AS number")
				}
				name = fmt.Sprint(n)
				v["asn"] = n
			}
			at := str(r.at("last_seen"))
			k := irrKey{member, family, kind}
			last[k] = max(last[k], at)
			if id := fmt.Sprint(member, "/", family, "/", name); seen[id] {
				return r.skip("repeats another row")
			} else {
				seen[id] = true
			}
			return im.put(r.t.Into, v)
		}); err != nil {
			return err
		}
	}
	recorded := map[irrKey]string{}
	if err := im.each("irrdb_update_logs", "irr_runs", func(r *row) error {
		member := r.int("cust_id")
		if !im.known("cust", member) {
			return r.skip("names a missing member")
		}
		for _, kind := range []string{"prefix", "asn"} {
			for _, family := range []int{4, 6} {
				if at := str(r.at(fmt.Sprintf("%s_v%d", kind, family))); at != "" {
					recorded[irrKey{member, family, kind}] = at
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	// Older releases kept no such log, but every entry says when it was seen.
	for k, at := range last {
		if at != "" && recorded[k] == "" {
			recorded[k] = at
		}
	}
	for k, at := range recorded {
		if err := im.put("irr_runs", cols{"member_id": k.member, "family": k.family, "kind": k.kind, "attempted_at": at, "succeeded_at": at}); err != nil {
			return err
		}
	}
	return nil
}

var (
	notHandle   = regexp.MustCompile(`[^a-z0-9-]+`)
	birdRelease = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)(\.[0-9]+)*`)
)

// software reads which program a router runs. The template decides, since it
// produced the configuration in use; the software field was often left wrong.
func (r *row) software() string {
	named := r.code("software", map[int64]string{1: "bird1", 2: "quagga", 3: "frr", 4: "openbgpd", 5: "cisco", 6: "bird2", 7: "bird3", 99: "other"}, "", "other")
	template := r.text("template")
	made := ""
	switch {
	case strings.Contains(template, "/bird2"):
		if made = "bird2"; named == "bird3" {
			made = "bird3"
		}
	case strings.Contains(template, "/bird3"):
		made = "bird3"
	case strings.Contains(template, "/bird/"):
		made = "bird1"
	default:
		if template != "" {
			r.warn("used a template that is not part of the older software; write what it added again as lines under Administration, Own templates, Router configuration")
		}
		return first(named, "other")
	}
	if named != "" && named != made {
		r.warn("software field said " + named + " but the template was made for " + made + ", which was kept")
	}
	return made
}

// milliseconds is the form routers record their updates in, because these
// texts are compared with each other.
func milliseconds(v any) any {
	t, err := time.Parse(time.RFC3339, str(v))
	if err != nil {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func (im *importer) routers() error {
	pairs := map[int64]int64{}
	var bird1, older, unsure []string
	if err := im.each("routers", "routers", func(r *row) error {
		id, vlan, family := r.int("id"), r.int("vlan_id"), r.int("protocol")
		handle := strings.Trim(notHandle.ReplaceAllString(strings.ToLower(r.text("handle")), "-"), "-")
		if handle == "" {
			handle = "router-" + r.key
		}
		if im.names["router\x00"+handle] {
			handle += "-" + r.key
		}
		im.names["router\x00"+handle] = true
		if handle != r.text("handle") {
			r.warn("handle changed to small letters, digits and dashes; adjust the script on that router")
		}
		if !im.known("vlan", vlan) {
			return r.skip("names a missing VLAN")
		}
		if family != 4 && family != 6 {
			return r.skip("serves neither IPv4 nor IPv6")
		}
		asn := r.asn("asn")
		if asn == nil {
			return r.skip("has no valid AS number")
		}
		kind := r.code("type", map[int64]string{1: "server", 2: "collector", 3: "as112", 99: "other"}, "other", "other")
		software := r.software()
		version := r.text("software_version")
		if bird := map[string]string{"bird1": "1", "bird2": "2", "bird3": "3"}[software]; bird != "" && version != "" {
			if m := birdRelease.FindStringSubmatch(version); m == nil || m[1] != bird {
				r.warn("software version does not fit " + software + "; left empty")
				version = ""
			} else {
				version = strings.TrimPrefix(m[0], "v")
				if minor, _ := strconv.Atoi(m[2]); bird == "2" && minor < 14 {
					older = append(older, handle)
				}
			}
		}
		switch {
		case software == "bird1":
			bird1 = append(bird1, handle)
		case software == "bird2" && version == "" && !strings.Contains(r.text("template"), "/bird2-2025/") && kind != "as112":
			unsure = append(unsure, handle) // that template was the one for releases before 2.14
		}
		peering := r.text("peering_ip")
		if a, ok := parseAddr(peering); !ok || a.Is4() != (family == 4) {
			r.warn("peering address is not valid for its family; no configuration can be generated until it is corrected")
		} else {
			peering = a.String()
		}
		if a, ok := parseAddr(r.text("router_id")); !ok || !a.Is4() {
			r.warn("router id is not an IPv4 address; no configuration can be generated until it is corrected")
		}
		glass := r.opt("api")
		if n := r.int("api_type"); n != 1 && glass != nil {
			glass = nil
			r.warn("looking-glass address was switched off or of another kind; left empty")
		}
		quarantine := r.bool("quarantine")
		access := r.code("lg_access", map[int64]string{0: "public", 1: "viewer", 2: "manager", 3: "operator"}, "public", "operator")
		if quarantine && access == "public" {
			access = "viewer" // the older system hid these from the public whatever the field said
		}
		started, finished := milliseconds(r.at("last_update_started")), milliseconds(r.at("last_updated"))
		if started != nil && (finished == nil || str(finished) < str(started)) {
			started = finished
			r.warn("was in the middle of an update; that mark was cleared")
		}
		if n := r.int("pair_id"); n != 0 {
			pairs[id] = n
		}
		rpki := r.bool("rpki")
		im.rpki = im.rpki || (rpki && (software == "bird2" || software == "bird3"))
		name := first(r.text("name"), handle)
		return im.put("routers", cols{"id": id, "handle": handle, "vlan_id": vlan, "family": family, "kind": kind, "name": name, "short_name": first(r.text("shortname"), name), "router_id": r.text("router_id"), "peering_ip": peering, "asn": asn,
			"software": software, "software_version": orNil(version), "os": r.opt("operating_system"), "os_version": r.opt("operating_system_version"), "mgmt_host": r.opt("mgmt_host"), "looking_glass_url": glass, "looking_glass_access": access,
			"quarantine": quarantine, "large_communities": r.bool("bgp_lc"), "rpki": rpki, "pass_well_known": r.bool("rfc1997_passthru"), "skip_md5": r.bool("skip_md5"), "paused": r.bool("pause_updates"), "update_started_at": started, "updated_at": finished})
	}); err != nil {
		return err
	}
	if len(bird1) > 0 {
		im.todo("BIRD 1 is no longer supported. Upgrade these routers to BIRD 2.14 or newer and change their software: %s.", strings.Join(bird1, ", "))
	}
	if len(older) > 0 {
		im.todo("The generated configuration needs BIRD 2.14 or newer. Upgrade first: %s.", strings.Join(older, ", "))
	}
	if len(unsure) > 0 {
		im.todo("Check that these routers run BIRD 2.14 or newer, and enter their version. They used the template for older releases and name none: %s.", strings.Join(unsure, ", "))
	}
	t := im.rep.table("routers")
	partner := map[int64]bool{}
	for _, id := range slices.Sorted(maps.Keys(pairs)) {
		other := pairs[id]
		if !im.known("routers", id) || !im.known("routers", other) || other == id || partner[other] {
			t.Warn.add("partner router is missing or paired already; link removed", fmt.Sprint(id))
			continue
		}
		partner[other] = true
		if _, err := im.tx.ExecContext(im.ctx, `UPDATE routers SET pair_id = ? WHERE id = ?`, other, id); err != nil {
			return err
		}
	}
	return nil
}

var actions = map[string]string{"AS_IS": "as_is", "NO_ADVERTISE": "deny", "PREPEND_ONCE": "prepend1", "PREPEND_TWICE": "prepend2", "PREPEND_THRICE": "prepend3"}

func (im *importer) rules() error {
	var offset int64
	for _, x := range []struct{ table, stage string }{{"route_server_filters", "draft"}, {"route_server_filters_prod", "live"}} {
		var last int64
		if err := im.each(x.table, "rs_rules", func(r *row) error {
			id, member, peer, vlan := r.int("id"), r.int("customer_id"), r.int("peer_id"), r.int("vlan_id")
			last = max(last, id)
			if !im.known("cust", member) {
				return r.skip("belongs to no member")
			}
			// An empty reference means "all", so a broken one must never be
			// stored as empty: the rule would suddenly apply to everyone.
			if peer != 0 && !im.known("cust", peer) || vlan != 0 && !im.known("vlan", vlan) {
				return r.skip("names a missing peer or VLAN")
			}
			if peer == member {
				return r.skip("names its own member as the peer, so it never matched")
			}
			family := r.positive("protocol")
			if family != nil && family != int64(4) && family != int64(6) {
				return r.skip("names an unknown family")
			}
			v := cols{"id": id + offset, "member_id": member, "stage": x.stage, "position": r.int("order_by"), "enabled": r.isNull("enabled") || r.bool("enabled")}
			if peer != 0 {
				v["peer_id"] = peer
			}
			if vlan != 0 {
				v["vlan_id"] = vlan
			}
			for _, side := range []struct{ action, prefix, into string }{{"action_advertise", "advertised_prefix", "advertise"}, {"action_receive", "received_prefix", "receive"}} {
				if s := r.text(side.action); s != "" {
					a, known := actions[s]
					if !known {
						return r.skip("asks for an unknown action")
					}
					v[side.into] = a
				}
				s := r.text(side.prefix)
				if s == "" || s == "*" || v[side.into] == nil {
					continue
				}
				p, moved, ok := subnet(s)
				if !ok {
					return r.skip("names an invalid prefix")
				}
				own := int64(6)
				if p.Addr().Is4() {
					own = 4
				}
				if family != nil && family != own {
					return r.skip("names a prefix of the other family, so it never matched")
				}
				if family == nil {
					family = own
					r.warn("had a prefix but no family; the family of the prefix was set")
				}
				if moved {
					r.warn("prefix had host bits set; they were cleared")
				}
				v[side.into+"_prefix"] = p.String()
			}
			if v["advertise"] == nil && v["receive"] == nil {
				return r.skip("asks for nothing")
			}
			v["family"] = family
			return im.put("rs_rules", v)
		}); err != nil {
			return err
		}
		offset += last
	}
	return im.comparePolicies()
}

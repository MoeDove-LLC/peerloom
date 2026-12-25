// Package ixf builds the member list that PeeringDB, IXPDB and peering tools
// fetch from an exchange, following the IX-F Member Export JSON Schema.
package ixf

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"peerloom/internal/settings"
)

const Latest = "1.0"

// Version maps what a client asked for to a version we can produce. Old
// pullers must keep working, so an unknown version gets the latest.
func Version(asked string) string {
	if asked == "0.6" || asked == "0.7" {
		return asked
	}
	return Latest
}

// Settings is the "ixf" section of the settings table.
type Settings struct {
	Public                bool     `json:"public"`
	HidePrivateASNs       bool     `json:"hidePrivateAsns"`
	HideDocumentationASNs bool     `json:"hideDocumentationAsns"`
	HideASNs              []uint32 `json:"hideAsns"`
	HideTags              []string `json:"hideTags"`
	LookingGlassURL       string   `json:"lookingGlassUrl"`
	HideExchangeKeys      []string `json:"hideExchangeKeys"`
	HideSwitchKeys        []string `json:"hideSwitchKeys"`
	HideMemberKeys        []string `json:"hideMemberKeys"`
	HideSessionKeys       []string `json:"hideSessionKeys"`
}

type Request struct {
	Version      string
	Contacts     bool            // include contact details: any signed-in caller
	Tags         bool            // include the per-member tag block
	InternalTags bool            // include tags only operators may see
	IXFIDs       map[int64]int64 // ixf_id by infrastructure, overriding ours
	AllowNoIXFID bool            // send 0 instead of leaving the infrastructure out
	LookingGlass string          // stands in for an address that nobody has entered
	Generator    string
	Now          time.Time
}

// Omission tells an operator what is missing from the export and why.
type Omission struct {
	Kind   string `json:"kind"` // infrastructure, vlan, member
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
	Listed bool   `json:"listed"` // present in the export, but incomplete
}

type Export struct {
	JSON      []byte
	ETag      string // changes only when something besides the timestamp does
	Members   int
	Omissions []Omission
	Missing   []string // settings the document would normally carry
}

type infrastructure struct {
	id, ixfID       int64
	name, country   string
	peeringDB       sql.NullInt64
	vlans, switches []object
}
type family struct {
	enabled        bool
	address, asSet string
	maxPrefixes    sql.NullInt64
}
type attachment struct {
	id, vlan, infra int64
	routeServer     bool
	ip              [2]family // IPv4, IPv6
}
type link struct {
	member, port, sw, infra int64
	speed, limit            sql.NullInt64
}
type service struct{ kind, software, version, os, osVersion string }

type tx interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func each(ctx context.Context, q tx, scan func(*sql.Rows) error, query string, args ...any) error {
	rs, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		if err := scan(rs); err != nil {
			return err
		}
	}
	return rs.Err()
}

// Build reads one consistent snapshot and renders the document.
func Build(ctx context.Context, db *sql.DB, r Request) (*Export, error) {
	q, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer q.Rollback()
	b := &builder{Request: r, q: q, out: &Export{Omissions: []Omission{}, Missing: []string{}}}
	b.Version = Version(r.Version)
	if err := settings.Read(ctx, q, "ixf", &b.set); err != nil {
		return nil, err
	}
	if b.who, err = settings.ReadExchange(ctx, q); err != nil {
		return nil, err
	}
	if err := b.exchanges(ctx); err != nil {
		return nil, err
	}
	if err := b.members(ctx); err != nil {
		return nil, err
	}
	return b.render()
}

type builder struct {
	Request
	q     tx
	set   Settings
	who   settings.Exchange
	infra map[int64]*infrastructure
	order []*infrastructure
	list  []object
	out   *Export
}

func (b *builder) skip(kind string, id int64, name, reason string) {
	b.out.Omissions = append(b.out.Omissions, Omission{Kind: kind, ID: id, Name: name, Reason: reason})
}

func (b *builder) exchanges(ctx context.Context) error {
	b.infra = map[int64]*infrastructure{}
	err := each(ctx, b.q, func(rs *sql.Rows) error {
		x := &infrastructure{vlans: []object{}, switches: []object{}}
		var id sql.NullInt64
		var hidden bool
		if err := rs.Scan(&x.id, &x.name, &x.country, &x.peeringDB, &id, &hidden); err != nil {
			return err
		}
		x.ixfID = id.Int64
		if n, ok := b.IXFIDs[x.id]; ok {
			x.ixfID = n
		}
		switch {
		case hidden:
			b.skip("infrastructure", x.id, x.name, "hidden")
		case x.ixfID == 0 && b.Version != "0.6" && !b.AllowNoIXFID:
			b.skip("infrastructure", x.id, x.name, "no_ixf_id")
		default:
			b.infra[x.id] = x
			b.order = append(b.order, x)
		}
		return nil
	}, `SELECT id, name, coalesce(country,''), peeringdb_id, ixf_id, hide_from_ixf FROM infrastructures ORDER BY id`)
	if err != nil {
		return err
	}

	type vlan struct {
		id, infra int64
		name      string
		used      bool
		prefix    [2]string
	}
	var vlans []*vlan
	err = each(ctx, b.q, func(rs *sql.Rows) error {
		var v vlan
		var f sql.NullInt64
		var prefix sql.NullString
		if err := rs.Scan(&v.id, &v.infra, &v.name, &v.used, &f, &prefix); err != nil {
			return err
		}
		if n := len(vlans); n == 0 || vlans[n-1].id != v.id {
			vlans = append(vlans, &v)
		}
		if f.Valid {
			vlans[len(vlans)-1].prefix[f.Int64/6] = prefix.String
		}
		return nil
	}, `SELECT v.id, v.infrastructure_id, v.name, EXISTS (SELECT 1 FROM port_vlans WHERE vlan_id = v.id), s.family, s.prefix
		FROM vlans v LEFT JOIN subnets s ON s.vlan_id = v.id WHERE v.export_ixf = 1 AND v.private = 0 ORDER BY v.id, s.family`)
	if err != nil {
		return err
	}
	for _, v := range vlans {
		x := b.infra[v.infra]
		if x == nil {
			continue
		}
		if v.prefix == [2]string{} {
			if !v.used {
				continue
			}
			// Members refer to this VLAN by id, so it stays in the document.
			b.out.Omissions = append(b.out.Omissions, Omission{Kind: "vlan", ID: v.id, Name: v.name, Reason: "no_subnet", Listed: true})
		}
		o := object{{"id", v.id}, {"name", v.name}}
		for i, key := range [2]string{"ipv4", "ipv6"} {
			if v.prefix[i] == "" {
				continue
			}
			p, err := netip.ParsePrefix(v.prefix[i])
			if err != nil {
				return fmt.Errorf("VLAN %d subnet: %w", v.id, err)
			}
			ip := object{{"prefix", p.Masked().Addr().String()}, {"mask_length", p.Bits()}}
			if glass := first(b.set.LookingGlassURL, b.LookingGlass); glass != "" && b.Version != "0.6" {
				ip.put("looking_glass_urls", []string{glass})
			}
			o.put(key, ip)
		}
		x.vlans = append(x.vlans, o)
	}

	return each(ctx, b.q, func(rs *sql.Rows) error {
		var id, infra int64
		var name, colo, city, country, vendor, model, os, osVersion string
		var pdb sql.NullInt64
		if err := rs.Scan(&id, &infra, &name, &colo, &city, &country, &pdb, &vendor, &model, &os, &osVersion); err != nil {
			return err
		}
		x := b.infra[infra]
		if x == nil {
			return nil
		}
		o := object{{"id", id}, {"name", name}, {"colo", colo}}
		o.text("city", first(city, b.who.City))
		o.text("country", first(country, b.who.Country))
		if pdb.Valid {
			o.put("pdb_facility_id", pdb.Int64)
		}
		if b.Version != "0.6" {
			o.put("manufacturer", vendor)
			o.text("model", model)
		}
		if b.Version == "1.0" {
			o.put("software", strings.TrimSpace(os+" "+osVersion))
		}
		x.switches = append(x.switches, o.without(b.set.HideSwitchKeys))
		return nil
	}, `SELECT s.id, s.infrastructure_id, s.name, f.name, coalesce(f.city,''), coalesce(f.country,''), f.peeringdb_id, v.name, coalesce(s.model,''), coalesce(s.os,''), coalesce(s.os_version,'')
		FROM switches s JOIN racks r ON r.id = s.rack_id JOIN facilities f ON f.id = r.facility_id JOIN vendors v ON v.id = s.vendor_id WHERE s.active = 1 ORDER BY s.id`)
}

func first(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func (b *builder) members(ctx context.Context) error {
	links := map[int64][]link{}
	if err := each(ctx, b.q, func(rs *sql.Rows) error {
		var l link
		err := rs.Scan(&l.member, &l.port, &l.sw, &l.infra, &l.speed, &l.limit)
		links[l.member] = append(links[l.member], l)
		return err
	}, `SELECT p.member_id, p.id, s.id, s.infrastructure_id, coalesce(l.speed_mbps, sp.speed_mbps), l.rate_limit_mbps FROM port_links l JOIN ports p ON p.id = l.port_id
		JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.state = 'connected' AND sp.role IN ('peering','reseller') ORDER BY p.id, l.id`); err != nil {
		return err
	}
	attached := map[int64][]*attachment{}
	if err := each(ctx, b.q, func(rs *sql.Rows) error {
		var a attachment
		var port int64
		if err := rs.Scan(&a.id, &port, &a.vlan, &a.infra, &a.routeServer, &a.ip[0].enabled, &a.ip[0].address, &a.ip[1].enabled, &a.ip[1].address); err != nil {
			return err
		}
		attached[port] = append(attached[port], &a)
		return nil
	}, `SELECT pv.id, pv.port_id, pv.vlan_id, v.infrastructure_id, pv.rs_client, pv.ipv4_enabled, coalesce(a4.address,''), pv.ipv6_enabled, coalesce(a6.address,'')
		FROM port_vlans pv JOIN vlans v ON v.id = pv.vlan_id LEFT JOIN ip_addresses a4 ON a4.id = pv.ipv4_id LEFT JOIN ip_addresses a6 ON a6.id = pv.ipv6_id
		WHERE v.private = 0 AND v.export_ixf = 1 ORDER BY pv.port_id, pv.id`); err != nil {
		return err
	}
	macs := map[int64][]string{}
	if err := each(ctx, b.q, func(rs *sql.Rows) error {
		var id int64
		var mac string
		err := rs.Scan(&id, &mac)
		macs[id] = append(macs[id], Colons(mac))
		return err
	}, `SELECT port_vlan_id, mac FROM port_macs ORDER BY id`); err != nil {
		return err
	}
	type at struct {
		vlan int64
		ip   string
	}
	services := map[at][]service{}
	if err := each(ctx, b.q, func(rs *sql.Rows) error {
		var k at
		var s service
		if err := rs.Scan(&k.vlan, &k.ip, &s.kind, &s.software, &s.version, &s.os, &s.osVersion); err != nil {
			return err
		}
		if a, err := netip.ParseAddr(k.ip); err == nil {
			k.ip = a.String()
		}
		services[k] = append(services[k], s)
		return nil
	}, `SELECT vlan_id, peering_ip, kind, software, coalesce(software_version,''), coalesce(os,''), coalesce(os_version,'') FROM routers WHERE kind IN ('server','collector') ORDER BY id`); err != nil {
		return err
	}
	type tag struct {
		slug, label string
		internal    bool
	}
	tags := map[int64][]tag{}
	if err := each(ctx, b.q, func(rs *sql.Rows) error {
		var id int64
		var t tag
		err := rs.Scan(&id, &t.slug, &t.label, &t.internal)
		tags[id] = append(tags[id], t)
		return err
	}, `SELECT mt.member_id, t.slug, t.label, t.internal FROM member_tags mt JOIN tags t ON t.id = mt.tag_id ORDER BY t.slug`); err != nil {
		return err
	}

	today, err := settings.Day(ctx, b.q, b.Now)
	if err != nil {
		return err
	}
	b.list = []object{}
	return each(ctx, b.q, func(rs *sql.Rows) error {
		var id int64
		var asn, via sql.NullInt64
		var name, site, joined, policy, kind, email, phone, nocURL, hours string
		var ip [2]family
		var manrs, reseller, resold bool
		if err := rs.Scan(&id, &asn, &name, &site, &joined, &policy, &kind, &email, &phone, &nocURL, &hours, &ip[0].asSet, &ip[1].asSet, &ip[0].maxPrefixes, &ip[1].maxPrefixes, &manrs, &reseller, &resold, &via); err != nil {
			return err
		}
		reason := ""
		switch n := uint32(asn.Int64); {
		case !asn.Valid:
			reason = "no_asn"
		case b.set.HidePrivateASNs && (n >= 64512 && n <= 65534 || n >= 4200000000 && n <= 4294967294):
			reason = "private_asn"
		case b.set.HideDocumentationASNs && (n >= 64496 && n <= 64511 || n >= 65536 && n <= 65551):
			reason = "documentation_asn"
		case slices.Contains(b.set.HideASNs, n):
			reason = "asn_setting"
		case slices.ContainsFunc(tags[id], func(t tag) bool {
			return slices.ContainsFunc(b.set.HideTags, func(h string) bool { return strings.EqualFold(h, t.slug) })
		}):
			reason = "tag_setting"
		case len(links[id]) == 0:
			reason = "no_peering_port"
		case !slices.ContainsFunc(links[id], func(l link) bool { return b.infra[l.infra] != nil }):
			reason = "infrastructure_left_out"
		}
		if reason != "" {
			b.skip("member", id, name, reason)
			return nil
		}

		connections := []object{}
		for i := 0; i < len(links[id]); {
			group := links[id][i:]
			end := slices.IndexFunc(group, func(l link) bool { return l.port != group[0].port })
			if end < 0 {
				end = len(group)
			}
			group, i = group[:end], i+end
			group = slices.DeleteFunc(slices.Clone(group), func(l link) bool { return b.infra[l.infra] == nil })
			if len(group) == 0 {
				continue
			}
			vlans := []object{}
			for _, a := range attached[group[0].port] {
				if a.infra != group[0].infra {
					continue
				}
				o := object{{"vlan_id", a.vlan}}
				for n, key := range [2]string{"ipv4", "ipv6"} {
					f := a.ip[n]
					if !f.enabled || f.address == "" {
						continue
					}
					session := object{{"address", f.address}}
					set := ip[n].asSet
					if n == 1 {
						set = first(set, ip[0].asSet)
					}
					if len(set) > 3 {
						session.put("as_macro", set)
					}
					session.put("routeserver", a.routeServer)
					session.put("mac_addresses", append([]string{}, macs[a.id]...))
					if ip[n].maxPrefixes.Valid {
						session.put("max_prefix", ip[n].maxPrefixes.Int64)
					}
					b.services(&session, services[at{a.vlan, f.address}])
					o.put(key, session.without(b.set.HideSessionKeys))
				}
				vlans = append(vlans, o)
			}
			if len(vlans) == 0 {
				continue
			}
			ifs := []object{}
			for _, l := range group {
				o := object{{"switch_id", l.sw}}
				if l.limit.Valid {
					o.put("if_speed", l.limit.Int64)
				} else if l.speed.Valid {
					o.put("if_speed", l.speed.Int64)
				}
				if l.limit.Valid && l.speed.Valid {
					o.put("if_phys_speed", l.speed.Int64)
				}
				ifs = append(ifs, o)
			}
			connections = append(connections, object{{"ixp_id", group[0].infra}, {"state", "active"}, {"if_list", ifs}, {"vlan_list", vlans}})
		}
		if len(connections) == 0 {
			b.out.Omissions = append(b.out.Omissions, Omission{Kind: "member", ID: id, Name: name, Reason: "no_exported_vlan", Listed: true})
		}

		o := object{{"asnum", asn.Int64}}
		if joined != "" {
			o.put("member_since", joined+"T00:00:00Z")
		}
		o.text("url", site)
		o.put("name", name)
		o.put("peering_policy", policy)
		o.put("member_type", map[string]string{"full": "peering", "probono": "peering", "internal": "ixp"}[kind])
		if b.Contacts {
			emails := []string{}
			if email != "" {
				emails = append(emails, email)
			}
			o.put("contact_email", emails)
			o.put("contact_phone", []string{phone})
			if u, err := url.Parse(nocURL); err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") {
				o.put("peering_policy_url", nocURL)
			}
			o.text("contact_hours", hours)
		}
		o = o.without(b.set.HideMemberKeys)
		if b.Tags {
			shown := object{}
			for _, t := range tags[id] {
				if !t.internal || b.InternalTags {
					shown.put(t.slug, t.label)
				}
			}
			extra := object{{"tags", shown}, {"in_manrs", manrs}, {"is_reseller", reseller}, {"is_resold", resold}}
			if len(shown) == 0 {
				extra[0].value = []string{} // existing readers expect a list when there are none
			}
			if via.Valid {
				extra.put("resold_via_asn", via.Int64)
			}
			o.put("ixp_manager", extra)
		}
		o.put("connection_list", connections)
		b.list = append(b.list, o)
		return nil
	}, `SELECT m.id, m.asn, m.name, coalesce(m.website,''), coalesce(m.joined_on,''), m.peering_policy, m.kind, coalesce(m.peering_email,''), coalesce(m.noc_phone,''), coalesce(m.noc_url,''), coalesce(m.noc_hours,''),
			coalesce(m.as_set_v4,''), coalesce(m.as_set_v6,''), m.max_prefixes_v4, m.max_prefixes_v6, m.in_manrs, m.is_reseller, m.reseller_id IS NOT NULL, r.asn
		FROM members m LEFT JOIN members r ON r.id = m.reseller_id WHERE m.kind <> 'associate' AND (m.joined_on IS NULL OR m.joined_on <= ?1) AND (m.left_on IS NULL OR m.left_on >= ?1)
			AND EXISTS (SELECT 1 FROM ports p JOIN port_links l ON l.port_id = p.id WHERE p.member_id = m.id AND l.state = 'connected') ORDER BY m.asn, m.id`, today)
}

func (b *builder) services(o *object, found []service) {
	if len(found) == 0 || b.Version == "0.6" {
		return
	}
	kinds, full := []string{}, []object{}
	for _, s := range found {
		kind := map[string]string{"server": "ixrouteserver", "collector": "ixroutecollector"}[s.kind]
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
		x := object{{"type", kind}, {"daemon", strings.TrimRight(s.software, "123")}}
		x.text("daemon_version", s.version)
		x.text("os", s.os)
		x.text("os_version", s.osVersion)
		full = append(full, x)
	}
	if b.Version == "0.7" {
		o.put("service_type", kinds)
		return
	}
	o.put("services", full)
}

func (b *builder) render() (*Export, error) {
	exchanges, missing := []object{}, map[string]bool{}
	for _, x := range b.order {
		o := object{{"shortname", x.name}}
		add := func(key, value, setting string) {
			if o.text(key, value); value == "" && !missing[setting] {
				missing[setting] = true
				b.out.Missing = append(b.out.Missing, setting)
			}
		}
		add("name", b.who.LegalName, "exchange.legalName")
		add("country", first(x.country, b.who.Country), "exchange.country")
		add("url", b.who.Website, "exchange.website")
		if x.peeringDB.Valid {
			o.put("peeringdb_id", x.peeringDB.Int64)
		}
		o.put("ixf_id", x.ixfID)
		o.put("ixp_id", x.id)
		for _, prefix := range []string{"support_", "emergency_"} {
			add(prefix+"email", b.who.SupportEmail, "exchange.supportEmail")
			add(prefix+"phone", b.who.SupportPhone, "exchange.supportPhone")
			add(prefix+"contact_hours", b.who.SupportHours, "exchange.supportHours")
		}
		add("billing_contact_hours", b.who.BillingHours, "exchange.billingHours")
		add("billing_email", b.who.BillingEmail, "exchange.billingEmail")
		add("billing_phone", b.who.BillingPhone, "exchange.billingPhone")
		o.put("peering_policy_list", []string{"open", "selective", "mandatory", "closed"})
		o = o.without(b.set.HideExchangeKeys)
		o.put("vlan", x.vlans)
		o.put("switch", x.switches)
		exchanges = append(exchanges, o)
	}
	doc := object{{"version", b.Version}, {"generator", b.Generator}, {"timestamp", ""}, {"ixp_list", exchanges}, {"member_list", b.list}}
	stable, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(stable)
	doc[2].value = b.Now.UTC().Format("2006-01-02T15:04:05Z")
	body := &bytes.Buffer{}
	e := json.NewEncoder(body)
	e.SetEscapeHTML(false)
	e.SetIndent("", "    ")
	if err := e.Encode(doc); err != nil {
		return nil, err
	}
	b.out.JSON, b.out.ETag, b.out.Members = body.Bytes(), `W/"`+hex.EncodeToString(sum[:12])+`"`, len(b.list)
	return b.out, nil
}

// Colons writes a stored MAC address the way people and exports do.
func Colons(mac string) string {
	if len(mac) != 12 {
		return mac
	}
	out := mac[:2]
	for i := 2; i < 12; i += 2 {
		out += ":" + mac[i:i+2]
	}
	return out
}

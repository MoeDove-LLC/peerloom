package api

import (
	"context"
	"database/sql"
	"slices"
)

// PortRouter is a router of the exchange that a member sets up a BGP session
// with: what has to be entered in the member's own router.
type PortRouter struct {
	VLANID     int64  `json:"vlanId"`
	VLAN       string `json:"vlan"`
	Name       string `json:"name"`
	Kind       string `json:"kind"` // server, collector or as112
	ASN        int64  `json:"asn"`
	Family     int    `json:"family"`
	Address    string `json:"address"`
	MD5        bool   `json:"md5"` // the session uses the key stored for the port
	Quarantine bool   `json:"quarantine"`
	Paused     bool   `json:"paused"`
	Manual     bool   `json:"manual"` // Peerloom does not write its configuration
	Older      bool   `json:"older"`  // or not yet: see routingOlder
	UpdatedAt  string `json:"updatedAt"`
	id         int64
	attachment int64
}

// planned says that the router never confirmed a configuration from here.
func (x PortRouter) planned() bool { return x.UpdatedAt == "" && !x.Manual }

// portRouters lists the routers for the VLANs of a member, or of one port when
// port is not 0. Quarantine routers appear only for a port in quarantine.
// Keep the conditions equal to the session query in routerconf.Load.
func portRouters(ctx context.Context, q portsQuerier, member, port int64) ([]PortRouter, error) {
	rs, err := q.QueryContext(ctx, `SELECT pv.id, r.id, v.id, v.name, r.name, r.kind, r.asn, r.family, r.peering_ip, r.skip_md5 = 0 AND coalesce(iif(r.family = 4, pv.ipv4_md5_enc, pv.ipv6_md5_enc), '') <> '', r.quarantine, r.paused,
			r.software NOT IN ('bird2','bird3'), `+routingOlder+`, coalesce(r.updated_at,'')
		FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN members m ON m.id = p.member_id JOIN vlans v ON v.id = pv.vlan_id JOIN routers r ON r.vlan_id = v.id
		WHERE p.member_id = ?1 AND (?2 = 0 OR p.id = ?2) AND iif(r.family = 4, pv.ipv4_enabled, pv.ipv6_enabled) = 1 AND r.asn <> m.asn
			AND (r.kind = 'server' AND pv.rs_client = 1 OR r.kind = 'collector' OR r.kind = 'as112' AND pv.as112_client = 1)
			AND (r.quarantine = 0 OR EXISTS (SELECT 1 FROM port_links l WHERE l.port_id = p.id AND l.state = 'quarantine'))
		ORDER BY v.tag, v.id, r.quarantine DESC, CASE r.kind WHEN 'server' THEN 0 WHEN 'collector' THEN 1 ELSE 2 END, r.family, r.name, pv.id`, member, port)
	all, err := collect(rs, err, func(rs *sql.Rows, x *PortRouter) error {
		return rs.Scan(&x.attachment, &x.id, &x.VLANID, &x.VLAN, &x.Name, &x.Kind, &x.ASN, &x.Family, &x.Address, &x.MD5, &x.Quarantine, &x.Paused, &x.Manual, &x.Older, &x.UpdatedAt)
	})
	// A router that never confirmed a configuration is only planned. Members of
	// a new exchange prepare for it, but beside one of its kind that runs it
	// would only puzzle them.
	out := []PortRouter{}
	for i, x := range all {
		alike := func(o PortRouter) bool {
			return o.attachment == x.attachment && o.Kind == x.Kind && o.Family == x.Family && o.Quarantine == x.Quarantine
		}
		if x.planned() && slices.ContainsFunc(all, func(o PortRouter) bool { return alike(o) && !o.planned() }) {
			continue
		}
		// While a router moves to a newer BIRD, two records have its address.
		// The one that Peerloom keeps up to date is the one that runs.
		if slices.ContainsFunc(all, func(o PortRouter) bool {
			return alike(o) && o.Address == x.Address && (x.Manual && o.UpdatedAt != "" && !o.Manual)
		}) || slices.ContainsFunc(all[:i], func(o PortRouter) bool { return alike(o) && o.Address == x.Address && o.Manual == x.Manual }) {
			continue
		}
		out = append(out, x)
	}
	return out, err
}

// portRoutersOf keeps those of one VLAN of a port.
func portRoutersOf(all []PortRouter, attachment int64) []PortRouter {
	return slices.DeleteFunc(slices.Clone(all), func(x PortRouter) bool { return x.attachment != attachment })
}

package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/url"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/traffic"
)

// KeyUse is an address that takes API keys, filled in with the numbers of the
// person who asks, so that it works as it stands.
type KeyUse struct {
	For    string `json:"for"` // the interface has the words for it
	Method string `json:"method"`
	Path   string `json:"path"`
	About  string `json:"about,omitempty"` // which port or router
}

// peopleKeyUses lists what a key opens for the member the caller acts for. The
// addresses of the interface take no keys, and nobody could guess these.
func (a *API) peopleKeyUses(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	me := identity.From(ctx)
	out := []KeyUse{{For: "check", Path: "/api/v4/test-auth"}}
	add := func(use, path, about string) { out = append(out, KeyUse{For: use, Path: path, About: about}) }
	if me.Role == identity.Operator {
		add("allTraffic", "/grapher/ixp?type=json", "")
		var handle string
		var switches int64 // an infrastructure that has some
		if err := a.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT handle FROM routers ORDER BY kind = 'server' DESC, handle LIMIT 1), ''), coalesce((SELECT min(infrastructure_id) FROM switches WHERE active = 1), 0)`).Scan(&handle, &switches); err != nil {
			return err
		}
		if handle != "" {
			add("router", "/admin/api/v4/router/gen-config/"+url.PathEscape(handle), handle)
			add("updated", "/admin/api/v4/router/updated", "")
		}
		if switches != 0 {
			add("monitoring", fmt.Sprintf("/admin/api/v4/nagios/switches/%d", switches), "")
		}
		add("sflow", "/admin/api/v4/sflow-receivers.json", "")
		if err := a.accessKeyUses(ctx, add); err != nil {
			return err
		}
	} else {
		add("traffic", fmt.Sprintf("/grapher/customer?id=%d&type=json", me.MemberID), "")
		if id, name, err := a.flowsLargest(ctx, me.MemberID); err != nil {
			return err
		} else if id != 0 {
			add("pairs", fmt.Sprintf("/grapher/multip2p?scid=%d&dcid=%d&type=json", me.MemberID, id), name)
		}
		set, err := portsSettings(ctx, a.DB)
		if err != nil {
			return err
		}
		type attachment struct {
			id   int64
			name string
		}
		rs, err := a.DB.QueryContext(ctx, `SELECT pv.id, v.name || coalesce(', ' || (SELECT s.name || ' ' || sp.name FROM port_links l JOIN switch_ports sp ON sp.id = l.switch_port_id JOIN switches s ON s.id = sp.switch_id WHERE l.port_id = p.id ORDER BY l.id LIMIT 1), '')
			FROM port_vlans pv JOIN ports p ON p.id = pv.port_id JOIN vlans v ON v.id = pv.vlan_id WHERE p.member_id = ? ORDER BY pv.id LIMIT 20`, me.MemberID)
		found, err := collect(rs, err, func(rs *sql.Rows, x *attachment) error { return rs.Scan(&x.id, &x.name) })
		if err != nil {
			return err
		}
		for _, x := range found {
			path := fmt.Sprintf("/api/v4/vlan-interfaces/%d/l2-addresses", x.id)
			add("macs", path, x.name)
			if set.memberMACs(me.Role) {
				out = append(out, KeyUse{For: "addMac", Method: "POST", Path: path, About: x.name})
			}
		}
		addresses, err := a.latencyAddresses(ctx, latencySettings{}, `WHERE member_id = ? ORDER BY id, family LIMIT 20`, me.MemberID)
		if err != nil {
			return err
		}
		for _, x := range addresses {
			if x.LastAt > 0 {
				add("latency", fmt.Sprintf("/grapher/latency?id=%d&protocol=ipv%d&type=json", x.ID, x.Family), x.Address)
			}
		}
	}
	if _, err := a.trafficFind(ctx, me, traffic.Exchange, 1); err == nil {
		add("months", "/api/v4/statistics/overall-by-month", "")
	}
	add("members", "/api/v4/member-export/ixf", "")
	var known sql.NullInt64 // an AS number with a name, the member's own if it has one
	if err := a.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT n.asn FROM as_names n JOIN members m ON m.asn = n.asn WHERE m.id = ?), (SELECT min(asn) FROM as_names))`, me.MemberID).Scan(&known); err != nil {
		return err
	}
	if known.Valid {
		add("asName", fmt.Sprintf("/api/v4/aut-num/%d", known.Int64), "")
	}
	if set, err := registryLoadLookups(ctx, a.DB); err != nil {
		return err
	} else if set.Whois {
		add("whois", "/api/v4/prefix-whois/192.0.2.0/24", "")
	}
	for i := range out {
		if out[i].Method == "" {
			out[i].Method = "GET"
		}
	}
	return httpx.JSON(w, 200, map[string]any{"items": out})
}

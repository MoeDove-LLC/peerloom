package api

import (
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/routerconf"
)

func TestRoutingSessions(t *testing.T) {
	h := routingWorld(t)
	h.createSet()
	url, answers, seen := routingBirdseye(t)
	down := httptest.NewServer(nil)
	down.Close()
	h.exec(`INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,quarantine) VALUES
		(20,'rc1',1,4,'collector','Collector','rc1','192.0.2.20','192.0.2.20',64999,'bird2',0),(21,'q1',1,4,'collector','Quarantine','q1','192.0.2.21','192.0.2.21',64999,'bird2',1),
		(22,'as112',1,4,'as112','AS112','as112','192.0.2.22','192.0.2.22',112,'bird2',0),(23,'far',2,4,'collector','Far','far','192.0.2.23','192.0.2.23',64999,'bird2',0)`)
	h.exec(`UPDATE routers SET looking_glass_url = CASE handle WHEN 'rs1-lan-ipv4' THEN ?1 WHEN 'rs2-lan-ipv4' THEN ?2 WHEN 'rs1-lan-ipv6' THEN ?3 || '/v6/api' WHEN 'rc1' THEN ?3 || '/rc/api' END`, url, down.URL, strings.TrimSuffix(url, "/api"))
	answers["/api/protocols/bgp"] = `{"protocols":{"pb_0001_as64500":{"state":"up","state_changed":"2026-12-01T10:00:00+00:00","bgp_state":"Established","neighbor_as":64500,"neighbor_address":"192.0.2.11","import_limit":250,"route_limit_at":210,"routes":{"imported":200}},"pb_0002_as64501":{"state":"start","bgp_state":"Active","neighbor_as":64501}}}`
	answers["/v6/api/protocols/bgp"] = `{"protocols":[]}`
	// A configuration of its own calls the session something else.
	answers["/rc/api/protocols/bgp"] = `{"protocols":{"peer_x":{"state":"start","state_changed":"2026-12-02T10:00:00+00:00","bgp_state":"Active","neighbor_as":64500,"neighbor_address":"192.0.2.11","routes":[]}}}`

	list := func(user, path string) (out []routingSession, said string) {
		t.Helper()
		var p struct{ Items []routingSession }
		h.must(user, "GET", path, nil, &p)
		var lines []string
		for _, s := range p.Items {
			lines = append(lines, fmt.Sprintf("%s %v %s", s.Router, s.Up, s.Code))
		}
		slices.Sort(lines)
		return p.Items, strings.Join(lines, "\n")
	}
	want := "Collector false \nRoute server 1 IPv4 true \nRoute server 1 IPv6 false no_session\nRoute server 2 IPv4 false unreachable\nRoute server 2 IPv6 false no_looking_glass"
	for _, user := range []string{"view", "op"} {
		if all, got := list(user, "/members/2/bgp-sessions"); got != want {
			t.Errorf("sessions as %q:\n%s", user, got)
		} else {
			up := all[slices.IndexFunc(all, func(s routingSession) bool { return s.Up })]
			if up.Prefixes != 210 || up.Limit != 250 || up.Filtered == nil || *up.Filtered != 2 || up.Since == "" || up.Address != "192.0.2.11" || up.PortID != 1 || up.Kind != "server" {
				t.Errorf("the session that is up: %+v", up)
			}
		}
	}
	if n := strings.Count(seen(), "protocols/bgp"); n != 3 { // each once, then from memory
		t.Errorf("the routers were asked %d times", n)
	}
	// Another member's sessions are nobody else's business, a port of another member has none here.
	if c := h.call("mgr", "GET", "/members/3/bgp-sessions", nil, nil); c != 403 {
		t.Errorf("somebody else's sessions: %d", c)
	}
	if c := h.call("", "GET", "/members/2/bgp-sessions", nil, nil); c != 401 {
		t.Errorf("as a visitor: %d", c)
	}
	if _, got := list("view", "/members/2/bgp-sessions?port=2"); got != "" {
		t.Errorf("a port of somebody else: %s", got)
	}
	if _, got := list("view", "/members/2/bgp-sessions?port=1"); got != want {
		t.Errorf("by port:\n%s", got)
	}
	// An overview does not ask for filtered routes, session by session.
	if all, got := list("view", "/members/2/bgp-sessions?brief=1"); got != want || slices.ContainsFunc(all, func(s routingSession) bool { return s.Filtered != nil }) {
		t.Errorf("in brief: %s %+v", got, all)
	}
	// What the exchange does not show its members is not told here either.
	h.exec(`INSERT OR REPLACE INTO settings (key,value) VALUES ('routing','{"filteredRoutes":false}')`)
	if all, _ := list("view", "/members/2/bgp-sessions"); slices.ContainsFunc(all, func(s routingSession) bool { return s.Filtered != nil }) {
		t.Error("the number of filtered routes is shown although members do not see them")
	}

	// Expected are exactly the sessions in the generated configurations.
	h.exec(`UPDATE port_vlans SET as112_client = 1 WHERE id = 1`)
	for _, state := range []string{"connected", "quarantine", "disabled"} {
		h.exec(`UPDATE port_links SET state = ? WHERE port_id = 1`, state)
		all, _ := list("op", "/members/2/bgp-sessions")
		for id := int64(1); id < 30; id++ {
			var handle string
			if h.DB.QueryRow(`SELECT handle FROM routers WHERE id = ?`, id).Scan(&handle) != nil {
				continue
			}
			conf, err := routerconf.Load(t.Context(), h.DB, h.Box, handle, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, s := range all {
				if s.RouterID == id {
					n++
				}
			}
			if in := strings.Count(conf, "protocol bgp pb_0001_as64500 {") + strings.Count(conf, "protocol bgp pb_as64500_vli1_"); in != n {
				t.Errorf("port %s, router %s: %d sessions in its configuration, %d expected here", state, handle, in, n)
			}
		}
	}
	// One route server runs by now. Another that never confirmed a configuration
	// is only planned, so nobody misses its session.
	h.exec(`UPDATE port_links SET state = 'connected' WHERE port_id = 1`)
	h.exec(`UPDATE routers SET updated_at = '2026-12-01T10:00:00.000Z' WHERE handle = 'rs1-lan-ipv4'`)
	if _, got := list("view", "/members/2/bgp-sessions"); strings.Contains(got, "Route server 2 IPv4") || !strings.Contains(got, "Route server 2 IPv6") {
		t.Errorf("with a router that is only planned:\n%s", got)
	}
	if all, _ := list("op", "/members/4/bgp-sessions"); all == nil || len(all) != 0 {
		t.Errorf("a member without a port: %+v", all)
	}
}

package api

import (
	"slices"
	"strings"
	"testing"
)

func portRouterNames(v PortVLAN) string {
	var names []string
	for _, x := range v.Routers {
		names = append(names, x.Name)
	}
	return strings.Join(names, " ")
}

// A member has to read somewhere what to enter in its own router. The page of
// the port, the page of its rules and the welcome mail say the same.
func TestMembersReadTheRouters(t *testing.T) {
	h := portsLab(t)
	h.must(200, "op", "PUT", "/settings", obj{"changes": obj{"exchange.supportEmail": "noc@example.net"}, "versions": map[string]int64{"exchange": h.version("exchange")}}, nil)
	in := portsForm(2, 101)
	service := portsService("192.0.2.10", "2001:db8:1::10")
	service["ipv4"].(obj)["md5"] = "s3cret"
	in["vlans"], in["state"] = []obj{service}, "connected"
	h.must(201, "op", "POST", "/ports", in, nil)
	h.exec(`UPDATE routers SET skip_md5 = 1 WHERE id = 3; UPDATE routers SET paused = 1 WHERE id = 2`)

	var p Port
	h.must(200, "view", "GET", "/ports/1", nil, &p)
	if got := portRouterNames(p.VLANs[0]); got != "RS1 v4 RS1 v6 RC1" {
		t.Fatalf("routers: %s", got)
	}
	x := p.VLANs[0].Routers
	if x[0].ASN != 65500 || x[0].Address != "192.0.2.8" || x[0].Kind != "server" || !x[0].MD5 || x[1].Address != "2001:db8:1::8" || x[1].MD5 || !x[1].Paused || x[2].Kind != "collector" || x[2].MD5 {
		t.Errorf("what to enter: %+v", x)
	}
	var b routingRuleBook
	h.must(200, "view", "GET", "/members/2/route-server-rules", nil, &b)
	if len(b.Servers) != 3 || b.Servers[0].Address != "192.0.2.8" || b.Servers[0].Manual || b.Servers[2].Kind != "collector" {
		t.Errorf("servers beside the rules: %+v", b.Servers)
	}
	for lang, want := range map[string][]string{
		"en": {"RS1 v4 (route server): AS65500, 192.0.2.8, not running yet\n", "RS1 v6 (route server): AS65500, 2001:db8:1::8, updates paused at the moment\n", "RC1 (route collector): AS65500, 192.0.2.126, without an MD5 key, not running yet\n"},
		"zh": {"RS1 v4（路由服务器）：AS65500，192.0.2.8，尚未运行\n", "RC1（路由收集器）：AS65500，192.0.2.126，不使用 MD5 密钥，尚未运行\n"},
	} {
		var out struct{ Draft WelcomeDraft }
		h.must(200, "op", "GET", "/members/2/welcome-mail?lang="+lang, nil, &out)
		for _, s := range want {
			if !strings.Contains(out.Draft.Text, s) {
				t.Errorf("%s: %q is missing from\n%s", lang, s, out.Draft.Text)
			}
		}
		if strings.Contains(out.Draft.Text, "Quarantine") || strings.Contains(out.Draft.Text, "s3cret") {
			t.Errorf("%s: too much in\n%s", lang, out.Draft.Text)
		}
	}

	// The routers know no session of a member without an AS number.
	h.exec(`UPDATE members SET asn = NULL WHERE id = 2`)
	if h.must(200, "view", "GET", "/ports/1", nil, &p); len(p.VLANs[0].Routers) != 0 {
		t.Errorf("without an AS number: %s", portRouterNames(p.VLANs[0]))
	}
	h.exec(`UPDATE members SET asn = 64500 WHERE id = 2`)

	// Rules reach only routers whose configuration comes from here.
	h.exec(`UPDATE routers SET software = 'bird1' WHERE id = 1`)
	h.must(200, "view", "GET", "/members/2/route-server-rules", nil, &b)
	if !b.Servers[0].Manual || b.Servers[1].Manual {
		t.Errorf("maintained by hand: %+v", b.Servers)
	}

	// Nor do they reach one that the import brought along and nobody has moved.
	h.exec(`UPDATE routers SET software = 'bird2'; UPDATE routers SET updated_at = '2026-01-01T00:00:00Z' WHERE id IN (1, 2); INSERT INTO router_configs (router_id,body_enc,fetched_at,applied_at) VALUES (1,'x','2026-01-02T00:00:00Z',NULL),(2,'x','2026-01-02T00:00:00Z','2026-01-02T00:00:00Z')`)
	h.must(200, "view", "GET", "/members/2/route-server-rules", nil, &b)
	h.must(200, "view", "GET", "/ports/1", nil, &p)
	for _, list := range [][]PortRouter{b.Servers, p.VLANs[0].Routers} {
		if !list[0].Older || list[1].Older || list[2].Older {
			t.Errorf("still with the older system: %+v", list)
		}
	}
	h.exec(`DELETE FROM router_configs; UPDATE routers SET updated_at = NULL; UPDATE routers SET software = 'bird1' WHERE id = 1`)

	// A second record for the same address is the same router on its way to a
	// newer BIRD. It takes over with its first update. A second server that
	// never ran is no business of members either, while the first one does.
	h.exec(`INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software) VALUES (9,'new-rs1-v4',1,4,'server','New RS1 v4','rs1','192.0.2.8','192.0.2.8',65500,'bird2'),(10,'rs2-v4',1,4,'server','RS2 v4','rs2','192.0.2.9','192.0.2.9',65500,'bird2')`)
	for _, name := range []string{"RS1 v4", "New RS1 v4"} {
		if h.must(200, "view", "GET", "/ports/1", nil, &p); portRouterNames(p.VLANs[0]) != name+" RS1 v6 RC1" {
			t.Errorf("one address twice, want %s: %s", name, portRouterNames(p.VLANs[0]))
		}
		h.exec(`UPDATE routers SET updated_at = '2026-01-01T00:00:00Z' WHERE id = 9`)
	}
	h.exec(`UPDATE routers SET updated_at = '2026-01-01T00:00:00Z' WHERE id = 10`)
	if h.must(200, "view", "GET", "/ports/1", nil, &p); portRouterNames(p.VLANs[0]) != "New RS1 v4 RS2 v4 RS1 v6 RC1" {
		t.Errorf("both run: %s", portRouterNames(p.VLANs[0]))
	}
	h.exec(`DELETE FROM routers WHERE id IN (9, 10)`)

	// The router for testing is nobody's business until the port is tested.
	h.exec(`UPDATE port_links SET state = 'quarantine'`)
	if h.must(200, "view", "GET", "/ports/1", nil, &p); portRouterNames(p.VLANs[0]) != "Quarantine RS1 v4 RS1 v6 RC1" {
		t.Errorf("in quarantine: %s", portRouterNames(p.VLANs[0]))
	}
	h.exec(`UPDATE port_vlans SET rs_client = 0, ipv6_enabled = 0, as112_client = 1; UPDATE port_links SET state = 'connected'`)
	if h.must(200, "view", "GET", "/ports/1", nil, &p); portRouterNames(p.VLANs[0]) != "RC1 AS112" {
		t.Errorf("without route servers: %s", portRouterNames(p.VLANs[0]))
	}
	// The audit log holds the port, not the routers beside it.
	h.must(200, "op", "POST", "/ports/1/vlans/1/macs", obj{"mac": "001122334499"}, nil)
	if s := h.text(`SELECT changes FROM audit_log ORDER BY id DESC LIMIT 1`); strings.Contains(s, "RC1") {
		t.Errorf("audit entry: %s", s)
	}
}

// A state says what was set up. What the switch sees is told beside it.
func TestLinkDownIsSaid(t *testing.T) {
	h := portsLab(t)
	for i, member := range []int64{2, 3} {
		in := portsForm(member, int64(101+2*i), int64(102+2*i))
		in["state"], in["lag"], in["vlans"] = "connected", true, []obj{portsServiceOnly([]string{"192.0.2.10", "192.0.2.11"}[i])}
		h.must(201, "op", "POST", "/ports", in, nil)
	}
	look := func() (list, home, warned, queued int) {
		t.Helper()
		var rows Page[PortRow]
		h.must(200, "view", "GET", "/ports", nil, &rows)
		var mine struct{ Ports []homePort }
		h.must(200, "view", "GET", "/home/member", nil, &mine)
		for _, l := range mine.Ports[0].Links {
			if l.Down {
				home++
			}
		}
		var p Port
		h.must(200, "op", "GET", "/ports/1", nil, &p)
		for _, w := range p.Warnings {
			if w.Code == "link_down" {
				warned++
			}
		}
		var q homeReply
		h.must(200, "op", "GET", "/home/queue", nil, &q)
		for _, g := range q.Groups {
			if g.Kind == "port_down" {
				queued = g.Total
				if d := g.Items[0].Detail; !slices.Equal(d, []string{"sw1 Ethernet2"}) || g.Items[0].PortID != 1 {
					t.Errorf("work queue: %+v", g.Items[0])
				}
			}
		}
		return rows.Items[0].Down, home, warned, queued
	}
	if a, b, c, d := look(); a+b+c+d != 0 {
		t.Errorf("all links are up: %d %d %d %d", a, b, c, d)
	}
	h.exec(`UPDATE switch_ports SET oper_state = 2 WHERE id = 102`)
	if a, b, c, d := look(); a != 1 || b != 1 || c != 1 || d != 1 {
		t.Errorf("one link is down: %d %d %d %d", a, b, c, d)
	}
	var rows Page[PortRow]
	if h.must(200, "op", "GET", "/ports?view=down", nil, &rows); rows.Total != 1 || rows.Items[0].ID != 1 {
		t.Errorf("list of ports without link: %+v", rows)
	}
	// Nobody expects light on a port that is switched off, and what a switch
	// said days ago is no news.
	for _, change := range []string{`UPDATE port_links SET state = 'disabled'`, `UPDATE port_links SET state = 'connected'; UPDATE switch_ports SET last_polled_at = '2024-01-01T00:00:00Z'`} {
		h.exec(change)
		if a, b, c, d := look(); a+b+c+d != 0 {
			t.Errorf("%s: %d %d %d %d", change, a, b, c, d)
		}
	}
}

// Quarantine alone separates nobody. Whoever chooses it reads so, unless a
// router for testing is there or the VLAN is one that members do not share.
func TestQuarantinePromisesNothing(t *testing.T) {
	h := portsLab(t)
	h.exec(`UPDATE vlans SET in_matrix = 0, in_peering_tool = 0, export_ixf = 0 WHERE id = 2`)
	codes := func(vlan int, state string) []string {
		t.Helper()
		in := portsForm(2, 101)
		s := portsServiceOnly("192.0.2.10")
		s["vlanId"] = vlan
		in["state"], in["vlans"] = state, []obj{s}
		var out struct{ Port Port }
		h.must(200, "op", "POST", "/ports/plan", in, &out)
		var found []string
		for _, w := range out.Port.Warnings {
			found = append(found, w.Code)
		}
		return found
	}
	if got := codes(1, "quarantine"); slices.Contains(got, "not_isolated") {
		t.Errorf("with a router for testing: %v", got)
	}
	if got := codes(2, "quarantine"); slices.Contains(got, "not_isolated") {
		t.Errorf("in a VLAN of its own: %v", got)
	}
	h.exec(`DELETE FROM routers WHERE quarantine = 1`)
	if got := codes(1, "quarantine"); !slices.Contains(got, "not_isolated") {
		t.Errorf("among all other members: %v", got)
	}
	if got := codes(1, "connected"); slices.Contains(got, "not_isolated") {
		t.Errorf("in service: %v", got)
	}
}

// A client whose routes nobody checks shows up everywhere an operator looks.
func TestUnfilteredClientsAreShown(t *testing.T) {
	h := portsLab(t)
	for i, member := range []int64{2, 3} {
		in := portsForm(member, int64(101+i))
		s := portsService([]string{"192.0.2.10", "192.0.2.11"}[i], "")
		s["irrFilter"] = member == 2
		in["vlans"] = []obj{s}
		h.must(201, "op", "POST", "/ports", in, nil)
	}
	var sum struct {
		Items      []routingIRRRow
		Total      int
		Unfiltered int
		Attention  []int64
	}
	h.must(200, "op", "GET", "/irr/summary", nil, &sum)
	if sum.Total != 2 || sum.Unfiltered != 1 || len(sum.Items[1].Unfiltered) != 1 || sum.Items[1].Unfiltered[0].ID != 2 || sum.Items[1].Unfiltered[0].VLAN != "Peering LAN" || len(sum.Items[0].Unfiltered) != 0 || !slices.Equal(sum.Attention, []int64{2}) {
		t.Errorf("IRR lists: %+v", sum)
	}
	for show, want := range map[string]int64{"unfiltered": 3, "attention": 2} {
		if h.must(200, "op", "GET", "/irr/summary?show="+show, nil, &sum); sum.Total != 1 || sum.Items[0].ID != want {
			t.Errorf("only %s: %+v", show, sum.Items)
		}
	}
	var own struct{ Unfiltered []routingOpenPort }
	if h.must(200, "op", "GET", "/members/3/irr", nil, &own); len(own.Unfiltered) != 1 || own.Unfiltered[0].ID != 2 {
		t.Errorf("page of the member: %+v", own)
	}
	var rows Page[PortRow]
	if h.must(200, "op", "GET", "/ports?view=unfiltered", nil, &rows); rows.Total != 1 || rows.Items[0].ID != 2 || rows.Items[0].VLANs[0].IRR != 0 {
		t.Errorf("list of ports: %+v", rows)
	}
	var p Port
	h.must(200, "op", "GET", "/ports/2", nil, &p)
	if !slices.ContainsFunc(p.Warnings, func(w PortWarning) bool { return w.Code == "not_filtered" }) {
		t.Errorf("the port says nothing: %+v", p.Warnings)
	}
	var q homeReply
	h.must(200, "op", "GET", "/home/queue?kind=rs_unfiltered", nil, &q)
	if len(q.Groups) != 1 || q.Groups[0].Items[0].Title != "Other" || q.Groups[0].Items[0].PortID != 2 {
		t.Errorf("work queue: %+v", q.Groups)
	}
}

// A LAG is one port, however many of its links wait.
func TestQueueNamesAPortOnce(t *testing.T) {
	h := portsLab(t)
	for i, member := range []int64{2, 3} {
		in := portsForm(member, int64(101+2*i), int64(102+2*i))
		in["state"], in["lag"] = "awaitingxconnect", true
		h.must(201, "op", "POST", "/ports", in, nil)
	}
	h.exec(`UPDATE port_links SET state = 'connected' WHERE switch_port_id = 103`)
	var q homeReply
	h.must(200, "op", "GET", "/home/queue?kind=port_awaiting", nil, &q)
	g := q.Groups[0]
	if g.Total != 2 || len(g.Items) != 2 || !slices.Equal(g.Items[0].Detail, []string{"sw1 Ethernet1, sw1 Ethernet2"}) || !slices.Equal(g.Items[1].Detail, []string{"sw1 Ethernet4"}) {
		t.Errorf("waiting ports: %+v", g)
	}
	h.exec(`UPDATE port_links SET state = 'quarantine' WHERE port_id = 1`)
	var home struct {
		Tasks []struct {
			Kind   string
			Count  int
			PortID int64
		}
	}
	h.must(200, "view", "GET", "/home/member", nil, &home)
	if x := home.Tasks[len(home.Tasks)-1]; x.Kind != "port_quarantine" || x.Count != 1 || x.PortID != 1 {
		t.Errorf("tasks of the member: %+v", home.Tasks)
	}
}

// The check names the cable that nobody confirmed as every other page does.
func TestReadinessNamesTheCable(t *testing.T) {
	h := portsLab(t)
	h.exec(`INSERT INTO patch_panels (id,rack_id,name,colo_reference,cable,connector,port_prefix) VALUES (1,1,'PP-01','PP-01','smf','lc','F');
		INSERT INTO patch_ports (id,panel_id,number,state,member_id,switch_port_id) VALUES (1,1,3,'awaiting_xconnect',2,101); INSERT INTO patch_ports (id,panel_id,number,pair_of_id) VALUES (2,1,4,1)`)
	in := portsForm(2, 101)
	in["state"], in["vlans"] = "quarantine", []obj{portsService("192.0.2.10", "")}
	h.must(201, "op", "POST", "/ports", in, nil)
	var plan PortStatePlan
	h.must(200, "op", "GET", "/ports/1/state?to=connected", nil, &plan)
	i := slices.IndexFunc(plan.Checks, func(c PortCheck) bool { return c.Key == "cross_connect" })
	if i < 0 || plan.Checks[i].Result != "fail" || plan.Checks[i].Detail["ports"] != "PP-01 F3/F4" {
		t.Errorf("checks: %+v", plan.Checks)
	}
}

// Members replace a network card by adding the new address first, so equal
// limits would lock them in. Switched off meanwhile is not "not found".
func TestMACLimitsLeaveRoom(t *testing.T) {
	h := portsLab(t)
	in := portsForm(2, 101)
	in["vlans"] = []obj{portsServiceOnly("192.0.2.10", "001122334401")}
	h.must(201, "op", "POST", "/ports", in, nil)
	rules := func(who string, low, high int) obj {
		return obj{"memberMacs": who, "minMacs": low, "maxMacs": high, "lagFirst": 1, "lagLast": 99, "learnedMacDays": 30}
	}
	h.refused("PUT", "/ports/settings", rules("managers", 1, 1), map[string]string{"maxMacs": "above_minimum"})
	h.must(200, "op", "PUT", "/ports/settings", rules("managers", 0, 1), nil)
	h.must(200, "op", "PUT", "/ports/settings", rules("off", 2, 2), nil)
	h.refused("PUT", "/ports/settings", rules("everyone", 2, 2), map[string]string{"maxMacs": "above_minimum"})
	var bad failure
	w := h.raw("mgr", "POST", "/ports/1/vlans/1/macs", obj{"mac": "001122334499"})
	if portsDecode(t, w.Body.Bytes(), &bad); w.Code != 404 || bad.Error.Code != "macs_off" {
		t.Errorf("switched off: %d %s", w.Code, w.Body)
	}
	// Equal limits that were stored before do not hold up other changes.
	h.exec(`UPDATE settings SET value = json_set(value, '$.memberMacs', 'managers') WHERE key = 'ports'`)
	h.must(200, "op", "PUT", "/ports/settings", rules("managers", 2, 2), nil)
	h.refused("PUT", "/ports/settings", rules("managers", 1, 1), map[string]string{"maxMacs": "above_minimum"})
}

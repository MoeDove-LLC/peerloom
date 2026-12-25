package api

import (
	"fmt"
	"testing"
)

// Every number on the page of figures leads to a list, which must hold as many.
func TestFigures(t *testing.T) {
	h := newHarness(t)
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := h.DB.Exec(q, args...); err != nil {
			t.Fatalf("%v in %s", err, q)
		}
	}
	sql(`INSERT INTO members (id,name,short_name,display_name,kind,asn,left_on) VALUES (14,'P','p14','P','probono',64514,NULL),(15,'A','a15','A','associate',NULL,NULL),(16,'Gone','g16','Gone','full',64516,'2020-01-01');
		INSERT INTO infrastructures (id,name,short_name,is_primary) VALUES (1,'One','one',1),(2,'Two','two',0);
		INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North','n','n'),(2,'South','s','s'),(3,'Empty','e','e');
		INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R1'),(2,2,'R2');
		INSERT INTO vendors (id,name) VALUES (1,'V');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'s1','s1.test'),(2,2,2,1,'s2','s2.test');
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (1,1,'LAN',10,'lan',0,1),(2,2,'LAN 2',10,'lan',0,1),(3,1,'Private',11,'priv',1,0)`)
	port := func(id, member, sw int64, state string, speed, limit any, more ...string) {
		t.Helper()
		sql(`INSERT OR IGNORE INTO ports (id,member_id) VALUES (?,?)`, id, member)
		res, err := h.DB.Exec(`INSERT INTO switch_ports (switch_id,name,speed_mbps) VALUES (?,?,1000)`, sw, fmt.Sprint(id, len(more), state, speed, limit))
		if err != nil {
			t.Fatal(err)
		}
		at, _ := res.LastInsertId()
		sql(`INSERT INTO port_links (port_id,switch_port_id,state,speed_mbps,rate_limit_mbps) VALUES (?,?,?,?,?)`, id, at, state, speed, limit)
	}
	port(1, 2, 1, "connected", 10000, nil) // a LAG of two
	port(1, 2, 1, "connected", 10000, nil, "second")
	port(2, 2, 2, "connected", 100000, nil)
	port(3, 3, 1, "connected", 10000, 2000) // sold with a limit
	port(4, 14, 1, "connected", nil, nil)   // speed as the switch reports it
	port(5, 14, 2, "disabled", 10000, nil)
	port(6, 1, 1, "connected", 10000, nil)  // the exchange itself
	port(7, 16, 1, "connected", 10000, nil) // has left
	port(8, 3, 2, "awaitingxconnect", 10000, nil)
	sql(`INSERT INTO port_vlans (port_id,vlan_id,rs_client,ipv6_enabled,ipv6_id) SELECT 1,1,1,0,NULL UNION ALL SELECT 3,1,1,0,NULL UNION ALL SELECT 4,1,0,0,NULL UNION ALL SELECT 2,2,0,0,NULL UNION ALL SELECT 6,1,1,0,NULL UNION ALL SELECT 8,2,1,0,NULL UNION ALL SELECT 4,3,1,0,NULL`)
	sql(`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (900,1,6,'2001:db8::9',randomblob(16))`)
	sql(`UPDATE port_vlans SET ipv6_enabled = 1, ipv6_id = 900 WHERE port_id = 3 AND vlan_id = 1`)

	var f struct {
		Kinds                       []figuresKind
		Facilities, Infrastructures []figuresPlace
		Total                       figuresPlace
		VLANs                       []figuresVLAN
	}
	if c := h.call("op", "GET", "/figures", nil, &f); c != 200 {
		t.Fatalf("figures: %d", c)
	}
	for _, user := range []string{"view", "mgr"} {
		if c := h.call(user, "GET", "/figures", nil, nil); c != 403 {
			t.Errorf("figures as %q: %d", user, c)
		}
	}
	if got := fmt.Sprint(f.Kinds); got != "[{full 2} {associate 1} {probono 1}]" {
		t.Errorf("kinds: %s", got)
	}
	if got := fmt.Sprint(f.Facilities); got != "[{1 North 3 4 23000 [{1000 1} {10000 3}]} {2 South 1 1 100000 [{100000 1}]}]" {
		t.Errorf("facilities: %s", got)
	}
	if got := fmt.Sprint(f.Infrastructures); got != "[{1 One 3 4 23000 [{1000 1} {10000 3}]} {2 Two 1 1 100000 [{100000 1}]}]" {
		t.Errorf("infrastructures: %s", got)
	}
	if got := fmt.Sprint(f.Total); got != "{0  3 5 123000 [{1000 1} {10000 3} {100000 1}]}" {
		t.Errorf("total: %s", got)
	}
	if got := fmt.Sprint(f.VLANs); got != "[{1 LAN One 3 2 1} {2 LAN 2 Two 1 0 0}]" {
		t.Errorf("VLANs: %s", got)
	}

	total := func(path string) int {
		t.Helper()
		var p Page[map[string]any]
		if c := h.call("op", "GET", path, nil, &p); c != 200 {
			t.Fatalf("%s: %d", path, c)
		}
		return p.Total
	}
	for _, k := range f.Kinds {
		if n := total("/members?kind=" + k.Kind); n != k.Members {
			t.Errorf("%d members of the kind %s, %d in the list", k.Members, k.Kind, n)
		}
	}
	links := func(path string) (n int) {
		t.Helper()
		var p Page[PortRow]
		h.call("op", "GET", path, nil, &p)
		for _, x := range p.Items {
			n += x.Connected
		}
		return n
	}
	for name, places := range map[string][]figuresPlace{"facility": f.Facilities, "infrastructure": f.Infrastructures} {
		for _, x := range places {
			if n := total(fmt.Sprintf("/members?%s=%d", name, x.ID)); n != x.Members {
				t.Errorf("%s: %d members, %d in the list", x.Name, x.Members, n)
			}
			if n := links(fmt.Sprintf("/ports?view=members&state=connected&%s=%d", name, x.ID)); n != x.Ports {
				t.Errorf("%s: %d ports, %d in the list", x.Name, x.Ports, n)
			}
			for _, s := range x.Speeds {
				if n := links(fmt.Sprintf("/ports?view=members&state=connected&%s=%d&speed=%d", name, x.ID, s.SpeedMbps)); n != s.Ports {
					t.Errorf("%s at %d: %d ports, %d in the list", x.Name, s.SpeedMbps, s.Ports, n)
				}
			}
		}
	}
	// The home page of operators begins with the same numbers. It counts a LAG once, as the list does.
	var home struct {
		Figures struct{ Members, ConnectedPorts, CapacityMbps int }
	}
	h.call("op", "GET", "/home/queue", nil, &home)
	if x := home.Figures; x.Members != total("/members?kind=external") || x.Members != 4 || x.ConnectedPorts != total("/ports?view=members&state=connected") || x.ConnectedPorts != 4 || int64(x.CapacityMbps) != f.Total.CapacityMbps {
		t.Errorf("home page: %+v", x)
	}
	for _, v := range f.VLANs {
		for query, want := range map[string]int{"": v.Members, "&uses=rs": v.RouteServers, "&uses=no_rs": v.Members - v.RouteServers, "&uses=ipv6": v.IPv6, "&uses=no_ipv6": v.Members - v.IPv6} {
			if n := total(fmt.Sprintf("/members?vlan=%d%s", v.ID, query)); n != want {
				t.Errorf("%s%s: %d, %d in the list", v.Name, query, want, n)
			}
		}
	}
	// What is in service at one place and waits at another is not in service at both.
	if n := total("/ports?state=awaitingxconnect&facility=1"); n != 0 {
		t.Errorf("%d ports wait in a facility where none does", n)
	}
	sql(`DELETE FROM port_vlans; DELETE FROM port_links; DELETE FROM ports; DELETE FROM members WHERE id > 3`)
	if c := h.call("op", "GET", "/figures", nil, &f); c != 200 || f.Facilities == nil || f.Total.Ports != 0 {
		t.Errorf("figures of an empty exchange: %d %+v", c, f)
	}
}

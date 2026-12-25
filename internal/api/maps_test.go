package api

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// newMapLab puts sw2, which nobody reads, into another building. The core link
// goes there from ports 4 and 6 of sw1. Port 4 receives 640 Mbit/s and sends
// half, port 6 is idle.
func newMapLab(t *testing.T) *trafficLab {
	l := newTrafficLab(t)
	l.exec(`INSERT INTO facilities (id,name,short_name,tag,city) VALUES (2,'South House','sh','SH','Oslo'),(3,'Empty House','eh','EH','Oslo'); INSERT INTO racks (id,facility_id,name) VALUES (2,2,'S 01'),(3,3,'E 01');
		UPDATE switches SET rack_id = 2 WHERE id = 2; INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,active) VALUES (3,1,3,1,'old1','old1',0);
		INSERT INTO switch_ports (id,switch_id,role,name,if_index,speed_mbps) VALUES (20,2,'core','Et20',20,1000),(21,2,'core','Et21',21,1000);
		UPDATE port_links SET switch_port_id = 20 WHERE id = 5; INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (6,3,6,'connected'),(7,4,21,'connected'); INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id,enabled) VALUES (2,1,6,7,1)`)
	return l
}

func (l *trafficLab) networkMap(user string) (m NetworkMap) {
	l.t.Helper()
	if c := l.call(user, "GET", "/maps/network", nil, &m); c != 200 {
		l.t.Fatalf("the map as %q: %d", user, c)
	}
	return m
}

func TestNetworkMap(t *testing.T) {
	l := newMapLab(t)
	link := func() MapLink {
		t.Helper()
		m := l.networkMap("op")
		if len(m.Links) != 1 {
			t.Fatalf("%d links", len(m.Links))
		}
		return m.Links[0]
	}
	var raw struct{ Links []map[string]any }
	l.call("op", "GET", "/maps/network", nil, &raw)
	if x := raw.Links[0]; x["aToB"] != nil || x["useBToA"] != nil || x["state"] != "unknown" {
		t.Errorf("before the first reading: %v", x) // not zero, which would be an idle link
	}
	l.measure(time.Now().Add(-10*time.Minute), 3)
	m := l.networkMap("op")
	// The switch out of service and its building are not on the map.
	if len(m.Switches) != 2 || m.Switches[0] != (MapSwitch{1, "sw1", 1}) || m.Switches[1] != (MapSwitch{2, "sw2", 2}) || len(m.Facilities) != 2 || m.Facilities[1] != (MapFacility{2, "South House", "Oslo"}) || !m.SwitchTraffic || m.LastAt == 0 || len(m.Places) != 0 || m.Version != 1 {
		t.Errorf("the map: %+v", m)
	}
	// sw2 is silent, so what sw1 receives is what comes from there.
	if x := link(); x.Name != "Core one" || x.A != 1 || x.B != 2 || x.Links != 2 || x.Down != 0 || x.Capacity != 2e9 || x.AToB != 320e6 || x.BToA != 640e6 || x.UseAToB != 16 || x.UseBToA != 32 {
		t.Errorf("the link: %+v", x)
	}
	for _, x := range []struct {
		ports, state string
		down         int
		use          trafficNumber
	}{
		{"UPDATE switch_ports SET oper_state = 1 WHERE id IN (4,6,20)", "unknown", 0, 32}, // of port 21 nobody knows
		{"UPDATE switch_ports SET oper_state = 1 WHERE id = 21", "up", 0, 32},
		{"UPDATE switch_ports SET oper_state = 2 WHERE id = 21", "partly", 1, 64}, // half the capacity is left
	} {
		l.exec(x.ports)
		if got := link(); got.State != x.state || got.Down != x.down || got.UseBToA != x.use || got.Full != 2e9 {
			t.Errorf("%s: %+v", x.ports, got)
		}
	}
	l.exec(`UPDATE switch_ports SET oper_state = 7 WHERE id = 4`)
	l.call("op", "GET", "/maps/network", nil, &raw)
	if x := raw.Links[0]; x["state"] != "down" || x["useBToA"] != nil || x["bToA"] != 640e6 {
		t.Errorf("all down: %v", x)
	}
	// A link that is switched off counts neither as capacity nor as down.
	l.exec(`UPDATE switch_ports SET oper_state = 1; UPDATE core_links SET enabled = 0 WHERE id = 2`)
	if x := link(); x.State != "up" || x.Links != 1 || x.Capacity != 1e9 {
		t.Errorf("one of two is off: %+v", x)
	}
	// A switch out of service stays on the map while a link leads to it.
	l.exec(`UPDATE switches SET active = 0 WHERE id = 2`)
	if m := l.networkMap("op"); len(m.Switches) != 2 {
		t.Errorf("a link leads nowhere: %+v", m.Switches)
	}
	l.exec(`UPDATE core_bundles SET enabled = 0`)
	if x := link(); x.State != "off" || x.Full != 2e9 {
		t.Errorf("switched off: %+v", x)
	}
	l.audience("core", "viewer")
	if m := l.networkMap("mgr"); len(m.Links) != 0 || len(m.Switches) != 1 {
		t.Errorf("a member sees a link that is switched off: %+v", m)
	}
}

// What side B counts is turned around when side A is silent.
func TestNetworkMapOtherSide(t *testing.T) {
	l := newMapLab(t)
	l.exec(`DELETE FROM core_links; INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id,enabled) VALUES (3,1,5,4,1)`)
	l.measure(time.Now().Add(-10*time.Minute), 3)
	if x := l.networkMap("op").Links[0]; x.A != 2 || x.B != 1 || x.AToB != 640e6 || x.BToA != 320e6 {
		t.Errorf("%+v", x)
	}
	// Old values do not pass for those of now.
	l = newMapLab(t)
	l.measure(time.Now().Add(-40*time.Minute), 3)
	var raw struct {
		Links  []map[string]any
		LastAt int64
	}
	if l.call("op", "GET", "/maps/network", nil, &raw); raw.Links[0]["aToB"] != nil || raw.LastAt != 0 {
		t.Errorf("values of half an hour ago: %+v", raw)
	}
}

func TestNetworkMapReaders(t *testing.T) {
	l := newMapLab(t)
	for _, x := range []struct {
		level string
		want  map[string]int
	}{
		{"operator", map[string]int{"": 403, "view": 403, "mgr": 403, "op": 200}}, // the default
		{"manager", map[string]int{"": 401, "view": 403, "mgr": 200, "op": 200}},
		{"viewer", map[string]int{"": 401, "view": 200, "mgr": 200, "op": 200}},
		{"public", map[string]int{"": 200, "view": 200, "mgr": 200, "op": 200}},
	} {
		if x.level != "operator" {
			l.audience("core", x.level)
		}
		for user, want := range x.want {
			if c := l.call(user, "GET", "/maps/network", nil, nil); c != want {
				t.Errorf("%s, as %q: %d want %d", x.level, user, c, want)
			}
			var out struct{ Closed []string }
			l.call(user, "GET", "/functions", nil, &out)
			if hidden := slices.Contains(out.Closed, "map"); user != "" && hidden != (want == 403) {
				t.Errorf("%s: missing from the menu of %q: %v", x.level, user, hidden)
			}
		}
	}
	if l.networkMap("mgr").SwitchTraffic {
		t.Error("the map leads members to traffic that is closed to them")
	}
}

func TestNetworkMapPlaces(t *testing.T) {
	l := newMapLab(t)
	for user, want := range map[string]int{"": 401, "mgr": 403} {
		if c := l.call(user, "PUT", "/maps/network", map[string]any{"places": []any{}, "version": 1}, nil); c != want {
			t.Errorf("as %q: %d", user, c)
		}
	}
	place := func(id, x, y int) map[string]int { return map[string]int{"id": id, "x": x, "y": y} }
	var f failure
	if c := l.call("op", "PUT", "/maps/network", map[string]any{"places": []any{place(1, 60_000, 0)}, "version": 1}, &f); c != 422 || f.Error.Fields["places"] != "range" {
		t.Errorf("far away: %d %v", c, f.Error)
	}
	var saved MapPlaces
	// Switch 99 went while somebody moved it around.
	if c := l.call("op", "PUT", "/maps/network", map[string]any{"places": []any{place(2, 300, -40), place(99, 1, 1), place(1, 10, 20)}, "version": 1}, &saved); c != 200 || saved.Version != 2 {
		t.Fatalf("%d %+v", c, saved)
	}
	want := []MapPlace{{1, 10, 20}, {2, 300, -40}}
	if m := l.networkMap("op"); !slices.Equal(m.Places, want) || m.Version != 2 {
		t.Errorf("%+v", m.MapPlaces)
	}
	if got := l.text(`SELECT group_concat(action || ' ' || entity) FROM audit_log WHERE entity = 'network_map'`); got != "update network_map" {
		t.Errorf("the log says %q", got)
	}
	l.exec(`DELETE FROM core_links; DELETE FROM port_links WHERE switch_port_id IN (20,21); DELETE FROM switches WHERE id = 2`)
	// Everything finds its place by itself again.
	if c := l.call("op", "PUT", "/maps/network", map[string]any{"places": []any{}, "version": 2}, &saved); c != 200 || len(saved.Places) != 0 || saved.Version != 3 {
		t.Errorf("%d %+v", c, saved)
	}
}

func TestExternalMaps(t *testing.T) {
	l := newTrafficLab(t)
	add := func(name, address, role string, height int) (m ExternalMap) {
		t.Helper()
		if c := l.call("op", "POST", "/external-maps", map[string]any{"name": name, "url": address, "frameHeight": height, "minRole": role}, &m); c != 200 {
			t.Fatalf("%s: %d", name, c)
		}
		return m
	}
	one := add("LAN One", "maps.example.net:8443/one.html?size=big&x=1", "public", 800)
	two := add("LAN Two", "https://MAPS2.example.net/two.html", "viewer", 600)
	three := add("Staff", "https://10.0.0.1/", "operator", 600)
	if one.ID != 1 || one.URL != "https://maps.example.net:8443/one.html?size=big&x=1" || one.Version != 1 {
		t.Errorf("%+v", one)
	}
	menu := func(user string) string {
		t.Helper()
		var out struct{ Items []ExternalMap }
		if c := l.call(user, "GET", "/maps", nil, &out); c != 200 {
			t.Fatalf("the menu as %q: %d", user, c)
		}
		names := []string{}
		for _, m := range out.Items {
			names = append(names, m.Name)
		}
		return strings.Join(names, ", ")
	}
	for user, want := range map[string]string{"": "LAN One", "view": "LAN One, LAN Two", "mgr": "LAN One, LAN Two", "op": "LAN One, LAN Two, Staff"} {
		if got := menu(user); got != want {
			t.Errorf("as %q: %s", user, got)
		}
	}

	// The frame opens for the server of its own map and for nobody else.
	w := l.raw("", "GET", "/maps/1/frame", nil)
	if csp := w.Header().Get("Content-Security-Policy"); w.Code != 200 || csp != "default-src 'none'; style-src 'unsafe-inline'; frame-src https://maps.example.net:8443; frame-ancestors 'self'; base-uri 'none'; form-action 'none'" || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	if body := w.Body.String(); !strings.Contains(body, `<iframe src="https://maps.example.net:8443/one.html?size=big&amp;x=1" title="LAN One" sandbox="allow-scripts allow-forms allow-popups allow-same-origin allow-popups-to-escape-sandbox"`) || strings.Contains(body, "allow-top-navigation") {
		t.Error(body)
	}
	if csp := l.raw("view", "GET", "/maps/2/frame", nil).Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-src https://maps2.example.net;") {
		t.Error(csp)
	}
	for user, codes := range map[string][3]int{"": {200, 404, 404}, "mgr": {200, 200, 404}, "op": {200, 200, 200}} {
		for i, want := range codes {
			path := []string{"/maps/1/frame", "/maps/2/frame", "/maps/3/frame"}[i]
			if c := l.raw(user, "GET", path, nil).Code; c != want {
				t.Errorf("%s as %q: %d want %d", path, user, c, want)
			}
		}
	}
	// A map under the address of Peerloom itself must not act as Peerloom.
	l.BaseURL = "https://IXP.example.net"
	for address, want := range map[string]string{"https://ixp.example.net:443/map/": "https://ixp.example.net", "https://ixp.example.net:/map/": "https://ixp.example.net", "https://ixp.example.net:8443/": "https://ixp.example.net:8443"} {
		m := add("Own", address, "operator", 600)
		w := l.raw("op", "GET", "/maps/"+strconv.FormatInt(m.ID, 10)+"/frame", nil)
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-src "+want+";") {
			t.Errorf("%s: %s", address, w.Header().Get("Content-Security-Policy"))
		}
		if own := want == "https://ixp.example.net"; strings.Contains(w.Body.String(), "allow-same-origin") == own || !strings.Contains(w.Body.String(), "allow-scripts") {
			t.Errorf("%s: %s", address, w.Body)
		}
		l.exec(`DELETE FROM external_maps WHERE id = ` + strconv.FormatInt(m.ID, 10))
	}
	l.exec(`UPDATE sqlite_sequence SET seq = 3 WHERE name = 'external_maps'`)
	if c := l.raw("op", "GET", "/maps/x/frame", nil).Code; c != 404 {
		t.Errorf("a map without a number: %d", c)
	}

	for address, want := range map[string]string{"": "required", "javascript:alert(1)": "map_address", "https://": "map_address", "https://a b/": "map_address", "https://me:secret@maps.example.net/": "map_address", "https://maps.example.net;script-src *": "map_address",
		"https://[2001:db8::1]/": "map_address", "https://地图.example/": "map_address", "https://maps.example.net:99999/": "map_address", "http://maps.example.net/": "map_https", "ftp://maps.example.net/": "map_address", "https://maps.example.net/\nx": "one_line"} {
		var f failure
		if c := l.call("op", "POST", "/external-maps", map[string]any{"name": "x", "url": address, "frameHeight": 600, "minRole": "public"}, &f); c != 422 || f.Error.Fields["url"] != want {
			t.Errorf("%q: %d %v, want %s", address, c, f.Error.Fields, want)
		}
	}
	var f failure
	if c := l.call("op", "POST", "/external-maps", map[string]any{"name": "", "url": "https://x.example", "frameHeight": 20, "minRole": "all"}, &f); c != 422 || f.Error.Fields["name"] != "required" || f.Error.Fields["frameHeight"] != "range" || f.Error.Fields["minRole"] != "choice" {
		t.Errorf("%d %v", c, f.Error.Fields)
	}
	// Where the site itself has no https, as in a trial, a map needs none either.
	l.BaseURL = "http://127.0.0.1:8080"
	if m := (ExternalMap{Name: "x", URL: "http://127.0.0.1:9000/", Height: 600, MinRole: "public"}); len(m.check(l.BaseURL)) != 0 {
		t.Errorf("without https: %v", m.check(l.BaseURL))
	}

	move := func(id int64, up bool) {
		t.Helper()
		if c := l.call("op", "POST", "/external-maps/"+string(rune('0'+id))+"/move", map[string]bool{"up": up}, nil); c != 204 {
			t.Fatalf("moving %d: %d", id, c)
		}
	}
	move(three.ID, true)
	move(one.ID, true) // is first already
	move(one.ID, false)
	if got := menu("op"); got != "Staff, LAN One, LAN Two" {
		t.Errorf("after moving: %s", got)
	}
	var list Page[ExternalMap]
	if c := l.call("op", "GET", "/external-maps?q=two", nil, &list); c != 200 || list.Total != 1 || list.Items[0].ID != two.ID || list.Items[0].Version != 1 { // the order is no change of the map
		t.Errorf("%d %+v", c, list)
	}
	if c := l.call("op", "PUT", "/external-maps/2", map[string]any{"name": "Two", "url": two.URL, "frameHeight": 500, "minRole": "manager", "version": 1}, nil); c != 200 || menu("view") != "LAN One" || menu("mgr") != "LAN One, Two" {
		t.Errorf("after the change: %d, %s, %s", c, menu("view"), menu("mgr"))
	}
	for user, want := range map[string]int{"": 401, "mgr": 403, "op": 204} {
		if c := l.call(user, "DELETE", "/external-maps/1", nil, nil); c != want {
			t.Errorf("deleting as %q: %d", user, c)
		}
	}
	// Its number stays taken, because older links and bookmarks name it.
	if m := add("New", "https://maps.example.net/", "public", 600); m.ID != 4 || menu("") != "New" {
		t.Errorf("%+v, %s", m, menu(""))
	}
}

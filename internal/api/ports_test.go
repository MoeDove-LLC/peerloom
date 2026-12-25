package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/routerconf"
)

type obj = map[string]any

// portsLab adds a small network to the harness: switches sw1 and sw2 in
// infrastructure 1, sw3 in infrastructure 2, a public and a second VLAN, and
// routers for every purpose. Member 4 is a reseller, member 5 its customer.
func portsLab(t *testing.T) *harness {
	h := newHarness(t)
	if _, err := h.DB.Exec(`UPDATE members SET asn = 65500 WHERE id = 1;
		INSERT INTO members (id,name,short_name,display_name,kind,asn,is_reseller) VALUES (4,'Reseller Net','resell','Reseller','full',64510,1),(6,'Friend','friend','Friend','associate',NULL,0);
		INSERT INTO members (id,name,short_name,display_name,kind,asn,reseller_id) VALUES (5,'Resold Net','resold','Resold','full',64511,4);
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'Main','main'),(2,'Second','second');
		INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North','n','n'),(2,'South','s','s'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R1'),(2,2,'R2');
		INSERT INTO vendors (id,name,lag_prefix) VALUES (1,'Arista','Port-channel'),(2,'Plain',NULL);
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,asn,loopback_ip,loopback_name) VALUES (1,1,1,1,'sw1','sw1.example.net',65001,'10.255.0.1','Loopback0'),(2,1,2,1,'sw2','sw2.example.net',65002,'10.255.0.2','Loopback0'),(3,2,2,2,'sw3','sw3.example.net',NULL,NULL,NULL)`); err != nil {
		t.Fatal(err)
	}
	for sw := 1; sw <= 3; sw++ {
		for n := 1; n <= 12; n++ {
			if _, err := h.DB.Exec(`INSERT INTO switch_ports (id,switch_id,name,if_name,if_index,speed_mbps,oper_state,last_polled_at) VALUES (?,?,?,?,?,10000,1,?)`, sw*100+n, sw, fmt.Sprintf("Ethernet%d", n), fmt.Sprintf("Et%d", n), n, portsNow()); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, in := range []obj{
		{"infrastructureId": 1, "name": "Peering LAN", "tag": 10, "configName": "peering", "exportIxf": true, "ipv4": "192.0.2.0/25", "ipv6": "2001:db8:1::/64", "pool": obj{"ipv4": true, "ipv6": "mirror", "reserveFirst": 2, "reservedFor": "Exchange"}},
		{"infrastructureId": 1, "name": "Test LAN", "tag": 11, "configName": "test", "ipv4": "192.0.2.0/25"},
		{"infrastructureId": 2, "name": "Second LAN", "tag": 10, "configName": "peering"},
	} {
		if c := h.call("op", "POST", "/vlans", in, nil); c != 201 {
			t.Fatalf("VLAN %v: %d", in["name"], c)
		}
	}
	if _, err := h.DB.Exec(`INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,software_version,quarantine) VALUES
		(1,'rs1-v4',1,4,'server','RS1 v4','rs1','192.0.2.8','192.0.2.8',65500,'bird2','2.17.1',0),(2,'rs1-v6',1,6,'server','RS1 v6','rs1','192.0.2.8','2001:db8:1::8',65500,'bird2','2.17.1',0),
		(3,'rc1-v4',1,4,'collector','RC1','rc1','192.0.2.126','192.0.2.126',65500,'bird2','2.17.1',0),(4,'q1-v4',1,4,'collector','Quarantine','q1','192.0.2.125','192.0.2.125',65500,'bird2','2.17.1',1),
		(5,'as112-v4',1,4,'as112','AS112','as112','192.0.2.6','192.0.2.6',112,'bird2','2.17.1',0)`); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Group(func(r chi.Router) { r.Use(h.ID.Load); h.Mount(r) })
	r.Route("/api", func(r chi.Router) { r.Use(h.ID.Load); h.Mount(r) })
	r.Route("/admin/api/v4", func(r chi.Router) {
		r.Use(h.ID.Load, h.ID.LoadKey, identity.Require(identity.Operator))
		h.MountPortsV4(r)
	})
	h.h = r
	return h
}

func (h *harness) must(want int, user, method, path string, body, out any) {
	h.t.Helper()
	w := h.raw(user, method, path, body)
	if w.Code != want {
		h.t.Fatalf("%s %s as %q: %d want %d: %s", method, path, user, w.Code, want, w.Body)
	}
	if out != nil {
		portsDecode(h.t, w.Body.Bytes(), out)
	}
}

// refused expects field errors, or an error code when want has the key "".
func (h *harness) refused(method, path string, body any, want map[string]string) failure {
	h.t.Helper()
	var got failure
	w := h.raw("op", method, path, body)
	portsDecode(h.t, w.Body.Bytes(), &got)
	if code := want[""]; code != "" {
		if got.Error.Code != code {
			h.t.Errorf("%s %s: %d %s want %s", method, path, w.Code, w.Body, code)
		}
	} else if w.Code != 422 || !reflect.DeepEqual(got.Error.Fields, want) {
		h.t.Errorf("%s %s: %d %v want %v", method, path, w.Code, got.Error.Fields, want)
	}
	return got
}

func (h *harness) raw(user, method, path string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequest(method, path, portsBody(h.t, h.opened(method, path, body)))
	if user != "" {
		r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie[user]})
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

func (h *harness) text(query string, args ...any) (s string) {
	h.t.Helper()
	if err := h.DB.QueryRow(query, args...).Scan(&s); err != nil {
		h.t.Fatalf("%s: %v", query, err)
	}
	return s
}

// snapshot is everything a refused or planned change must leave alone.
func (h *harness) snapshot() string {
	h.t.Helper()
	var all []string
	for _, table := range []string{"ports", "port_links", "port_vlans", "port_macs", "ip_addresses", "switch_ports", "vlans", "subnets", "core_bundles", "core_links", "audit_log", "sflow_targets", "settings"} {
		all = append(all, table+h.text(`SELECT count(*) FROM `+table))
	}
	return strings.Join(all, " ") + h.text(`SELECT group_concat(role, '') FROM switch_ports`)
}

type turnUp struct {
	Port    Port
	Effects []PortEffect
}

func portsForm(member int64, switchPorts ...int64) obj {
	var links []obj
	for _, id := range switchPorts {
		links = append(links, obj{"switchPortId": id, "speedMbps": 10000})
	}
	return obj{"memberId": member, "links": links, "vlans": []obj{}}
}

func portsService(v4, v6 string, macs ...string) obj {
	return obj{"vlanId": 1, "ipv4": obj{"enabled": v4 != "", "address": v4}, "ipv6": obj{"enabled": v6 != "", "address": v6}, "rsClient": true, "irrFilter": true, "macs": macs}
}

func portsServiceOnly(v4 string, macs ...string) obj {
	s := portsService(v4, "", macs...)
	s["rsClient"] = false
	return s
}

func TestPortsPermissions(t *testing.T) {
	h := portsLab(t)
	in := portsForm(2, 101)
	in["vlans"] = []obj{portsService("192.0.2.10", "2001:db8:1::10", "00:11:22:33:44:55")}
	in["vlans"].([]obj)[0]["ipv4"].(obj)["md5"] = "s3cret"
	in["vlans"].([]obj)[0]["notes"] = "only for staff"
	h.must(201, "op", "POST", "/ports", in, nil)
	in = portsForm(3, 102)
	in["vlans"] = []obj{portsService("192.0.2.11", "", "001122334456")}
	h.must(201, "op", "POST", "/ports", in, nil)

	// Everything but this list is for operators only.
	open := map[string]map[string]int{
		"GET /ports": {"": 401, "view": 200, "mgr": 200, "op": 200}, "GET /ports/1": {"": 401, "view": 200, "mgr": 200, "op": 200}, "GET /ports/2": {"": 401, "view": 404, "mgr": 404, "op": 200},
		"POST /ports/1/vlans/1/macs": {"": 401, "view": 404, "mgr": 404}, "DELETE /ports/1/vlans/1/macs/1": {"": 401, "view": 404, "mgr": 404},
		"POST /ports/1/vlans/1/reveal": {"": 401, "view": 403}, "POST /ports/2/vlans/2/reveal": {"": 401, "view": 403, "mgr": 404},
	}
	for line, users := range open {
		method, path, _ := strings.Cut(line, " ")
		for user, want := range users {
			body := any(nil)
			if method == "POST" {
				body = obj{"mac": "001122334499"}
			}
			if strings.HasSuffix(path, "reveal") {
				body = obj{"family": 4}
			}
			if got := h.raw(user, method, path, body).Code; got != want {
				t.Errorf("%s as %q: %d want %d", line, user, got, want)
			}
		}
	}
	before := h.snapshot()
	seen := 0
	// The list of paths comes from this module; the requests go to the full API.
	own := chi.NewRouter()
	h.portsRoutes(own, own, own, own)
	own.Route("/admin/api/v4", h.MountPortsV4)
	err := chi.Walk(own, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		path := strings.NewReplacer("{id}", "1", "{sub}", "1", "{mac}", "1", "{file}", "1.json").Replace(route)
		if _, known := open[method+" "+path]; known || strings.HasPrefix(path, "/v4/") { // API key paths have a test of their own
			return nil
		}
		seen++
		for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403} {
			if got := h.raw(user, method, path, obj{}).Code; got != want {
				t.Errorf("%s %s as %q: %d want %d", method, path, user, got, want)
			}
		}
		return nil
	})
	if err != nil || seen < 60 {
		t.Errorf("walked only %d routes: %v", seen, err)
	}
	if after := h.snapshot(); after != before {
		t.Errorf("refused requests changed data:\n%s\n%s", before, after)
	}

	// A member sees its own ports only, whatever it asks for, and no staff notes.
	var list Page[PortRow]
	h.must(200, "view", "GET", "/ports?member=3", nil, &list)
	if list.Total != 1 || list.Items[0].MemberID != 2 {
		t.Errorf("member list: %+v", list)
	}
	h.must(200, "view", "GET", "/ports?q=192.0.2.11", nil, &list)
	if list.Total != 0 {
		t.Errorf("a member can search for the ports of others: %+v", list)
	}
	w := h.raw("mgr", "GET", "/ports/1", nil)
	for _, secret := range []string{"only for staff", "s3cret"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("a member reads %q: %s", secret, w.Body)
		}
	}
	if w := h.raw("op", "GET", "/ports/1", nil); !strings.Contains(w.Body.String(), "only for staff") || strings.Contains(w.Body.String(), "s3cret") || !strings.Contains(w.Body.String(), `"hasMd5":true`) {
		t.Errorf("operator view: %s", w.Body)
	}
	// Showing the key is recorded, without the key.
	var key map[string]string
	h.must(200, "mgr", "POST", "/ports/1/vlans/1/reveal", obj{"family": 4}, &key)
	if key["md5"] != "s3cret" || h.text(`SELECT group_concat(action || actor_id || member_id || changes) FROM audit_log WHERE action = 'reveal'`) != "reveal22{}" {
		t.Errorf("reveal: %v", key)
	}
	if n := h.text(`SELECT count(*) FROM audit_log WHERE changes LIKE '%s3cret%'`); n != "0" {
		t.Error("the audit log holds an MD5 key")
	}
}

func TestPortsTurnUp(t *testing.T) {
	h := portsLab(t)
	in := portsForm(2, 101, 102)
	in["vlans"] = []obj{portsService("192.0.2.10", "2001:DB8:1::10", "0011.22AA.BBCC", "00-11-22-aa-bb-cc")}
	in["state"] = "quarantine"

	// The plan shows the result and stores nothing.
	before := h.snapshot()
	var plan, done turnUp
	h.must(200, "op", "POST", "/ports/plan", in, &plan)
	if after := h.snapshot(); after != before {
		t.Fatalf("a plan changed data:\n%s\n%s", before, after)
	}
	h.must(201, "op", "POST", "/ports", in, &done)
	p := done.Port
	plan.Port.CreatedAt, done.Port.CreatedAt = "", ""
	if !reflect.DeepEqual(plan, done) {
		t.Errorf("plan and result differ:\n%+v\n%+v", plan, done)
	}
	if !p.LAG || p.LAGName != "Port-channel" || portsOr(p.LAGNumber, 0) != 1 || p.State != "quarantine" || p.NextState != "connected" || p.SpeedMbps != 20000 || len(p.Links) != 2 {
		t.Errorf("port: %+v", p)
	}
	v := p.VLANs[0]
	if v.IPv6.Address != "2001:db8:1::10" || len(v.MACs) != 1 || v.MACs[0].MAC != "001122aabbcc" || v.AllowMoreSpecifics {
		t.Errorf("attachment: %+v", v)
	}
	if h.text(`SELECT group_concat(role) FROM switch_ports WHERE id IN (101,102)`) != "peering,peering" {
		t.Error("the switch ports did not become member ports")
	}

	// The next LAG on the same switch gets the next number, elsewhere the first.
	for ports, want := range map[[2]int64]int{{103, 104}: 2, {201, 202}: 1} {
		h.must(201, "op", "POST", "/ports", portsForm(3, ports[0], ports[1]), &done)
		if portsOr(done.Port.LAGNumber, 0) != want {
			t.Errorf("LAG on %v: %+v", ports, done.Port.LAGNumber)
		}
	}

	// Every problem is reported at once, and names what holds the value.
	bad := obj{"memberId": 6, "state": "flying", "mtu": 9, "links": []obj{{"switchPortId": 101, "speedMbps": 0}, {"switchPortId": 301, "speedMbps": 100, "rateLimitMbps": 100}, {"switchPortId": 999, "speedMbps": 1}},
		"vlans": []obj{portsService("192.0.2.10", "2001:db8:2::1", "01:00:00:00:00:01", "0000.0000.0000", "zz", "001122aabbcc"), {"vlanId": 1, "ipv4": obj{"enabled": true, "hostname": "a b"}, "ipv6": obj{"address": "192.0.2.9", "maxPrefixes": 0, "md5": "a\"b"}}, {"vlanId": 77}}}
	before = h.snapshot()
	got := h.refused("POST", "/ports", bad, map[string]string{"memberId": "member_not_connected", "state": "choice", "mtu": "range",
		"links.0.switchPortId": "taken", "links.0.speedMbps": "required", "links.1.rateLimitMbps": "rate_limit", "links.2.switchPortId": "missing",
		"vlans.0.ipv4.address": "taken", "vlans.0.ipv6.address": "outside", "vlans.0.macs.0": "mac_multicast", "vlans.0.macs.1": "mac_zero", "vlans.0.macs.2": "mac", "vlans.0.macs.3": "taken",
		"vlans.1.ipv4.address": "required", "vlans.1.ipv4.hostname": "hostname", "vlans.1.ipv6.address": "ipv6", "vlans.1.ipv6.maxPrefixes": "range", "vlans.1.ipv6.md5": "md5", "vlans.2.vlanId": "missing"})
	if !slices.Contains(got.Error.Details, Blocker{"port", p.ID, "Example"}) {
		t.Errorf("the holder is not named: %+v", got.Error.Details)
	}
	h.refused("POST", "/ports", obj{}, map[string]string{"memberId": "required", "links": "required"})
	for address, code := range map[string]string{"192.0.2.0": "edge", "192.0.2.127": "edge", "192.0.2.1": "reserved", "192.0.2.8": "router", "192.0.2.200": "outside", "nonsense": "ipv4"} {
		in := portsForm(3, 105)
		in["vlans"] = []obj{portsService(address, "")}
		h.refused("POST", "/ports", in, map[string]string{"vlans.0.ipv4.address": code})
	}
	// No LAG across switches, and no VLAN of another infrastructure.
	h.refused("POST", "/ports", portsForm(3, 105, 205), map[string]string{"links.1.switchPortId": "other_switch"})
	in = portsForm(3, 301)
	in["vlans"] = []obj{portsService("", "")}
	h.refused("POST", "/ports", in, map[string]string{"vlans.0.vlanId": "other_infrastructure"})
	if after := h.snapshot(); after != before {
		t.Errorf("refused changes left data behind:\n%s\n%s", before, after)
	}
	h.DB.Exec(`UPDATE switch_ports SET role = 'core' WHERE id = 105; UPDATE switch_ports SET active = 0 WHERE id = 106`)
	h.refused("POST", "/ports", portsForm(3, 105), map[string]string{"links.0.switchPortId": "role"})
	h.refused("POST", "/ports", portsForm(3, 106), map[string]string{"links.0.switchPortId": "inactive"})

	// Two people press the button at the same moment: one of them wins.
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- h.raw("op", "POST", "/ports", portsForm(3, 107)).Code }()
	}
	if a, b := <-results, <-results; a+b != 201+422 {
		t.Errorf("double submit: %d and %d", a, b)
	}
}

func TestPortsLAGRange(t *testing.T) {
	h := portsLab(t)
	set := obj{"memberMacs": "off", "minMacs": 1, "maxMacs": 2, "lagFirst": 100, "lagLast": 101, "learnedMacDays": 30}
	h.must(200, "op", "PUT", "/ports/settings", set, nil)
	h.refused("PUT", "/ports/settings", obj{"minMacs": 3, "maxMacs": 2, "lagFirst": 5, "lagLast": 4, "hostnameDomain": "a b"}, map[string]string{"memberMacs": "choice", "maxMacs": "range", "lagLast": "range", "learnedMacDays": "range", "hostnameDomain": "hostname"})
	for i, want := range []int{100, 101} {
		var got turnUp
		h.must(201, "op", "POST", "/ports", portsForm(3, int64(101+2*i), int64(102+2*i)), &got)
		if portsOr(got.Port.LAGNumber, 0) != want {
			t.Errorf("number %v want %d", got.Port.LAGNumber, want)
		}
	}
	before := h.snapshot()
	h.refused("POST", "/ports", portsForm(3, 105, 106), map[string]string{"lagNumber": "lag_range_full"})
	if h.snapshot() != before {
		t.Error("a full range left data behind")
	}
	// A number that is in use is refused with the name of who uses it.
	h.must(201, "op", "POST", "/ports", portsForm(2, 107), nil)
	got := h.refused("PUT", "/ports/3", obj{"lag": true, "lagNumber": 100}, map[string]string{"lagNumber": "taken"})
	if len(got.Error.Details) != 1 || got.Error.Details[0].Label != "Other" {
		t.Errorf("details: %+v", got.Error.Details)
	}
	// Two links without a LAG are allowed, with a warning.
	in := portsForm(3, 108, 109)
	in["lag"] = false
	var got2 turnUp
	h.must(201, "op", "POST", "/ports", in, &got2)
	if got2.Port.LAG || !slices.ContainsFunc(got2.Port.Warnings, func(w PortWarning) bool { return w.Code == "lag_off" }) {
		t.Errorf("warnings: %+v", got2.Port.Warnings)
	}
}

func TestPortsEditing(t *testing.T) {
	h := portsLab(t)
	in := portsForm(2, 101)
	in["vlans"] = []obj{portsService("192.0.2.10", "2001:db8:1::10", "001122aabbcc")}
	in["vlans"].([]obj)[0]["ipv4"].(obj)["md5"] = "key-one"
	h.must(201, "op", "POST", "/ports", in, nil)
	other := portsForm(3, 102)
	other["vlans"] = []obj{portsService("192.0.2.11", "")}
	h.must(201, "op", "POST", "/ports", other, nil)

	// A second link turns the port into a LAG; removing it again keeps the rest.
	var p Port
	h.must(200, "op", "POST", "/ports/1/links", obj{"switchPortId": 103, "speedMbps": 10000}, &p)
	if !p.LAG || p.Bundle() != "Port-channel1" || p.Links[1].State != "awaitingxconnect" || p.State != "awaitingxconnect" {
		t.Errorf("second link: %+v", p)
	}
	h.refused("POST", "/ports/1/links", obj{"switchPortId": 201, "speedMbps": 10000}, map[string]string{"switchPortId": "other_switch"})
	h.refused("PUT", "/ports/1/links/1", obj{"switchPortId": 102, "speedMbps": 10000}, map[string]string{"switchPortId": "taken"})
	h.must(200, "op", "PUT", "/ports/1/links/1", obj{"switchPortId": 104, "speedMbps": 1000, "rateLimitMbps": 500, "notes": "moved", "duplex": "half", "autoneg": false}, &p)
	if l := p.Links[0]; portsOr(l.SwitchPortID, 0) != 104 || portsOr(l.RateLimitMbps, 0) != 500 || l.Duplex != "half" || l.Autoneg {
		t.Errorf("changed link: %+v", l)
	}
	h.must(404, "op", "PUT", "/ports/1/links/2", obj{"switchPortId": 104, "speedMbps": 1000}, nil) // link of another port
	h.must(200, "op", "DELETE", "/ports/1/links/3", nil, &p)
	if len(p.Links) != 1 {
		t.Errorf("after removing a link: %+v", p.Links)
	}

	// The stored key survives an edit that does not mention it.
	edit := obj{"ipv4": obj{"enabled": true, "address": "192.0.2.12", "hostname": "Router.Example.NET."}, "ipv6": obj{"enabled": false, "address": ""}, "rsClient": true, "irrFilter": false, "allowMoreSpecifics": true}
	h.must(200, "op", "PUT", "/ports/1/vlans/1", edit, &p)
	v := p.VLANs[0]
	if v.IPv4.Address != "192.0.2.12" || v.IPv4.Hostname != "router.example.net" || !v.IPv4.HasMD5 || v.IPv6.Address != "" || v.AllowMoreSpecifics || len(v.MACs) != 1 {
		t.Errorf("edited: %+v", v)
	}
	edit["ipv4"].(obj)["md5"] = ""
	h.must(200, "op", "PUT", "/ports/1/vlans/1", edit, &p)
	if p.VLANs[0].IPv4.HasMD5 || !strings.Contains(h.text(`SELECT changes FROM audit_log ORDER BY id DESC LIMIT 1`), `"md5Changed":[null,["ipv4"]]`) {
		t.Error("removing the key was not stored or not recorded")
	}
	edit["macs"] = []string{}
	h.refused("PUT", "/ports/1/vlans/1", edit, map[string]string{"macs": "readonly"})
	delete(edit, "macs")
	h.must(404, "op", "PUT", "/ports/1/vlans/2", edit, nil)
	edit["ipv4"] = obj{"enabled": true, "address": "192.0.2.11"}
	got := h.refused("PUT", "/ports/1/vlans/1", edit, map[string]string{"ipv4.address": "taken"})
	if len(got.Error.Details) != 1 || got.Error.Details[0] != (Blocker{"port", 2, "Other"}) {
		t.Errorf("holder: %+v", got.Error.Details)
	}

	// Moving to another VLAN takes addresses, keys and MAC addresses along.
	edit["ipv4"] = obj{"enabled": true, "address": "192.0.2.12", "md5": "key-two"}
	h.must(200, "op", "PUT", "/ports/1/vlans/1", edit, nil)
	h.refused("POST", "/ports/1/vlans/1/copy", obj{"vlanId": 1}, map[string]string{"vlanId": "same_vlan"})
	h.refused("POST", "/ports/1/vlans/1/copy", obj{"vlanId": 3}, map[string]string{"vlanId": "other_infrastructure"})
	h.must(200, "op", "POST", "/ports/1/vlans/1/copy", obj{"vlanId": 2}, &p)
	if len(p.VLANs) != 2 || p.VLANs[1].IPv4.Address != "192.0.2.12" || len(p.VLANs[1].MACs) != 1 {
		t.Fatalf("copy: %+v", p.VLANs)
	}
	var key map[string]string
	h.must(200, "op", "POST", fmt.Sprintf("/ports/1/vlans/%d/reveal", p.VLANs[1].ID), obj{"family": 4}, &key)
	if key["md5"] != "key-two" {
		t.Errorf("copied key: %v", key)
	}
	if !slices.ContainsFunc(p.Warnings, func(w PortWarning) bool { return w.Code == "address_elsewhere" }) || !slices.ContainsFunc(p.Warnings, func(w PortWarning) bool { return w.Code == "untagged_many_vlans" }) {
		t.Errorf("warnings: %+v", p.Warnings)
	}
	h.must(200, "op", "DELETE", "/ports/1/vlans/1", nil, &p)
	h.must(404, "op", "DELETE", "/ports/1/vlans/1", nil, nil)
	h.must(200, "op", "POST", fmt.Sprintf("/ports/1/vlans/%d/copy", p.VLANs[0].ID), obj{"vlanId": 1, "move": true, "ipv4": "192.0.2.13"}, &p)
	if len(p.VLANs) != 1 || p.VLANs[0].VLANID != 1 || p.VLANs[0].IPv4.Address != "192.0.2.13" {
		t.Errorf("move: %+v", p.VLANs)
	}

	// Collector targets.
	h.refused("POST", "/ports/1/sflow-targets", obj{"ip": "224.0.0.1", "udpPort": 0}, map[string]string{"ip": "ip", "udpPort": "range"})
	h.must(200, "op", "POST", "/ports/1/sflow-targets", obj{"ip": "2001:DB8::9", "udpPort": 6343}, &p)
	h.refused("POST", "/ports/1/sflow-targets", obj{"ip": "2001:db8::9", "udpPort": 6343}, map[string]string{"ip": "taken"})
	h.must(200, "op", "PUT", "/ports/1/sflow-targets/1", obj{"ip": "2001:db8::9", "udpPort": 6344}, &p)
	h.must(404, "op", "PUT", "/ports/2/sflow-targets/1", obj{"ip": "2001:db8::9", "udpPort": 6344}, nil)
	var targets Page[SflowTarget]
	h.must(200, "op", "GET", "/sflow-targets?q=example", nil, &targets)
	if targets.Total != 1 || targets.Items[0].UDPPort != 6344 || targets.Items[0].IP != "2001:db8::9" {
		t.Errorf("targets: %+v", targets)
	}

	// Deleting shows first what goes, then does it. The addresses stay in the pool.
	var gone PortRemoval
	h.must(200, "op", "GET", "/ports/1/removal", nil, &gone)
	if len(gone.Ports) != 1 || gone.MACs != 1 || gone.Sflow != 1 || !slices.Equal(gone.Addresses, []string{"192.0.2.13"}) || !slices.Equal(gone.Links, []string{"sw1 Et4"}) {
		t.Errorf("removal: %+v", gone)
	}
	h.must(200, "op", "GET", "/ports/1", nil, nil)
	pool := h.text(`SELECT count(*) FROM ip_addresses`)
	h.must(204, "op", "DELETE", "/ports/1", nil, nil)
	h.must(404, "op", "DELETE", "/ports/1", nil, nil)
	if left := h.text(`SELECT (SELECT count(*) FROM port_macs) || (SELECT count(*) FROM sflow_targets) || (SELECT count(*) FROM port_links WHERE port_id = 1)`); left != "000" || h.text(`SELECT count(*) FROM ip_addresses`) != pool {
		t.Errorf("left behind: %s", left)
	}
}

// The form refuses keys over 80 bytes, but an import keeps them.
func TestPortsLongKey(t *testing.T) {
	h := portsLab(t)
	form := portsForm(2, 101)
	form["vlans"] = []obj{portsService("192.0.2.20", "2001:db8:1::20")}
	var made turnUp
	h.must(201, "op", "POST", "/ports", form, &made)
	id := made.Port.VLANs[0].ID
	if _, err := h.DB.Exec(`UPDATE port_vlans SET ipv4_md5_enc = ?, ipv6_md5_enc = ? WHERE id = ?`, h.Box.Seal(portsMD5Place(id, 4), strings.Repeat("k", 80)), h.Box.Seal(portsMD5Place(id, 6), strings.Repeat("k", 81)), id); err != nil {
		t.Fatal(err)
	}
	var p Port
	path := fmt.Sprintf("/ports/%d", made.Port.ID)
	h.must(200, "op", "GET", path, nil, &p)
	var found []PortWarning
	for _, w := range p.Warnings {
		if w.Code == "md5_too_long" {
			found = append(found, w)
		}
	}
	if len(found) != 1 || found[0].Params["family"] != "6" || found[0].Params["vlan"] != "Peering LAN" {
		t.Errorf("warnings: %+v", p.Warnings)
	}
	if h.must(200, "mgr", "GET", path, nil, &p); len(p.Warnings) != 0 {
		t.Errorf("warnings are for operators: %+v", p.Warnings)
	}
}

func TestPortsReseller(t *testing.T) {
	setup := func(t *testing.T) (*harness, Port) {
		h := portsLab(t)
		in := portsForm(5, 101)
		in["state"] = "connected"
		in["links"].([]obj)[0]["fanoutSwitchPortId"] = 102
		var got turnUp
		h.must(201, "op", "POST", "/ports", in, &got)
		if !got.Port.Resold || got.Port.Links[0].Fanout != "sw1 Et2" || h.text(`SELECT role FROM switch_ports WHERE id = 102`) != "fanout" ||
			h.text(`SELECT group_concat(member_id || state || speed_mbps, ' ') FROM port_links l JOIN ports p ON p.id = l.port_id ORDER BY l.id`) != "5connected10000 4connected10000" {
			t.Fatalf("handover: %+v", got.Port.Links)
		}
		return h, got.Port
	}
	left := func(h *harness) string {
		return h.text(`SELECT (SELECT coalesce(group_concat(m.short_name,' '),'-') FROM ports p JOIN members m ON m.id = p.member_id) || ' | ' || (SELECT group_concat(role,' ') FROM switch_ports WHERE id IN (101,102))`)
	}
	t.Run("state follows", func(t *testing.T) {
		h, _ := setup(t)
		h.must(200, "op", "POST", "/ports/1/state", obj{"state": "disabled", "reason": "unpaid"}, nil)
		if h.text(`SELECT group_concat(state) FROM port_links`) != "disabled,disabled" {
			t.Error("the handover did not follow")
		}
		h.refused("POST", "/ports/2/state", obj{"state": "connected"}, map[string]string{"": "fanout_side"})
		h.refused("PUT", "/ports/2/links/2", obj{"switchPortId": 103, "speedMbps": 1000}, map[string]string{"": "fanout_side"})
		h.refused("POST", "/ports", obj{"memberId": 2, "links": []obj{{"switchPortId": 103, "speedMbps": 1000, "fanoutSwitchPortId": 104}}}, map[string]string{"links.0.fanoutSwitchPortId": "no_reseller"})
		h.refused("POST", "/ports", obj{"memberId": 5, "links": []obj{{"switchPortId": 103, "speedMbps": 1000, "fanoutSwitchPortId": 102}}}, map[string]string{"links.0.fanoutSwitchPortId": "taken"})
	})
	t.Run("delete the member side alone", func(t *testing.T) {
		h, _ := setup(t)
		var gone PortRemoval
		h.must(200, "op", "GET", "/ports/1/removal", nil, &gone)
		if gone.Related == nil || gone.Related.Label != "Reseller: sw1 Et2" {
			t.Errorf("the other half is not named: %+v", gone)
		}
		h.must(204, "op", "DELETE", "/ports/1", nil, nil)
		if got := left(h); got != "resell | peering peering" {
			t.Error(got)
		}
	})
	t.Run("delete both", func(t *testing.T) {
		h, _ := setup(t)
		h.must(204, "op", "DELETE", "/ports/1?related=1", nil, nil)
		if got := left(h); got != "- | peering unset" {
			t.Error(got)
		}
		if n := h.text(`SELECT count(*) FROM audit_log WHERE action = 'delete' AND entity = 'port'`); n != "2" {
			t.Errorf("%s audit entries for two ports", n)
		}
	})
	t.Run("delete the reseller side alone", func(t *testing.T) {
		h, _ := setup(t)
		h.must(204, "op", "DELETE", "/ports/2", nil, nil)
		if got := left(h); got != "resold | peering unset" {
			t.Error(got)
		}
	})
	t.Run("delete the reseller side with the member", func(t *testing.T) {
		h, _ := setup(t)
		h.must(204, "op", "DELETE", "/ports/2?related=1", nil, nil)
		if got := left(h); got != "- | peering unset" {
			t.Error(got)
		}
	})
	t.Run("take the handover away", func(t *testing.T) {
		h, _ := setup(t)
		// What goes with it is shown first and recorded afterwards.
		h.must(200, "op", "POST", "/ports/2/vlans", portsServiceOnly("192.0.2.30", "001122334477"), nil)
		var gone PortRemoval
		h.must(200, "op", "GET", "/ports/1/removal?link=1&handover=1", nil, &gone)
		if len(gone.Ports) != 1 || gone.Ports[0].ID != 2 || gone.MACs != 1 || !slices.Equal(gone.Addresses, []string{"192.0.2.30"}) || !slices.Equal(gone.Links, []string{"sw1 Et2"}) {
			t.Errorf("removal: %+v", gone)
		}
		// A script that knows nothing of the handover leaves it alone.
		h.must(200, "op", "PUT", "/ports/1/links/1", obj{"switchPortId": 101, "speedMbps": 10000}, nil)
		if got := left(h); got != "resell resold | peering fanout" {
			t.Errorf("a field that was left out took the handover away: %s", got)
		}
		h.must(200, "op", "PUT", "/ports/1/links/1", obj{"switchPortId": 101, "speedMbps": 10000, "fanoutSwitchPortId": nil}, nil)
		if got := left(h); got != "resold | peering unset" {
			t.Error(got)
		}
		if log := h.text(`SELECT coalesce(group_concat(changes), '') FROM audit_log WHERE action = 'delete' AND entity = 'port' AND entity_id = 2 AND member_id = 4`); !strings.Contains(log, "001122334477") {
			t.Errorf("the log does not say what the reseller lost: %q", log)
		}
	})
	t.Run("hand over elsewhere", func(t *testing.T) {
		h, _ := setup(t)
		h.must(200, "op", "PUT", "/ports/1/links/1", obj{"switchPortId": 101, "speedMbps": 1000, "fanoutSwitchPortId": 103}, nil)
		if got := h.text(`SELECT group_concat(action || changes, ' ') FROM audit_log WHERE entity = 'port' AND entity_id = 2 AND action = 'update'`); !strings.Contains(got, "sw1 Et2") || !strings.Contains(got, "sw1 Et3") {
			t.Errorf("the reseller's port has no record of the move: %q", got)
		}
	})
}

func TestPortsState(t *testing.T) {
	h := portsLab(t)
	protocols := `{"pb_1":{"neighbor_address":"192.0.2.10","state":"up","bgp_state":"Established"},"pb_2":{"neighbor_address":"192.0.2.11","state":"start","bgp_state":"Active"}}`
	glass := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/protocols/bgp" {
			t.Errorf("asked for %s", r.URL)
		}
		fmt.Fprintf(w, `{"protocols":%s}`, protocols)
	}))
	defer glass.Close()
	h.DB.Exec(`UPDATE routers SET looking_glass_url = ? WHERE id = 4`, glass.URL+"/api/")
	in := portsForm(2, 101)
	in["vlans"] = []obj{portsService("192.0.2.10", "2001:db8:1::10", "001122aabbcc")}
	in["vlans"].([]obj)[0]["as112Client"] = true
	h.must(201, "op", "POST", "/ports", in, nil)

	// What the plan promises is what the generated router configuration holds.
	holds := func(handle, address string) bool {
		text, err := routerconf.Load(context.Background(), h.DB, h.Box, handle, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(text, address)
	}
	routers := map[string][2]string{"server4": {"rs1-v4", "192.0.2.10"}, "server6": {"rs1-v6", "2001:db8:1::10"}, "collector4": {"rc1-v4", "192.0.2.10"}, "quarantine4": {"q1-v4", "192.0.2.10"}, "as1124": {"as112-v4", "192.0.2.10"}}
	verify := func(effects []PortEffect, after bool) {
		t.Helper()
		found := 0
		for _, e := range effects {
			r, ok := routers[fmt.Sprintf("%s%d", e.Kind, e.Family)]
			if !ok {
				continue
			}
			found++
			want := e.Before
			if after {
				want = e.After
			}
			if holds(r[0], r[1]) != want {
				t.Errorf("%s: promised %v (after: %v)", r[0], want, after)
			}
		}
		if found != len(routers) {
			t.Errorf("%d of %d routers in the plan: %+v", found, len(routers), effects)
		}
	}
	step := func(to string, body obj) {
		t.Helper()
		var plan PortStatePlan
		h.must(200, "op", "GET", "/ports/1/state?to="+to, nil, &plan)
		verify(plan.Effects, false)
		body["state"] = to
		h.must(200, "op", "POST", "/ports/1/state", body, nil)
		verify(plan.Effects, true)
	}
	var p Port
	step("quarantine", obj{})
	h.must(200, "op", "GET", "/ports/1", nil, &p)
	if p.Links[0].PreviousState != "awaitingxconnect" || p.Links[0].StateSince == nil || p.NextState != "connected" {
		t.Errorf("after quarantine: %+v", p.Links[0])
	}

	// Leaving quarantine shows the checks and does not pretend to know more.
	results := func(checks []PortCheck) string {
		var out []string
		for _, c := range checks {
			out = append(out, c.Key+":"+c.Result)
		}
		return strings.Join(out, " ")
	}
	var plan PortStatePlan
	h.must(200, "op", "GET", "/ports/1/state?to=connected", nil, &plan)
	if got := results(plan.Checks); got != "addresses:pass link:pass speed:pass macs:unknown irr:fail bgp:pass ping:unknown traffic:unknown" || plan.Open != 4 || plan.Blocked || !plan.Usual {
		t.Errorf("checks: %s %+v", got, plan)
	}
	h.refused("POST", "/ports/1/state", obj{"state": "connected"}, map[string]string{"": "checks_open"})
	// A router without any session writes an empty list, and the check is asked
	// for again and again until the session is there.
	was := protocols
	for _, x := range [][2]string{{`[]`, "fail map[address:192.0.2.10 router:Quarantine state:not configured]"}, {`"?"`, "unknown map[address:192.0.2.10 error:bad_answer router:Quarantine]"},
		{`{"pb_1":{"neighbor_address":"192.0.2.10","state":"start","bgp_state":"Active"}}`, "fail map[address:192.0.2.10 router:Quarantine state:Active]"}} {
		protocols, plan = x[0], PortStatePlan{}
		h.must(200, "op", "GET", "/ports/1/state?to=connected", nil, &plan)
		for _, c := range plan.Checks {
			if got := fmt.Sprint(c.Result, " ", c.Detail); c.Key == "bgp" && got != x[1] {
				t.Errorf("the router says %s: %s, want %s", x[0], got, x[1])
			}
		}
	}
	// Nor does the plan promise what is not written here: the router is kept by
	// hand, or nobody has moved it from the older system yet.
	protocols = `[]`
	for change, back := range map[string]string{`software = 'frr'`: `software = 'bird2'`, `updated_at = '2026-01-01T00:00:00Z'`: `updated_at = NULL`} {
		h.exec(`UPDATE routers SET ` + change + ` WHERE id = 4`)
		plan = PortStatePlan{}
		h.must(200, "op", "GET", "/ports/1/state?to=connected", nil, &plan)
		for _, c := range plan.Checks {
			if c.Key == "bgp" && c.Detail["state"] != "configured elsewhere" {
				t.Errorf("%s: %+v", change, c)
			}
		}
		for _, e := range plan.Effects {
			if e.Elsewhere != (e.Kind == "quarantine") {
				t.Errorf("%s: %+v", change, e)
			}
		}
		h.exec(`UPDATE routers SET ` + back + ` WHERE id = 4`)
	}
	protocols = was
	h.DB.Exec(`INSERT INTO learned_macs VALUES (1,1,'001122aabbcc',?1,?1); INSERT INTO irr_prefixes VALUES (2,4,'198.51.100.0/24','x'),(2,6,'2001:db8:9::/48','x')`, portsNow())
	h.must(200, "op", "GET", "/ports/1/state?to=connected", nil, &plan)
	if got := results(plan.Checks); got != "addresses:pass link:pass speed:pass macs:pass irr:pass bgp:pass ping:unknown traffic:unknown" {
		t.Errorf("checks: %s", got)
	}
	step("connected", obj{"confirmed": []string{"ping", "traffic", "bgp"}, "reason": ""})
	if log := h.text(`SELECT changes FROM audit_log ORDER BY id DESC LIMIT 1`); !strings.Contains(log, `"key":"ping"`) || !strings.Contains(log, `"result":"confirmed"`) {
		t.Errorf("the checks are not in the log: %s", log)
	}

	// Faults show up as faults, and an old poll proves nothing.
	h.must(200, "op", "POST", "/ports/1/state", obj{"state": "quarantine", "reason": "retest"}, nil)
	h.DB.Exec(`UPDATE switch_ports SET speed_mbps = 1000; INSERT INTO learned_macs VALUES (1,1,'0200000000aa',?1,?1); DELETE FROM irr_prefixes WHERE family = 6; INSERT INTO patch_panels (id,rack_id,name,colo_reference,cable,connector) VALUES (1,1,'P1','x','smf','lc'); INSERT INTO patch_ports (panel_id,number,state,switch_port_id) VALUES (1,7,'awaiting_xconnect',101)`, portsNow())
	h.must(200, "op", "GET", "/ports/1/state?to=connected", nil, &plan)
	if got := results(plan.Checks); got != "addresses:pass link:pass speed:fail macs:fail irr:fail cross_connect:fail bgp:pass ping:unknown traffic:unknown" {
		t.Errorf("checks: %s", got)
	}
	h.DB.Exec(`UPDATE switch_ports SET last_polled_at = '2020-01-01T00:00:00Z'`)
	glass.Close()
	h.must(200, "op", "GET", "/ports/1/state?to=connected", nil, &plan)
	if got := results(plan.Checks); !strings.Contains(got, "link:unknown speed:unknown") || !strings.Contains(got, "bgp:unknown") {
		t.Errorf("checks: %s", got)
	}
	// Warnings can be accepted. For a port without a service that takes a script
	// which insists; the interface does not offer it.
	h.must(200, "op", "POST", "/ports/1/state", obj{"state": "connected", "acceptWarnings": true, "reason": "agreed by phone"}, nil)
	in = portsForm(3, 102)
	in["state"] = "quarantine"
	h.must(201, "op", "POST", "/ports", in, nil)
	h.refused("POST", "/ports/2/state", obj{"state": "connected"}, map[string]string{"": "not_ready"})
	h.must(200, "op", "GET", "/ports/2/state?to=connected", nil, &plan)
	if !plan.Blocked {
		t.Errorf("nothing tells the interface to stop: %+v", plan)
	}
	h.must(200, "op", "POST", "/ports/2/state", obj{"state": "connected", "acceptWarnings": true}, nil)
	h.refused("POST", "/ports/2/state", obj{"state": "off"}, map[string]string{"state": "choice"})
	h.refused("POST", "/ports/2/state", obj{"state": "disabled", "links": []int{1}}, map[string]string{"links": "missing"})
	h.must(404, "op", "POST", "/ports/99/state", obj{"state": "disabled"}, nil)

	// The state before is offered when a port is switched on again.
	h.must(200, "op", "POST", "/ports/1/state", obj{"state": "disabled", "reason": "maintenance"}, &p)
	if p.NextState != "connected" {
		t.Errorf("next after disabled: %q", p.NextState)
	}
	// One link of a LAG alone.
	h.must(201, "op", "POST", "/ports", portsForm(3, 201, 202), nil)
	h.must(200, "op", "POST", "/ports/3/state", obj{"state": "connected", "links": []int64{3}}, &p)
	if p.State != "mixed" {
		t.Errorf("state of a half connected LAG: %q", p.State)
	}
}

func TestPortsMACs(t *testing.T) {
	h := portsLab(t)
	for i, member := range []int64{2, 3} {
		in := portsForm(member, int64(101+i))
		in["vlans"] = []obj{portsService(fmt.Sprintf("192.0.2.%d", 10+i), "", fmt.Sprintf("00:11:22:33:44:0%d", i))}
		h.must(201, "op", "POST", "/ports", in, nil)
	}
	h.must(200, "op", "POST", "/ports/1/vlans", obj{"vlanId": 2}, nil)
	// Off by default: the action does not exist for members.
	var p Port
	h.must(200, "mgr", "GET", "/ports/1", nil, &p)
	if p.EditMACs || h.raw("mgr", "POST", "/ports/1/vlans/1/macs", obj{"mac": "001122334499"}).Code != 404 {
		t.Error("members may edit although the setting is off")
	}
	allow := func(who string) {
		h.must(200, "op", "PUT", "/ports/settings", obj{"memberMacs": who, "minMacs": 1, "maxMacs": 2, "lagFirst": 1, "lagLast": 99, "learnedMacDays": 30}, nil)
	}
	allow("managers")
	h.must(200, "mgr", "GET", "/ports/1", nil, &p)
	if !p.EditMACs || p.MaxMACs != 2 {
		t.Errorf("rights: %+v", p)
	}
	h.must(200, "view", "GET", "/ports/1", nil, &p)
	if p.EditMACs {
		t.Error("a viewer is told it may edit")
	}
	want := func(code int, name, user, method, path string, body any) {
		t.Helper()
		var bad failure
		w := h.raw(user, method, path, body)
		portsDecode(t, w.Body.Bytes(), &bad)
		if w.Code != code || (bad.Error.Code != name && bad.Error.Fields["mac"] != name) {
			t.Errorf("%s %s as %s: %d %s", method, path, user, w.Code, w.Body)
		}
	}
	want(403, "forbidden", "view", "POST", "/ports/1/vlans/1/macs", obj{"mac": "001122334499"})
	want(404, "not_found", "mgr", "POST", "/ports/2/vlans/2/macs", obj{"mac": "001122334499"})
	want(404, "not_found", "mgr", "DELETE", "/ports/2/vlans/2/macs/2", nil)
	want(404, "not_found", "mgr", "POST", "/ports/1/vlans/2/macs", obj{"mac": "001122334499"}) // VLAN of another port
	want(409, "mac_minimum", "mgr", "DELETE", "/ports/1/vlans/1/macs/1", nil)
	h.must(200, "mgr", "POST", "/ports/1/vlans/1/macs", obj{"mac": "0011.2233.44AA"}, &p)
	if m := p.VLANs[0].MACs; len(m) != 2 || m[1].MAC != "0011223344aa" {
		t.Errorf("added: %+v", m)
	}
	want(409, "mac_limit", "mgr", "POST", "/ports/1/vlans/1/macs", obj{"mac": "001122334499"})
	for mac, code := range map[string]string{"": "required", "0011": "mac", "ff:ff:ff:ff:ff:ff": "mac_multicast", "00:00:00:00:00:00": "mac_zero", "0011223344aa": "taken"} {
		want(422, code, "mgr", "POST", "/ports/1/vlans/1/macs", obj{"mac": mac})
	}
	// A member learns that an address is taken, not by whom.
	w := h.raw("mgr", "POST", "/ports/1/vlans/1/macs", obj{"mac": "001122334401"})
	if w.Code != 422 || strings.Contains(w.Body.String(), "Other") {
		t.Errorf("conflict for a member: %s", w.Body)
	}
	if got := h.refused("POST", "/ports/1/vlans/1/macs", obj{"mac": "001122334401"}, map[string]string{"mac": "taken"}); len(got.Error.Details) != 1 || got.Error.Details[0].Label != "Other" {
		t.Errorf("conflict for an operator: %+v", got.Error)
	}
	// Operators are not bound by the limits, and other VLANs are separate.
	h.must(200, "op", "POST", "/ports/1/vlans/1/macs", obj{"mac": "001122334499"}, nil)
	h.must(200, "op", "POST", "/ports/1/vlans/3/macs", obj{"mac": "001122334401"}, nil)
	h.must(200, "mgr", "DELETE", "/ports/1/vlans/1/macs/1", nil, nil)

	// The setting can let everyone at the member do it, within the same limits.
	allow("everyone")
	h.must(200, "view", "GET", "/ports/1", nil, &p)
	if !p.EditMACs {
		t.Error("a viewer is not told it may edit")
	}
	want(409, "mac_limit", "view", "POST", "/ports/1/vlans/1/macs", obj{"mac": "0011223344bb"})
	want(404, "not_found", "view", "DELETE", "/ports/2/vlans/2/macs/2", nil)
	h.must(200, "op", "POST", "/ports/1/vlans/1/macs", obj{"mac": "0011223344bb"}, &p)
	h.must(200, "view", "DELETE", fmt.Sprintf("/ports/1/vlans/1/macs/%d", p.VLANs[0].MACs[2].ID), nil, nil)
	allow("managers")

	// Vendor names, and the table that compares learned with configured.
	if w := h.raw("op", "PUT", "/oui", nil); w.Code != 422 {
		t.Errorf("empty vendor list: %d", w.Code)
	}
	r := httptest.NewRequest("PUT", "/oui", strings.NewReader("00-11-22   (hex)\t\tEXAMPLE\r\n001122     (base 16)\t\tExample Devices\r\n"))
	r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie["op"]})
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, r)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"prefixes":1`) {
		t.Fatalf("vendor list: %d %s", rec.Code, rec.Body)
	}
	for mac, want := range map[string]string{"00:11:22:33:44:55": "Example Devices", "001122": "Example Devices", "02:00:00:00:00:01": "local", "a4-b1-c1-00-00-00": ""} {
		var got obj
		h.must(200, "op", "GET", "/oui/"+mac, nil, &got)
		if got["vendor"] != want {
			t.Errorf("%s: %v", mac, got)
		}
	}
	h.must(422, "op", "GET", "/oui/xyz", nil, nil)
	h.DB.Exec(`INSERT INTO learned_macs VALUES (1,1,'001122334499','2026-01-01T00:00:00Z','2026-01-02T00:00:00Z'),(1,1,'020000000001','2026-01-01T00:00:00Z','2026-01-03T00:00:00Z')`)
	for q, want := range map[string]string{"": "001122334401.0 001122334401.0 001122334499.1 0011223344aa.0 020000000001.1", "source=unexpected": "020000000001.1", "source=unseen&vlan=1": "001122334401.0 0011223344aa.0", "source=learned&sort=-seen": "020000000001.1 001122334499.1", "q=Example+Dev&source=learned": "001122334499.1", "q=44:99": "001122334499.1", "source=configured&q=192": "-"} {
		var page Page[MACRow]
		h.must(200, "op", "GET", "/macs?"+q, nil, &page)
		var got []string
		for _, m := range page.Items {
			got = append(got, fmt.Sprintf("%s.%d", m.MAC, map[bool]int{true: 1}[m.Seen]))
		}
		if len(got) == 0 {
			got = []string{"-"}
		}
		if s := strings.Join(got, " "); s != want || page.Total != len(page.Items) {
			t.Errorf("MAC table %q: %s", q, s)
		}
	}

	// A failed download keeps the stored list.
	source := portsOUISource
	defer func() { portsOUISource = source }()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", 503) }))
	defer fake.Close()
	portsOUISource = fake.URL
	if _, err := h.DB.Exec(`INSERT INTO settings (key, value) VALUES ('ports', '{"vendorDownload":true}') ON CONFLICT (key) DO UPDATE SET value = json_set(value, '$.vendorDownload', json('true'))`); err != nil {
		t.Fatal(err)
	}
	h.refused("POST", "/oui/refresh?replace=1", nil, map[string]string{"": "oui_unreachable"})
	if h.text(`SELECT count(*) FROM oui`) != "1" {
		t.Error("the vendor list is gone")
	}

	// The same rules hold for scripts, with a key instead of a session.
	script := func(user, method, path string, body any) *httptest.ResponseRecorder {
		member := map[string]int64{"mgr": 2, "view": 3}[user]
		secret := h.apiKey(member)
		r := httptest.NewRequest(method, "/api/v4"+path, portsBody(t, body))
		r.Header.Set("X-IXP-Manager-API-Key", secret)
		w := httptest.NewRecorder()
		h.h.ServeHTTP(w, r)
		return w
	}
	h.must(401, "", "GET", "/api/v4/vlan-interfaces/1/l2-addresses", nil, nil)
	if w := script("view", "POST", "/vlan-interfaces/1/l2-addresses", obj{"mac": "001122334477"}); w.Code != 403 {
		t.Errorf("viewer key: %d", w.Code)
	}
	if w := script("mgr", "GET", "/vlan-interfaces/2/l2-addresses", nil); w.Code != 403 {
		t.Errorf("another member's addresses: %d %s", w.Code, w.Body)
	}
	if w := script("mgr", "GET", "/vlan-interfaces/1/l2-addresses", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"mac":"001122334499"`) {
		t.Errorf("own addresses: %d %s", w.Code, w.Body)
	}
	h.must(200, "op", "DELETE", "/ports/1/vlans/1/macs/4", nil, nil)
	w = script("mgr", "POST", "/vlan-interfaces/1/l2-addresses", obj{"mac": "001122334477"})
	var made portsV4MAC
	portsDecode(t, w.Body.Bytes(), &made)
	if w.Code != 201 || made.ID == 0 || made.MAC != "001122334477" {
		t.Fatalf("create by key: %d %s", w.Code, w.Body)
	}
	if w := script("mgr", "DELETE", fmt.Sprintf("/vlan-interfaces/1/l2-addresses/%d", made.ID), nil); w.Code != 204 {
		t.Errorf("delete by key: %d %s", w.Code, w.Body)
	}
	if w := script("mgr", "DELETE", "/vlan-interfaces/9/l2-addresses/1", nil); w.Code != 404 {
		t.Errorf("unknown attachment: %d", w.Code)
	}
	// With the setting on "everyone" the key of an ordinary user is enough.
	allow("everyone")
	w = script("view", "POST", "/vlan-interfaces/1/l2-addresses", obj{"mac": "001122334478"})
	portsDecode(t, w.Body.Bytes(), &made)
	if w.Code != 201 {
		t.Fatalf("create by a viewer's key: %d %s", w.Code, w.Body)
	}
	if w := script("view", "DELETE", fmt.Sprintf("/vlan-interfaces/1/l2-addresses/%d", made.ID), nil); w.Code != 204 {
		t.Errorf("delete by a viewer's key: %d %s", w.Code, w.Body)
	}
	if w := script("view", "POST", "/vlan-interfaces/2/l2-addresses", obj{"mac": "001122334478"}); w.Code != 403 {
		t.Errorf("another member's addresses: %d %s", w.Code, w.Body)
	}
}

func TestPortsJobs(t *testing.T) {
	h := portsLab(t)
	source := portsOUISource
	defer func() { portsOUISource = source }()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "001122     (base 16)\t\tExample Maker\n")
	}))
	defer fake.Close()
	portsOUISource = fake.URL
	run := map[string]func(context.Context) (string, error){}
	for _, j := range h.PortsJobs() {
		run[j.Name] = j.Run
	}
	if _, err := run["vendor-list"](t.Context()); err != nil || h.text(`SELECT count(*) FROM oui`) != "0" {
		t.Errorf("downloaded without permission: %v", err)
	}
	if _, err := h.DB.Exec(`INSERT INTO settings (key, value) VALUES ('ports', '{"vendorDownload":true}')`); err != nil {
		t.Fatal(err)
	}
	if got, err := run["vendor-list"](t.Context()); err != nil || got != jobs.Say("vendor_list", "prefixes", 1) {
		t.Errorf("vendor list: %q %v", got, err)
	}
	fake.Close()
	if _, err := run["vendor-list"](t.Context()); err == nil || h.text(`SELECT count(*) FROM oui`) != "1" {
		t.Errorf("a failed download must keep the old list: %v", err)
	}
	// None of these switches can be asked yet, and the job says so by name.
	if got, err := run["learn-macs"](t.Context()); err == nil || !strings.HasPrefix(err.Error(), "3 switches could not be read: sw1: ") || got != jobs.Say("macs_learned", "switches", 0, "addresses", 0, "expired", 0) {
		t.Errorf("learn: %q %v", got, err)
	}
}

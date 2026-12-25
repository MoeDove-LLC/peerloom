package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/jobs"
)

// platformHarness mounts only this module, the way the server does, on an
// exchange with two switches. Member 2 has a port in VLAN 10, member 3 a LAG
// across both switches.
func platformHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.FilesDir, h.BaseURL = t.TempDir(), "https://ixp.example.net"
	r := chi.NewRouter()
	h.PlatformLinks(r.With(h.ID.Load, h.ID.LoadKey))
	r.Route("/admin/api/v4", func(r chi.Router) {
		r.Use(h.ID.Load, h.ID.LoadKey, identity.Require(identity.Operator))
		h.PlatformMachine(r)
	})
	r.Group(func(r chi.Router) {
		r.Use(h.ID.Load)
		role := func(want identity.Role) chi.Router { return r.With(identity.Require(want)) }
		h.platformRoutes(role(identity.Operator), role(identity.Manager), role(identity.Viewer), r)
	})
	h.h = r
	h.exec(`UPDATE members SET kind = 'internal' WHERE id = 1;
		UPDATE members SET asn = 64999, joined_on = '2020-01-02' WHERE id = 1;
		UPDATE members SET asn = 13335, joined_on = '2021-03-04', as_set_v4 = 'AS-EXAMPLE', company = '{"registeredName":"AT&T O''Brien Holdings"}' WHERE id = 2;
		UPDATE members SET asn = 3856, joined_on = '2022-05-06' WHERE id = 3;
		INSERT INTO infrastructures (id,name,short_name,is_primary,ixf_id) VALUES (1,'LAN One','one',1,77);
		INSERT INTO facilities (id,name,short_name,tag,city) VALUES (1,'North House','nh','NH','Dublin');
		INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R 01');
		INSERT INTO vendors (id,name,short_name) VALUES (1,'Arista','arista');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,mgmt_ipv4,mgmt_ipv6,mgmt_mac,model,last_polled_at,active) VALUES
			(1,1,1,1,'swi1','swi1.example.net','192.0.2.1',NULL,'001c73aabb01','DCS-7050',strftime('%Y-%m-%dT%H:%M:%SZ','now'),1),
			(2,1,1,1,'swi2','swi2.example.net',NULL,'2001:db8:ff::2',NULL,'DCS-7050',strftime('%Y-%m-%dT%H:%M:%SZ','now'),1),
			(3,1,1,1,'old1','old1.example.net',NULL,NULL,NULL,NULL,NULL,0);
		INSERT INTO switch_ports (id,switch_id,role,name,if_index,speed_mbps,mac) VALUES (1,1,'peering','Ethernet12',12,10000,'001c73aabb12'),(2,1,'peering','Ethernet13',13,10000,NULL),(3,2,'peering','Ethernet1',1,10000,NULL),(4,1,'unset','Ethernet14',14,1000,NULL);
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering LAN',10,'peering'),(2,1,'Second LAN',20,'second');
		INSERT INTO subnets (vlan_id,family,prefix) VALUES (1,4,'198.51.100.0/24'),(1,6,'2001:db8:1::/64');
		INSERT INTO ports (id,member_id,name) VALUES (1,2,'Main port'),(2,3,NULL);
		INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (1,1,1,'connected'),(2,2,2,'connected'),(3,2,3,'connected')`)
	for i, a := range []string{"198.51.100.10", "2001:db8:1::10", "198.51.100.11", "2001:db8:1::11", "198.51.100.12", "198.51.100.200", "198.51.100.1"} {
		h.address(int64(i+1), 1, a)
	}
	h.exec(`UPDATE ip_addresses SET reserved_for = 'Ticket 7' WHERE id = 6;
		INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,ipv6_id,rs_client) VALUES (1,1,1,1,1,1,2,1),(2,2,1,1,3,0,NULL,0);
		INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (1,1,'3c4937000001'),(2,1,'3c4937000002');
		INSERT INTO learned_macs (port_id,vlan_id,mac,first_seen,last_seen) VALUES (1,1,'3c4937000001',strftime('%Y-%m-%dT%H:%M:%SZ','now'),strftime('%Y-%m-%dT%H:%M:%SZ','now')),(2,1,'3c4937000099','2024-01-01T00:00:00Z',strftime('%Y-%m-%dT%H:%M:%SZ','now'));
		INSERT INTO oui (prefix,organisation) VALUES ('3c4937','Example Devices');
		INSERT INTO patch_panels (id,rack_id,name,colo_reference,cable,connector) VALUES (1,1,'PP-01','COLO-1','smf','lc');
		INSERT INTO patch_ports (id,panel_id,number,state,member_id,colo_circuit_ref,ticket_ref,assigned_on) VALUES (42,1,1,'connected',2,'XC_100%','T-1','2024-01-01'),(43,1,2,'awaiting_xconnect',3,'XC-200','T-2','2024-02-02');
		INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,mgmt_host,looking_glass_url,updated_at) VALUES
			(1,'rs1-ipv4',1,4,'server','Route server 1','rs1','198.51.100.1','198.51.100.1',64999,'bird2','192.0.2.8','http://192.0.2.8/api',strftime('%Y-%m-%dT%H:%M:%SZ','now'));
		INSERT INTO router_configs (router_id,body_enc,fetched_at,applied_at) VALUES (1,'x','2024-01-01T00:00:00Z','2024-01-01T00:00:00Z')`)
	return h
}

func (h *harness) exec(query string, args ...any) {
	h.t.Helper()
	if _, err := h.DB.Exec(query, args...); err != nil {
		h.t.Fatalf("%v\n%.200s", err, query)
	}
}

func (h *harness) address(id, vlan int64, ip string) {
	h.t.Helper()
	a := netip.MustParseAddr(ip)
	key, family := a.As16(), 4
	if a.Is6() {
		family = 6
	}
	h.exec(`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (?,?,?,?,?)`, id, vlan, family, ip, key[:])
}

// send makes any request and returns the whole reply.
func (h *harness) send(user string, r *http.Request) *httptest.ResponseRecorder {
	if user != "" {
		r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie[user]})
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

func (h *harness) get(user, path string) *httptest.ResponseRecorder {
	return h.send(user, httptest.NewRequest("GET", path, nil))
}

// allow checks one request for every kind of caller: anonymous, viewer,
// manager, operator.
func (h *harness) allow(method, path string, body any, want [4]int) {
	h.t.Helper()
	for i, user := range []string{"", "view", "mgr", "op"} {
		if got := h.call(user, method, path, body, nil); got != want[i] {
			h.t.Errorf("%s %s as %q: %d want %d", method, path, user, got, want[i])
		}
	}
}

func TestPlatformPermissions(t *testing.T) {
	h := platformHarness(t)
	operators, members, everyone := [4]int{401, 403, 403, 200}, [4]int{401, 200, 200, 200}, [4]int{200, 200, 200, 200}
	for path, want := range map[string][4]int{
		"/search?q=as13335": members, "/home/member": members, "/home/queue": operators, "/audit": operators, "/audit/filters": operators,
		"/settings": operators, "/settings/ixf-check": operators, "/jobs": operators, "/jobs/housekeeping/runs": operators,
		"/documents": everyone, "/documents/members": operators, "/documents/limits": operators, "/document-folders": operators,
		"/documents?member=2": members, "/documents?member=3": {401, 404, 404, 200}, "/documents/9/download": {401, 404, 404, 404},
		"/documents/9/versions": {401, 403, 403, 404}, "/documents/9/downloads": {401, 403, 403, 404},
		"/v4/ping": everyone, "/v4/test": everyone, "/v4/test-auth": members, "/v4/member-export/ixf": everyone, "/v4/member-export/ixf/0.6": everyone,
		"/apiv1/member-list/list": everyone, "/apiv1/member-list/list/version/0.7": everyone,
		"/admin/api/v4/nagios/customers/1/4": operators, "/admin/api/v4/nagios/switches/1": operators, "/admin/api/v4/nagios/birdseye-daemons": operators,
		"/admin/api/v4/nagios/birdseye-bgp-sessions/1/4/1": operators, "/admin/api/v4/sflow-receivers/pretag.map": operators, "/admin/api/v4/sflow-receivers/receivers.lst": operators,
		"/admin/api/v4/sflow-receivers.json": operators, "/admin/api/v4/sflow-receivers.yaml": operators, "/admin/api/v4/sflow-db-mapper/learned-macs": operators,
		"/admin/api/v4/sflow-db-mapper/configured-macs": operators, "/admin/api/v4/vlan-interface/l2-addresses/1": operators,
	} {
		h.allow("GET", path, nil, want)
	}
	h.allow("PUT", "/settings", map[string]any{"changes": map[string]any{"exchange.city": "Cork"}}, operators)
	h.allow("POST", "/document-folders", map[string]any{"name": "Policies"}, [4]int{401, 403, 403, 200})
	h.allow("PUT", "/document-folders/1", map[string]any{"name": "Rules"}, operators)
	h.allow("DELETE", "/document-folders/1", nil, [4]int{401, 403, 403, 204})
	h.allow("PUT", "/documents/9", map[string]any{"name": "x"}, [4]int{401, 403, 403, 404})
	h.allow("DELETE", "/documents/9", nil, [4]int{401, 403, 403, 404})
	h.allow("POST", "/documents", nil, [4]int{401, 403, 403, 400})
	h.allow("POST", "/documents/9/versions", nil, [4]int{401, 403, 403, 404})
	h.allow("POST", "/jobs/nothing/run", nil, [4]int{401, 403, 403, 404})
}

// hits flattens a search reply to "type:title:state" in display order.
func (h *harness) hits(user, q string) []string {
	h.t.Helper()
	var out struct{ Groups []searchGroup }
	if c := h.call(user, "GET", "/search?q="+strings.NewReplacer("%", "%25", " ", "%20", "&", "%26", "#", "%23", "+", "%2B").Replace(q), nil, &out); c != 200 {
		h.t.Fatalf("search %q: %d", q, c)
	}
	list := []string{}
	for _, g := range out.Groups {
		for _, x := range g.Items {
			list = append(list, g.Type+":"+x.Title+":"+x.State)
		}
	}
	return list
}

func TestPlatformSearch(t *testing.T) {
	h := platformHarness(t)
	h.exec(`INSERT INTO contacts (id,member_id,name,email) VALUES (1,2,'Ann Example','ann@example.net'),(2,3,'Bob Other','bob@other.example');
		INSERT INTO users (id,username,name,email) VALUES (4,'bob.other','Bob','bob@other.example'); INSERT INTO memberships (user_id,member_id,role) VALUES (4,3,'viewer');
		INSERT INTO members (id,name,short_name,display_name,kind,asn,status,left_on) VALUES (4,'Gone Net','gone','Gone','full',64777,'normal','2023-01-01'),(5,'Held Net','held','Held','full',64778,'suspended',NULL);
		INSERT INTO outbox_mails (id,message_id,kind,subject,created_at) VALUES (1,'m1','welcome','Welcome','2026-01-02T03:04:05Z');
		INSERT INTO outbox_recipients (id,mail_id,address,status,next_attempt_at,give_up_at) VALUES (7,1,'Ann@example.net','failed','2026-01-02T03:04:05Z','2026-01-04T03:04:05Z')`)
	const (
		example = "member:Example Net:normal"
		mine    = "address:198.51.100.10:assigned"
		theirs  = "address:198.51.100.11:assigned"
		mac     = "mac:3c:49:37:00:00:01:configured_seen"
	)
	for _, c := range []struct {
		user, q string
		want    []string // must all be there
		not     []string // substrings that must not
	}{
		{"op", "13335", []string{example}, nil},
		{"op", "AS13335", []string{example}, []string{"vlan:"}},
		{"op", "as 13335", []string{example}, nil},
		{"op", "as-example", []string{example}, nil},
		{"op", "RIPE::AS-EXAMPLE", []string{example}, nil},
		{"op", "10", []string{"vlan:Peering LAN:"}, nil},
		{"op", "at&t", []string{example}, nil},
		{"op", "O'Brien", []string{example}, nil},
		{"view", "O'Brien", nil, []string{example}}, // the registered name is not in the directory
		{"op", "198.51.100.10", []string{mine}, []string{"198.51.100.1:", "198.51.100.11"}},
		{"op", "198.51.100.12", []string{"address:198.51.100.12:free"}, nil},
		{"op", "198.51.100.200", []string{"address:198.51.100.200:reserved"}, nil},
		{"op", "198.51.100.77", []string{"address:198.51.100.77:not_listed"}, nil},
		{"op", "198.51.100.1", []string{"address:198.51.100.1:router", "router:Route server 1:"}, []string{"198.51.100.10"}},
		{"op", "2001:0DB8:0001::0010", []string{"address:2001:db8:1::10:assigned"}, nil},
		{"op", ".11", []string{theirs}, nil},
		{"op", "::10", []string{"address:2001:db8:1::10:assigned"}, nil},
		{"op", ":10", []string{"address:2001:db8:1::10:assigned"}, nil},
		{"op", "198.51.", []string{mine, theirs}, nil},
		{"op", "198.51.100.0/24", []string{"subnet:198.51.100.0/24:"}, nil},
		{"op", "192.0.2.1", []string{"switch:swi1:"}, nil},
		{"op", "3c:49:37:00:00:01", []string{mac}, nil},
		{"op", "3C49.3700.0001", []string{mac}, nil},
		{"op", "3c-49-37-00-00-01", []string{mac}, nil},
		{"op", "3c4937000001", []string{mac}, nil},
		{"op", "3c:49:37", []string{mac, "mac:3c:49:37:00:00:99:seen"}, nil},
		{"op", "3C4937", []string{mac, "mac:3c:49:37:00:00:99:seen"}, nil},
		{"op", "001c.73aa.bb12", []string{"switch_port:swi1 Ethernet12:connected"}, nil},
		{"op", "001c73aabb01", []string{"switch:swi1:"}, nil},
		{"op", "PPP-00042", []string{"cross_connect:PPP-00042:connected"}, nil},
		{"op", "ppp42", []string{"cross_connect:PPP-00042:connected"}, nil},
		{"op", "xc:_100%", []string{"cross_connect:PPP-00042:connected"}, []string{"PPP-00043"}},
		{"op", "xc:T-2", []string{"cross_connect:PPP-00043:awaiting_xconnect"}, nil},
		{"op", "swi1 ethernet12", []string{"switch_port:swi1 Ethernet12:connected"}, []string{"Ethernet13"}},
		{"op", "swi1 eth14", nil, nil},
		{"op", "Ethernet14", []string{"switch_port:swi1 Ethernet14:unused"}, nil},
		{"op", "@mgr", []string{"user:mgr:"}, nil},
		{"op", "@bob.o", []string{"user:bob.other:"}, nil},
		{"op", "bob@other.example", []string{"user:bob.other:", "contact:Bob Other:"}, nil},
		{"op", "rs1", []string{"router:Route server 1:"}, nil},
		{"op", "north", []string{"facility:North House:"}, nil},
		{"op", "gone", []string{"member:Gone Net:left"}, nil},
		{"op", "%", nil, []string{"member:"}},
		{"op", "zzzz", nil, []string{":"}},

		// Members: the directory, and otherwise only their own things.
		{"view", "3856", []string{"member:Other Net:normal"}, nil},
		{"view", "gone", nil, []string{"Gone"}},
		{"view", "as64778", nil, []string{"Held"}},
		{"view", "198.51.100.10", []string{mine}, nil},
		{"view", "198.51.100.11", nil, []string{"address:"}},
		{"view", "198.51.100.12", nil, []string{"address:"}},
		{"view", "198.51.100.77", nil, []string{"address:"}},
		{"view", "198.51.", []string{mine}, []string{"100.11", "100.12"}},
		{"view", "3c:49:37", []string{mac}, []string{"00:02", "00:99"}},
		{"view", "PPP-42", []string{"cross_connect:PPP-00042:connected"}, nil},
		{"view", "PPP-43", nil, []string{"cross_connect"}},
		{"mgr", "xc:T-1", nil, []string{"cross_connect"}}, // our ticket reference, not theirs
		{"mgr", "xc:_100", []string{"cross_connect:PPP-00042:connected"}, nil},
		{"view", "swi1 ethernet12", []string{"port:Main port:"}, []string{"switch_port"}},
		{"view", "ethernet13", nil, []string{"port"}},
		{"view", "10", nil, []string{"vlan"}},
		{"view", "192.0.2.1", nil, []string{"switch"}},
		{"view", "@mgr", []string{"user:mgr:"}, nil},
		{"view", "@bob", nil, []string{"bob"}},
		{"view", "ann", nil, []string{"contact"}},
		{"mgr", "ann", []string{"contact:Ann Example:"}, nil},
		{"mgr", "bob", nil, []string{"bob", "Bob"}},
		{"op", "ann@example.net", []string{"mail:Welcome:failed", "contact:Ann Example:"}, nil},
		{"mgr", "ann@example.net", []string{"contact:Ann Example:"}, []string{"mail:"}},
	} {
		got := h.hits(c.user, c.q)
		for _, w := range c.want {
			if !slices.Contains(got, w) {
				t.Errorf("%s %q: no %s in %v", c.user, c.q, w, got)
			}
		}
		for _, bad := range c.not {
			if slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, bad) }) {
				t.Errorf("%s %q: %s in %v", c.user, c.q, bad, got)
			}
		}
	}
	// The best kind of match comes first.
	if got := h.hits("op", "198.51.100.1"); got[0] != "address:198.51.100.1:router" {
		t.Errorf("order: %v", got)
	}
	// A viewer sees colleagues but not their mail addresses.
	if s := h.get("view", "/search?q=@mgr").Body.String(); strings.Contains(s, "m@example.net") {
		t.Errorf("address shown to a viewer: %s", s)
	}
	if c := h.call("op", "GET", "/search?q="+strings.Repeat("a", 201), nil, nil); c != 422 {
		t.Errorf("long search: %d", c)
	}
	if got := h.hits("op", ""); len(got) != 0 {
		t.Errorf("empty search: %v", got)
	}
}

func TestPlatformQueue(t *testing.T) {
	h := platformHarness(t)
	type reply struct {
		Groups  []queueGroup
		Figures struct {
			Members        int
			ConnectedPorts int
			CapacityMbps   int64
		}
	}
	read := func(path string) map[string]queueGroup {
		t.Helper()
		var q reply
		if c := h.call("op", "GET", path, nil, &q); c != 200 {
			t.Fatalf("%s: %d", path, c)
		}
		if q.Figures.Members != 2 || q.Figures.ConnectedPorts < 1 {
			t.Errorf("figures: %+v", q.Figures)
		}
		out := map[string]queueGroup{}
		for _, g := range q.Groups {
			out[g.Kind] = g
		}
		return out
	}
	// The fixture has one member waiting for a cross-connect, one MAC address
	// nobody configured, and one route server client without IRR data.
	g := read("/home/queue")
	if len(g) != 3 || g["xc_connect"].Items[0].Title != "Other" || g["mac_unknown"].Items[0].Detail[0] != "3c:49:37:00:00:99" || g["irr_missing"].Total != 2 || g["irr_missing"].Items[0].Reason != "empty" {
		t.Fatalf("first look: %+v", g)
	}
	h.exec(`UPDATE port_links SET state = 'quarantine' WHERE id = 1; UPDATE port_links SET state = 'awaitingxconnect' WHERE id = 3;
		UPDATE routers SET updated_at = '2024-01-01T00:00:00Z';
		INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,update_started_at,paused) VALUES (2,'stuck',1,4,'server','Stuck','s','1.1.1.1','198.51.100.2',1,'bird2','2024-01-01T00:00:00Z',0),(3,'paused',1,4,'server','Paused','p','1.1.1.2','198.51.100.3',1,'bird2',NULL,1);
		UPDATE switches SET last_poll_error = 'timeout' WHERE id = 1;
		UPDATE patch_ports SET state = 'awaiting_cease' WHERE id = 42;
		UPDATE members SET left_on = date('now','+3 days') WHERE id = 3;
		INSERT INTO ports (id,member_id) VALUES (9,2);
		INSERT INTO api_keys (id,membership_id,digest,description,expires_at) SELECT 77,id,'d','Automation',strftime('%Y-%m-%dT%H:%M:%SZ','now','+2 days') FROM memberships WHERE user_id = 2;
		INSERT INTO app_passwords (user_id,description,kind,hash,devices,expires_at,created_at) SELECT 1,'Switches','bcrypt','x',1,strftime('%Y-%m-%dT%H:%M:%SZ','now','+3 days'),'2024-01-01T00:00:00Z' UNION ALL SELECT 1,'later','bcrypt','x',0,strftime('%Y-%m-%dT%H:%M:%SZ','now','+90 days'),'2024-01-01T00:00:00Z';
		INSERT INTO jobs (name,every_seconds,next_run_at,status,message,finished_at) VALUES ('poll',60,strftime('%Y-%m-%dT%H:%M:%SZ','now','+1 hour'),'failed','no route','2024-01-01T00:00:00Z')`)
	g = read("/home/queue")
	for kind, title := range map[string]string{"port_quarantine": "Example", "port_awaiting": "Other", "router_stale": "Route server 1", "router_stuck": "Stuck", "switch_unreachable": "swi1", "xc_cease": "Example",
		"member_leaving": "Other", "port_unfinished": "Example", "key_expiring": "Automation", "app_password_expiring": "Switches", "job_failed": "poll"} {
		if len(g[kind].Items) != 1 || g[kind].Total != 1 || g[kind].Items[0].Title != title {
			t.Errorf("%s: %+v", kind, g[kind])
		}
	}
	if r := g["port_unfinished"].Items[0].Reason; r != "no_link" {
		t.Errorf("unfinished port: %s", r)
	}
	// Its owner is the one to talk to, and has a page.
	if id := g["key_expiring"].Items[0].ID; id != 2 {
		t.Errorf("an API key leads to %d, want its owner", id)
	}
	if x := g["app_password_expiring"].Items[0]; x.ID != 1 || x.Reason != "devices" || x.Detail[0] != "op" {
		t.Errorf("an application password: %+v", x)
	}
	h.exec(`INSERT INTO settings (key,value) VALUES ('security','{"appPasswords":false}')`)
	if g := read("/home/queue"); g["app_password_expiring"].Total != 0 {
		t.Error("application passwords are switched off and still listed")
	}
	if one := read("/home/queue?kind=router_stuck"); len(one) != 1 {
		t.Errorf("one kind: %v", one)
	}
}

func TestPlatformMemberHome(t *testing.T) {
	h := platformHarness(t)
	h.exec(`UPDATE port_links SET state = 'quarantine' WHERE id = 1`)
	type reply struct {
		Member struct {
			ID  int64
			ASN int64
		}
		Ports         []homePort
		CrossConnects struct{ Total, Awaiting int }
		Tasks         []struct {
			Kind  string
			Count int
		}
		RecentMembers []struct{ Name string }
	}
	var v, m reply
	h.call("view", "GET", "/home/member", nil, &v)
	h.call("mgr", "GET", "/home/member", nil, &m)
	if v.Member.ID != 2 || v.Member.ASN != 13335 || len(v.Ports) != 1 || v.Ports[0].Links[0].Place != "swi1 Ethernet12" || v.Ports[0].Links[0].SpeedMbps != 10000 ||
		!slices.Equal(v.Ports[0].Addresses, []string{"198.51.100.10", "2001:db8:1::10"}) || !v.Ports[0].RouteServer || v.CrossConnects.Total != 1 {
		t.Errorf("summary: %+v", v)
	}
	kinds := func(r reply) string {
		s := ""
		for _, x := range r.Tasks {
			s += x.Kind + " "
		}
		return s
	}
	if got := kinds(v); got != "second_factor port_quarantine " {
		t.Errorf("viewer's tasks: %s", got)
	}
	if got := kinds(m); got != "noc_contact second_manager second_factor port_quarantine " {
		t.Errorf("manager's tasks: %s", got)
	}
	if len(v.RecentMembers) != 1 || v.RecentMembers[0].Name != "Other" {
		t.Errorf("newcomers: %+v", v.RecentMembers)
	}
}

func TestPlatformAudit(t *testing.T) {
	h := platformHarness(t)
	h.exec(`INSERT INTO audit_log (at,actor_id,on_behalf_of,action,entity,entity_id,member_id,summary,changes) VALUES
		('2024-05-01T23:59:59Z',1,NULL,'create','port',7,2,'Port 7','{"name":[null,"A"]}'),
		('2024-05-02T10:00:00Z',1,2,'update','router',8,NULL,'100% rs1','{"md5":["old pass","new pass"],"snmpCommunity":["x","y"],"name":["a","b"],"apiKey":["not set","set"],"hasPassword":[false,true]}'),
		('2024-05-03T00:00:00Z',NULL,NULL,'update','member',2,2,'Imported','[1,2]')`)
	type page struct {
		Items []AuditEntry
		Total int
	}
	for q, want := range map[string]int{"": 3, "entity=port": 1, "entity=port&entityId=7": 1, "entityId=8": 1, "member=2": 2, "actor=op": 2, "actor=MGR": 1, "action=update": 2, "q=100%25": 1, "q=imported": 1,
		"from=2024-05-02": 2, "to=2024-05-02": 2, "from=2024-05-02&to=2024-05-02": 1, "entity=nothing": 0, "size=1&page=2": 3} {
		var p page
		if c := h.call("op", "GET", "/audit?"+q, nil, &p); c != 200 || p.Total != want || p.Items == nil {
			t.Errorf("filter %q: %d, %d entries, want %d", q, c, p.Total, want)
		}
	}
	var p page
	h.call("op", "GET", "/audit?entity=router", nil, &p)
	e := p.Items[0]
	if e.Actor != "op" || e.OnBehalfOf != "mgr" || e.Changes["md5"] != [2]any{"•••", "•••"} || e.Changes["snmpCommunity"] != [2]any{"•••", "•••"} ||
		e.Changes["name"] != [2]any{"a", "b"} || e.Changes["apiKey"] != [2]any{"not set", "set"} || e.Changes["hasPassword"] != [2]any{false, true} {
		t.Errorf("entry: %+v", e)
	}
	p = page{}
	h.call("op", "GET", "/audit", nil, &p)
	if p.Items[0].Summary != "Imported" || len(p.Items[0].Changes) != 0 {
		t.Errorf("newest first, whatever its shape: %+v", p.Items[0])
	}
	var bad failure
	if c := h.call("op", "GET", "/audit?from=yesterday&member=x", nil, &bad); c != 422 || bad.Error.Fields["from"] != "date" || bad.Error.Fields["member"] != "type" {
		t.Errorf("bad filters: %d %+v", c, bad)
	}
	var f map[string][]string
	h.call("op", "GET", "/audit/filters", nil, &f)
	if !slices.Equal(f["entities"], []string{"member", "port", "router"}) || !slices.Equal(f["actors"], []string{"op"}) {
		t.Errorf("filter menus: %v", f)
	}
}

func TestPlatformSettings(t *testing.T) {
	h := platformHarness(t)
	put := func(changes map[string]any, out any) int {
		return h.call("op", "PUT", "/settings", map[string]any{"changes": changes}, out)
	}
	if c := put(map[string]any{"exchange.siteName": "Test IX portal", "ixf.accessKey": "correct horse", "queue.leavingDays": 45}, nil); c != 200 {
		t.Fatalf("save: %d", c)
	}
	body := h.get("op", "/settings").Body.String()
	if strings.Contains(body, "correct horse") || !strings.Contains(body, "Test IX portal") {
		t.Errorf("settings: %s", body)
	}
	var stored, log string
	h.DB.QueryRow(`SELECT group_concat(value) FROM settings`).Scan(&stored)
	h.DB.QueryRow(`SELECT changes FROM audit_log WHERE entity = 'settings'`).Scan(&log)
	if strings.Contains(stored+log, "correct horse") || !strings.Contains(log, `"exchange.siteName"`) || !strings.Contains(log, `"ixf.accessKey"`) {
		t.Errorf("stored %s\nlogged %s", stored, log)
	}
	var bad failure
	if c := put(map[string]any{"queue.leavingDays": 0, "exchange.city": "Cork", "nonsense.key": 1}, &bad); c != 422 || bad.Error.Fields["queue.leavingDays"] != "range" || bad.Error.Fields["nonsense.key"] != "unknown" {
		t.Errorf("validation: %d %+v", c, bad)
	}
	if strings.Contains(h.get("op", "/settings").Body.String(), "Cork") {
		t.Error("a refused form was partly saved")
	}
	if c := put(map[string]any{}, nil); c != 400 {
		t.Errorf("nothing to save: %d", c)
	}
}

// The export names the looking glass of this site, as long as visitors can use it.
func TestPlatformExportLookingGlass(t *testing.T) {
	h := platformHarness(t)
	h.exec(`UPDATE infrastructures SET ixf_id = 1; UPDATE routers SET looking_glass_access = 'public'`)
	const here = `"https://ixp.example.net/looking-glass"`
	named := func(what, version string, want int, address string) {
		t.Helper()
		for _, user := range []string{"", "op"} {
			s := h.get(user, "/v4/member-export/ixf"+version).Body.String()
			if strings.Count(s, `"looking_glass_urls"`) != want || strings.Count(s, address) != want {
				t.Errorf("%s: %q, want %d times %s in\n%s", what, user, want, address, s)
			}
		}
	}
	named("both subnets", "", 2, here)
	named("both subnets", "/0.7", 2, here)
	named("the oldest version knows none", "/0.6", 0, here)
	for what, change := range map[string]string{
		"no router for visitors": `UPDATE routers SET looking_glass_access = 'viewer'`, "only a quarantine router": `UPDATE routers SET quarantine = 1`, "no address of a router": `UPDATE routers SET looking_glass_url = ''`,
		"closed": `INSERT INTO settings (key,value) VALUES ('routing','{"lookingGlass":false}')`,
	} {
		h.exec(change)
		named(what, "", 0, here)
		h.exec(`UPDATE routers SET looking_glass_access = 'public', quarantine = 0, looking_glass_url = 'http://192.0.2.8/api'; DELETE FROM settings WHERE key = 'routing'`)
	}
	h.exec(`INSERT INTO settings (key,value) VALUES ('ixf','{"lookingGlassUrl":"https://lg.example.net"}'), ('routing','{"lookingGlass":false}')`)
	named("an address that was entered counts in any case", "", 2, `"https://lg.example.net"`)
}

func TestPlatformExport(t *testing.T) {
	h := platformHarness(t)
	h.exec(`UPDATE members SET peering_email = 'peer@example.net', noc_phone = '+353 1 000' WHERE id = 2;
		INSERT INTO tags (id,slug,label,internal) VALUES (1,'cdn','CDN',0),(2,'watch','Watch list',1); INSERT INTO member_tags VALUES (2,1),(2,2)`)
	w := h.get("", "/v4/member-export/ixf")
	if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Content-Type") != "application/json" || strings.Contains(w.Body.String(), "peer@example.net") {
		t.Errorf("anonymous: %d %v", w.Code, w.Header())
	}
	r := httptest.NewRequest("GET", "/v4/member-export/ixf", nil)
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	if c := h.send("", r).Code; c != 304 {
		t.Errorf("unchanged export: %d", c)
	}
	if s := h.get("view", "/v4/member-export/ixf").Body.String(); !strings.Contains(s, "peer@example.net") {
		t.Error("a signed-in caller gets contact details")
	}
	for user, internal := range map[string]bool{"": false, "mgr": false, "op": true} {
		if s := h.get(user, "/v4/member-export/ixf?withtags=1").Body.String(); !strings.Contains(s, `"cdn": "CDN"`) || strings.Contains(s, "Watch list") != internal {
			t.Errorf("tags as %q", user)
		}
	}
	if s := h.get("", "/v4/member-export/ixf?withtags=true").Body.String(); strings.Contains(s, "ixp_manager") {
		t.Error("only withtags=1 adds tags")
	}
	if s := h.get("", "/v4/member-export/ixf?ixfid_1=5").Body.String(); !strings.Contains(s, `"ixf_id": 5`) {
		t.Error("ixfid_1 was ignored")
	}
	// The export lists everybody who has joined, has not left and has a
	// connected port. Suspending a member does not take it out.
	h.exec(`UPDATE members SET status = 'suspended' WHERE id = 3`)
	if s := h.get("", "/v4/member-export/ixf").Body.String(); !strings.Contains(s, `"asnum": 3856`) {
		t.Error("a suspended member left the export")
	}
	h.exec(`UPDATE members SET status = 'normal' WHERE id = 3`)
	if c := h.get("", "/v4/member-export/ixf?ixfid_1=x").Code; c != 422 {
		t.Errorf("bad ixfid_1: %d", c)
	}
	// An access key is checked even while the export is open, and never where
	// none is configured.
	if c := h.get("op", "/v4/member-export/ixf?access_key=").Code; c != 401 {
		t.Errorf("empty key: %d", c)
	}
	h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"ixf.public": false, "ixf.accessKey": "open sesame"}}, nil)
	for path, want := range map[string]int{"/v4/member-export/ixf": 401, "/v4/member-export/ixf/1.0?access_key=wrong": 401, "/v4/member-export/ixf?access_key=open%20sesame": 200, "/apiv1/member-list/list": 401} {
		if w := h.get("", path); w.Code != want || strings.Contains(w.Body.String(), "peer@example.net") {
			t.Errorf("closed export, %s: %d want %d", path, w.Code, want)
		}
	}
	if c := h.get("view", "/v4/member-export/ixf").Code; c != 200 {
		t.Errorf("closed export, signed in: %d", c)
	}
	// The oldest path never knew who was asking.
	h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"ixf.public": true}}, nil)
	if s := h.get("op", "/apiv1/member-list/list").Body.String(); strings.Contains(s, "peer@example.net") {
		t.Error("the anonymous path shows contact details")
	}
	if w := h.get("", "/participants.json?withtags=1"); w.Code != 302 || w.Header().Get("Location") != "/api/v4/member-export/ixf?withtags=1" {
		t.Errorf("participants.json: %d %s", w.Code, w.Header().Get("Location"))
	}
	var check struct {
		Members         int
		MissingSettings []string
	}
	h.call("op", "GET", "/settings/ixf-check", nil, &check)
	if check.Members != 2 || !slices.Contains(check.MissingSettings, "exchange.supportEmail") {
		t.Errorf("check: %+v", check)
	}
}

func TestPlatformPingAndTest(t *testing.T) {
	h := platformHarness(t)
	var ping map[string]any
	h.call("", "GET", "/v4/ping", nil, &ping)
	if ping["software"] != "Peerloom" || ping["url"] != "https://ixp.example.net" || ping["ixf-export"] != true || ping["infrastructures"].([]any)[0].(map[string]any)["ixf_ix_id"] != 77.0 {
		t.Errorf("ping: %v", ping)
	}
	if s := h.get("", "/v4/test").Body.String(); !strings.Contains(s, "\nAuthenticated: No\n") {
		t.Errorf("anonymous: %q", s)
	}
	if s := h.get("view", "/v4/test").Body.String(); !strings.Contains(s, "\nAuthenticated: Yes, as: view\n") {
		t.Errorf("signed in: %q", s)
	}
	if s := h.get("mgr", "/v4/test?format=json").Body.String(); strings.TrimSpace(s) != `{"authenticated":true,"user_id":2,"username":"mgr","priv":2,"current_customer_id":2,"current_customer":"Example"}` {
		t.Errorf("as JSON: %s", s)
	}
	if s := h.get("", "/v4/test?format=json").Body.String(); strings.TrimSpace(s) != `{"authenticated":false}` {
		t.Errorf("anonymous as JSON: %s", s)
	}
	r := httptest.NewRequest("GET", "/v4/test", nil)
	r.Header.Set("X-IXP-Manager-API-Key", "wrong")
	if c := h.send("", r).Code; c != 401 {
		t.Errorf("a wrong key must not pass as anonymous: %d", c)
	}
}

func TestPlatformNagios(t *testing.T) {
	h := platformHarness(t)
	const base = "/admin/api/v4/nagios/"
	text := func(path string) string {
		t.Helper()
		w := h.get("op", base+path)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	has := func(path, s string, want ...string) {
		t.Helper()
		for _, x := range want {
			if !strings.Contains(s, x) {
				t.Errorf("%s: missing %q in\n%s", path, x, s)
			}
		}
	}
	s := text("customers/1/4")
	has("customers", s, "host_name            example-as13335-ipv4-vlanid1-vliid1\n", "address              198.51.100.10\n", "alias                Example Net / swi1 / Peering LAN.\n",
		"hostgroup_name       all-ipv4-vlanid-1\n", "hostgroup_name       switch-ipv4-vlanid-1-swi2\n", "hostgroup_name       rack-ipv4-vlanid-1-r-01\n", "hostgroup_name       facility-ipv4-vlanid-1-north-house\n",
		"members              example-as13335-ipv4-vlanid1-vliid1, \\\n                    other-as3856-ipv4-vlanid1-vliid2\n", "use                  ixp-manager-member-ping-service\n")
	if !strings.HasSuffix(s, "### END ###\n") || strings.Count(s, "define host {") != 2 {
		t.Errorf("a LAG across switches is one host:\n%s", s)
	}
	h.exec(`UPDATE port_vlans SET ipv4_ping = 0 WHERE id = 1; UPDATE port_vlans SET busy_host = 1 WHERE id = 2; UPDATE members SET name = 'Evil; }' || char(10) || 'define host {' WHERE id = 3`)
	s = text("customers/1/4/default?host_definition=my-host")
	has("customers with options", s, "check_command        null\n", "use                  my-host\n", "use                  ixp-manager-member-ping-busy-service\n")
	if strings.Count(s, "define service {") != 1 || strings.Contains(s, "\ndefine host {\n / swi1") || strings.Contains(s, "Evil;") {
		t.Errorf("text from a member name leaks into the format:\n%s", s)
	}
	// Post works like get.
	r := httptest.NewRequest("POST", base+"customers/1/4", strings.NewReader("host_definition=posted"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if w := h.send("op", r); w.Code != 200 || !strings.Contains(w.Body.String(), "use                  posted\n") {
		t.Errorf("posted form: %d", w.Code)
	}
	has("customers without anyone", text("customers/2/4"), "### END ###")
	if strings.Contains(text("customers/2/4"), "hostgroup {") {
		t.Error("an empty group")
	}
	h.exec(`UPDATE members SET status = 'suspended' WHERE id = 3`)
	if strings.Contains(text("customers/1/4"), "as3856") {
		t.Error("a suspended member is monitored")
	}

	s = text("switches/1")
	has("switches", s, "host_name            swi1.example.net\n    alias                swi1\n    address              192.0.2.1\n    _DBID                1\n", "address              2001:db8:ff::2\n",
		"hostgroup_name       ixp-production-switches-infraid-1\n", "hostgroup_name       ixp-switches-infraid-1-nh\n", "hostgroup_name       ixp-switches-infraid-1-arista-dcs-7050\n", ", \\\n                            swi2.example.net\n", "# Left out: old1")
	if strings.Contains(s, "old1.example.net") {
		t.Error("an unused switch is listed")
	}

	has("daemons", text("birdseye-daemons"), "host_name            bird-rs1-ipv4\n", "_apiurl              http://192.0.2.8/api\n", "hostgroup_name       bird-daemons\n")
	has("daemons of a VLAN", text("birdseye-daemons/default/1"), "hostgroup_name       bird-daemons-vlanid-1\n")
	s = text("birdseye-bgp-sessions/1/4/1")
	has("sessions", s, "host_name            example-as13335-ipv4-vlanid1-vliid1\n    service_description  BGP session to rs1-ipv4\n", "_protocol            pb_0001_as13335\n", "birdseye-rs-bgp-sessions-vlanid-1-ipv4-all\n", "birdseye-rs-bgp-sessions-vlanid-1-ipv4-rs1-ipv4\n")
	h.exec(`UPDATE routers SET kind = 'collector'`)
	has("collector sessions", text("birdseye-bgp-sessions/1/4/2"), "_protocol            pb_as13335_vli1_ipv4\n")

	for path, want := range map[string]int{"customers/9/4": 404, "customers/1/5": 404, "customers/x/4": 404, "customers/1/4/fancy": 404, "switches/9": 404, "birdseye-daemons/default/2": 404,
		"birdseye-bgp-sessions/1/4/1": 404, "birdseye-bgp-sessions/1/4/7": 404, "customers/1/4?host_definition=a%0Ab": 422} {
		if w := h.get("op", base+path); w.Code != want {
			t.Errorf("%s: %d want %d", path, w.Code, want)
		}
	}
}

func TestPlatformSflow(t *testing.T) {
	h := platformHarness(t)
	const base = "/admin/api/v4/"
	h.exec(`INSERT INTO sflow_targets (port_id,ip,udp_port) VALUES (1,'192.0.2.50',6343),(1,'2001:db8::50',6344),(2,'192.0.2.51',6343)`)
	for path, want := range map[string]string{
		"sflow-receivers/pretag.map":      "set_tag=1       src_mac=3c:49:37:00:00:01\nset_tag=1       dst_mac=3c:49:37:00:00:01\nset_tag=2       src_mac=3c:49:37:00:00:99\nset_tag=2       dst_mac=3c:49:37:00:00:99\n",
		"sflow-receivers/receivers.lst":   "id=1       ip=192.0.2.50:6343       tag=1\nid=1       ip=[2001:db8::50]:6344       tag=1\nid=2       ip=192.0.2.51:6343       tag=2\n",
		"sflow-db-mapper/learned-macs":    `{"1":{"10":{"3c4937000001":1,"3c4937000099":2}}}` + "\n",
		"sflow-db-mapper/configured-macs": `{"1":{"10":{"3c4937000001":1,"3c4937000002":2}}}` + "\n",
		"vlan-interface/l2-addresses/1":   `{"1":"3c4937000001"}` + "\n",
	} {
		if got := h.get("op", base+path).Body.String(); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", path, got, want)
		}
	}
	var out struct {
		List      []sflowTarget `json:"receiver_list"`
		Timestamp string
		Version   string `json:"ixpmanager_version"`
	}
	h.call("op", "GET", base+"sflow-receivers.json", nil, &out)
	if len(out.List) != 3 || out.List[0].Port != 1 || out.List[0].UDP != 6343 || !slices.Equal(out.List[2].MACs.Configured, []string{"3c:49:37:00:00:02"}) || out.Version == "" || out.Timestamp == "" {
		t.Errorf("JSON: %+v", out)
	}
	if s := h.get("op", base+"sflow-receivers.yaml").Body.String(); !strings.HasPrefix(s, "receiver_list:\n  - virtualinterfaceid: 1\n    dst_ip: \"192.0.2.50\"\n    dst_port: 6343\n    macaddresses:\n      learned:\n        - \"3c:49:37:00:00:01\"\n") {
		t.Errorf("YAML:\n%s", s)
	}
	h.exec(`DELETE FROM learned_macs; DELETE FROM sflow_targets`)
	if s := h.get("op", base+"sflow-db-mapper/learned-macs").Body.String(); s != "[]\n" {
		t.Errorf("nothing learned: %q", s)
	}
	if s := h.get("op", base+"sflow-receivers.yaml").Body.String(); !strings.HasPrefix(s, "receiver_list: []\n") {
		t.Errorf("no receivers: %q", s)
	}
	if c := h.get("op", base+"vlan-interface/l2-addresses/99").Code; c != 404 {
		t.Errorf("unknown port VLAN: %d", c)
	}
}

// upload posts a file with form fields.
func (h *harness) upload(user, path, filename, content string, fields map[string]string, out any) int {
	h.t.Helper()
	b := &bytes.Buffer{}
	m := multipart.NewWriter(b)
	for k, v := range fields {
		m.WriteField(k, v)
	}
	if filename != "" {
		f, _ := m.CreateFormFile("file", filename)
		io.WriteString(f, content)
	}
	m.Close()
	r := httptest.NewRequest("POST", path, b)
	r.Header.Set("Content-Type", m.FormDataContentType())
	w := h.send(user, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			h.t.Fatalf("upload to %s: %d %s", path, w.Code, w.Body)
		}
	}
	return w.Code
}

func (h *harness) stored() int {
	list, _ := os.ReadDir(h.documentDir())
	return len(list)
}

// Whoever follows a link to a document in a browser gets a page and never JSON,
// and nothing there says whether a hidden document exists.
func TestDocumentLinksInABrowser(t *testing.T) {
	h := platformHarness(t)
	var public, staff Document
	h.upload("op", "/documents", "terms.txt", "body", map[string]string{"minRole": "public"}, &public)
	h.upload("op", "/documents", "plan.txt", "body", nil, &staff)
	follow := func(user, path string, header ...string) string {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := h.send(user, r)
		return strings.TrimSpace(fmt.Sprint(w.Code, " ", w.Header().Get("Location")))
	}
	hidden, gone := fmt.Sprint(staff.ID), "99"
	closed := func(open bool) {
		h.exec(`INSERT INTO settings (key,value) VALUES ('documents', json_object('open', json(?1))) ON CONFLICT (key) DO UPDATE SET value = json_object('open', json(?1))`, fmt.Sprint(open))
	}
	for _, id := range []string{hidden, gone} {
		for from, back := range map[string]string{"/docstore/file/view/" + id: "%2Fdocstore%2Ffile%2Fview%2F" + id, "/docstore/file/download/" + id: "%2Fdocstore%2Ffile%2Fdownload%2F" + id, "/documents/" + id + "/download?view=1": "%2Fdocuments%2F" + id + "%2Fdownload%3Fview%3D1"} {
			if got := follow("", from); got != "302 /login?next="+back {
				t.Errorf("%s without a session: %s", from, got)
			}
			if got := follow("mgr", from); got != "302 /documents?missing=1" {
				t.Errorf("%s as a manager: %s", from, got)
			}
			if got := follow("", from, "X-IXP-Manager-API-Key", "wrong"); got != "401" {
				t.Errorf("%s with a key: %s", from, got)
			}
		}
	}
	if got := follow("mgr", "/docstore/file/view/x"); got != "302 /documents?missing=1" {
		t.Errorf("no number: %s", got)
	}
	// The way back stays on this site, whatever a client puts into the first line of its request.
	if got := follow("", "http://evil.example/docstore/file/view/"+gone); got != "302 /login?next=%2Fdocstore%2Ffile%2Fview%2F"+gone {
		t.Errorf("with a host: %s", got)
	}
	for _, user := range []string{"", "mgr"} {
		if got := follow(user, "/docstore/file/view/"+fmt.Sprint(public.ID)); got != "200" {
			t.Errorf("a public one as %q: %s", user, got)
		}
	}
	closed(false)
	for user, want := range map[string]string{"": "302 /login?next=%2Fdocstore%2Ffile%2Fview%2F" + fmt.Sprint(public.ID), "mgr": "302 /documents?missing=1", "op": "200"} {
		if got := follow(user, "/docstore/file/view/"+fmt.Sprint(public.ID)); got != want {
			t.Errorf("closed, as %q: %s", user, got)
		}
	}
	// Scripts hear what they always did.
	if c := h.get("mgr", "/docstore/file/view/1").Code; c != 403 {
		t.Errorf("a script while closed: %d", c)
	}
}

func TestPlatformDocuments(t *testing.T) {
	h := platformHarness(t)
	var public, viewer, manager, secret, theirs, mine Document
	var folder DocumentFolder
	h.call("op", "POST", "/document-folders", map[string]any{"name": "Policies", "description": "Rules"}, &folder)
	for _, d := range []struct {
		name, role, member, folder string
		into                       *Document
	}{{"terms.txt", "public", "", "", &public}, {"minutes.pdf", "viewer", "", fmt.Sprint(folder.ID), &viewer}, {"prices.pdf", "manager", "", "", &manager}, {"plan.pdf", "", "", "", &secret},
		{"other.pdf", "viewer", "3", "", &theirs}, {"contract.pdf", "manager", "2", "", &mine}} {
		if c := h.upload("op", "/documents", d.name, "body of "+d.name, map[string]string{"minRole": d.role, "memberId": d.member, "folderId": d.folder}, d.into); c != 200 || d.into.Version != 1 || d.into.Name != d.name {
			t.Fatalf("upload %s: %d %+v", d.name, c, d.into)
		}
	}
	if secret.MinRole != "operator" {
		t.Errorf("without a choice nobody else may read: %s", secret.MinRole)
	}
	// Who can fetch what, and who sees it in the list.
	for _, x := range []struct {
		d    Document
		want [4]int
	}{{public, [4]int{200, 200, 200, 200}}, {viewer, [4]int{401, 200, 200, 200}}, {manager, [4]int{401, 404, 200, 200}}, {secret, [4]int{401, 404, 404, 200}}, {theirs, [4]int{401, 404, 404, 200}}, {mine, [4]int{401, 404, 200, 200}}} {
		h.allow("GET", fmt.Sprintf("/documents/%d/download", x.d.ID), nil, x.want)
	}
	type listing struct {
		Folders []DocumentFolder
		Items   []Document
		Total   int
	}
	names := func(user, path string) string {
		t.Helper()
		var l listing
		if c := h.call(user, "GET", path, nil, &l); c != 200 {
			return fmt.Sprint(c)
		}
		s := ""
		for _, f := range l.Folders {
			s += f.Name + "/ "
		}
		for _, d := range l.Items {
			s += d.Name + " "
		}
		return strings.TrimSpace(s)
	}
	for _, x := range []struct{ user, path, want string }{
		{"", "/documents", "terms.txt"}, {"view", "/documents", "Policies/ terms.txt"}, {"mgr", "/documents", "Policies/ prices.pdf terms.txt"}, {"op", "/documents", "Policies/ plan.pdf prices.pdf terms.txt"},
		{"view", "/documents?folder=1", "minutes.pdf"}, {"", "/documents?folder=1", "404"}, {"view", "/documents?member=2", ""}, {"mgr", "/documents?member=2", "contract.pdf"},
		{"mgr", "/documents?member=2&folder=1", "404"}, {"mgr", "/documents?member=99", "404"}, {"op", "/documents?member=99", "404"},
		{"view", "/documents?q=minutes", "minutes.pdf"}, {"view", "/documents?q=plan", ""}, {"op", "/documents?q=other", ""}, {"op", "/documents?q=%25", ""},
	} {
		if got := names(x.user, x.path); got != x.want {
			t.Errorf("%s as %q: %q want %q", x.path, x.user, got, x.want)
		}
	}
	// An uploaded file never runs in the site's own origin.
	w := h.get("view", fmt.Sprintf("/documents/%d/download", viewer.ID))
	if d := w.Header(); d.Get("Content-Type") != "application/octet-stream" || d.Get("Content-Disposition") != "attachment; filename=minutes.pdf" || d.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(d.Get("Content-Security-Policy"), "sandbox") || !strings.Contains(d.Get("Cache-Control"), "no-store") || w.Body.String() != "body of minutes.pdf" {
		t.Errorf("download: %v %s", d, w.Body)
	}
	if w := h.get("", fmt.Sprintf("/documents/%d/download?view=1", public.ID)); w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "inline") {
		t.Errorf("view: %v", w.Header())
	}
	if w := h.get("view", fmt.Sprintf("/documents/%d/download?view=1", viewer.ID)); w.Code != 302 {
		t.Errorf("a PDF is not shown: %d", w.Code)
	}
	// Older links reach the general library only.
	for path, want := range map[string]int{fmt.Sprintf("/docstore/file/download/%d", public.ID): 200, fmt.Sprintf("/docstore/file/view/%d", public.ID): 200, fmt.Sprintf("/docstore/file/download/%d", mine.ID): 404} {
		if c := h.get("mgr", path).Code; c != want {
			t.Errorf("%s: %d want %d", path, c, want)
		}
	}

	// Versions: readers get the newest, operators also earlier ones.
	path := fmt.Sprintf("/documents/%d", public.ID)
	if c := h.upload("op", path+"/versions", "terms-2.txt", "second edition", map[string]string{"note": "New fees"}, &public); c != 200 || public.Version != 2 || public.Name != "terms.txt" {
		t.Errorf("new version: %d %+v", c, public)
	}
	if s := h.get("", path+"/download").Body.String(); s != "second edition" {
		t.Errorf("newest version: %q", s)
	}
	h.allow("GET", path+"/download?version=1", nil, [4]int{404, 404, 404, 200})
	if s := h.get("op", path+"/download?version=1").Body.String(); s != "body of terms.txt" {
		t.Errorf("first version: %q", s)
	}
	var versions struct{ Items []DocumentVersion }
	h.call("op", "GET", path+"/versions", nil, &versions)
	if len(versions.Items) != 2 || versions.Items[0].Note != "New fees" || versions.Items[0].UploadedBy != "op" {
		t.Errorf("versions: %+v", versions)
	}

	// The log counts signed-in readers once per download, not per piece.
	h.exec(`DELETE FROM document_downloads`)
	h.get("", path+"/download")
	h.get("view", path+"/download")
	h.get("view", path+"/download")
	h.get("mgr", path+"/download")
	r := httptest.NewRequest("GET", path+"/download", nil)
	r.Header.Set("Range", "bytes=7-")
	if w := h.send("mgr", r); w.Code != 206 || w.Body.String() != "edition" {
		t.Errorf("part of a file: %d %q", w.Code, w.Body)
	}
	var log struct {
		Items []struct {
			Username string
			Times    int
		}
		Total int
	}
	h.call("op", "GET", path+"/downloads?sort=username", nil, &log)
	if log.Total != 2 || log.Items[0].Username != "mgr" || log.Items[0].Times != 1 || log.Items[1].Times != 2 {
		t.Errorf("download log: %+v", log)
	}
	if b, _ := json.Marshal(func() (l listing) { h.call("op", "GET", "/documents", nil, &l); return }()); !strings.Contains(string(b), `"downloads":3,"people":2`) {
		t.Errorf("counts: %s", b)
	}
	if strings.Contains(h.get("mgr", "/documents").Body.String(), `"downloads"`) {
		t.Error("members see download counts")
	}

	// Editing and removing.
	if c := h.call("op", "PUT", path, map[string]any{"name": "Terms.txt", "minRole": "viewer", "folderId": folder.ID}, &public); c != 200 || public.Folder != "Policies" || public.MinRole != "viewer" {
		t.Errorf("edit: %d %+v", c, public)
	}
	if c := h.get("", path+"/download").Code; c != 401 {
		t.Errorf("no longer public: %d", c)
	}
	files := h.stored()
	if c := h.call("op", "DELETE", path, nil, nil); c != 204 || h.stored() != files-2 {
		t.Errorf("delete: %d, %d files left of %d", c, h.stored(), files)
	}
}

func TestPlatformDocumentsRefused(t *testing.T) {
	h := platformHarness(t)
	var first Document
	h.upload("op", "/documents", "a.txt", "x", nil, &first)
	for _, x := range []struct {
		name          string
		file, content string
		fields        map[string]string
		field, code   string
	}{
		{"no file", "", "", map[string]string{"name": "b.txt"}, "file", "required"},
		{"neither file nor name", "", "", nil, "name", "required"},
		{"empty file", "b.txt", "", nil, "file", "empty"},
		{"wrong checksum", "b.txt", "x", map[string]string{"sha256": strings.Repeat("0", 64)}, "sha256", "mismatch"},
		{"unknown role", "b.txt", "x", map[string]string{"minRole": "root"}, "minRole", "choice"},
		{"a member's document for all", "b.txt", "x", map[string]string{"minRole": "public", "memberId": "2"}, "minRole", "choice"},
		{"unknown member", "b.txt", "x", map[string]string{"memberId": "99"}, "memberId", "missing"},
		{"unknown folder", "b.txt", "x", map[string]string{"folderId": "99"}, "folderId", "missing"},
		{"same name", "A.TXT", "x", nil, "name", "taken"},
		{"path in the name", "b.txt", "x", map[string]string{"name": "../../etc/passwd"}, "name", "characters"},
		{"line break in the name", "b.txt", "x", map[string]string{"name": "a\r\nSet-Cookie: x"}, "name", "characters"},
		{"dots", "b.txt", "x", map[string]string{"name": ".."}, "name", "characters"},
		{"long name", "b.txt", "x", map[string]string{"name": strings.Repeat("n", 101)}, "name", "too_long"},
	} {
		var bad failure
		if c := h.upload("op", "/documents", x.file, x.content, x.fields, &bad); c != 422 || bad.Error.Fields[x.field] != x.code {
			t.Errorf("%s: %d %+v", x.name, c, bad.Error)
		}
	}
	if n := h.stored(); n != 1 {
		t.Errorf("%d files on disk after refused uploads", n)
	}
	// The size limit is a setting.
	h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"documents.maxMegabytes": 1}}, nil)
	var bad struct {
		Error struct {
			Code    string
			Details struct{ Bytes int64 }
		}
	}
	for _, size := range []int{1<<20 + 1, 3 << 20} {
		if c := h.upload("op", "/documents", "big.bin", strings.Repeat("b", size), nil, &bad); c != 413 || bad.Error.Code != "too_large" || bad.Error.Details.Bytes != 1<<20 {
			t.Errorf("%d bytes: %d %+v", size, c, bad)
		}
	}
	if c := h.upload("op", "/documents", "fits.bin", strings.Repeat("b", 1<<20), nil, nil); c != 200 || h.stored() != 2 {
		t.Errorf("a file at the limit: %d", c)
	}
}

func TestPlatformFolders(t *testing.T) {
	h := platformHarness(t)
	folder := func(in map[string]any, id int64) (f DocumentFolder, e failure, c int) {
		t.Helper()
		method, path := "POST", "/document-folders"
		if id != 0 {
			method, path = "PUT", fmt.Sprintf("/document-folders/%d", id)
		}
		var raw json.RawMessage
		c = h.call("op", method, path, in, &raw)
		json.Unmarshal(raw, &f)
		json.Unmarshal(raw, &e)
		return
	}
	a, _, _ := folder(map[string]any{"name": "A"}, 0)
	b, _, _ := folder(map[string]any{"name": "B", "parentId": a.ID}, 0)
	m, _, _ := folder(map[string]any{"name": "A", "memberId": 2}, 0)
	if m.ID == 0 || m.MemberID == nil {
		t.Fatalf("the same name in another library: %+v", m)
	}
	for name, x := range map[string]struct {
		in          map[string]any
		id          int64
		field, code string
	}{
		"into itself":               {map[string]any{"name": "A", "parentId": a.ID}, a.ID, "parentId", "loop"},
		"into its own child":        {map[string]any{"name": "A", "parentId": b.ID}, a.ID, "parentId", "loop"},
		"into a member's library":   {map[string]any{"name": "C", "parentId": m.ID}, 0, "parentId", "missing"},
		"out of a member's library": {map[string]any{"name": "C", "memberId": 2, "parentId": a.ID}, 0, "parentId", "missing"},
		"same name":                 {map[string]any{"name": "a"}, 0, "name", "taken"},
		"no name":                   {map[string]any{"name": " "}, 0, "name", "required"},
		"unknown member":            {map[string]any{"name": "C", "memberId": 99}, 0, "memberId", "missing"},
	} {
		if _, e, c := folder(x.in, x.id); c != 422 || e.Error.Fields[x.field] != x.code {
			t.Errorf("%s: %d %+v", name, c, e.Error)
		}
	}
	// A document cannot be filed under another member's folder.
	var bad failure
	if c := h.upload("op", "/documents", "x.txt", "x", map[string]string{"memberId": "3", "folderId": fmt.Sprint(m.ID)}, &bad); c != 422 || bad.Error.Fields["folderId"] != "missing" {
		t.Errorf("folder of another member: %d %+v", c, bad)
	}
	h.upload("op", "/documents", "x.txt", "x", map[string]string{"folderId": fmt.Sprint(b.ID)}, nil)
	path := fmt.Sprintf("/document-folders/%d", a.ID)
	var full struct {
		Error struct {
			Code    string
			Details struct{ Folders, Documents int }
		}
	}
	if c := h.call("op", "DELETE", path, nil, &full); c != 409 || full.Error.Code != "folder_not_empty" || full.Error.Details.Folders != 1 || full.Error.Details.Documents != 1 {
		t.Errorf("folder with contents: %d %+v", c, full)
	}
	if c := h.call("op", "DELETE", path+"?contents=delete", nil, nil); c != 204 || h.stored() != 0 {
		t.Errorf("folder with its contents: %d", c)
	}
}

func TestPlatformHousekeeping(t *testing.T) {
	h := platformHarness(t)
	var d Document
	h.upload("op", "/documents", "keep.txt", "x", map[string]string{"minRole": "viewer"}, &d)
	h.exec(`INSERT INTO audit_log (at,action,entity,summary) VALUES ('2001-01-01T00:00:00Z','create','x','old'); INSERT INTO login_events (user_id,method,ip,at) VALUES (1,'password','x','2001-01-01T00:00:00Z');
		INSERT INTO password_resets (digest,user_id,expires_at) VALUES ('d',1,'2001-01-01T00:00:00Z'); INSERT INTO login_throttle (username,failures,last_failure_at) VALUES ('x',3,'2001-01-01T00:00:00Z');
		INSERT INTO api_keys (membership_id,digest,description,expires_at) VALUES (1,'old','x','2001-01-01T00:00:00Z'),(1,'new','x',strftime('%Y-%m-%dT%H:%M:%SZ','now','-2 days'));
		INSERT INTO document_downloads (document_id,version,user_id,at) VALUES (1,1,2,'2001-01-01T00:00:00Z'),(1,1,2,'2001-01-02T00:00:00Z'),(1,1,3,'2001-01-03T00:00:00Z')`)
	old := time.Now().Add(-48 * time.Hour)
	for name, at := range map[string]time.Time{"orphan": old, "arriving": time.Now()} {
		p := h.documentDir() + "/" + name
		os.WriteFile(p, []byte("x"), 0o600)
		os.Chtimes(p, at, at)
	}
	said, err := h.housekeeping(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := jobs.Say("removed", "audit_entries", 1, "sign_ins", 1, "downloads", 1, "password_resets", 1, "sign_in_blocks", 1, "api_keys", 1, "stored_files", 1); said != want {
		t.Errorf("said %s, want %s", said, want)
	}
	if n := h.stored(); n != 2 {
		t.Errorf("%d files, want the document and the one arriving", n)
	}
	if said, err = h.housekeeping(t.Context()); err != nil || said != jobs.Say("nothing_to_remove") {
		t.Errorf("second run: %q %v", said, err)
	}
	// Keeping the audit log for good is a choice.
	h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"retention.auditMonths": 0}}, nil)
	h.exec(`INSERT INTO audit_log (at,action,entity,summary) VALUES ('2001-01-01T00:00:00Z','create','x','old')`)
	if said, _ = h.housekeeping(t.Context()); said != jobs.Say("nothing_to_remove") {
		t.Errorf("kept for good: %q", said)
	}
}

func TestPlatformJobs(t *testing.T) {
	h := platformHarness(t)
	h.exec(`INSERT INTO jobs (name,daily_at,next_run_at,status,message,finished_at) VALUES ('housekeeping','03:04',strftime('%Y-%m-%dT%H:%M:%SZ','now','+1 hour'),'ok','Nothing to remove',strftime('%Y-%m-%dT%H:%M:%SZ','now'))`)
	var list struct {
		Items []struct{ Name, Status, Message string }
	}
	h.call("op", "GET", "/jobs", nil, &list)
	if len(list.Items) != 1 || list.Items[0].Message != "Nothing to remove" {
		t.Errorf("list: %+v", list)
	}
	if c := h.call("op", "POST", "/jobs/housekeeping/run", nil, nil); c != 202 {
		t.Errorf("run now: %d", c)
	}
	var by, logged int
	h.DB.QueryRow(`SELECT requested_by, (SELECT count(*) FROM audit_log WHERE entity = 'job' AND action = 'run') FROM jobs`).Scan(&by, &logged)
	if by != 1 || logged != 1 {
		t.Errorf("requested by %d, %d entries", by, logged)
	}
	h.exec(`UPDATE jobs SET status = 'running', lease_until = strftime('%Y-%m-%dT%H:%M:%SZ','now','+1 minute')`)
	var bad failure
	if c := h.call("op", "POST", "/jobs/housekeeping/run", nil, &bad); c != 409 || bad.Error.Code != "job_running" {
		t.Errorf("while running: %d %+v", c, bad)
	}
}

func TestNagiosHostName(t *testing.T) {
	if got := nagiosMemberHost("A. B/C", 1, 6, 2, 3); got != "a--b-c-as1-ipv6-vlanid2-vliid3" {
		t.Error(got)
	}
}

// TestPlatformSearchTargets opens every kind of hit the way links.ts does and
// looks for the record itself behind the address.
func TestPlatformSearchTargets(t *testing.T) {
	h := platformHarness(t)
	r := chi.NewRouter()
	r.Use(h.ID.Load)
	h.Mount(r)
	h.h = r
	h.exec(`INSERT INTO contacts (id,member_id,name,email) VALUES (7,2,'Ann Example','ann@example.net'); INSERT INTO documents (id,name,min_role,updated_at) VALUES (8,'rules.txt','public','2026-01-01');
		INSERT INTO document_versions (document_id,number,size,sha256,storage_key,uploaded_at) VALUES (8,1,5,'x','k','2026-01-01')`)
	id := func(hit map[string]any, key string) string { n, _ := hit[key].(float64); return strconv.Itoa(int(n)) }
	title := func(hit map[string]any) string { return url.QueryEscape(hit["title"].(string)) }
	list := func(path string) func(map[string]any) string {
		return func(hit map[string]any) string { return path + "?q=" + title(hit) }
	}
	record := func(path string) func(map[string]any) string {
		return func(hit map[string]any) string { return path + "/" + id(hit, "id") }
	}
	port := func(hit map[string]any) string { return "/ports/" + id(hit, "portId") }
	address := func(hit map[string]any) string {
		family := "4"
		if strings.Contains(hit["title"].(string), ":") {
			family = "6"
		}
		return "/vlans/" + id(hit, "vlanId") + "/addresses?family=" + family + "&q=" + title(hit)
	}
	for _, x := range []struct {
		q, kind string
		open    func(map[string]any) string
		want    string // text of the answer; default: the id of the hit
	}{
		{"example", "member", record("/members"), ""},
		{"198.51.100.10", "address", port, `"address":"198.51.100.10"`},
		{"198.51.100.12", "address", address, ""}, {"198.51.100.200", "address", address, ""}, {"198.51.100.1", "address", address, ""}, {"2001:db8:1::99", "address", address, ""},
		{"198.51.100.77", "address", func(hit map[string]any) string { return "/vlans/" + id(hit, "vlanId") }, `198.51.100.0/24`},
		{"198.51.100.0/24", "subnet", record("/vlans"), `198.51.100.0/24`},
		{"3c4937000001", "mac", port, `"mac":"3c4937000001"`}, {"3c4937000099", "mac", port, `"mac":"3c4937000099"`},
		{"swi1 ethernet12", "switch_port", port, `"name":"Ethernet12"`},
		{"Ethernet14", "switch_port", func(hit map[string]any) string {
			return "/switches/" + id(hit, "switchId") + "/ports?q=" + url.QueryEscape(fmt.Sprint(hit["slug"]))
		}, ""},
		{"swi1", "switch", record("/switches"), ""}, {"rs1", "router", record("/routers"), ""}, {"peering lan", "vlan", record("/vlans"), ""},
		{"PPP-00042", "cross_connect", record("/patch/ports"), ""}, {"PP-01", "panel", record("/patch/panels"), ""},
		{"@mgr", "user", record("/users"), ""}, {"ann", "contact", list("/contacts"), ""}, {"north", "facility", list("/facilities"), ""}, {"R 01", "rack", list("/racks"), ""}, {"rules", "document", list("/documents"), ""},
	} {
		if x.q == "2001:db8:1::99" {
			h.address(990, 1, x.q)
		}
		var found struct {
			Groups []struct {
				Type  string
				Items []map[string]any
			}
		}
		h.call("op", "GET", "/search?q="+url.QueryEscape(x.q), nil, &found)
		hit := map[string]any(nil)
		for _, g := range found.Groups {
			if g.Type == x.kind {
				hit = g.Items[0]
			}
		}
		if hit == nil {
			t.Errorf("%q finds no %s: %+v", x.q, x.kind, found)
			continue
		}
		path, want := x.open(hit), x.want
		if want == "" {
			want = `"id":` + id(hit, "id") + ","
		}
		if w := h.get("op", path); w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s %q leads to %s: %d without %s: %.300s", x.kind, x.q, path, w.Code, want, w.Body)
		}
	}
}

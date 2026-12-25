package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestMembersDirectory(t *testing.T) {
	h := membersHarness(t)
	h.membersExec(membersNetworkSeed)
	h.membersExec(`UPDATE members SET noc_email='SECRET@example.net', peering_email='SECRET2@example.net', noc_phone='SECRET3', as_set_v4='AS-SECRET', company='{"registeredName":"SECRET Ltd"}', billing='{"city":"SECRET"}', website='https://example.net' WHERE id=2`)
	h.membersExec(`INSERT INTO members (id,name,short_name,display_name,kind,status,joined_on,left_on) VALUES (10,'Gone','gone','Gone','full','normal','2020-01-01',?1),(11,'Paused','paused','Paused','full','suspended','2020-01-01',NULL),
		(12,'Soon','soon','Soon','full','normal',?2,NULL),(13,'Friends','friends','Friends','associate','normal','2020-01-01',NULL),(14,'Last day','lastday','Last day','full','not_connected','2020-01-01',?3)`, membersDay(-1), membersDay(1), membersDay(0))
	h.membersExec(`INSERT INTO tags (id,slug,label) VALUES (1,'x','SECRET tag'); INSERT INTO member_tags VALUES (2,1)`)
	for q, want := range map[string][]string{
		"": {"example", "ixp", "lastday", "other"}, "?kind=associate": {"friends"}, "?kind=all": {"example", "friends", "ixp", "lastday", "other"}, "?q=as64500": {"example"}, "?q=SECRET": {}, "?q=gone": {},
	} {
		var p Page[PublicMember]
		membersAsk(h, "", "GET", "/public/members"+q, nil, &p)
		got := []string{}
		for _, m := range p.Items {
			got = append(got, m.ShortName)
		}
		if slices.Sort(got); !slices.Equal(got, want) || p.Total != len(want) {
			t.Errorf("%q: %v want %v", q, got, want)
		}
	}
	// The exact keys are the contract: a new one must be added here knowingly.
	_, body, _ := h.membersText("", "/public/members/example")
	keys := func(raw json.RawMessage) string {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%v: %s", err, raw)
		}
		var k []string
		for x := range m {
			k = append(k, x)
		}
		slices.Sort(k)
		return strings.Join(k, " ")
	}
	if got := keys(json.RawMessage(body)); got != "asn connections inManrs inPeeringdb joinedOn kind logo manrsCheckedAt name peeringPolicy shortName website" {
		t.Errorf("public fields: %s", got)
	}
	if strings.Contains(body, "SECRET") || strings.Contains(body, "Secret pair") || strings.Contains(body, "198.51.100.7") {
		t.Errorf("private data in public: %s", body)
	}
	if _, signedIn, _ := h.membersText("view", "/public/members/example"); signedIn != body {
		t.Error("the public answer depends on who asks")
	}
	var d PublicMemberDetail
	membersAsk(h, "", "GET", "/public/members/EXAMPLE", nil, &d)
	if len(d.Connections) != 1 || d.Connections[0].SpeedMbps != 20000 || d.Connections[0].Facility != "Harbour DC" || len(d.Connections[0].VLANs) != 1 || d.Connections[0].VLANs[0].IPv6 != "2001:db8::10" || !d.Connections[0].VLANs[0].RouteServer {
		t.Errorf("connections: %+v", d.Connections)
	}
	if membersAsk(h, "", "GET", "/public/members/other", nil, &d); len(d.Connections) != 0 {
		t.Errorf("a port without a cable is no connection: %+v", d.Connections)
	}
	for _, name := range []string{"gone", "paused", "soon", "nobody", "2"} {
		for _, user := range []string{"", "view", "op"} {
			if c := h.call(user, "GET", "/public/members/"+name, nil, nil); c != 404 {
				t.Errorf("%s as %q: %d", name, user, c)
			}
		}
		if c := h.call("view", "GET", "/directory/"+name+"/contact", nil, nil); c != 404 {
			t.Errorf("contact of %s: %d", name, c)
		}
	}
	if code, body, _ := h.membersText("view", "/directory/example/contact"); code != 200 || !strings.Contains(body, "SECRET2@example.net") || strings.Contains(body, "Ltd") {
		t.Errorf("contact: %d %s", code, body)
	}
	if c := h.call("view", "GET", "/directory/friends/contact", nil, nil); c != 404 {
		t.Errorf("associates have no peering contact: %d", c)
	}

	for path, want := range map[string]string{"/customer/detail/2": "/directory/example", "/customer/detail/10": "/directory", "/customer/detail/999": "/directory", "/customer/details": "/directory", "/customer/associates": "/directory?kind=associate"} {
		if code, _, head := h.membersText("", path); code/100 != 3 || head.Get("Location") != want {
			t.Errorf("%s: %d %s", path, code, head.Get("Location"))
		}
	}

	h.membersExec(`INSERT INTO settings (key,value) VALUES ('members','{"publicDirectory":false}')`)
	h.membersExec(`INSERT INTO totp (user_id,secret_enc,enabled) VALUES (3,'x',1)`) // "view" still owes a code
	for user, want := range map[string]int{"": 401, "view": 401, "mgr": 200} {
		if a, b := h.call(user, "GET", "/public/members", nil, nil), h.call(user, "GET", "/public/members/example", nil, nil); a != want || b != want {
			t.Errorf("private directory as %q: %d %d", user, a, b)
		}
	}
}

func TestMembersOffboarding(t *testing.T) {
	h := membersHarness(t)
	h.membersExec(membersNetworkSeed)
	h.membersExec(`INSERT INTO patch_panels (id,rack_id,name,colo_reference,cable,connector) VALUES (1,1,'PP1','c','smf','lc');
		INSERT INTO patch_ports (id,panel_id,number,state,member_id,colo_circuit_ref) VALUES (42,1,7,'connected',2,'XC-9');
		INSERT INTO equipment (member_id,rack_id,name) VALUES (2,1,'Router');
		INSERT INTO console_servers (id,name,vendor_id,rack_id) VALUES (1,'cs1',1,1); INSERT INTO console_connections (console_server_id,member_id,port,description) VALUES (1,2,'3','spare');
		INSERT INTO members (id,name,short_name,display_name,kind,reseller_id) VALUES (8,'Resold','resold','Resold','full',2);
		INSERT INTO members (id,name,short_name,display_name,kind,reseller_id,joined_on,left_on) VALUES (9,'Resold before','before','Before','full',2,'2020-01-01','2021-01-01');
		INSERT INTO api_keys (membership_id,digest,description,expires_at) SELECT id,'d','automation','2027-01-01' FROM memberships WHERE user_id = 2;
		INSERT INTO memberships (user_id,member_id,role) VALUES (3,3,'viewer');
		INSERT INTO contacts (member_id,name) VALUES (2,'Ann'); INSERT INTO rs_rules (member_id,stage,position,peer_id,receive) VALUES (2,'live',1,3,'deny'),(2,'draft',1,3,'deny'),(3,'live',1,2,'deny'),(3,'draft',1,2,'as_is');
		INSERT INTO peering_partners (member_id,partner_id,mark,updated_at) VALUES (2,3,'declined','2026-01-01T00:00:00Z'); INSERT INTO peering_templates (member_id,language,subject,body,updated_at) VALUES (2,'en','Peering','Hello','2026-01-01T00:00:00Z');
		INSERT INTO peering_history (member_id,partner_id,kind,at) VALUES (3,2,'contacted','2026-01-01T00:00:00Z'),(8,2,'contacted','2026-01-01T00:00:00Z')`)
	var out struct {
		Items     []MemberHolding
		CanDelete bool
	}
	if c := membersAsk(h, "op", "GET", "/members/2/offboarding", nil, &out); c != 200 || out.CanDelete {
		t.Fatalf("check: %d %+v", c, out)
	}
	got := map[string]string{}
	for _, x := range out.Items {
		got[x.Kind] = fmt.Sprint(x.Total, x.Blocks)
	}
	for kind, want := range map[string]string{"port": "1 true", "cross_connect": "1 true", "console_connection": "1 true", "equipment": "1 true", "resold_member": "1 true", "address": "3 false", "mac": "1 false",
		"user": "2 false", "api_key": "1 false", "contact": "1 false", "rs_rule": "1 false", "rs_rule_elsewhere": "2 false", "peering": "1 false", "peering_elsewhere": "2 false", "peering_template": "1 false"} {
		if got[kind] != want {
			t.Errorf("%s: %q want %q", kind, got[kind], want)
		}
	}
	if out.Items[0].Items[0].Detail != "sw1 eth1, sw1 eth2" || out.Items[0].Items[0].State != "connected" || out.Items[1].Items[0].Label != "PP1 7" {
		t.Errorf("items: %+v", out.Items[:2])
	}
	if c := h.call("op", "GET", "/members/99/offboarding", nil, nil); c != 404 {
		t.Errorf("missing member: %d", c)
	}

	var bad failure
	if c := membersAsk(h, "op", "DELETE", "/members/2", membersObj{"confirm": "Example"}, &bad); c != 422 || bad.Error.Fields["confirm"] != "mismatch" {
		t.Errorf("wrong confirmation: %d", c)
	}
	if c := membersAsk(h, "op", "DELETE", "/members/2", membersObj{"confirm": "example"}, &bad); c != 409 || len(bad.Error.Details) != 5 {
		t.Errorf("delete while resources remain: %d %+v", c, bad)
	}
	if c := membersAsk(h, "op", "DELETE", "/members/1", membersObj{"confirm": "ixp"}, &bad); c != 409 || bad.Error.Details[0].Kind != "operator" {
		t.Errorf("delete of the operators' own member: %d %+v", c, bad)
	}
	h.membersExec(`DELETE FROM ports WHERE member_id = 2; UPDATE patch_ports SET member_id = NULL; DELETE FROM equipment; DELETE FROM console_connections; DELETE FROM members WHERE id = 8`)
	if membersAsk(h, "op", "GET", "/members/2/offboarding", nil, &out); !out.CanDelete {
		t.Errorf("nothing blocks any more: %+v", out)
	}
	if c := h.call("op", "DELETE", "/members/2", membersObj{"confirm": "example"}, nil); c != 204 {
		t.Fatalf("delete: %d", c)
	}
	var left, log string
	h.DB.QueryRow(`SELECT (SELECT group_concat(username) FROM users) || '|' || (SELECT count(*) FROM contacts) || '|' || (SELECT count(*) FROM rs_rules) || '|' || (SELECT count(*) FROM members WHERE id = 9 AND reseller_id IS NULL)`).Scan(&left)
	h.DB.QueryRow(`SELECT changes FROM audit_log WHERE action = 'delete'`).Scan(&log)
	// "view" also belongs to member 3 and keeps the account, "mgr" does not.
	if left != "op,view|0|0|1" || !strings.Contains(log, `"removed.contact":[1,null]`) {
		t.Errorf("after deletion: %s\n%s", left, log)
	}
	if c := h.call("mgr", "GET", "/portal/member", nil, nil); c != 401 {
		t.Errorf("a removed user is still signed in: %d", c)
	}
}

func TestMembersPeeringDB(t *testing.T) {
	h := membersHarness(t)
	answer, status, got := "", 200, (*http.Request)(nil)
	fake := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.WriteHeader(status)
		w.Write([]byte(answer))
	}))
	defer fake.Close()
	sealed := h.Box.Seal("settings:peeringdb:apiKey", "k-123")
	h.membersExec(`INSERT INTO settings (key,value) VALUES ('peeringdb', json_object('enabled', json('true'), 'url', ?, 'apiKeyEnc', ?)); INSERT INTO irr_sources (id,host,sources) VALUES (4,'whois.ripe.net','RIPE')`, fake.URL+"/api/", sealed)
	before := h.membersFingerprint()

	answer = `{"data":[{"id":77,"asn":64510,"name":" Example 云 Networks International Holding ","website":"example.org","irr_as_set":"RIPE::AS-EXAMPLE AS-SECOND","policy_general":"Restrictive","info_prefixes4":1200,"info_prefixes6":0,
		"poc_set":[{"role":"NOC","phone":"+1 555 0100","email":"noc@example.org"},{"role":"NOC","phone":"","email":"second@example.org"},{"role":"Policy","phone":"","email":"peering@example.org"}]}]}`
	var s MemberSuggestions
	if c := membersAsk(h, "op", "GET", "/members/peeringdb?asn=64510", nil, &s); c != 200 || s.NetworkID != 77 {
		t.Fatalf("lookup: %d %+v", c, s)
	}
	if got.URL.Path != "/api/net" || got.URL.Query().Get("asn") != "64510" || got.Header.Get("Authorization") != "Api-Key k-123" {
		t.Errorf("request: %s %v", got.URL, got.Header)
	}
	for field, want := range (membersObj{"name": "Example 云 Networks International Holding", "displayName": "Example 云 Networks Internation", "shortName": "examplenet", "website": "https://example.org", "peeringPolicy": "selective",
		"maxPrefixesV4": 1200.0, "asSetV4": "AS-EXAMPLE", "irrSourceId": 4.0, "nocEmail": "noc@example.org", "nocPhone": "+1 555 0100", "peeringEmail": "peering@example.org"}) {
		if s.Fields[field] != want {
			t.Errorf("%s: %v want %v", field, s.Fields[field], want)
		}
	}
	if _, zero := s.Fields["maxPrefixesV6"]; zero || len(s.Notes) != 1 || s.Notes[0].Code != "as_set_several" {
		t.Errorf("suggestions: %+v", s)
	}
	answer = `{"data":[{"id":1,"asn":64501,"name":"Другая","irr_as_set":"ARIN::AS-X","policy_general":"Open","poc_set":[{"role":"NOC","email":"n@example.org"}]}]}`
	if membersAsk(h, "op", "GET", "/members/peeringdb?asn=64501", nil, &s); s.Fields["shortName"] != "as64501" || s.Fields["peeringEmail"] != "n@example.org" || s.Notes[0].Code != "irr_source_missing" || s.Notes[0].Value != "ARIN" {
		t.Errorf("fallbacks: %+v", s)
	}
	// A source that asks several registries asks this one too. One with this
	// registry alone goes first, and the default need not be chosen.
	h.membersExec(`INSERT INTO irr_sources (id,host,sources) VALUES (5,'whois.radb.net','NTTCOM'),(6,'whois.radb.net','RADB, ARIN')`)
	for _, want := range []any{6.0, nil, 7.0} {
		s = MemberSuggestions{}
		if membersAsk(h, "op", "GET", "/members/peeringdb?asn=64501", nil, &s); s.Fields["irrSourceId"] != want || len(s.Notes) != 0 {
			t.Errorf("source with several registries: %v %+v, want %v", s.Fields["irrSourceId"], s.Notes, want)
		}
		if want == nil {
			h.membersExec(`INSERT INTO irr_sources (id,host,sources) VALUES (7,'rr.arin.net','ARIN')`)
		} else {
			h.membersExec(`INSERT INTO settings (key,value) VALUES ('irr', '{"defaultSourceId":6}') ON CONFLICT (key) DO NOTHING`)
		}
	}
	h.membersExec(`DELETE FROM irr_sources WHERE id > 4; DELETE FROM settings WHERE key = 'irr'`)
	if after := h.membersFingerprint(); after != before {
		t.Errorf("a lookup changed the database: %s, before %s", after, before)
	}
	var bad failure
	for _, c := range []struct {
		status int
		body   string
		want   int
		code   string
	}{{404, `{}`, 404, "peeringdb_no_network"}, {200, `{"data":[]}`, 404, "peeringdb_no_network"}, {429, ``, 503, "peeringdb_throttled"}, {500, ``, 502, "peeringdb_unavailable"}, {200, `<html>`, 502, "peeringdb_unavailable"}} {
		status, answer = c.status, c.body
		if got := membersAsk(h, "op", "GET", "/members/peeringdb?asn=64510", nil, &bad); got != c.want || bad.Error.Code != c.code {
			t.Errorf("PeeringDB %d %q: %d %s", c.status, c.body, got, bad.Error.Code)
		}
	}
	fake.Close()
	if got := membersAsk(h, "op", "GET", "/members/peeringdb?asn=64510", nil, &bad); got != 502 {
		t.Errorf("unreachable: %d", got)
	}
}

// fingerprint summarises the tables a lookup must not touch.
func (h *harness) membersFingerprint() (s string) {
	h.DB.QueryRow(`SELECT (SELECT count(*) FROM members) || '/' || (SELECT count(*) FROM irr_sources) || '/' || (SELECT count(*) FROM audit_log)`).Scan(&s)
	return s
}

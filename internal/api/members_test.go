package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
)

// membersHarness mounts only this module, so the tests do not depend on the
// rest of the API.
func membersHarness(t *testing.T) *harness {
	h := newHarness(t)
	r := chi.NewRouter()
	r.Use(h.ID.Load)
	need := func(role identity.Role) chi.Router { return r.With(identity.Require(role)) }
	h.membersRoutes(need(identity.Operator), need(identity.Manager), need(identity.Viewer), r)
	h.MemberRedirects(r)
	h.h = r
	return h
}

func (h *harness) membersExec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.DB.Exec(q, args...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) membersText(user, path string) (int, string, http.Header) {
	h.t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	if user != "" {
		r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie[user]})
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w.Code, w.Body.String(), w.Header()
}

// membersAsk is call with a cleared target, so nothing from an earlier answer
// can satisfy a check.
func membersAsk[T any](h *harness, user, method, path string, body any, out *T) int {
	h.t.Helper()
	*out = *new(T)
	return h.call(user, method, path, body, out)
}

func membersDay(offset int) string {
	return time.Now().UTC().AddDate(0, 0, offset).Format(time.DateOnly)
}

type membersObj = map[string]any

// membersNetworkSeed gives member 2 a connected port with addresses and a MAC,
// and member 3 a port that is still waiting for its cable.
const membersNetworkSeed = `
	INSERT INTO infrastructures (id,name,short_name,is_primary) VALUES (1,'Main LAN','main',1);
	INSERT INTO facilities (id,name,short_name,tag,city) VALUES (1,'Harbour DC','hdc','HDC','Dublin');
	INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R1');
	INSERT INTO vendors (id,name) VALUES (1,'Acme');
	INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'sw1','sw1.example.net');
	INSERT INTO switch_ports (id,switch_id,role,name,speed_mbps) VALUES (1,1,'peering','eth1',10000),(2,1,'peering','eth2',10000),(3,1,'peering','eth3',1000);
	INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (1,1,'Peering',100,'peering',0,1),(2,1,'Secret pair',200,'secret',1,0);
	INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,1,4,'192.0.2.10',zeroblob(16)),(2,1,6,'2001:db8::10',x'20010db8000000000000000000000010'),(3,2,4,'198.51.100.7',zeroblob(16));
	INSERT INTO ports (id,member_id) VALUES (1,2),(2,3);
	INSERT INTO port_links (id,port_id,switch_port_id,state,speed_mbps) VALUES (1,1,1,'connected',10000),(2,1,2,'connected',NULL),(3,2,3,'awaitingxconnect',1000);
	INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,ipv6_id,rs_client) VALUES (1,1,1,1,1,1,2,1),(2,1,2,1,3,0,NULL,0);
	INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (1,1,'001122aabbcc');`

func TestMembersPermissions(t *testing.T) {
	h := membersHarness(t)
	h.membersExec(`INSERT INTO contacts (id,member_id,name) VALUES (1,2,'Ann'),(2,3,'Bob')`)
	h.membersExec(`INSERT INTO member_notes (id,member_id,title,body,internal,created_at,updated_at) VALUES (1,2,'t','b',1,'2026-01-01','2026-01-01')`)
	h.membersExec(`INSERT INTO tags (id,slug,label) VALUES (1,'cdn','CDN')`)
	h.membersExec(`INSERT INTO contact_groups (id,name) VALUES (1,'Technical')`)
	note, person := membersObj{"title": "a", "body": "b", "internal": true}, membersObj{"name": "Zed"}
	type want struct{ anon, viewer, manager, operator int }
	staff := func(code int) want { return want{401, 403, 403, code} }
	for _, c := range []struct {
		method, path string
		body         any
		want
	}{
		{"GET", "/members", nil, staff(200)},
		{"GET", "/members.csv", nil, staff(200)},
		{"GET", "/members/2", nil, staff(200)},
		{"GET", "/members/options", nil, staff(200)},
		{"GET", "/members/checks?asn=1", nil, staff(200)},
		{"GET", "/members/peeringdb?asn=0", nil, staff(422)},
		{"POST", "/members", membersObj{}, staff(422)},
		{"PATCH", "/members/2", membersObj{}, staff(422)},
		{"DELETE", "/members/2", membersObj{"confirm": "no"}, staff(422)},
		{"GET", "/members/2/offboarding", nil, staff(200)},
		{"GET", "/members/2/activity", nil, staff(200)},
		{"PUT", "/members/2/tags", membersObj{"tagIds": []int{}}, staff(200)},
		{"GET", "/member-tags", nil, staff(200)},
		{"POST", "/member-tags", membersObj{}, staff(422)},
		{"PUT", "/member-tags/1", membersObj{"label": "CDN"}, staff(200)},
		{"DELETE", "/member-tags/99", nil, staff(404)},
		{"POST", "/members/2/notes", note, staff(200)},
		{"PUT", "/member-notes/1", note, staff(200)},
		{"DELETE", "/member-notes/99", nil, staff(404)},
		{"POST", "/contact-groups", membersObj{}, staff(422)},
		{"POST", "/contact-groups/defaults", membersObj{"names": []string{"Technical"}}, staff(200)},
		{"PUT", "/contact-groups/1", membersObj{"name": "Technical"}, staff(200)},
		{"DELETE", "/contact-groups/99", nil, staff(404)},
		// Data of the caller's own member, then of another one.
		{"GET", "/members/2/notes", nil, want{401, 200, 200, 200}},
		{"GET", "/members/3/notes", nil, want{401, 404, 404, 200}},
		{"POST", "/members/2/notes/read", nil, want{401, 204, 204, 204}},
		{"POST", "/members/3/notes/read", nil, want{401, 404, 404, 204}},
		{"GET", "/contacts", nil, want{401, 403, 200, 200}},
		{"GET", "/contacts.csv", nil, want{401, 403, 200, 200}},
		{"GET", "/contacts?member=2", nil, want{401, 403, 200, 200}},
		{"GET", "/contacts?member=3", nil, want{401, 403, 404, 200}},
		{"POST", "/contacts", membersObj{"memberId": 3, "name": "Zed"}, want{401, 403, 404, 200}},
		{"PUT", "/contacts/1", person, want{401, 403, 200, 200}},
		{"PUT", "/contacts/2", person, want{401, 403, 404, 200}},
		{"DELETE", "/contacts/2", nil, want{401, 403, 404, 204}},
		{"GET", "/contact-groups", nil, want{401, 403, 200, 200}},
		{"GET", "/portal/member", nil, want{401, 200, 200, 200}},
		{"PATCH", "/portal/member", membersObj{}, want{401, 403, 422, 422}},
		{"GET", "/directory/other/contact", nil, want{401, 200, 200, 200}},
		{"GET", "/public/members", nil, want{200, 200, 200, 200}},
		{"GET", "/public/members/other", nil, want{200, 200, 200, 200}},
	} {
		for _, u := range []struct {
			name string
			code int
		}{{"", c.anon}, {"view", c.viewer}, {"mgr", c.manager}, {"op", c.operator}} {
			if got := h.call(u.name, c.method, c.path, c.body, nil); got != u.code {
				t.Errorf("%s %s as %q: %d want %d", c.method, c.path, u.name, got, u.code)
			}
		}
	}
	if _, body, _ := h.membersText("mgr", "/contacts.csv"); strings.Contains(body, "Zed\r") || strings.Contains(body, "Other") {
		t.Errorf("the export of a manager holds another member's contacts:\n%s", body)
	}
}

func TestMembersCreateAndEdit(t *testing.T) {
	h := membersHarness(t)
	var bad failure
	if c := membersAsk(h, "op", "POST", "/members", membersObj{"name": " ", "shortName": "Bad Name", "asn": 23456, "kind": "vip", "status": "gone", "peeringPolicy": "maybe", "nocHours": "always",
		"website": "ftp://x.example", "nocEmail": "nope", "joinedOn": "2026-02-30", "leftOn": "2020-01-01", "maxPrefixesV4": -1, "asSetV4": "FOO BAR", "irrSourceId": 9, "resellerId": 99, "nocPhone": strings.Repeat("1", 26),
		"displayName": strings.Repeat("x", 31), "company": membersObj{"country": "Ireland"}, "billing": membersObj{"email": "x", "invoiceEmail": "a@example.net, broken", "frequency": "daily", "invoiceMethod": "fax"}}, &bad); c != 422 {
		t.Fatalf("invalid member: %d", c)
	}
	for field, code := range map[string]string{"name": "required", "shortName": "short_name", "asn": "asn", "kind": "choice", "status": "choice", "peeringPolicy": "choice", "nocHours": "choice", "website": "url",
		"nocEmail": "email", "joinedOn": "date", "leftOn": "before_join", "maxPrefixesV4": "range", "asSetV4": "as_set", "irrSourceId": "missing", "resellerId": "missing", "nocPhone": "too_long", "displayName": "too_long",
		"company.country": "country", "billing.email": "email", "billing.invoiceEmail": "email", "billing.frequency": "choice", "billing.invoiceMethod": "choice"} {
		if bad.Error.Fields[field] != code {
			t.Errorf("%s: %q want %q", field, bad.Error.Fields[field], code)
		}
	}
	if c := membersAsk(h, "op", "POST", "/members", membersObj{"name": "X", "shortName": "x"}, &bad); c != 422 || bad.Error.Fields["asn"] != "required" {
		t.Errorf("a full member needs an ASN: %d %v", c, bad.Error.Fields)
	}
	if c := h.call("op", "POST", "/members", membersObj{"name": "X", "shortName": "x", "id": 5}, nil); c != 400 {
		t.Errorf("read-only field accepted: %d", c)
	}
	for _, body := range []any{nil, []int{1}, "text"} {
		if c := h.call("op", "POST", "/members", body, nil); c != 400 {
			t.Errorf("body %v: %d", body, c)
		}
	}

	var m Member
	in := membersObj{"name": "A Network With A Very Long Name Indeed", "shortName": "longnet", "asn": 4200000001, "website": "www.example.net", "asSetV4": "as4200000001:as-long_net", "company": membersObj{"country": "ie"}}
	if c := membersAsk(h, "op", "POST", "/members", in, &m); c != 201 || m.Kind != "full" || m.Status != "normal" || m.JoinedOn != membersDay(0) || m.DisplayName != "A Network With A Very Long Nam" ||
		m.Website != "https://www.example.net" || m.AsSetV4 != "AS4200000001:AS-LONG_NET" || m.Company.RegisteredName != in["name"] || m.Company.Country != "IE" || m.State != "current" || !m.AllowPeeringDBLogin || m.Tags == nil || m.Resold == nil {
		t.Fatalf("create: %d %+v", c, m)
	}
	if c := membersAsk(h, "op", "POST", "/members", membersObj{"name": "Y", "shortName": "longnet", "asn": 1}, &bad); c != 422 || bad.Error.Fields["shortName"] != "taken" {
		t.Errorf("duplicate short name: %d %v", c, bad.Error.Fields)
	}
	var assoc Member
	if c := membersAsk(h, "op", "POST", "/members", membersObj{"name": "Friends", "shortName": "friends", "kind": "associate"}, &assoc); c != 201 || assoc.ASN != nil {
		t.Errorf("associate without an ASN: %d", c)
	}

	path := fmt.Sprintf("/members/%d", m.ID)
	// A partial edit keeps everything it does not name.
	h.membersExec(`UPDATE members SET company = json_set(company, '$.legacyRef', 'K-7') WHERE id = ?`, m.ID)
	if c := membersAsk(h, "op", "PATCH", path, membersObj{"version": m.Version, "nocEmail": "noc@example.net", "asn": nil, "company": membersObj{"number": "123"}, "kind": "internal"}, &m); c != 200 || m.NOCEmail != "noc@example.net" ||
		m.ASN != nil || m.Company.Number != "123" || m.Company.Country != "IE" || m.Website == "" || m.Version != 2 {
		t.Errorf("partial edit: %d %+v", c, m)
	}
	var ref string
	if h.DB.QueryRow(`SELECT json_extract(company, '$.legacyRef') FROM members WHERE id = ?`, m.ID).Scan(&ref); ref != "K-7" {
		t.Errorf("unknown company key lost: %q", ref)
	}
	if c := membersAsk(h, "op", "PATCH", path, membersObj{"version": 2, "kind": "full"}, &bad); c != 422 || bad.Error.Fields["asn"] != "required" {
		t.Errorf("changing the kind must check the ASN again: %d %v", c, bad.Error.Fields)
	}
	// Saving without a change adds neither a version nor a log entry.
	if membersAsk(h, "op", "PATCH", path, membersObj{"version": 2, "nocEmail": "noc@example.net "}, &m); m.Version != 2 {
		t.Errorf("no-op edit made version %d", m.Version)
	}
	var stale struct {
		Error struct {
			Code    string
			Details struct {
				Current   Member
				ChangedBy string
			}
		}
	}
	if c := membersAsk(h, "op", "PATCH", path, membersObj{"version": 1, "nocEmail": "x@example.net"}, &stale); c != 409 || stale.Error.Code != "conflict" || stale.Error.Details.Current.NOCEmail != "noc@example.net" || stale.Error.Details.ChangedBy != "op" {
		t.Errorf("stale edit: %d %+v", c, stale)
	}
	if c := membersAsk(h, "op", "PATCH", path, membersObj{"nocEmail": "x@example.net"}, &bad); c != 422 || bad.Error.Fields["version"] != "required" {
		t.Errorf("edit without a version: %d", c)
	}
	if c := h.call("op", "PATCH", "/members/999", membersObj{"version": 1}, nil); c != 404 {
		t.Errorf("edit of a missing member: %d", c)
	}

	// An imported flaw does not stop other fields from being corrected.
	h.membersExec(`UPDATE members SET noc_email = 'broken', joined_on = NULL, short_name = 'With Space' WHERE id = 3`)
	if c := membersAsk(h, "op", "PATCH", "/members/3", membersObj{"version": 1, "nocPhone": "+353 1 234 5678"}, &m); c != 200 || m.NOCPhone == "" {
		t.Errorf("edit of an imported record: %d", c)
	}
	if c := membersAsk(h, "op", "PATCH", "/members/3", membersObj{"version": 2, "nocEmail": "still broken"}, &bad); c != 422 || len(bad.Error.Fields) != 1 {
		t.Errorf("only the edited field is judged: %d %v", c, bad.Error.Fields)
	}

	var log string
	h.DB.QueryRow(`SELECT group_concat(action || ' ' || changes, x'0a') FROM audit_log WHERE member_id = ? AND entity = 'member'`, path[len("/members/"):]).Scan(&log)
	if lines := strings.Split(log, "\n"); len(lines) != 2 || !strings.Contains(lines[1], `"company.number":["","123"]`) || strings.Contains(lines[1], "website") || strings.Contains(lines[0], `""`) {
		t.Errorf("audit trail:\n%s", log)
	}
}

func TestMembersAsSetSyntax(t *testing.T) {
	for in, want := range map[string]string{
		"as-example": "AS-EXAMPLE", "AS64500": "AS64500", "AS64500:AS-CUST_1:AS-X": "AS64500:AS-CUST_1:AS-X", "ripe::as-example": "AS-EXAMPLE", "RADB-X::AS64500": "AS64500",
		"AS64500:AS64501": "", "FOO": "", "AS-": "", "AS-A B": "", "::AS-A": "", "AS-A:": "", "AS0": "", "ÄS-X": "",
	} {
		got, _, ok := membersAsSet(in)
		if ok != (want != "") || (ok && got != want) {
			t.Errorf("%q: %q %v, want %q", in, got, ok, want)
		}
	}
	h := membersHarness(t)
	h.membersExec(`INSERT INTO irr_sources (id,host,sources) VALUES (1,'whois.radb.net','RADB'),(2,'whois.ripe.net','RIPE, RIPE-NONAUTH')`)
	var m Member
	if c := membersAsk(h, "op", "PATCH", "/members/2", membersObj{"version": 1, "asSetV4": "RIPE::AS-EXAMPLE"}, &m); c != 200 || m.AsSetV4 != "AS-EXAMPLE" || m.IRRSourceID == nil || *m.IRRSourceID != 2 {
		t.Errorf("source prefix: %d %+v", c, m)
	}
	var bad failure
	if c := membersAsk(h, "op", "PATCH", "/members/2", membersObj{"version": 2, "asSetV4": "RADB::AS-OTHER"}, &bad); c != 422 || bad.Error.Fields["asSetV4"] != "irr_source_conflict" {
		t.Errorf("prefix that contradicts the source: %d %v", c, bad.Error.Fields)
	}
	if c := membersAsk(h, "op", "PATCH", "/members/3", membersObj{"version": 1, "asSetV6": "ARIN::AS-OTHER"}, &bad); c != 422 || bad.Error.Fields["asSetV6"] != "irr_source_unknown" {
		t.Errorf("prefix nobody configured: %d %v", c, bad.Error.Fields)
	}
}

func TestMembersReseller(t *testing.T) {
	h := membersHarness(t)
	h.membersExec(membersNetworkSeed)
	var m Member
	var bad failure
	membersAsk(h, "op", "PATCH", "/members/3", membersObj{"version": 1, "isReseller": true}, &m)
	if c := membersAsk(h, "op", "PATCH", "/members/3", membersObj{"version": 2, "resellerId": 2}, &bad); c != 422 || bad.Error.Fields["resellerId"] != "reseller_resold" {
		t.Errorf("reseller that is resold: %d %v", c, bad.Error.Fields)
	}
	if c := membersAsk(h, "op", "PATCH", "/members/2", membersObj{"version": 1, "resellerId": 1}, &bad); c != 422 || bad.Error.Fields["resellerId"] != "missing" {
		t.Errorf("resold by a member that is no reseller: %d %v", c, bad.Error.Fields)
	}
	if c := membersAsk(h, "op", "PATCH", "/members/2", membersObj{"version": 1, "resellerId": 3}, &m); c != 200 || m.ResellerName != "Other" || m.BilledByReseller {
		t.Errorf("resold: %d %+v", c, m)
	}
	if membersAsk(h, "op", "GET", "/members/3", nil, &m); len(m.Resold) != 1 || m.Resold[0].Name != "Example" || m.Resold[0].State != "current" {
		t.Errorf("reseller sees %+v", m.Resold)
	}
	if c := membersAsk(h, "op", "PATCH", "/members/3", membersObj{"version": 2, "isReseller": false}, &bad); c != 422 || bad.Error.Fields["isReseller"] != "has_resold" {
		t.Errorf("reseller with resold members: %d %v", c, bad.Error.Fields)
	}
	h.membersExec(`UPDATE port_links SET fanout_link_id = 3 WHERE id = 1`)
	if c := membersAsk(h, "op", "PATCH", "/members/2", membersObj{"version": 2, "resellerId": nil}, &bad); c != 422 || bad.Error.Fields["resellerId"] != "fanout_in_use" {
		t.Errorf("leaving a reseller whose fanout port is in use: %d %v", c, bad.Error.Fields)
	}

	h.membersExec(`INSERT INTO settings (key,value) VALUES ('members','{"billedByReseller":true}')`)
	var own MemberProfile
	if membersAsk(h, "mgr", "GET", "/portal/member", nil, &own); own.Billing != nil || own.BilledTo != "Other" {
		t.Errorf("billing shown although the reseller is invoiced: %+v", own)
	}
	if c := membersAsk(h, "mgr", "PATCH", "/portal/member", membersObj{"version": 2, "billing": membersObj{"city": "Cork"}}, &bad); c != 403 || bad.Error.Code != "billed_by_reseller" {
		t.Errorf("billing edit: %d %+v", c, bad)
	}
	if c := h.call("mgr", "PATCH", "/portal/member", membersObj{"version": 2, "nocPhone": "0123456789", "billing": nil}, nil); c != 200 {
		t.Errorf("other details stay editable: %d", c)
	}
}

func TestMembersOperatorsKeepAccess(t *testing.T) {
	h := membersHarness(t)
	var bad failure
	for field, v := range (membersObj{"kind": "associate", "status": "suspended", "leftOn": membersDay(-1)}) {
		if c := membersAsk(h, "op", "PATCH", "/members/1", membersObj{"version": 1, "joinedOn": "2020-01-01", field: v}, &bad); c != 422 || bad.Error.Fields[field] != "has_operators" {
			t.Errorf("%s: %d %v", field, c, bad.Error.Fields)
		}
	}
}

func TestMembersList(t *testing.T) {
	h := membersHarness(t)
	h.membersExec(membersNetworkSeed)
	h.membersExec(`UPDATE members SET left_on = ?1, joined_on = '2020-01-01', status = 'suspended' WHERE id = 3`, membersDay(-1))
	h.membersExec(`INSERT INTO members (id,name,short_name,display_name,kind,asn,joined_on,left_on,reseller_id,is_reseller,company) VALUES
		(4,'AT&T "50%"','att','AT&T','associate',NULL,'2020-01-01',?1,NULL,0,'{}'), (5,'=cmd()','cmd','Cmd','probono',64500,'2020-01-01',?2,6,0,'{"registeredName":"Hidden Ltd"}'),
		(6,'Resale','resale','Resale','full',13335,?3,NULL,NULL,1,'{}')`, membersDay(0), membersDay(9), membersDay(5))
	h.membersExec(`INSERT INTO tags (id,slug,label) VALUES (1,'cdn','CDN'),(2,'cloud','Cloud'); INSERT INTO member_tags VALUES (2,1),(2,2),(5,2)`)
	for q, want := range map[string][]int64{
		"":                                 {5, 4, 2, 6, 1},
		"?state=all":                       {5, 4, 2, 3, 6, 1},
		"?state=left":                      {3},
		"?state=leaving":                   {5},
		"?state=upcoming":                  {6},
		"?state=nonsense":                  {5, 4, 2, 6, 1},
		"?kind=associate,probono":          {5, 4},
		"?status=suspended":                {},
		"?status=suspended&state=all":      {3},
		"?tag=cdn":                         {2},
		"?tag=CLOUD":                       {5, 2},
		"?tag=cloud&kind=full":             {2},
		"?q=AT%26T":                        {4},
		"?q=50%25":                         {4},
		"?q=as64500":                       {5, 2},
		"?q=AS+13335":                      {6},
		"?q=64500&kind=full":               {2},
		"?q=hidden":                        {5},
		"?q=zzz":                           {},
		"?reseller=resellers":              {6},
		"?reseller=resold":                 {5},
		"?reseller=6":                      {5},
		"?reseller=direct&kind=associate":  {4},
		"?sort=-ports":                     {2, 1, 4, 5, 6},
		"?sort=-capacity&size=1":           {2},
		"?sort=name&size=2&page=2":         {2, 6},
		"?sort=(select+1)":                 {5, 4, 2, 6, 1},
		"?kind=full')+OR+1=1--&state=left": {},
	} {
		var p Page[MemberRow]
		membersAsk(h, "op", "GET", "/members"+q, nil, &p)
		ids := []int64{}
		for _, m := range p.Items {
			ids = append(ids, m.ID)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("%s: %v want %v", q, ids, want)
		}
	}
	var p Page[MemberRow]
	membersAsk(h, "op", "GET", "/members?tag=cdn", nil, &p)
	if m := p.Items[0]; p.Total != 1 || m.Ports != 1 || m.CapacityMbps != 20000 || !m.RSClient || !slices.Equal(m.Facilities, []string{"hdc"}) || len(m.Tags) != 2 || m.Tags[0].Label != "CDN" {
		t.Errorf("row: %+v", m)
	}
	code, body, head := h.membersText("op", "/members.csv?state=all&sort=name")
	if code != 200 || !strings.HasPrefix(head.Get("Content-Type"), "text/csv") || strings.Count(body, "\r\n")+strings.Count(body, "\n") < 7 || !strings.Contains(body, `"AT&T ""50%"""`) || !strings.Contains(body, "'=cmd()") {
		t.Errorf("export: %d\n%s", code, body)
	}
	if _, body, _ := h.membersText("op", "/members.csv?tag=cdn"); strings.Count(body, "\n") != 2 {
		t.Errorf("the export must follow the filters:\n%s", body)
	}
	var o struct{ Resellers, IRRSources []membersOption }
	if membersAsk(h, "op", "GET", "/members/options", nil, &o); len(o.Resellers) != 1 || o.IRRSources == nil {
		t.Errorf("options: %+v", o)
	}
	var c MemberChecks
	if membersAsk(h, "op", "GET", "/members/checks?asn=64500&except=5&shortName=example", nil, &c); c.Errors["shortName"] != "taken" || len(c.Warnings) != 2 || c.Warnings[0].Members[0].ID != 2 || c.Warnings[1].Code != "asn_documentation" {
		t.Errorf("checks: %+v", c)
	}
	if membersAsk(h, "op", "GET", "/members/checks?asn=4200000001&except=2&shortName=example", nil, &c); len(c.Errors) != 0 || c.Warnings[0].Code != "asn_private" {
		t.Errorf("checks: %+v", c)
	}
}

func TestMembersOwnProfile(t *testing.T) {
	h := membersHarness(t)
	h.membersExec(`UPDATE members SET noc_email='noc@example.net', company='{"registeredName":"Example Ltd","notes":"SECRET-A"}', billing='{"city":"Cork","vatNumber":"IE1","notes":"SECRET-B","vatRate":"SECRET-C"}' WHERE id=2`)
	h.membersExec(`INSERT INTO member_notes (member_id,title,body,internal,created_at,updated_at) VALUES (2,'x','SECRET-D',1,'2026-01-01','2026-01-01'),(2,'Works','Friday',0,'2026-01-01','2026-01-01')`)
	if code, body, _ := h.membersText("view", "/portal/member"); code != 200 || strings.Contains(body, "SECRET") || !strings.Contains(body, "Example Ltd") || !strings.Contains(body, `"unreadNotes":1`) {
		t.Errorf("own profile: %d %s", code, body)
	}
	var bad failure
	for name, body := range map[string]membersObj{"asn": {"asn": 1}, "name": {"name": "X"}, "asSetV4": {"asSetV4": "AS-X"}, "status": {"status": "normal"}, "vatNumber": {"billing": membersObj{"vatNumber": "x"}}, "notes": {"billing": membersObj{"notes": "x"}}} {
		body["version"] = 1
		if c := h.call("mgr", "PATCH", "/portal/member", body, nil); c != 400 {
			t.Errorf("a manager changed %s: %d", name, c)
		}
	}
	if c := membersAsk(h, "mgr", "PATCH", "/portal/member", membersObj{"version": 1, "nocEmail": " "}, &bad); c != 422 || bad.Error.Fields["nocEmail"] != "required" {
		t.Errorf("blank NOC address: %d %v", c, bad.Error.Fields)
	}
	if c := membersAsk(h, "mgr", "PATCH", "/portal/member", membersObj{"version": 1, "peeringPolicy": "secret", "billing": membersObj{"email": "x"}}, &bad); c != 422 || bad.Error.Fields["peeringPolicy"] != "choice" || bad.Error.Fields["billing.email"] != "email" {
		t.Errorf("validation: %d %v", c, bad.Error.Fields)
	}
	var own MemberProfile
	if c := membersAsk(h, "mgr", "PATCH", "/portal/member", membersObj{"version": 1, "nocHours": "24x7", "peeringPolicy": "selective", "billing": membersObj{"contactName": "Ann", "invoiceEmail": "a@example.net; b@example.net"}}, &own); c != 200 ||
		own.NOCHours != "24x7" || own.Billing.City != "Cork" || own.Billing.InvoiceEmail != "a@example.net, b@example.net" || own.Version != 2 {
		t.Errorf("edit: %d %+v", c, own)
	}
	var billing string
	if h.DB.QueryRow(`SELECT billing FROM members WHERE id=2`).Scan(&billing); !strings.Contains(billing, "SECRET-B") || !strings.Contains(billing, "IE1") {
		t.Errorf("staff-only billing fields lost: %s", billing)
	}
	code := h.call("mgr", "PATCH", "/portal/member", membersObj{"version": 1, "nocHours": "8x5"}, nil)
	r, _ := json.Marshal(membersObj{"version": 1, "nocHours": "8x5"})
	req := httptest.NewRequest("PATCH", "/portal/member", strings.NewReader(string(r)))
	req.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie["mgr"]})
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, req)
	if code != 409 || w.Code != 409 || strings.Contains(w.Body.String(), "SECRET") {
		t.Errorf("a conflict must not reveal staff notes: %d %s", w.Code, w.Body)
	}
	var log Page[MemberEvent]
	if membersAsk(h, "op", "GET", "/members/2/activity", nil, &log); log.Total != 1 || log.Items[0].Actor != "mgr" || !strings.Contains(string(log.Items[0].Changes), `"nocHours":["","24x7"]`) {
		t.Errorf("activity: %+v", log)
	}
}

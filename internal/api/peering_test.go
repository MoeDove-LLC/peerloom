package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/mail"
)

type peeringLab struct {
	*harness
	mail *mail.Recorder
}

// peeringWorldLab has two infrastructures that use the same tag and the same
// addresses, two members with one AS number, and a member with two ports.
//
//	VLAN 1 (tag 10, infrastructure 1): 2 on .1 and .2 (second port with IPv6), 3 on .3, 4 on .4, 6 on .6, 7 on .7
//	VLAN 2 (tag 10, infrastructure 2): 2 on .1, 3 on .3
//	VLAN 3 (tag 30, private, nobody follows it): 2 on 198.51.100.1, 3 on 198.51.100.3
func peeringWorldLab(t *testing.T) *peeringLab {
	t.Helper()
	h := &peeringLab{newHarness(t), &mail.Recorder{}}
	h.Mail, h.BaseURL = h.mail, "https://ixp.example.net"
	h.exec(`UPDATE members SET peering_email='peer@other.example', noc_email='noc@other.example', noc_phone='+353 1 000', as_set_v4='AS-OTHER', peering_policy='selective' WHERE id = 3;
		UPDATE members SET as_set_v4='AS-EXAMPLE', max_prefixes_v4=100, website='https://example.net', in_peeringdb=1, noc_email='noc@example.net', peering_email='peering@example.net' WHERE id = 2;
		UPDATE users SET name='Maria Manager' WHERE id = 2;
		INSERT INTO members (id,name,short_name,display_name,kind,asn,peering_email,status,left_on) VALUES (4,'Twin Net','twin','Twin','full',64501,NULL,'normal',NULL),(5,'Friend','friend','Friend','associate',64505,'f@friend.example','normal',NULL),
			(6,'Late Payer','late','Late','full',64506,'l@late.example','suspended',NULL),(7,'Former','former','Former','full',64507,'f@former.example','normal','2020-01-01'),(8,'Far Away','far','Far','full',64508,'f@far.example','normal',NULL);
		INSERT INTO infrastructures (id,name,short_name,is_primary) VALUES (1,'One','one',1),(2,'Two','two',0);
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,in_matrix,in_peering_tool,export_ixf) VALUES (1,1,'LAN One',10,'lan',0,1,1,1),(2,2,'LAN Two',10,'lan',0,1,1,1),(3,1,'Private',30,'priv',1,0,0,0);
		INSERT INTO subnets (vlan_id,family,prefix) VALUES (1,4,'192.0.2.0/24'),(1,6,'2001:db8:1::/64');
		INSERT INTO ports (id,member_id) VALUES (1,2),(2,2),(3,3),(4,4),(6,6),(7,7),(11,2),(13,3);
		INSERT INTO port_links (port_id,state) VALUES (1,'connected'),(2,'connected'),(3,'connected'),(4,'awaitingxconnect'),(11,'connected'),(13,'connected')`)
	for id, a := range map[int]string{1: "192.0.2.1", 2: "192.0.2.2", 3: "192.0.2.3", 4: "192.0.2.4", 6: "192.0.2.6", 7: "192.0.2.7", 9: "192.0.2.9", 250: "192.0.2.250"} {
		h.exec(`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (?,1,4,?,randomblob(16))`, id, a)
	}
	h.exec(`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (21,2,4,'192.0.2.1',randomblob(16)),(23,2,4,'192.0.2.3',randomblob(16)),(31,3,4,'198.51.100.1',randomblob(16)),(33,3,4,'198.51.100.3',randomblob(16)),
			(62,1,6,'2001:db8:1::2',randomblob(16)),(63,1,6,'2001:db8:1::3',randomblob(16)),(64,1,6,'2001:db8:1::4',randomblob(16));
		INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,ipv6_id,rs_client) VALUES (1,1,1,1,1,0,NULL,0),(2,2,1,1,2,1,62,1),(3,3,1,1,3,1,63,1),(4,4,1,1,4,1,64,0),(6,6,1,1,6,0,NULL,1),(7,7,1,1,7,0,NULL,1),
			(21,11,2,1,21,0,NULL,0),(23,13,2,1,23,0,NULL,0),(31,1,3,1,31,0,NULL,0),(33,3,3,1,33,0,NULL,0);
		INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software) VALUES (1,'rs1',1,4,'server','RS1','rs1','192.0.2.250','192.0.2.250',64999,'bird2');
		INSERT INTO settings (key,value) VALUES ('exchange','{"siteName":"Test IX","city":"Dublin","country":"IE"}') ON CONFLICT (key) DO UPDATE SET value = excluded.value;
		UPDATE ip_addresses SET held_since = NULL -- nobody got an address today`)
	r := chi.NewRouter()
	r.Use(h.ID.Load)
	h.Mount(r)
	r.Route("/admin/api/v4", func(r chi.Router) {
		r.Use(identity.Require(identity.Operator))
		h.MountMachine(r)
	})
	h.h = r
	return h
}

func (h *peeringLab) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.DB.Exec(q, args...); err != nil {
		h.t.Fatalf("%v in %s", err, q)
	}
}

func (h *peeringLab) text(q string, args ...any) (s string) {
	h.t.Helper()
	if err := h.DB.QueryRow(q, args...).Scan(&s); err != nil {
		h.t.Fatalf("%v in %s", err, q)
	}
	return s
}

func (h *peeringLab) must(user, method, path string, body, out any) {
	h.t.Helper()
	var raw json.RawMessage
	if c := h.call(user, method, path, body, &raw); c > 299 {
		h.t.Fatalf("%s %s as %q: %d %s", method, path, user, c, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatalf("%s: %v", raw, err)
		}
	}
}

// refused expects an error with a status and code, and returns its body.
func (h *peeringLab) refused(status int, code, user, method, path string, body any) (out struct {
	Error struct {
		Code    string
		Fields  map[string]string
		Details map[string]any
	}
}) {
	h.t.Helper()
	if c := h.call(user, method, path, body, &out); c != status || out.Error.Code != code {
		h.t.Errorf("%s %s as %q: %d %q, want %d %q", method, path, user, c, out.Error.Code, status, code)
	}
	return out
}

type peeringBody = map[string]any

func (h *peeringLab) report(samples ...peeringBody) (out struct {
	Accepted, Ignored int
	Reasons           map[string]int
}) {
	h.t.Helper()
	h.must("op", "POST", "/admin/api/v4/sflow/bgp-sessions", samples, &out)
	return out
}

func (h *peeringLab) partner(member, partner int) (p PeeringDetail) {
	h.t.Helper()
	h.must("op", "GET", fmt.Sprintf("/members/%d/peering/partners/%d", member, partner), nil, &p)
	return p
}

type peeringListed struct {
	Items    []PeeringRow
	Total    int
	Unable   string
	VLANs    []peeringVLAN
	Counts   map[string]int
	Sessions peeringSource
	CanAct   bool
}

func (h *peeringLab) list(user, path string) (l peeringListed) {
	h.t.Helper()
	h.must(user, "GET", path, nil, &l)
	return l
}

func (l peeringListed) names() string {
	var out []string
	for _, p := range l.Items {
		out = append(out, p.Name+":"+p.Status)
	}
	return strings.Join(out, " ")
}

func TestPeeringAccess(t *testing.T) {
	h := peeringWorldLab(t)
	type who struct{ anonymous, viewer, manager, operator int }
	own, foreign, staff := who{401, 200, 200, 200}, who{401, 403, 403, 200}, who{401, 403, 403, 200}
	text := peeringBody{"language": "en", "subject": "Hello", "text": "Peer with us", "copies": []string{}}
	for _, c := range []struct {
		method, path string
		body         any
		want         who
	}{
		{"GET", "/members/2/peering", nil, own}, {"GET", "/members/3/peering", nil, foreign},
		{"GET", "/members/2/peering/partners/3", nil, own}, {"GET", "/members/3/peering/partners/2", nil, foreign},
		{"PUT", "/members/2/peering/partners/3/mark", peeringBody{"mark": "auto"}, own}, {"PUT", "/members/3/peering/partners/2/mark", peeringBody{"mark": "auto"}, foreign},
		{"PUT", "/members/2/peering/partners/3/notes", peeringBody{"notes": "", "before": ""}, own}, {"PUT", "/members/3/peering/partners/2/notes", peeringBody{"notes": "", "before": ""}, foreign},
		{"GET", "/members/2/peering/partners/3/request", nil, own}, {"GET", "/members/3/peering/partners/2/request", nil, foreign},
		{"POST", "/members/2/peering/partners/3/request/preview", text, own}, {"POST", "/members/3/peering/partners/2/request/preview", text, foreign},
		{"POST", "/members/2/peering/partners/3/contacted", nil, own}, {"POST", "/members/3/peering/partners/2/contacted", nil, foreign},
		{"GET", "/members/2/peering/templates", nil, own}, {"GET", "/members/3/peering/templates", nil, foreign},
		{"PUT", "/members/2/peering/templates/en", peeringBody{"subject": "S", "text": "T"}, own}, {"PUT", "/members/3/peering/templates/en", peeringBody{"subject": "S", "text": "T"}, foreign},
		{"DELETE", "/members/2/peering/templates/en", nil, own}, {"DELETE", "/members/3/peering/templates/en", nil, foreign},
		{"POST", "/members/3/peering/partners/2/request", peeringBody{"language": "en", "subject": "Hello", "text": "Peer with us", "again": true}, who{401, 403, 403, 200}},
		{"GET", "/peering/collectors", nil, staff}, {"POST", "/admin/api/v4/sflow/bgp-sessions", []any{}, staff},
		{"GET", "/lookup?q=64500", nil, own}, {"GET", "/public/peering-matrix", nil, who{200, 200, 200, 200}},
	} {
		for user, want := range map[string]int{"": c.want.anonymous, "view": c.want.viewer, "mgr": c.want.manager, "op": c.want.operator} {
			if got := h.call(user, c.method, c.path, c.body, nil); got != want {
				t.Errorf("%s %s as %q: %d want %d", c.method, c.path, user, got, want)
			}
		}
	}
	// A member that does not exist must look like one of somebody else.
	h.refused(403, "forbidden", "mgr", "GET", "/members/99/peering", nil)
	h.refused(404, "not_found", "op", "GET", "/members/99/peering", nil)
	h.refused(404, "not_found", "mgr", "GET", "/members/2/peering/partners/99", nil)

	// The exchange can keep changes to managers. Viewers still read.
	h.must("op", "PUT", "/settings", peeringBody{"changes": peeringBody{"peering.viewersAct": false}}, nil)
	for _, c := range [][2]string{{"PUT", "partners/3/mark"}, {"PUT", "partners/3/notes"}, {"POST", "partners/3/contacted"}, {"GET", "partners/3/request"}, {"POST", "partners/3/request/preview"}, {"POST", "partners/3/request"}, {"DELETE", "templates/en"}} {
		body := text
		if c[0] == "PUT" {
			body = peeringBody{map[string]string{"partners/3/mark": "mark", "partners/3/notes": "notes"}[c[1]]: "auto"}
		}
		h.refused(403, "forbidden", "view", c[0], "/members/2/peering/"+c[1], body)
	}
	if l := h.list("view", "/members/2/peering"); l.CanAct || l.Total == 0 {
		t.Errorf("a viewer should read but not act: %+v", l)
	}
	if l := h.list("mgr", "/members/2/peering"); !l.CanAct {
		t.Error("a manager should act")
	}
}

func TestPeeringStatus(t *testing.T) {
	h := peeringWorldLab(t)
	// Nobody reports sessions yet, so "no session" would be a guess.
	l := h.list("view", "/members/2/peering")
	if l.Sessions.State != "none" || l.names() != "Other:route_server Twin:unknown" || l.Total != 2 {
		t.Errorf("before any report: %s %+v", l.names(), l.Sessions)
	}
	if len(l.VLANs) != 2 || l.VLANs[0].Name != "LAN One" || !slices.Equal(l.VLANs[0].Families, []int{4, 6}) || !slices.Equal(l.VLANs[1].Families, []int{4}) {
		t.Errorf("networks: %+v", l.VLANs)
	}

	// IPv4, seen from the partner's side, on the member's second port.
	if got := h.report(peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2", "proto": 4, "vlan": 10}); got.Accepted != 1 {
		t.Fatalf("report: %+v", got)
	}
	l = h.list("mgr", "/members/2/peering")
	if l.Sessions.State != "current" || l.names() != "Other:partial Twin:possible" {
		t.Errorf("after one session: %s", l.names())
	}
	other := l.Items[0]
	if len(other.Networks) != 2 || other.Networks[0].IPv4 == nil || !other.Networks[0].IPv4.Session || !other.Networks[0].IPv4.RouteServer || other.Networks[0].IPv4.LastSeen == "" {
		t.Errorf("IPv4 on LAN One: %+v", other.Networks)
	}
	if v6 := other.Networks[0].IPv6; v6 == nil || v6.Session || !v6.RouteServer {
		t.Errorf("an IPv4 session must not count for IPv6: %+v", v6)
	}
	if two := other.Networks[1]; two.IPv4 == nil || two.IPv4.Session || two.IPv4.RouteServer || two.IPv6 != nil {
		t.Errorf("a session on LAN One must not count on LAN Two, which has the same tag: %+v", two.IPv4)
	}
	// The other member with the same AS number has its own state.
	if twin := l.Items[1]; twin.ASN != 64501 || twin.Networks[0].IPv4.Session || twin.Connected || twin.CanWrite {
		t.Errorf("twin: %+v", twin)
	}
	// Seen from the partner it is the same session.
	if p := h.partner(3, 2); !p.Networks[0].IPv4.Session || p.Status != "partial" {
		t.Errorf("seen from the other side: %+v", p.Networks[0].IPv4)
	}
	h.report(peeringBody{"src": "2001:DB8:1::2", "dst": "2001:db8:1:0::3", "proto": 6}, peeringBody{"src": "192.0.2.1", "dst": "192.0.2.3", "vlan": 10})
	if p := h.partner(2, 3); p.Networks[0].IPv6 == nil || !p.Networks[0].IPv6.Session {
		t.Errorf("IPv6 session: %+v", p.Networks[0].IPv6)
	}

	// A port that waits for its cable has no session with a route server. Both
	// are set up for them all the same, so it is no reason to ask for more.
	h.exec(`DELETE FROM bgp_sessions; UPDATE port_links SET state = 'awaitingxconnect' WHERE port_id IN (1, 2)`)
	for _, side := range [][2]int{{2, 3}, {3, 2}} {
		if p := h.partner(side[0], side[1]); p.Status != "route_server_idle" || p.Networks[0].IPv4.RouteServer || !p.Networks[0].IPv4.RouteServerIdle || p.Networks[1].IPv4.RouteServerIdle {
			t.Errorf("%v, no port in service: %s %+v", side, p.Status, p.Networks[0].IPv4)
		}
	}
	h.exec(`UPDATE port_links SET state = 'connected' WHERE port_id IN (1, 2)`)

	// The member's own rules decide whether the route servers connect them.
	h.exec(`INSERT INTO rs_rules (member_id,stage,position,peer_id,vlan_id,family,receive) VALUES (3,'live',1,2,1,4,'deny'),(3,'draft',1,NULL,NULL,NULL,'deny')`)
	h.exec(`DELETE FROM bgp_sessions`)
	if p := h.partner(3, 2); !p.Networks[0].IPv4.Blocked || p.Networks[0].IPv6.Blocked {
		t.Errorf("own rules: %+v %+v", p.Networks[0].IPv4, p.Networks[0].IPv6)
	}
	if p := h.partner(2, 3); p.Networks[0].IPv4.Blocked {
		t.Error("a partner's rules must stay private")
	}

	// Old sessions do not count, and a longer look-back brings them back.
	h.exec(`INSERT INTO bgp_sessions (vlan_id,low_id,high_id,first_seen,last_seen,samples) VALUES (1,2,4,?1,?1,1)`, platformStamp(platformNow().AddDate(0, 0, -40)))
	if p := h.partner(2, 4); p.Networks[0].IPv4.Session {
		t.Error("a session from 40 days ago still counts")
	}
	h.must("op", "PUT", "/settings", peeringBody{"changes": peeringBody{"peering.lookbackDays": 50}}, nil)
	if p := h.partner(2, 4); !p.Networks[0].IPv4.Session {
		t.Error("the look-back setting has no effect")
	}
	// A collector that went silent is not taken for "nobody peers".
	h.exec(`UPDATE bgp_collectors SET last_call_at = '2020-01-01T00:00:00Z'`)
	if l := h.list("op", "/members/2/peering"); l.Sessions.State != "silent" {
		t.Errorf("source: %+v", l.Sessions)
	}

	// Members without a peering list say why.
	h.exec(`INSERT INTO users (id,username,email,password_hash) SELECT 9,'friend','x@friend.example',password_hash FROM users WHERE id=1; INSERT INTO memberships (user_id,member_id,role) VALUES (9,5,'manager')`)
	for member, want := range map[int]string{5: "associate", 7: "left", 8: "no_network"} {
		if l := h.list("op", fmt.Sprintf("/members/%d/peering", member)); l.Unable != want || l.Items == nil {
			t.Errorf("member %d: %q want %q", member, l.Unable, want)
		}
	}
	h.refused(409, "peering_associate", "op", "GET", "/members/5/peering/partners/3", nil)
}

func TestPeeringListFilters(t *testing.T) {
	h := peeringWorldLab(t)
	h.report(peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2"})
	h.must("mgr", "PUT", "/members/2/peering/partners/8/mark", peeringBody{"mark": "declined"}, nil)
	for query, want := range map[string]string{
		"":                 "Far:declined Other:partial Twin:possible",
		"q=as64501":        "Other:partial Twin:possible",
		"q=64501+tw":       "Twin:possible",
		"q=zzz":            "",
		"status=possible":  "Twin:possible",
		"policy=selective": "Other:partial",
		"vlan=2":           "Other:partial",
		"family=6":         "Other:partial Twin:possible",
		"vlan=2&family=6":  "",
		"sort=-name":       "Twin:possible Other:partial Far:declined",
		"sort=status":      "Twin:possible Other:partial Far:declined",
		"sort=-asn":        "Far:declined Twin:possible Other:partial",
		"sort=nonsense":    "Far:declined Other:partial Twin:possible",
		"size=1&page=2":    "Other:partial",
		"size=1&page=9":    "",
	} {
		if l := h.list("view", "/members/2/peering?"+query); l.names() != want || l.Items == nil {
			t.Errorf("%q: %s want %s", query, l.names(), want)
		}
	}
	if l := h.list("view", "/members/2/peering?status=possible"); l.Counts["partial"] != 1 || l.Counts["declined"] != 1 || l.Total != 1 {
		t.Errorf("counts: %+v", l.Counts)
	}
	// Without the mark there is nothing left to say about somebody on no
	// common VLAN, but the history keeps the entry reachable.
	h.must("mgr", "PUT", "/members/2/peering/partners/8/mark", peeringBody{"mark": "auto"}, nil)
	if l := h.list("view", "/members/2/peering?q=far"); l.Total != 0 {
		t.Errorf("unmarked: %s", l.names())
	}
}

func TestPeeringNotes(t *testing.T) {
	h := peeringWorldLab(t)
	const at = "/members/2/peering/partners/3"
	var p PeeringDetail
	// The first change counts, whatever it is.
	h.must("view", "PUT", at+"/mark", peeringBody{"mark": "peered"}, &p)
	if p.Mark != "peered" || p.Status != "peered" || len(p.History) != 1 || p.History[0].Username != "view" || p.History[0].Mark != "peered" {
		t.Errorf("first mark: %+v", p)
	}
	if f := h.refused(422, "invalid", "mgr", "PUT", at+"/mark", peeringBody{"mark": "maybe"}); f.Error.Fields["mark"] != "choice" {
		t.Errorf("unknown mark: %+v", f)
	}
	h.refused(404, "not_found", "mgr", "PUT", "/members/2/peering/partners/2/mark", peeringBody{"mark": "peered"})
	for _, hidden := range []int{1, 5, 6, 7} { // the exchange, an associate, a suspended and a former member
		h.refused(404, "not_found", "mgr", "PUT", fmt.Sprintf("/members/2/peering/partners/%d/mark", hidden), peeringBody{"mark": "peered"})
	}

	h.must("mgr", "PUT", at+"/notes", peeringBody{"notes": " Ask for Joe \r\nafter June ", "before": ""}, &p)
	if p.Notes != "Ask for Joe \nafter June" || !p.HasNotes || p.Mark != "peered" {
		t.Errorf("notes: %q %+v", p.Notes, p.Mark)
	}
	if f := h.refused(409, "notes_changed", "view", "PUT", at+"/notes", peeringBody{"notes": "Mine", "before": ""}); f.Error.Details["notes"] != "Ask for Joe \nafter June" {
		t.Errorf("the other text is missing: %+v", f)
	}
	h.must("mgr", "PUT", at+"/notes", peeringBody{"notes": "", "before": p.Notes}, &p)
	if p.Notes != "" || p.HasNotes {
		t.Errorf("notes cannot be cleared: %q", p.Notes)
	}
	if f := h.refused(422, "invalid", "mgr", "PUT", at+"/notes", peeringBody{"notes": strings.Repeat("x", 20_001), "before": ""}); f.Error.Fields["notes"] != "too_long" {
		t.Errorf("long notes: %+v", f)
	}

	// What the exchange does for a member is shown without a name.
	h.must("op", "POST", at+"/contacted", nil, &p)
	if p.LastRequest == "" || p.Requests != 1 || p.History[0].Kind != "contacted" || p.History[0].Username != "op" || !p.History[0].ByStaff {
		t.Errorf("contacted: %+v", p.History[0])
	}
	h.must("mgr", "GET", at, nil, &p)
	if p.History[0].Username != "" || !p.History[0].ByStaff || p.History[1].Username != "mgr" {
		t.Errorf("history for the member: %+v", p.History[:2])
	}
	// Nothing of this is visible to the partner.
	if q := h.partner(3, 2); q.Mark != "auto" || q.Notes != "" || len(q.History) != 0 {
		t.Errorf("the partner sees notes about itself: %+v", q)
	}
	if n := h.text(`SELECT count(*) FROM audit_log WHERE entity = 'peering' AND member_id = 2 AND entity_id = 3`); n != "4" {
		t.Errorf("%s audit entries", n)
	}
	h.exec(`DELETE FROM port_vlans WHERE port_id IN (3,13); DELETE FROM ports WHERE member_id = 3; DELETE FROM members WHERE id = 3`)
	if n := h.text(`SELECT (SELECT count(*) FROM peering_partners) + (SELECT count(*) FROM peering_history)`); n != "0" {
		t.Errorf("%s rows outlive the member", n)
	}
}

func TestPeeringRequest(t *testing.T) {
	h := peeringWorldLab(t)
	const at = "/members/2/peering/partners/3/request"
	h.report(peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2"}) // LAN One IPv4 is done
	var d struct {
		To, Subject, Text, Refusal, Language string
		From                                 PeeringSender
	}
	h.must("mgr", "GET", at, nil, &d)
	if d.To != "peer@other.example" || d.From.ReplyTo != "m@example.net" || d.Subject != "[Test IX] Peering request from Example (AS64500)" || d.Refusal != "" {
		t.Errorf("draft: %+v", d)
	}
	for _, want := range []string{"Hello Other peering team", "  LAN One\n    IPv6  ours 2001:db8:1::2  yours 2001:db8:1::3\n  LAN Two\n    IPv4  ours 192.0.2.1  yours 192.0.2.3\n", "AS-SET: AS-EXAMPLE\n", "Maximum prefixes: IPv4 100\n",
		"PeeringDB: https://www.peeringdb.com/asn/64500\n", "Exchange location: Dublin, IE\n", "NOC: noc@example.net\n", "Maria Manager\nExample"} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("the draft lacks %q:\n%s", want, d.Text)
		}
	}
	if strings.Contains(d.Text, "192.0.2.2 ") || strings.ContainsAny(d.Text, "{}") {
		t.Errorf("the draft offers a session that already runs, or has open placeholders:\n%s", d.Text)
	}
	h.must("mgr", "GET", at+"?lang=zh", nil, &d)
	if d.Language != "zh" || !strings.Contains(d.Text, "我方 2001:db8:1::2  贵方 2001:db8:1::3") || !strings.Contains(d.Subject, "对等互联请求") {
		t.Errorf("Chinese draft: %s\n%s", d.Subject, d.Text)
	}
	// For the exchange, answers go to the member and not to the operator.
	if h.must("op", "GET", at, nil, &d); d.From.ReplyTo != "peering@example.net" || !slices.Contains(d.From.Copies, "op@example.net") {
		t.Errorf("sender for the exchange: %+v", d.From)
	}

	in := peeringBody{"language": "en", "subject": "Peering?", "text": "Hello\r\nthere", "copies": []string{"noc@example.net"}}
	for field, c := range map[string]struct {
		code  string
		value any
	}{"subject": {"required", " "}, "text": {"required", "\n"}, "language": {"choice", "fr"}, "copies": {"not_yours", []string{"victim@elsewhere.example"}}} {
		bad := peeringBody{}
		for k, v := range in {
			bad[k] = v
		}
		bad[field] = c.value
		for _, path := range []string{at, at + "/preview"} {
			if f := h.refused(422, "invalid", "mgr", "POST", path, bad); f.Error.Fields[field] != c.code {
				t.Errorf("%s: %+v", field, f.Error.Fields)
			}
		}
	}
	h.refused(422, "invalid", "mgr", "POST", at, peeringBody{"language": "en", "subject": "a\r\nBcc: x@y.example", "text": "x"})
	h.refused(400, "bad_json", "mgr", "POST", at, peeringBody{"language": "en", "subject": "a", "text": "x", "to": "victim@elsewhere.example"})
	if len(h.mail.Sent()) != 0 {
		t.Fatal("a refused request was sent")
	}

	// What goes out is what the preview shows, with a line that stays.
	var seen peeringOutgoing
	h.must("mgr", "POST", at+"/preview", in, &seen)
	if len(h.mail.Sent()) != 0 {
		t.Fatal("the preview sent a mail")
	}
	var p PeeringDetail
	h.must("mgr", "POST", at, in, &p)
	sent := h.mail.Sent()
	if len(sent) != 2 || sent[0].To[0] != "peer@other.example" || sent[1].To[0] != "noc@example.net" || sent[0].ReplyTo != "m@example.net" || sent[0].Subject != seen.Subject || sent[0].Text != seen.Text || seen.To != "peer@other.example" {
		t.Fatalf("sent: %+v\npreview: %+v", sent, seen)
	}
	if want := "Hello\nthere\n\n-- \nSent by Maria Manager for Example through the member portal of Test IX.\nReplies go to m@example.net."; seen.Text != want {
		t.Errorf("text: %q", seen.Text)
	}
	if e := p.History[0]; e.Kind != "request" || e.Outcome != "sent" || e.To != "peer@other.example" || e.Text != seen.Text || e.Copies[0] != "noc@example.net" || p.Requests != 1 || p.Refusal != "too_soon" || p.NextAt == "" {
		t.Errorf("history: %+v %s", e, p.Refusal)
	}

	// One request a day to the same partner, and a question within a month.
	if f := h.refused(429, "request_too_soon", "view", "POST", at, in); f.Error.Details["until"] == nil {
		t.Errorf("no time given: %+v", f)
	}
	h.exec(`UPDATE peering_history SET at = ?`, platformStamp(platformNow().Add(-25*time.Hour)))
	if f := h.refused(409, "request_recent", "mgr", "POST", at, in); f.Error.Details["at"] == nil {
		t.Errorf("no time given: %+v", f)
	}
	h.mail.Reset()
	in["again"] = true
	in["copies"] = nil
	h.must("mgr", "POST", at, in, nil)
	if len(h.mail.Sent()) != 1 {
		t.Errorf("%d mails", len(h.mail.Sent()))
	}
	h.refused(409, "request_no_address", "mgr", "POST", "/members/2/peering/partners/4/request", in)
	h.refused(409, "request_no_address", "mgr", "POST", "/members/2/peering/partners/4/request/preview", in)
	h.refused(409, "request_apart", "mgr", "POST", "/members/2/peering/partners/8/request", in)
	h.exec(`DELETE FROM peering_history`)
	h.must("mgr", "PUT", "/members/2/peering/partners/3/mark", peeringBody{"mark": "avoid"}, nil)
	h.refused(409, "request_avoid", "mgr", "POST", at, in)
}

func TestPeeringRequestLimitsAndFailures(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`UPDATE members SET peering_email = 'p@twin.example' WHERE id = 4`)
	const other, twin = "/members/2/peering/partners/3/request", "/members/2/peering/partners/4/request"
	in := peeringBody{"language": "en", "subject": "Peering?", "text": "Hello"}

	// A mail that did not leave uses up nothing and is kept as failed.
	h.mail.Fail(&mail.Refusal{Permanent: true, Err: errors.New("no such mailbox")})
	h.refused(502, "mail_failed", "mgr", "POST", other, in)
	if p := h.partner(2, 3); p.History[0].Outcome != "failed" || p.Refusal != "" || p.LastRequest != "" || p.Requests != 0 {
		t.Errorf("after a failure: %+v", p)
	}
	h.mail.Fail(mail.ErrNotConfigured)
	h.refused(503, "mail_off", "mgr", "POST", other, in)
	if p := h.partner(2, 3); len(p.History) != 1 {
		t.Errorf("a mail that was never tried is on record: %+v", p.History)
	}

	// While the mail server cannot be reached, the request waits in the outbox
	// and counts. It leaves later as it was written, with the same reply address.
	h.exec(`DELETE FROM peering_history`)
	h.mail.Fail(errors.New("connection refused"))
	var p PeeringDetail
	h.must("mgr", "POST", other, peeringBody{"language": "en", "subject": "Peering?", "text": "Hello", "copies": []string{"noc@example.net"}}, &p)
	if e := p.History[0]; e.Outcome != "sending" || p.Refusal != "too_soon" || p.Requests != 1 {
		t.Errorf("while it waits: %+v %s", e, p.Refusal)
	}
	var queue struct{ Items []QueuedMail }
	h.must("op", "GET", "/mail-queue?state=waiting", nil, &queue)
	if len(queue.Items) != 2 || queue.Items[0].Kind != "peering" || queue.Items[0].MemberID != 2 || queue.Items[0].Secret {
		t.Fatalf("queue: %+v", queue.Items)
	}
	h.refused(403, "forbidden", "mgr", "GET", "/mail-queue", nil)
	h.mail.Fail(nil)
	h.exec(`UPDATE outbox_recipients SET next_attempt_at = created_at FROM outbox_mails m WHERE m.id = mail_id`)
	h.must("op", "POST", fmt.Sprintf("/mail-queue/%d/retry", queue.Items[1].ID), nil, nil) // takes the other one along
	sent := h.mail.Sent()
	if len(sent) != 2 || !slices.ContainsFunc(sent, func(m mail.Message) bool {
		return m.Only == "peer@other.example" && m.ReplyTo == "m@example.net" && len(m.To) == 1 && len(m.Cc) == 0
	}) {
		t.Errorf("sent later: %+v", sent)
	}
	if p := h.partner(2, 3); p.History[0].Outcome != "sent" {
		t.Errorf("after the delivery: %+v", p.History[0])
	}

	// A request of a member that was removed in the meantime stays here.
	h.exec(`DELETE FROM peering_history; DELETE FROM outbox_mails`)
	h.mail.Reset()
	h.mail.Fail(errors.New("connection refused"))
	h.must("mgr", "POST", other, in, nil)
	h.mail.Fail(nil)
	h.exec(`DELETE FROM peering_history`)
	h.must("op", "GET", "/mail-queue?state=waiting", nil, &queue)
	h.must("op", "POST", fmt.Sprintf("/mail-queue/%d/retry", queue.Items[0].ID), nil, nil)
	if n := len(h.mail.Sent()); n != 0 {
		t.Errorf("%d mails for a request that is gone", n)
	}

	// Many clicks at once are one request.
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { h.call("mgr", "POST", other, in, nil) })
	}
	wg.Wait()
	if n := len(h.mail.Sent()); n != 1 {
		t.Errorf("%d mails from five clicks", n)
	}
	h.must("op", "PUT", "/settings", peeringBody{"changes": peeringBody{"peering.requestsPerDay": 1}}, nil)
	if f := h.refused(429, "request_daily_limit", "mgr", "POST", twin, in); f.Error.Details["until"] == nil || f.Error.Details["limit"] != 1.0 {
		t.Errorf("daily limit: %+v", f)
	}
	h.exec(`UPDATE peering_history SET at = '2020-01-01T00:00:00Z'`)
	h.must("mgr", "POST", twin, in, nil)

	h.Mail = nil
	h.refused(503, "mail_off", "mgr", "POST", other, in)
}

// What the offboarding page says about sessions comes from both directions and
// names each counterpart once.
func TestPeeringOffboarding(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`INSERT INTO bgp_sessions (vlan_id,low_id,high_id,first_seen,last_seen,samples) VALUES (1,1,3,'2026-01-01T00:00:00Z','2026-01-02T00:00:00Z',1),(1,62,63,'2026-01-01T00:00:00Z','2026-01-03T00:00:00Z',1),
		(1,3,4,'2026-01-01T00:00:00Z','2026-01-05T00:00:00Z',1),(1,1,2,'2026-01-01T00:00:00Z','2026-01-05T00:00:00Z',1),(2,21,23,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z',1)`)
	var out struct{ Items []MemberHolding }
	for member, want := range map[int]string{2: "Other Net LAN One,LAN Two, 2026-01-03", 3: "Example Net LAN One,LAN Two, 2026-01-03|Twin Net LAN One, 2026-01-05", 6: ""} {
		h.must("op", "GET", fmt.Sprintf("/members/%d/offboarding", member), nil, &out)
		var got []string
		for _, x := range out.Items {
			for _, i := range x.Items {
				if x.Kind == "bgp_session" {
					got = append(got, i.Label+" "+i.Detail)
				}
			}
		}
		if s := strings.Join(got, "|"); s != want {
			t.Errorf("member %d: %q, want %q", member, s, want)
		}
	}
}

func TestPeeringTemplates(t *testing.T) {
	h := peeringWorldLab(t)
	const at = "/members/2/peering/templates"
	var out struct {
		Templates []PeeringTemplate
		Places    []string
	}
	h.must("view", "GET", at, nil, &out)
	if len(out.Templates) != 2 || out.Templates[0].Own || out.Templates[1].Language != "zh" || len(out.Places) == 0 {
		t.Fatalf("templates: %+v", out)
	}
	for _, x := range out.Templates {
		for _, m := range patchPlace.FindAllStringSubmatch(x.Subject+x.Text, -1) {
			if !slices.Contains(out.Places, m[1]) {
				t.Errorf("the built-in %s template uses {%s}", x.Language, m[1])
			}
		}
	}
	for _, c := range []struct{ subject, text, field, code string }{
		{"", "x", "subject", "required"}, {"{nobody}", "x", "subject", "placeholder"}, {"x", "Hi {nobody}", "text", "placeholder"}, {"{addresses}", "x", "subject", "placeholder"}, {"x", strings.Repeat("x", 10_001), "text", "too_long"},
	} {
		if f := h.refused(422, "invalid", "mgr", "PUT", at+"/en", peeringBody{"subject": c.subject, "text": c.text}); f.Error.Fields[c.field] != c.code {
			t.Errorf("%s: %+v", c.field, f.Error.Fields)
		}
	}
	h.refused(404, "not_found", "mgr", "PUT", at+"/fr", peeringBody{"subject": "x", "text": "x"})
	h.must("mgr", "PUT", at+"/en", peeringBody{"subject": "{member} asks {partner}", "text": "Hi {partner}, set: {as_set}\nPhone {noc}"}, &out)
	if !out.Templates[0].Own || out.Templates[1].Own || out.Templates[0].UpdatedBy != "mgr" {
		t.Errorf("saved: %+v", out.Templates[0])
	}
	var d struct{ Subject, Text string }
	if h.must("view", "GET", "/members/2/peering/partners/3/request", nil, &d); d.Subject != "Example asks Other" || d.Text != "Hi Other, set: AS-EXAMPLE\nPhone noc@example.net" {
		t.Errorf("draft from the member's own text: %+v", d)
	}
	h.must("op", "GET", "/members/3/peering/templates", nil, &out)
	if out.Templates[0].Own {
		t.Error("one member's text reached another member")
	}
	if h.must("mgr", "DELETE", at+"/en", nil, &out); out.Templates[0].Own || out.Templates[0].Text != peeringWording["en"].Text {
		t.Error("the built-in text did not come back")
	}
}

func TestPeeringReport(t *testing.T) {
	h := peeringWorldLab(t)
	now := platformNow()
	got := h.report(
		peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2", "proto": 4, "vlan": 10, "agent": "10.0.0.1", "seen_at": platformStamp(now.Add(-time.Hour)), "count": 3},
		peeringBody{"src": "192.0.2.2", "dst": "::ffff:192.0.2.3", "count": 2},
		peeringBody{"src": "192.0.2.3", "dst": "192.0.2.1", "vlan": 10},                                     // same tag and addresses on both infrastructures
		peeringBody{"src": "192.0.2.3", "dst": "203.0.113.9"},                                               // not in the address list
		peeringBody{"src": "192.0.2.3", "dst": "192.0.2.9"},                                                 // nobody holds it
		peeringBody{"src": "192.0.2.3", "dst": "192.0.2.250"},                                               // a route server
		peeringBody{"src": "192.0.2.1", "dst": "198.51.100.3"},                                              // two VLANs
		peeringBody{"src": "198.51.100.1", "dst": "198.51.100.3"},                                           // nobody follows that VLAN
		peeringBody{"src": "192.0.2.1", "dst": "192.0.2.2"},                                                 // one member's two ports
		peeringBody{"src": "192.0.2.1", "dst": "192.0.2.1"}, peeringBody{"src": "junk", "dst": "192.0.2.1"}, // no pair of addresses
		peeringBody{"src": "192.0.2.3", "dst": "2001:db8:1::2"}, peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2", "proto": 6}, // two families
		peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2", "seen_at": "yesterday"},
		peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2", "seen_at": platformStamp(now.Add(-48 * time.Hour))}, peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2", "seen_at": platformStamp(now.Add(time.Hour))},
	)
	want := map[string]int{"ambiguous": 1, "unknown_address": 1, "unassigned_address": 1, "router": 1, "different_vlans": 1, "vlan_not_followed": 1, "same_member": 1, "invalid": 5, "time": 2}
	if got.Accepted != 2 || got.Ignored != 14 || fmt.Sprint(got.Reasons) != fmt.Sprint(want) {
		t.Errorf("answer: %+v\nwant %v", got, want)
	}
	if s := h.text(`SELECT group_concat(vlan_id || ' ' || low_id || ' ' || high_id || ' ' || samples || ' ' || agent || ' ' || (first_seen < last_seen)) FROM bgp_sessions`); s != "1 2 3 5  1" && s != "1 2 3 5 10.0.0.1 1" {
		t.Errorf("stored: %q", s)
	}
	// A tag that is known picks the VLAN when the addresses alone do not.
	h.exec(`UPDATE vlans SET tag = 20 WHERE id = 2`)
	if got := h.report(peeringBody{"src": "192.0.2.3", "dst": "192.0.2.1", "vlan": 20}); got.Accepted != 1 || h.text(`SELECT count(*) FROM bgp_sessions WHERE vlan_id = 2 AND low_id = 21 AND high_id = 23`) != "1" {
		t.Errorf("tag: %+v", got)
	}

	// Bad bodies are refused as a whole; an empty call is a sign of life.
	h.refused(400, "bad_json", "op", "POST", "/admin/api/v4/sflow/bgp-sessions", peeringBody{"src": "x"})
	h.refused(400, "bad_json", "op", "POST", "/admin/api/v4/sflow/bgp-sessions", []peeringBody{{"source": "x"}})
	h.refused(413, "too_large", "op", "POST", "/admin/api/v4/sflow/bgp-sessions", make([]PeeringSample, peeringBatch+1))
	h.report()
	var page struct {
		Collectors []PeeringCollector
		Networks   []struct {
			VLAN             string
			Family, Sessions int
		}
		Address string
	}
	h.must("op", "GET", "/peering/collectors", nil, &page)
	if len(page.Collectors) != 1 || page.Collectors[0].Calls != 3 || page.Collectors[0].Accepted != 3 || page.Collectors[0].Ignored != 14 || page.Collectors[0].LastUnknown != "203.0.113.9" || page.Collectors[0].Username != "op" || page.Collectors[0].Silent {
		t.Errorf("collectors: %+v", page.Collectors)
	}
	if len(page.Networks) != 4 || page.Networks[0].Sessions != 1 || page.Networks[1].Sessions != 0 || page.Address != "https://ixp.example.net/admin/api/v4/sflow/bgp-sessions" {
		t.Errorf("networks: %+v %s", page.Networks, page.Address)
	}
}

func TestPeeringSessionsForgotten(t *testing.T) {
	h := peeringWorldLab(t)
	count := func() string { return h.text(`SELECT count(*) FROM bgp_sessions`) }
	pair := peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2"}
	for what, change := range map[string]string{
		"an address moves on":      `UPDATE port_vlans SET ipv4_id = 9 WHERE id = 2`,
		"the port leaves the VLAN": `DELETE FROM port_vlans WHERE id = 2`,
		"the port is handed over":  `UPDATE ports SET member_id = 8 WHERE id = 2`,
	} {
		h := peeringWorldLab(t)
		h.report(pair)
		h.exec(`UPDATE port_vlans SET ipv4_id = ipv4_id, ipv4_enabled = 0, ipv4_enabled = 1 WHERE id = 2`)
		if n := h.text(`SELECT count(*) FROM bgp_sessions`); n != "1" {
			t.Errorf("saving without a change removed the session")
		}
		h.exec(change)
		if n := h.text(`SELECT count(*) FROM bgp_sessions`); n != "0" {
			t.Errorf("when %s, %s sessions stay", what, n)
		}
	}
	h.report(pair)
	run := func() string {
		s, err := h.PeeringJobs()[0].Run(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	h.exec(`UPDATE bgp_sessions SET first_seen = ?1, last_seen = ?1`, platformStamp(platformNow().AddDate(0, 0, -59)))
	if s := run(); s != jobs.Say("nothing_to_remove") || count() != "1" {
		t.Errorf("59 days: %s", s)
	}
	h.exec(`UPDATE bgp_sessions SET last_seen = ?1`, platformStamp(platformNow().AddDate(0, 0, -61)))
	h.must("op", "PUT", "/settings", peeringBody{"changes": peeringBody{"peering.lookbackDays": 90}}, nil)
	if s := run(); count() != "1" {
		t.Errorf("61 days with a long look-back: %s", s)
	}
	h.must("op", "PUT", "/settings", peeringBody{"changes": peeringBody{"peering.lookbackDays": nil}}, nil)
	if s := run(); s != jobs.Say("old_sessions", "sessions", 1, "collectors", 0, "days", 60) || count() != "0" {
		t.Errorf("61 days: %s", s)
	}
}

func TestPeeringMatrix(t *testing.T) {
	h := peeringWorldLab(t)
	read := func(user, query string) (m PeeringMatrix) {
		t.Helper()
		h.must(user, "GET", "/public/peering-matrix"+query, nil, &m)
		return m
	}
	names := func(m PeeringMatrix) string {
		var out []string
		for _, x := range m.Members {
			out = append(out, fmt.Sprintf("%s:%v", x.ShortName, x.RouteServer))
		}
		return strings.Join(out, " ")
	}
	m := read("", "")
	if m.VLANID != 1 || m.Family != 4 || m.Source.State != "none" || names(m) != "example:true other:true twin:false" || m.Sessions == nil || len(m.VLANs) != 2 {
		t.Errorf("matrix: %+v", m)
	}
	// Whoever has no port in service there does not use them yet.
	h.exec(`UPDATE port_links SET state = 'awaitingxconnect' WHERE port_id IN (1, 2)`)
	if m = read("", ""); names(m) != "example:false other:true twin:false" || !m.Members[0].RouteServerIdle || m.Members[1].RouteServerIdle || m.Members[2].RouteServerIdle {
		t.Errorf("without a port in service: %+v", m.Members)
	}
	h.exec(`UPDATE port_links SET state = 'connected' WHERE port_id IN (1, 2)`)
	h.report(peeringBody{"src": "192.0.2.3", "dst": "192.0.2.2"}, peeringBody{"src": "192.0.2.4", "dst": "192.0.2.2"}, peeringBody{"src": "2001:db8:1::3", "dst": "2001:db8:1::4"})
	h.exec(`INSERT INTO bgp_sessions (vlan_id,low_id,high_id,first_seen,last_seen,samples) VALUES (1,1,3,?1,?1,1),(1,3,6,?1,?1,1)`, platformStamp(platformNow())) // a second session of one pair, and one with a suspended member
	if m = read("", "?vlan=1&proto=4"); fmt.Sprint(m.Sessions) != "[0 1 0 2]" && fmt.Sprint(m.Sessions) != "[0 2 0 1]" {
		t.Errorf("each pair once: %v", m.Sessions)
	}
	if m = read("", "?vlan=1&proto=6"); m.Family != 6 || fmt.Sprint(m.Sessions) != "[1 2]" {
		t.Errorf("IPv6: %+v", m)
	}
	if m = read("", "?vlan=2"); names(m) != "example:false other:false" || len(m.Sessions) != 0 {
		t.Errorf("the other VLAN with the same tag: %+v", m)
	}
	raw := httptest.NewRecorder()
	h.h.ServeHTTP(raw, httptest.NewRequest("GET", "/public/peering-matrix", nil))
	for _, secret := range []string{"noc@", "peer@", "192.0.2.", `"id":3,`, "memberId", "Late", "Former"} {
		if strings.Contains(raw.Body.String(), secret) {
			t.Errorf("the public matrix holds %q", secret)
		}
	}
	h.refused(404, "not_found", "", "GET", "/public/peering-matrix?vlan=3", nil)
	h.refused(404, "not_found", "", "GET", "/public/peering-matrix?vlan=x", nil)

	// A VLAN nobody uses does not come up first.
	h.exec(`INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,in_matrix) VALUES (9,1,'A new one',90,'new',1)`)
	if m = read("", ""); m.VLANID != 1 || m.VLANs[0].ID != 9 {
		t.Errorf("first VLAN: %+v", m.VLANs)
	}

	// A private VLAN is for those on it.
	h.exec(`UPDATE vlans SET in_matrix = 1 WHERE id = 3`)
	h.refused(404, "not_found", "", "GET", "/public/peering-matrix?vlan=3", nil)
	if m = read("view", "?vlan=3"); names(m) != "example:false other:false" || !m.Members[0].Own {
		t.Errorf("private VLAN: %+v", m.Members)
	}

	// Members hide themselves, from everybody and at once.
	var me struct {
		Version  int64
		InMatrix bool
	}
	h.must("mgr", "GET", "/portal/member", nil, &me)
	if !me.InMatrix {
		t.Error("members should be shown unless they say otherwise")
	}
	if c := h.call("view", "PATCH", "/portal/member", peeringBody{"version": me.Version, "inMatrix": false}, nil); c != 403 {
		t.Errorf("a viewer changed the switch: %d", c)
	}
	h.must("mgr", "PATCH", "/portal/member", peeringBody{"version": me.Version, "inMatrix": false}, nil)
	for _, user := range []string{"", "view", "op"} {
		if m = read(user, ""); names(m) != "other:true twin:false" || len(m.Sessions) != 0 || m.Hidden != (user == "view") {
			t.Errorf("hidden, as %q: %+v", user, m)
		}
	}
	if s := h.text(`SELECT changes FROM audit_log WHERE entity = 'member' ORDER BY id DESC LIMIT 1`); s != `{"inMatrix":[true,false]}` {
		t.Errorf("audit: %s", s)
	}

	// The exchange decides who may look.
	for access, want := range map[string][4]int{"public": {200, 200, 200, 200}, "viewer": {401, 200, 200, 200}, "manager": {401, 403, 200, 200}, "operator": {401, 403, 403, 200}} {
		h.must("op", "PUT", "/settings", peeringBody{"changes": peeringBody{"peering.matrixAccess": access}}, nil)
		for i, user := range []string{"", "view", "mgr", "op"} {
			for _, path := range []string{"/public/peering-matrix", "/public/peering-matrix.csv"} {
				r := httptest.NewRequest("GET", path, nil)
				if user != "" {
					r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie[user]})
				}
				w := httptest.NewRecorder()
				if h.h.ServeHTTP(w, r); w.Code != want[i] {
					t.Errorf("%s shown to %s, as %q: %d want %d", path, access, user, w.Code, want[i])
				}
			}
		}
	}
	h.refused(422, "invalid", "op", "PUT", "/settings", peeringBody{"changes": peeringBody{"peering.matrixAccess": "everybody"}})
}

func TestPeeringMatrixFile(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`UPDATE members SET display_name = '=cmd()' WHERE id = 4`)
	h.report(peeringBody{"src": "192.0.2.4", "dst": "192.0.2.2"})
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, httptest.NewRequest("GET", "/public/peering-matrix.csv?vlan=1&proto=4", nil))
	want := "\ufeffvlan,protocol,asn_a,member_a,asn_b,member_b,direct_session,route_servers\nLAN One,IPv4,64500,Example,64501,Other,false,true\nLAN One,IPv4,64500,Example,64501,'=cmd(),true,false\n"
	if w.Body.String() != want || !strings.Contains(w.Header().Get("Content-Disposition"), "peering-matrix-1-ipv4.csv") {
		t.Errorf("file: %q", w.Body)
	}
	// An exchange without a VLAN in the matrix gets an empty page, not an error.
	h.exec(`UPDATE vlans SET in_matrix = 0`)
	var m PeeringMatrix
	if h.must("", "GET", "/public/peering-matrix", nil, &m); m.VLANID != 0 || m.VLANs == nil || m.Members == nil {
		t.Errorf("no VLAN: %+v", m)
	}
}

func TestPeeringLookup(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`INSERT INTO irr_asns (member_id,family,asn,first_seen) VALUES (2,4,65010,'2026-01-01T00:00:00Z'),(6,4,65010,'2026-01-01T00:00:00Z');
		INSERT INTO irr_prefixes (member_id,family,prefix,first_seen) VALUES (2,4,'203.0.112.0/22','2026-01-01T00:00:00Z'),(3,4,'203.0.113.0/24','2026-01-01T00:00:00Z'),(4,4,'203.0.112.0/20','2026-01-01T00:00:00Z'),(6,4,'203.0.113.0/24','2026-01-01T00:00:00Z');
		INSERT INTO irr_runs (member_id,family,kind,attempted_at,succeeded_at,error,detail) VALUES (3,4,'prefix','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','timeout','whois.internal.example refused')`)
	look := func(user, q string) (l PeeringLookup) {
		t.Helper()
		h.must(user, "GET", "/lookup?q="+q, nil, &l)
		return l
	}
	verdicts := func(l PeeringLookup) string {
		var out []string
		for _, x := range l.Listed {
			out = append(out, x.ShortName+" "+x.Entry+" "+x.Verdict)
		}
		return strings.Join(out, ", ")
	}
	l := look("view", "AS64501")
	if l.Kind != "asn" || l.Value != "64501" || l.Special != "documentation" || len(l.Members) != 2 || l.Members[0].Name != "Other" || l.Members[1].Name != "Twin" {
		t.Fatalf("both members with the number: %+v", l)
	}
	if m := l.Members[0]; m.AsSetV4 != "AS-OTHER" || len(m.Attachments) != 2 || m.Attachments[0].VLAN != "LAN One" || m.Attachments[0].IPv4 != "192.0.2.3" || !m.Attachments[0].RouteServer || m.Attachments[0].PortID != 0 || len(m.IRR) != 4 {
		t.Errorf("member: %+v", m)
	}
	if l = look("op", "64501"); len(l.Members[0].Attachments) != 3 || l.Members[0].Attachments[0].PortID == 0 {
		t.Errorf("the exchange sees private VLANs and ports: %+v", l.Members[0].Attachments)
	}
	if l = look("view", "asn%2064500"); len(l.Members[0].Attachments) != 4 || l.Members[0].Attachments[0].PortID == 0 {
		t.Errorf("members see their own: %+v", l.Members[0].Attachments)
	}
	raw := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/lookup?q=64501", nil)
	r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie["mgr"]})
	if h.h.ServeHTTP(raw, r); strings.Contains(raw.Body.String(), "whois.internal") || strings.Contains(raw.Body.String(), "noc@") || strings.Contains(raw.Body.String(), "Private") {
		t.Errorf("too much for a member: %s", raw.Body)
	}
	if l = look("view", "65010"); verdicts(l) != "example AS65010 passes" || len(l.Members) != 0 {
		t.Errorf("a customer of a member: %s", verdicts(l))
	}
	if l = look("op", "65010"); len(l.Listed) != 2 {
		t.Errorf("suspended members are for the exchange: %s", verdicts(l))
	}
	if l = look("op", "64506"); len(l.Members) != 1 || l.Members[0].Status != "suspended" {
		t.Errorf("a suspended member, for the exchange: %+v", l.Members)
	}
	if l = look("view", "64506"); len(l.Members) != 0 {
		t.Errorf("a suspended member, for another member: %+v", l.Members)
	}
	if l = look("mgr", "64999"); len(l.Routers) != 1 || l.Routers[0].Name != "RS1" {
		t.Errorf("route server: %+v", l.Routers)
	}
	for asn, want := range map[string]string{"64512": "private", "4200000000": "private", "65535": "reserved", "3333": ""} {
		if l = look("view", asn); l.Special != want || l.Members == nil || l.Listed == nil {
			t.Errorf("AS%s: %q", asn, l.Special)
		}
	}

	if l = look("view", "203.0.113.0/24"); l.Kind != "prefix" || verdicts(l) != "other 203.0.113.0/24 passes, example 203.0.112.0/22 not_exact, twin 203.0.112.0/20 no_route_servers" {
		t.Errorf("prefix: %s", verdicts(l))
	}
	h.exec(`UPDATE port_vlans SET allow_more_specifics = 1 WHERE id = 2`)
	if l = look("view", "203.0.113.77/24"); l.Value != "203.0.113.0/24" || !strings.Contains(verdicts(l), "example 203.0.112.0/22 passes") {
		t.Errorf("more specifics allowed: %s %s", l.Value, verdicts(l))
	}
	if l = look("view", "203.0.113.0/25"); !strings.HasPrefix(verdicts(l), "other 203.0.113.0/24 too_long, example 203.0.112.0/22 too_long") {
		t.Errorf("too long for the route servers: %s", verdicts(l))
	}
	h.exec(`UPDATE port_vlans SET irr_filter = 0 WHERE id = 3`)
	if l = look("view", "203.0.113.0/24"); !strings.HasPrefix(verdicts(l), "other 203.0.113.0/24 not_checked") {
		t.Errorf("no registry check: %s", verdicts(l))
	}
	if l = look("view", "203.0.113.9"); !strings.HasPrefix(verdicts(l), "other 203.0.113.0/24 not_checked, example 203.0.112.0/22 passes") || l.LAN != nil {
		t.Errorf("one address: %s", verdicts(l))
	}
	if l = look("view", "2001:DB8:1::3"); l.Value != "2001:db8:1::3/128" || l.LAN == nil || l.LAN.VLAN != "LAN One" || len(l.Members) != 1 || l.Members[0].Name != "Other" {
		t.Errorf("an address on the peering LAN: %+v", l)
	}
	if l = look("view", "198.51.100.3"); len(l.Members) != 0 {
		t.Errorf("an address on a private VLAN: %+v", l.Members)
	}
	if l = look("view", "192.0.2.250"); len(l.Routers) != 1 {
		t.Errorf("the route server's address: %+v", l)
	}
	if l = look("view", "0.0.0.0/0"); l.LAN != nil || len(l.Listed) != 0 {
		t.Errorf("everything: %+v", l)
	}
	for q, code := range map[string]string{"": "required", "0": "asn", "4294967296": "asn", "AS99999999999": "lookup", "example": "lookup", "192.0.2.0/33": "lookup", "192.0.2": "lookup"} {
		if f := h.refused(422, "invalid", "view", "GET", "/lookup?q="+q, nil); f.Error.Fields["q"] != code {
			t.Errorf("%q: %+v", q, f.Error.Fields)
		}
	}
}

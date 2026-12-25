package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/birdseye"
	"peerloom/internal/identity"
	"peerloom/internal/routerconf"
	"peerloom/internal/routerops"
)

// routingLab has helpers of its own, so they cannot clash with those of other
// modules' tests.
type routingLab struct{ *harness }

// routingWorld is an exchange with one VLAN. Member 2 (AS64500) uses the
// route servers over IPv4 and IPv6, member 3 (AS64501) over IPv4, and member 4
// has an AS number but no port.
func routingWorld(t *testing.T) *routingLab {
	t.Helper()
	h := &routingLab{newHarness(t)}
	h.exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (4,'Away','away','Away','full',64502),(5,'NoASN','noasn','NoASN','associate',NULL);
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'Main','main');
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'LAN',10,'lan'),(2,1,'Other LAN',11,'lan2');
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (3,1,'Private',12,'priv',1,0);
		INSERT INTO subnets (vlan_id,family,prefix) VALUES (1,4,'192.0.2.0/24'),(1,6,'2001:db8:1::/64');
		INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,1,4,'192.0.2.11',randomblob(16)),(2,1,6,'2001:db8:1::11',randomblob(16)),(3,1,4,'192.0.2.12',randomblob(16));
		INSERT INTO ports (id,member_id) VALUES (1,2),(2,3);
		INSERT INTO port_links (port_id,state) VALUES (1,'connected'),(2,'connected');
		INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,ipv6_id,rs_client) VALUES (1,1,1,1,1,1,2,1),(2,2,1,1,3,0,NULL,1);`)
	r := chi.NewRouter()
	r.Use(h.ID.Load)
	h.routingRoutes(r.With(identity.Require(identity.Operator)), r.With(identity.Require(identity.Manager)), r.With(identity.Require(identity.Viewer)), r)
	h.h = r
	routingLG = birdseye.New() // no answers left over from another test
	return h
}

func (h *routingLab) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.DB.Exec(q, args...); err != nil {
		h.t.Fatalf("%v in %s", err, q)
	}
}

func (h *routingLab) scalar(q string, args ...any) (s string) {
	h.t.Helper()
	if err := h.DB.QueryRow(q, args...).Scan(&s); err != nil {
		h.t.Fatalf("%v in %s", err, q)
	}
	return s
}

// must is call for requests that have to work.
func (h *routingLab) must(user, method, path string, body, out any) {
	h.t.Helper()
	var raw json.RawMessage
	if c := h.call(user, method, path, body, &raw); c > 299 {
		h.t.Fatalf("%s %s as %q: %d %s", method, path, user, c, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatal(err)
		}
	}
}

func routingSetBody(edit func(m map[string]any, routers []map[string]any)) map[string]any {
	var routers []map[string]any
	for server := 1; server <= 2; server++ {
		for _, family := range []int{4, 6} {
			ip := fmt.Sprintf("192.0.2.%d", server)
			if family == 6 {
				ip = fmt.Sprintf("2001:DB8:1:0::%d", server)
			}
			routers = append(routers, map[string]any{"server": server, "family": family, "handle": fmt.Sprintf("RS%d-lan-ipv%d", server, family), "name": fmt.Sprintf("Route server %d IPv%d", server, family),
				"shortName": fmt.Sprintf("RS%d v%d", server, family), "routerId": fmt.Sprintf("192.0.2.%d", server), "peeringIp": ip, "mgmtHost": "", "lookingGlassUrl": ""})
		}
	}
	m := map[string]any{"vlanId": 1, "kind": "server", "asn": 64999, "software": "bird2", "softwareVersion": "2.17.1", "lookingGlassAccess": "public", "largeCommunities": true, "routers": routers}
	if edit != nil {
		edit(m, routers)
	}
	return m
}

func (h *routingLab) createSet() []routingRouter {
	h.t.Helper()
	var out struct{ Items []routingRouter }
	h.must("op", "POST", "/routers/set", routingSetBody(nil), &out)
	return out.Items
}

// Every request is tried by everybody. Reads must work and writes must get as
// far as looking at their input for those who are allowed.
func TestRoutingPermissions(t *testing.T) {
	h := routingWorld(t)
	h.createSet()
	const (
		operator = iota // operators only
		manager         // also managers of the member in the path
		viewer          // also everybody at the member in the path
	)
	for path, need := range map[string]int{
		"GET /routers": operator, "GET /routers/options": operator, "GET /routers/live": operator, "GET /routers/update-script": operator, "GET /routers/1": operator, "GET /routers/1/config": operator,
		"POST /routers": operator, "POST /routers/set": operator, "PUT /routers/1": operator, "DELETE /routers/99": operator, "POST /routers/1/pause": operator, "POST /routers/99/resume": operator, "POST /routers/99/unlock": operator,
		"GET /routing/settings": operator, "PUT /routing/settings": operator,
		"GET /irr-sources": operator, "GET /irr-sources/99": operator, "POST /irr-sources": operator, "PUT /irr-sources/1": operator, "DELETE /irr-sources/99": operator, "POST /irr-sources/test": operator,
		"GET /irr/summary": operator, "POST /irr/refresh": operator, "GET /route-server-members": operator,
		"GET /members/N/irr": viewer, "GET /members/N/irr/entries?kind=asn&family=4": viewer, "POST /members/N/irr/refresh": viewer, "GET /members/N/filtered-routes": viewer,
		"GET /members/N/route-server-rules": viewer, "GET /members/N/route-server-rules/options": viewer,
		"POST /members/N/route-server-rules": manager, "PUT /members/N/route-server-rules/order": manager, "PUT /members/N/route-server-rules/1": manager, "DELETE /members/N/route-server-rules/1": manager,
		"POST /members/N/route-server-rules/publish": manager, "POST /members/N/route-server-rules/revert": manager,
	} {
		method, path, _ := strings.Cut(path, " ")
		for _, member := range []string{"2", "3"} {
			target := strings.Replace(path, "/N/", "/"+member+"/", 1)
			for _, user := range []string{"", "view", "mgr", "op"} {
				want := 0 // got through
				switch {
				case user == "":
					want = 401
				case user == "op":
				case need == operator, need == manager && user == "view", member == "3":
					want = 403
				}
				// The body is wrong for every write, so nothing changes.
				got := h.call(user, method, target, map[string]any{"nonsense": true}, nil)
				if want == 0 && (got == 401 || got == 403 || got >= 500 && got != 502) || want != 0 && got != want {
					t.Errorf("%s %s as %q: %d, want %d", method, target, user, got, want)
				}
			}
		}
	}
	for _, path := range []string{"/members/99/irr", "/members/99/route-server-rules", "/members/x/filtered-routes"} {
		if c := h.call("op", "GET", path, nil, nil); c != 404 {
			t.Errorf("%s: %d", path, c)
		}
		if c := h.call("view", "GET", path, nil, nil); c != 403 && c != 404 {
			t.Errorf("%s as viewer: %d", path, c)
		}
	}
}

func TestRoutingSet(t *testing.T) {
	h := routingWorld(t)
	// A mistake in the last router must leave nothing behind.
	for name, x := range map[string]struct {
		edit  func(m map[string]any, r []map[string]any)
		field string
		code  string
	}{
		"family":        {func(m map[string]any, r []map[string]any) { r[3]["peeringIp"] = "192.0.2.9" }, "routers.3.peeringIp", "family"},
		"outside":       {func(m map[string]any, r []map[string]any) { r[2]["peeringIp"] = "198.51.100.1" }, "routers.2.peeringIp", "outside_subnet"},
		"twice":         {func(m map[string]any, r []map[string]any) { r[2]["peeringIp"] = "192.0.2.1" }, "routers.2.peeringIp", "taken"},
		"same handle":   {func(m map[string]any, r []map[string]any) { r[3]["handle"] = "rs1-LAN-ipv4" }, "routers.3.handle", "taken"},
		"handle":        {func(m map[string]any, r []map[string]any) { r[1]["handle"] = "rs1/../x" }, "routers.1.handle", "handle"},
		"router id":     {func(m map[string]any, r []map[string]any) { r[1]["routerId"] = "2001:db8::1" }, "routers.1.routerId", "address"},
		"same spot":     {func(m map[string]any, r []map[string]any) { r[2]["server"] = 1 }, "routers.2.server", "choice"},
		"asn":           {func(m map[string]any, r []map[string]any) { m["asn"] = 4294967296 }, "asn", "asn"},
		"vlan":          {func(m map[string]any, r []map[string]any) { m["vlanId"] = 77 }, "vlanId", "missing"},
		"private":       {func(m map[string]any, r []map[string]any) { m["vlanId"] = 3 }, "vlanId", "private"},
		"old version":   {func(m map[string]any, r []map[string]any) { m["softwareVersion"] = "2.9.1" }, "softwareVersion", "version_old"},
		"wrong version": {func(m map[string]any, r []map[string]any) { m["softwareVersion"] = "3.1" }, "softwareVersion", "version"},
		"rpki":          {func(m map[string]any, r []map[string]any) { m["rpki"] = true }, "rpki", "no_rtr"},
		"url":           {func(m map[string]any, r []map[string]any) { r[0]["lookingGlassUrl"] = "http://u:p@192.0.2.1/api" }, "routers.0.lookingGlassUrl", "url"},
		"script url":    {func(m map[string]any, r []map[string]any) { r[0]["lookingGlassUrl"] = "javascript:alert(1)" }, "routers.0.lookingGlassUrl", "url"},
		"none":          {func(m map[string]any, r []map[string]any) { m["routers"] = []any{} }, "routers", "choice"},
	} {
		var bad failure
		if c := h.call("op", "POST", "/routers/set", routingSetBody(x.edit), &bad); c != 422 || bad.Error.Fields[x.field] != x.code {
			t.Errorf("%s: %d %+v, want %s=%s", name, c, bad.Error, x.field, x.code)
		}
	}
	if n := h.scalar(`SELECT count(*) || '/' || (SELECT count(*) FROM audit_log WHERE entity = 'router') FROM routers`); n != "0/0" {
		t.Fatalf("a refused set left something behind: %s", n)
	}

	set := h.createSet()
	if len(set) != 4 || set[0].Handle != "rs1-lan-ipv4" || set[1].PeeringIP != "2001:db8:1::1" || set[0].State != "never" {
		t.Fatalf("set: %+v", set)
	}
	for i, pair := range []int{2, 3, 0, 1} {
		if set[i].PairID == nil || *set[i].PairID != set[pair].ID || set[i].Pair != set[pair].Handle {
			t.Errorf("router %d is paired with %v", i, set[i].PairID)
		}
	}
	if n := h.scalar(`SELECT count(*) FROM audit_log WHERE entity = 'router' AND action = 'create'`); n != "4" {
		t.Errorf("%s audit entries", n)
	}
	var page Page[routingRouter]
	for q, want := range map[string]int{"?q=ipv4": 2, "?family=6": 2, "?kind=collector": 0, "?state=never": 4, "?vlan=2": 0, "?sort=-handle&q=192.0.2.1": 1} {
		if h.must("op", "GET", "/routers"+q, nil, &page); page.Total != want || len(page.Items) != want {
			t.Errorf("%s: %d", q, page.Total)
		}
	}
	// Addresses are only unique within a VLAN.
	lone := routingSetBody(func(m map[string]any, r []map[string]any) {
		m["vlanId"] = 2
		r[0]["handle"] = "rc1"
		m["routers"] = r[:1]
	})
	h.must("op", "POST", "/routers/set", lone, nil)
}

func TestRoutingPairs(t *testing.T) {
	h := routingWorld(t)
	set := h.createSet()
	put := func(x routingRouter, pair any) (int, failure) {
		t.Helper()
		b, _ := json.Marshal(x)
		m := map[string]any{}
		json.Unmarshal(b, &m)
		m["pairId"] = pair
		delete(m, "version") // the form is opened again each time
		var bad failure
		return h.call("op", "PUT", fmt.Sprintf("/routers/%d", x.ID), m, &bad), bad
	}
	pairs := func() string {
		return h.scalar(`SELECT group_concat(id || '-' || coalesce(pair_id,'x'), ' ' ORDER BY id) FROM routers`)
	}
	one, two := set[0], set[2]
	for name, x := range map[string]struct {
		pair any
		code string
	}{"itself": {one.ID, "pair_unlike"}, "other family": {set[1].ID, "pair_unlike"}, "missing": {99, "missing"}} {
		if c, bad := put(one, x.pair); c != 422 || bad.Error.Fields["pairId"] != x.code {
			t.Errorf("%s: %d %+v", name, c, bad)
		}
	}
	var third routingRouter
	h.must("op", "POST", "/routers", map[string]any{"handle": "rs3", "name": "RS3", "shortName": "RS3", "vlanId": 1, "family": 4, "kind": "server", "asn": 64999, "routerId": "192.0.2.3", "peeringIp": "192.0.2.3", "software": "bird3"}, &third)
	if c, bad := put(third, one.ID); c != 422 || bad.Error.Fields["pairId"] != "pair_taken" {
		t.Errorf("a paired router was taken away: %d %+v", c, bad)
	}
	if got := pairs(); got != "1-3 2-4 3-1 4-2 5-x" {
		t.Fatalf("refusals changed the pairs: %s", got)
	}
	// Moving a router to a new partner frees the old one, and says so.
	if c, bad := put(one, nil); c != 200 {
		t.Fatalf("unpair: %d %+v", c, bad)
	}
	if got := pairs(); got != "1-x 2-4 3-x 4-2 5-x" {
		t.Errorf("after unpairing: %s", got)
	}
	if got := h.scalar(`SELECT changes FROM audit_log WHERE entity_id = ? AND action = 'update' ORDER BY id DESC LIMIT 1`, two.ID); got != `{"pairId":[1,null]}` {
		t.Errorf("the partner's audit entry: %s", got)
	}
	if c, _ := put(third, one.ID); c != 200 || pairs() != "1-5 2-4 3-x 4-2 5-1" {
		t.Errorf("new pair: %d %s", c, pairs())
	}
	if c := h.call("op", "DELETE", "/routers/1", nil, nil); c != 204 || pairs() != "2-4 3-x 4-2 5-x" {
		t.Errorf("deleting one of a pair: %d %s", c, pairs())
	}
	// The address may stay as it is even when the subnet has changed since.
	h.exec(`UPDATE subnets SET prefix = '198.51.100.0/24' WHERE family = 4`)
	if c, bad := put(two, nil); c != 200 {
		t.Errorf("unchanged address refused: %d %+v", c, bad)
	}
}

func TestRoutingStates(t *testing.T) {
	h := routingWorld(t)
	h.createSet()
	at := func(ago time.Duration) string { return routingAgo(ago) }
	state := func() string {
		var x routingRouter
		h.must("op", "GET", "/routers/1", nil, &x)
		return x.State
	}
	// In this order: what comes after the loop needs the configuration of the last one.
	for _, x := range []struct {
		want string
		set  []any
	}{
		{"never", []any{nil, nil, nil}},
		{"current", []any{at(2 * time.Minute), at(time.Minute), nil}},
		{"stale", []any{at(26 * time.Hour), at(25 * time.Hour), nil}},
		{"updating", []any{at(time.Minute), at(time.Hour), nil}},
		{"stuck", []any{at(16 * time.Minute), at(time.Hour), nil}},
		{"failed", []any{at(time.Minute), at(time.Hour), "syntax error"}},
	} {
		h.exec(`UPDATE routers SET update_started_at = ?, updated_at = ?, last_error = ? WHERE id = 1`, x.set...)
		h.exec(`DELETE FROM router_configs; INSERT INTO router_configs (router_id,body_enc,fetched_at,applied_at) SELECT id, 'x', updated_at, updated_at FROM routers WHERE updated_at IS NOT NULL`)
		if got := state(); got != x.want {
			t.Errorf("state %s, want %s", got, x.want)
		}
	}
	var bad failure
	if c := h.call("op", "POST", "/routers/1/pause", map[string]any{"reason": " "}, &bad); c != 422 || bad.Error.Fields["reason"] != "required" {
		t.Errorf("pause without a reason: %d", c)
	}
	h.exec(`UPDATE routers SET update_started_at = ?, updated_at = ?, last_error = 'boom', lock_by = '192.0.2.250' WHERE id = 1`, at(time.Hour), at(2*time.Hour))
	h.must("op", "POST", "/routers/1/pause", map[string]any{"reason": "maintenance"}, nil)
	if state() != "paused" {
		t.Error("paused should win")
	}
	h.must("op", "POST", "/routers/1/resume", nil, nil)
	h.must("op", "POST", "/routers/1/unlock", nil, nil)
	var x routingRouter
	h.must("op", "GET", "/routers/1", nil, &x)
	if x.State != "stale" && x.State != "current" || x.Error != "" || x.PauseReason != "" || x.StartedAt != x.UpdatedAt {
		t.Errorf("after unlocking: %+v", x)
	}
	if got := h.scalar(`SELECT group_concat(action, ' ' ORDER BY id) FROM audit_log WHERE entity_id = 1 AND entity = 'router'`); got != "create pause resume unlock" {
		t.Errorf("audit: %s", got)
	}
}

// An import can leave MD5 keys behind that BIRD cannot use. Their sessions are
// off, which must show without anybody reading the config.
func TestRoutingLongKeys(t *testing.T) {
	h := routingWorld(t)
	h.createSet() // 1 and 3 are IPv4, 2 and 4 are IPv6
	key := func(id, n int) string {
		return h.Box.Seal(fmt.Sprintf("port_vlan:%d:ipv4_md5", id), strings.Repeat("k", n))
	}
	h.exec(`UPDATE port_vlans SET ipv4_md5_enc = ? WHERE id = 1`, key(1, routerconf.MaxMD5+1))
	h.exec(`UPDATE port_vlans SET ipv4_md5_enc = ? WHERE id = 2`, key(2, routerconf.MaxMD5))
	want := []routingLongKey{{Port: 1, Label: "AS64500 Example"}}
	get := func(id int) (x routingRouter) {
		h.t.Helper()
		h.must("op", "GET", fmt.Sprintf("/routers/%d", id), nil, &x)
		return x
	}
	x := get(1)
	if !slices.Equal(x.LongKeys, want) {
		t.Errorf("IPv4 router: %+v", x.LongKeys)
	}
	if got := get(2).LongKeys; len(got) != 0 {
		t.Errorf("the IPv6 router has no such key: %+v", got)
	}
	// Every answer that replaces the router on screen says the same.
	var after routingRouter
	h.must("op", "PUT", "/routers/1", x, &after)
	if !slices.Equal(after.LongKeys, want) {
		t.Errorf("after saving: %+v", after.LongKeys)
	}
	h.must("op", "POST", "/routers/1/pause", map[string]any{"reason": "test"}, &after)
	if !slices.Equal(after.LongKeys, want) {
		t.Errorf("after pausing: %+v", after.LongKeys)
	}
	conf, err := routerconf.Load(t.Context(), h.DB, h.Box, "rs1-lan-ipv4", time.Now())
	if err != nil || strings.Count(conf, "disabled yes;") != 1 || strings.Contains(conf, strings.Repeat("k", routerconf.MaxMD5+1)) {
		t.Errorf("the config should switch exactly one session off: %v", err)
	}
	for name, change := range map[string]string{
		"MD5 is off for the router": `UPDATE routers SET skip_md5 = 1`,
		"not at the route servers":  `UPDATE port_vlans SET rs_client = 0 WHERE id = 1`,
		"IPv4 is off":               `UPDATE port_vlans SET ipv4_enabled = 0 WHERE id = 1`,
		"not connected":             `UPDATE port_links SET state = 'notconnected' WHERE port_id = 1`,
		"in quarantine":             `UPDATE port_links SET state = 'quarantine' WHERE port_id = 1`,
		"not a member yet":          `UPDATE members SET joined_on = '2999-01-01' WHERE id = 2`,
		"the exchange itself":       `UPDATE members SET asn = (SELECT asn FROM routers WHERE id = 1) WHERE id = 2`,
	} {
		h.exec(change)
		// The page and the config must agree on which sessions exist.
		conf, err := routerconf.Load(t.Context(), h.DB, h.Box, "rs1-lan-ipv4", time.Now())
		if err != nil || strings.Contains(conf, "disabled yes;") {
			t.Fatalf("%s: the config still has the session: %v", name, err)
		}
		if got := get(1).LongKeys; len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
		h.exec(`UPDATE routers SET skip_md5 = 0; UPDATE port_vlans SET rs_client = 1, ipv4_enabled = 1; UPDATE port_links SET state = 'connected'; UPDATE members SET joined_on = NULL, asn = 64500 WHERE id = 2`)
	}
	h.exec(`UPDATE routers SET software = 'bird1' WHERE id = 1`)
	if got := get(1).LongKeys; len(got) != 0 {
		t.Errorf("Peerloom does not write the config of this router: %+v", got)
	}
	h.exec(`UPDATE routers SET software = 'bird2'`)
	h.exec(`UPDATE routers SET quarantine = 1 WHERE id = 1; UPDATE port_links SET state = 'quarantine' WHERE port_id = 1`)
	if got := get(1).LongKeys; !slices.Equal(got, want) {
		t.Errorf("a quarantine router: %+v", got)
	}
	h.exec(`UPDATE routers SET quarantine = 0; UPDATE port_links SET state = 'connected'`)
	h.exec(`UPDATE port_vlans SET rs_client = 0 WHERE id = 1; UPDATE routers SET kind = 'collector' WHERE id = 1`)
	if got := get(1).LongKeys; !slices.Equal(got, want) {
		t.Errorf("a collector talks to everybody: %+v", got)
	}
}

func TestRoutingConfigPreview(t *testing.T) {
	h := routingWorld(t)
	h.createSet()
	h.exec(`UPDATE port_vlans SET ipv4_md5_enc = ? WHERE id = 1`, h.Box.Seal("port_vlan:1:ipv4_md5", "hunter2"))
	type preview struct {
		Text         string
		Sessions     int
		Same         bool
		Applied      *struct{ AppliedAt string }
		Pending      *struct{ FetchedAt string }
		Diff         *routerops.Diff
		Joined, Left []string
	}
	var p preview
	h.must("op", "GET", "/routers/1/config", nil, &p)
	if p.Sessions != 2 || p.Applied != nil || p.Diff != nil || strings.Contains(p.Text, "hunter2") || !strings.Contains(p.Text, "pb_0001_as64500") {
		t.Fatalf("first preview: %d sessions, %+v", p.Sessions, p.Applied)
	}
	// Let the router fetch and confirm its config, then change the member list.
	rec := &routerops.Recorder{DB: h.DB, Box: h.Box}
	conf, err := routerconf.Load(t.Context(), h.DB, h.Box, "rs1-lan-ipv4", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Fetched(t.Context(), "rs1-lan-ipv4", conf); err != nil {
		t.Fatal(err)
	}
	if h.must("op", "GET", "/routers/1/config", nil, &p); p.Pending == nil || p.Applied != nil {
		t.Errorf("a fetched config is not an applied one: %+v", p)
	}
	h.exec(`UPDATE router_configs SET applied_at = ?`, routingAgo(0))
	p = preview{}
	if h.must("op", "GET", "/routers/1/config", nil, &p); !p.Same || p.Applied == nil || p.Diff.Added+p.Diff.Removed != 0 || p.Pending != nil {
		t.Errorf("unchanged config: %+v", p.Diff)
	}
	h.exec(`UPDATE port_vlans SET rs_client = 0 WHERE id = 1; UPDATE port_vlans SET ipv4_max_prefixes = 77 WHERE id = 2`)
	raw := json.RawMessage{}
	h.must("op", "GET", "/routers/1/config", nil, &raw)
	if json.Unmarshal(raw, &p); p.Same || len(p.Left) != 1 || !strings.Contains(p.Left[0], "64500") || len(p.Joined) != 0 || p.Diff.Removed == 0 || p.Diff.Added == 0 || strings.Contains(string(raw), "hunter2") {
		t.Errorf("changed config: same %v, left %v, joined %v", p.Same, p.Left, p.Joined)
	}
	if got := h.scalar(`SELECT count(*) FROM router_configs`); got != "1" {
		t.Errorf("looking at the preview stored %s versions", got)
	}
	h.exec(`UPDATE routers SET software = 'frr', software_version = NULL WHERE id = 2`)
	if c := h.call("op", "GET", "/routers/2/config", nil, &raw); c != 422 || !strings.Contains(string(raw), "config_invalid") || !strings.Contains(string(raw), "rs1-lan-ipv6") {
		t.Errorf("unsupported software: %d %s", c, raw)
	}
}

func TestRoutingSettings(t *testing.T) {
	h := routingWorld(t)
	var s map[string]any
	h.must("op", "GET", "/routing/settings", nil, &s)
	if s["maxLen4"] != 24.0 || s["maxLen6"] != 48.0 {
		t.Fatalf("defaults: %v", s)
	}
	s["rtr"] = []any{map[string]any{"host": "RPKI1.example.net", "port": 3323}, map[string]any{"host": "bad host", "port": 0}}
	s["transitAsns"], s["maxLen4"], s["maxPrefixes6"], s["defaultSourceId"] = []int{174, 0}, 33, 0, 9
	var bad failure
	if c := h.call("op", "PUT", "/routing/settings", s, &bad); c != 422 || bad.Error.Fields["rtr.1.host"] != "host" || bad.Error.Fields["rtr.1.port"] != "range" || bad.Error.Fields["rtr.0.host"] != "" ||
		bad.Error.Fields["transitAsns"] != "asn" || bad.Error.Fields["maxLen4"] != "range" || bad.Error.Fields["maxPrefixes6"] != "range" || bad.Error.Fields["defaultSourceId"] != "missing" {
		t.Errorf("validation: %d %+v", c, bad.Error.Fields)
	}
	h.exec(`INSERT INTO irr_sources (id,host,sources) VALUES (9,'whois.example.net','RIPE')`)
	s["rtr"], s["transitAsns"], s["maxLen4"], s["maxPrefixes6"] = []any{map[string]any{"host": "rpki1.example.net", "port": 3323}}, []int{174, 3356, 174}, 25, 5000
	h.must("op", "PUT", "/routing/settings", s, &s)
	if len(s["transitAsns"].([]any)) != 2 {
		t.Errorf("duplicate ASN kept: %v", s["transitAsns"])
	}
	// The generator reads what was stored.
	h.createSet()
	h.exec(`UPDATE routers SET rpki = 1 WHERE id = 1`)
	conf, err := routerconf.Load(t.Context(), h.DB, h.Box, "rs1-lan-ipv4", time.Now())
	if err != nil || !strings.Contains(conf, "rpki1.example.net") || !strings.Contains(conf, "3356") {
		t.Errorf("settings did not reach the config: %v", err)
	}
	s["rtr"] = []any{}
	if c := h.call("op", "PUT", "/routing/settings", s, &bad); c != 422 || bad.Error.Fields["rtr"] != "rtr_in_use" {
		t.Errorf("removing the last validator in use: %d %+v", c, bad.Error.Fields)
	}
	if c := h.call("op", "DELETE", "/irr-sources/9", nil, nil); c != 409 {
		t.Errorf("deleting the default source: %d", c)
	}
}

// routingBGPQ4 stands in for bgpq4 and prints what the test wrote to its files.
func routingBGPQ4(t *testing.T) (dir string) {
	dir = t.TempDir()
	path := filepath.Join(dir, "bgpq4")
	script := "#!/bin/sh\nf=prefix4\ncase \" $* \" in *\" -6 \"*) f=prefix6;; *\" -3j \"*) f=asn;; esac\nwhile [ -f " + dir + "/wait ]; do sleep 0.05; done\ncat " + dir + "/$f\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEERLOOM_BGPQ4", path)
	routingWrite(t, dir, "prefix4", `{"pl":[{"prefix":"10.0.0.0/8"},{"prefix":"9.0.0.0/8"}]}`)
	routingWrite(t, dir, "prefix6", `{"pl":[{"prefix":"2001:db8::/32"}]}`)
	routingWrite(t, dir, "asn", `{"pl":[64999,64500]}`)
	return dir
}

func routingWrite(t *testing.T, dir, name, body string) {
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (h *routingLab) settled(member int64) routingIRRState {
	h.t.Helper()
	for range 200 {
		var s routingIRRState
		h.must("op", "GET", fmt.Sprintf("/members/%d/irr", member), nil, &s)
		if !s.Running && s.FinishedAt != "" {
			return s
		}
		time.Sleep(25 * time.Millisecond)
	}
	h.t.Fatal("the refresh did not finish")
	return routingIRRState{}
}

type routingIRRState struct {
	Running    bool
	FinishedAt string
	NextAt     string
	Sources    string
	Object4    string
	Commands   []string
	Lists      []routingList
	Report     struct {
		Error string
		Items []struct {
			Kind, Code     string
			Added, Removed int
		}
	}
}

func TestRoutingIRR(t *testing.T) {
	h := routingWorld(t)
	dir := routingBGPQ4(t)
	var bad failure
	if c := h.call("op", "POST", "/irr-sources", map[string]any{"host": "-h evil", "sources": "RIPE;id"}, &bad); c != 422 || bad.Error.Fields["host"] != "host" || bad.Error.Fields["sources"] != "registries" {
		t.Errorf("source validation: %d %+v", c, bad.Error)
	}
	var src routingSource
	h.must("op", "POST", "/irr-sources", map[string]any{"host": "Whois.Example.NET", "sources": "ripe, ripe-nonauth", "notes": ""}, &src)
	if src.Host != "whois.example.net" || src.Sources != "RIPE,RIPE-NONAUTH" {
		t.Errorf("source: %+v", src)
	}
	var probe struct {
		Code    string
		Entries int
		Sample  []string
	}
	h.must("op", "POST", "/irr-sources/test", map[string]any{"host": src.Host, "sources": src.Sources, "object": "AS-EXAMPLE"}, &probe)
	if probe.Code != "ok" || probe.Entries != 2 {
		t.Errorf("test of a source: %+v", probe)
	}
	if c := h.call("op", "POST", "/irr-sources/test", map[string]any{"host": src.Host, "sources": "RIPE", "object": "AS-X; id"}, &bad); c != 422 || bad.Error.Fields["object"] != "as_set" {
		t.Errorf("test with a bad object: %d", c)
	}
	h.exec(`UPDATE members SET irr_source_id = ? WHERE id IN (2,3)`, src.ID)
	if c := h.call("op", "DELETE", "/irr-sources/1", nil, &bad); c != 409 || len(bad.Error.Details) != 3 { // two members, and it is the default
		t.Errorf("deleting a source in use: %d %+v", c, bad)
	}

	if c := h.call("mgr", "POST", "/members/2/irr/refresh", map[string]any{"acceptShrink": true}, nil); c != 403 {
		t.Errorf("a member forced a shrink: %d", c)
	}
	if c := h.call("op", "POST", "/members/4/irr/refresh", map[string]any{}, &bad); c != 409 || bad.Error.Code != "irr_not_used" {
		t.Errorf("member without a session: %d %+v", c, bad)
	}
	routingWrite(t, dir, "wait", "")
	if c := h.call("view", "POST", "/members/2/irr/refresh", map[string]any{}, nil); c != 202 {
		t.Fatalf("refresh by a member: %d", c)
	}
	if c := h.call("op", "POST", "/members/2/irr/refresh", map[string]any{}, &bad); c != 409 || bad.Error.Code != "irr_busy" {
		t.Errorf("second refresh: %d %+v", c, bad)
	}
	var st routingIRRState
	if h.must("view", "GET", "/members/2/irr", nil, &st); !st.Running || st.Commands != nil || st.Sources != "RIPE,RIPE-NONAUTH" || st.Object4 != "AS64500" {
		t.Errorf("while running, seen by the member: %+v", st)
	}
	os.Remove(filepath.Join(dir, "wait"))
	st = h.settled(2)
	if len(st.Lists) != 4 || st.Lists[0].Entries != 2 || st.Lists[0].Code != "" || st.NextAt == "" || len(st.Commands) == 0 || st.Report.Error != "" {
		t.Errorf("after the refresh: %+v", st)
	}
	var wait struct {
		Error struct {
			Code    string
			Details map[string]string
		}
	}
	if c := h.call("mgr", "POST", "/members/2/irr/refresh", map[string]any{}, &wait); c != 429 || wait.Error.Details["until"] == "" {
		t.Errorf("a member may not refresh again at once: %d %+v", c, wait)
	}
	var list Page[struct{ Value string }]
	if h.must("view", "GET", "/members/2/irr/entries?kind=prefix&family=4", nil, &list); list.Total != 2 || list.Items[0].Value != "9.0.0.0/8" {
		t.Errorf("entries should be sorted by value: %+v", list)
	}
	if h.must("view", "GET", "/members/2/irr/entries?kind=asn&family=6&q=AS64999", nil, &list); list.Total != 1 {
		t.Errorf("search: %+v", list)
	}
	if c := h.call("view", "GET", "/members/2/irr/entries?kind=users&family=4", nil, nil); c != 404 {
		t.Errorf("unknown list: %d", c)
	}

	// An empty answer must not empty the filters, and shows up in the summary.
	routingWrite(t, dir, "prefix4", `{"pl":[]}`)
	h.must("op", "POST", "/members/2/irr/refresh", map[string]any{"acceptShrink": true}, nil)
	if st = h.settled(2); st.Lists[0].Entries != 2 || st.Lists[0].Code != "empty" {
		t.Errorf("after an empty answer: %+v", st.Lists[0])
	}
	var sum struct {
		Items     []routingIRRRow
		Total     int
		Attention []int64
		Tool      map[string]string
	}
	h.must("op", "GET", "/irr/summary", nil, &sum)
	if sum.Total != 2 || !slices.Equal(sum.Attention, []int64{2, 3}) || sum.Tool["path"] == "" || len(sum.Items[0].Lists) != 4 {
		t.Errorf("summary: %+v", sum)
	}
	routingWrite(t, dir, "prefix4", `{"pl":[{"prefix":"9.0.0.0/8"}]}`)
	h.must("op", "POST", "/irr/refresh", map[string]any{"memberIds": []int{2, 3}}, nil)
	for i := 0; h.scalar(`SELECT count(*) FROM irr_prefixes WHERE member_id = 3`) != "1" && i < 200; i++ {
		time.Sleep(25 * time.Millisecond)
	}
	h.settled(3)
	if h.must("op", "GET", "/irr/summary?show=attention", nil, &sum); sum.Total != 0 {
		t.Errorf("after refreshing everybody: %+v", sum.Items)
	}
	t.Setenv("PEERLOOM_BGPQ4", "/nonexistent/bgpq4")
	if sum.Tool = nil; true {
		h.must("op", "GET", "/irr/summary", nil, &sum)
	}
	if sum.Tool["error"] == "" {
		t.Error("a missing tool should be reported")
	}
	if n := h.scalar(`SELECT count(*) FROM audit_log WHERE entity = 'irr'`); n != "2" {
		t.Errorf("%s audit entries for refreshes by operators", n)
	}
}

type routingBookView struct {
	routingRuleBook
}

func TestRoutingRules(t *testing.T) {
	h := routingWorld(t)
	h.createSet()
	const base = "/members/2/route-server-rules"
	var bad failure
	for name, x := range map[string]struct {
		body  map[string]any
		field string
		code  string
	}{
		"no action":          {map[string]any{"enabled": true}, "advertise", "no_action"},
		"no family":          {map[string]any{"advertise": "deny", "advertisePrefix": "10.0.0.0/8"}, "advertisePrefix", "needs_family"},
		"wrong family":       {map[string]any{"family": 6, "advertise": "deny", "advertisePrefix": "10.0.0.0/8"}, "advertisePrefix", "family"},
		"host bits":          {map[string]any{"family": 4, "receive": "deny", "receivePrefix": "10.0.0.1/8"}, "receivePrefix", "host_bits"},
		"too long":           {map[string]any{"family": 4, "receive": "deny", "receivePrefix": "10.0.0.0/25"}, "receivePrefix", "too_specific"},
		"default route":      {map[string]any{"family": 4, "receive": "deny", "receivePrefix": "0.0.0.0/0"}, "receivePrefix", "prefix"},
		"config text":        {map[string]any{"family": 4, "receive": "deny", "receivePrefix": "10.0.0.0/8 then accept;"}, "receivePrefix", "prefix"},
		"unused prefix":      {map[string]any{"family": 4, "receive": "deny", "advertisePrefix": "10.0.0.0/8"}, "advertisePrefix", "needs_action"},
		"itself":             {map[string]any{"peerId": 2, "advertise": "deny"}, "peerId", "self"},
		"peer without ASN":   {map[string]any{"peerId": 5, "advertise": "deny"}, "peerId", "no_asn"},
		"unknown peer":       {map[string]any{"peerId": 99, "advertise": "deny"}, "peerId", "missing"},
		"VLAN of others":     {map[string]any{"vlanId": 2, "advertise": "deny"}, "vlanId", "missing"},
		"unknown action":     {map[string]any{"advertise": "prepend4"}, "advertise", "choice"},
		"unknown family":     {map[string]any{"family": 5, "advertise": "deny"}, "family", "choice"},
		"mapped IPv4 prefix": {map[string]any{"family": 6, "advertise": "deny", "advertisePrefix": "::ffff:10.0.0.0/104"}, "advertisePrefix", "prefix"},
	} {
		if c := h.call("mgr", "POST", base, x.body, &bad); c != 422 || bad.Error.Fields[x.field] != x.code {
			t.Errorf("%s: %d %+v, want %s=%s", name, c, bad.Error.Fields, x.field, x.code)
		}
	}
	var b routingBookView
	add := func(m map[string]any) {
		t.Helper()
		m["enabled"] = true
		h.must("mgr", "POST", base, m, &b)
	}
	add(map[string]any{"advertise": "prepend1"})
	add(map[string]any{"peerId": 3, "advertise": "deny"})
	if len(b.Draft) != 2 || !b.Changed || len(b.Live) != 0 || len(b.Added) != 2 || len(b.Warnings) != 1 || b.Warnings[0].Code != "never_reached" || b.Warnings[0].RuleID != b.Draft[1].ID {
		t.Fatalf("draft: %+v", b)
	}
	first := b.Revision
	h.must("mgr", "PUT", base+"/order", map[string]any{"ids": []int64{b.Draft[1].ID, b.Draft[0].ID}}, &b)
	if b.Draft[0].PeerName != "Other" || len(b.Warnings) != 0 || len(b.Effect) != 2 || b.Effect[1].PeerASN != 64501 || b.Effect[1].After != "deny" || !b.Effect[1].All || b.Effect[0].After != "prepend1" {
		t.Errorf("after reordering: %+v %+v", b.Warnings, b.Effect)
	}
	if c := h.call("mgr", "PUT", base+"/order", map[string]any{"ids": []int64{b.Draft[1].ID}}, &bad); c != 409 || bad.Error.Code != "rules_changed" {
		t.Errorf("an incomplete order: %d", c)
	}
	// Nothing reaches the routers before publishing, and only what was reviewed does.
	if h.scalar(`SELECT count(*) FROM rs_rules WHERE stage = 'live'`) != "0" {
		t.Fatal("the draft went live by itself")
	}
	if c := h.call("mgr", "POST", base+"/publish", map[string]any{"revision": first}, &bad); c != 409 || bad.Error.Code != "rules_changed" {
		t.Errorf("publishing something not reviewed: %d", c)
	}
	h.must("mgr", "POST", base+"/publish", map[string]any{"revision": b.Revision}, &b)
	if b.Changed || len(b.Live) != 2 || len(b.Effect) != 0 || b.Live[0].PeerASN == nil || len(b.Servers) != 4 {
		t.Errorf("after publishing: %+v", b)
	}
	conf, err := routerconf.Load(t.Context(), h.DB, h.Box, "rs1-lan-ipv4", time.Now())
	if err != nil || strings.Index(conf, "to_as = 64501") > strings.Index(conf, "if true then") || !strings.Contains(conf, "to_as = 64501") {
		t.Errorf("published rules in the config: %v", err)
	}
	// Edit, insert above, delete, revert.
	h.must("mgr", "PUT", fmt.Sprintf("%s/%d", base, b.Draft[0].ID), map[string]any{"peerId": 3, "advertise": "deny", "receive": "deny", "enabled": false}, &b)
	h.must("mgr", "POST", base, map[string]any{"family": 4, "receive": "deny", "receivePrefix": "10.0.0.0/8", "enabled": true, "before": b.Draft[0].ID}, &b)
	if len(b.Draft) != 3 || b.Draft[0].ReceivePrefix == nil || len(b.Added) != 2 || len(b.Removed) != 1 {
		t.Errorf("after inserting: %+v", b)
	}
	h.must("mgr", "DELETE", fmt.Sprintf("%s/%d", base, b.Draft[2].ID), nil, &b)
	if c := h.call("op", "DELETE", fmt.Sprintf("/members/3/route-server-rules/%d", b.Draft[0].ID), nil, nil); c != 404 {
		t.Errorf("a rule was deleted through another member: %d", c)
	}
	if c := h.call("mgr", "DELETE", fmt.Sprintf("%s/%d", base, b.Live[0].ID), nil, nil); c != 404 {
		t.Errorf("a live rule was deleted directly: %d", c)
	}
	h.must("mgr", "POST", base+"/revert", map[string]any{"revision": b.Revision}, &b)
	if b.Changed || len(b.Draft) != 2 || b.Draft[0].Receive != nil {
		t.Errorf("after reverting: %+v", b.Draft)
	}
	add(map[string]any{"receive": "deny"})
	if len(b.Warnings) != 1 || b.Warnings[0].Code != "blocks_all" || b.Warnings[0].Direction != "receive" {
		t.Errorf("refusing everything deserves a warning: %+v", b.Warnings)
	}
	h.must("view", "GET", base, nil, &b)
	if b.CanEdit {
		t.Error("a viewer cannot edit")
	}
	var options struct {
		Peers []routingPeer
		VLANs []struct{ Name string }
	}
	h.must("mgr", "GET", base+"/options", nil, &options)
	if len(options.Peers) != 1 || options.Peers[0].ASN != 64501 || len(options.VLANs) != 1 {
		t.Errorf("options: %+v", options)
	}
	var page Page[struct{ Changed bool }]
	if h.must("op", "GET", "/route-server-members?rules=1", nil, &page); page.Total != 1 || !page.Items[0].Changed {
		t.Errorf("members with rules: %+v", page)
	}
	if h.must("op", "GET", "/route-server-members?sort=-live", nil, &page); page.Total != 2 || page.Items[1].Changed {
		t.Errorf("members at the route servers: %+v", page)
	}
	// Without a route-server session only an operator can prepare rules.
	h.exec(`UPDATE port_vlans SET rs_client = 0 WHERE id = 1`)
	if c := h.call("mgr", "POST", base, map[string]any{"advertise": "deny"}, &bad); c != 409 || bad.Error.Code != "no_route_server" {
		t.Errorf("no session: %d %+v", c, bad)
	}
	h.must("op", "POST", base, map[string]any{"vlanId": 2, "advertise": "deny"}, nil)
	h.exec(`DELETE FROM rs_rules WHERE stage = 'draft'`)
	for i := range routingMaxRules {
		h.exec(`INSERT INTO rs_rules (member_id,stage,position,advertise) VALUES (2,'draft',?,'deny')`, i+1)
	}
	if c := h.call("op", "POST", base, map[string]any{"advertise": "deny"}, &bad); c != 409 || bad.Error.Code != "too_many_rules" {
		t.Errorf("full list: %d", c)
	}
}

// The effect shown before publishing must match what the generated config
// does, so compare both for many random rule lists.
func TestRoutingEffectMatchesConfig(t *testing.T) {
	h := routingWorld(t)
	h.createSet()
	ctx := context.Background()
	rnd := rand.New(rand.NewPCG(1, 2))
	pick := func(s ...any) any { return s[rnd.IntN(len(s))] }
	line := regexp.MustCompile(`(?m)^ +if (.*) then \{ (.*) \}$`)
	// read turns generated lines back into (peer, prefix, action).
	read := func(text, peer string) func(asn int64, prefix string) string {
		found := line.FindAllStringSubmatch(text, -1)
		return func(asn int64, prefix string) string {
			for _, m := range found {
				fits := true
				for _, c := range strings.Split(m[1], " && ") {
					switch {
					case c == "true":
					case strings.HasPrefix(c, peer+" = "):
						fits = fits && c == fmt.Sprintf("%s = %d", peer, asn)
					case strings.HasPrefix(c, "net = "):
						fits = fits && c == "net = "+prefix
					default:
						t.Fatalf("unexpected condition %q", c)
					}
				}
				if !fits {
					continue
				}
				if strings.Contains(m[2], "false") || strings.Contains(m[2], "reject") {
					return "deny"
				}
				if n := strings.Count(m[2], "prepend"); n > 0 {
					return fmt.Sprintf("prepend%d", n)
				}
				return routingAsIs
			}
			return routingAsIs
		}
	}
	between := func(s, from, to string) string {
		_, s, ok := strings.Cut(s, from)
		if !ok {
			return ""
		}
		s, _, _ = strings.Cut(s, to)
		return s
	}
	checked := 0
	for range 40 {
		h.exec(`DELETE FROM rs_rules`)
		for i := range 1 + rnd.IntN(6) {
			family := pick(nil, 4, 6)
			prefix := func() any {
				switch family {
				case 4:
					return pick(nil, "10.0.0.0/8", "10.1.0.0/16")
				case 6:
					return pick(nil, "2001:db8:a::/48")
				}
				return nil
			}
			actions := []any{"as_is", "deny", "prepend1", "prepend3"}
			h.exec(`INSERT INTO rs_rules (member_id,stage,position,peer_id,vlan_id,family,advertise_prefix,receive_prefix,advertise,receive,enabled) VALUES (2,'live',?,?,?,?,?,?,?,?,?)`,
				i+1, pick(nil, 3, 4, 5), pick(nil, nil, 1, 2), family, prefix(), prefix(), pick(actions...), pick(append(actions, nil)...), pick(1, 1, 1, 0))
		}
		rules, err := routingLoadRules(ctx, h.DB, 2, "live")
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range []routingContext{{1, "LAN", 4}, {1, "LAN", 6}} {
			conf, err := routerconf.Load(ctx, h.DB, h.Box, fmt.Sprintf("rs1-lan-ipv%d", at.Family), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			allows := between(conf, "function member_allows(", "\n}\n")
			sides := map[string]func(int64, string) string{
				routingAdvertise: read(between(allows, "bgp_path.first = 64500 then {", "\n  }"), "to_as"),
				routingReceive:   read(between(conf, "filter out_0001_as64500 {", "\n}"), "bgp_path.first"),
			}
			for direction, generated := range sides {
				for _, asn := range []int64{0, 64501, 64502} {
					for _, prefix := range []string{"", "10.0.0.0/8", "10.1.0.0/16", "2001:db8:a::/48"} {
						if got, want := routingDecide(rules, direction, at, asn, prefix), generated(asn, prefix); got != want {
							t.Fatalf("%s AS%d %q on IPv%d: page says %s, config says %s\n%s", direction, asn, prefix, at.Family, got, want, routingRuleKeys(rules))
						}
						checked++
					}
				}
			}
		}
	}
	if checked < 1000 {
		t.Errorf("only %d cases checked", checked)
	}
}

func TestRoutingEffect(t *testing.T) {
	deny, asIs, p1, p2, pre := "deny", "as_is", "prepend1", "prepend2", "10.0.0.0/8"
	v4, peer, asn, lan := 4, int64(3), int64(64501), int64(1)
	where := []routingContext{{1, "LAN", 4}, {1, "LAN", 6}, {2, "LAN 2", 4}}
	all := func(action *string) routingRule { return routingRule{Advertise: action, Enabled: true} }
	one := func(action *string) routingRule {
		return routingRule{PeerID: &peer, PeerASN: &asn, PeerName: "Other", Advertise: action, Enabled: true}
	}
	say := func(live, draft []routingRule) (out []string) {
		for _, c := range routingEffect(live, draft, where) {
			out = append(out, fmt.Sprintf("%s %d %s %s>%s %d", c.Direction, c.PeerASN, c.Prefix, c.Before, c.After, len(c.Where)))
		}
		return out
	}
	onlyLan := all(&deny)
	onlyLan.VLANID = &lan
	named := one(&deny)
	named.Family, named.AdvertisePrefix = &v4, &pre
	off := all(&deny)
	off.Enabled = false
	for name, x := range map[string]struct {
		live, draft []routingRule
		want        []string
	}{
		"nothing":            {nil, nil, nil},
		"switched off":       {nil, []routingRule{off}, nil},
		"same outcome":       {nil, []routingRule{all(&asIs)}, nil},
		"harmless reorder":   {[]routingRule{one(&deny), named}, []routingRule{named, one(&deny)}, nil},
		"everybody":          {nil, []routingRule{all(&p1)}, []string{"advertise 0  as_is>prepend1 3"}},
		"with an exception":  {[]routingRule{one(&deny)}, []routingRule{one(&deny), all(&p1)}, []string{"advertise 0  as_is>prepend1 3", "advertise 64501  deny>deny 3"}},
		"one peer":           {nil, []routingRule{one(&p2)}, []string{"advertise 64501  as_is>prepend2 3"}},
		"one prefix":         {nil, []routingRule{named}, []string{"advertise 64501 10.0.0.0/8 as_is>deny 2"}},
		"one VLAN":           {nil, []routingRule{onlyLan}, []string{"advertise 0  as_is>deny 2"}},
		"meaningful reorder": {[]routingRule{one(&deny), all(&p1)}, []routingRule{all(&p1), one(&deny)}, []string{"advertise 64501  deny>prepend1 3"}},
	} {
		if got := say(x.live, x.draft); !slices.Equal(got, x.want) {
			t.Errorf("%s: %q, want %q", name, got, x.want)
		}
	}
}

// routingBirdseye stands in for the looking glass of every router.
func routingBirdseye(t *testing.T) (url string, answers map[string]string, seen func() string) {
	var mu sync.Mutex
	var log []string
	answers = map[string]string{
		"/api/status":               `{"api":{"version":"1.2"},"status":{"version":"2.17.1","router_id":"192.0.2.1"}}`,
		"/api/protocols/bgp":        `{"api":{"max_routes":1000},"protocols":{"pb_0001_as64500":{"table":"t_0001_as64500","state":"up","bgp_state":"Established","neighbor_as":64500,"neighbor_address":"192.0.2.11"},"pb_0002_as64501":{"state":"start","bgp_state":"Active","neighbor_as":64501}}}`,
		"/api/symbols":              `{"symbols":{"routing table":["master4","t_0001_as64500"]}}`,
		"/api/routes/table/master4": `{"routes":[{"network":"198.51.100.0/24"}]}`,
		"/api/route/198.51.100.7%2F32/table/master4":               `{"routes":[{"network":"198.51.100.0/24"}]}`,
		"/api/routes/lc-zwild/protocol/pb_0001_as64500/64999/1101": `{"routes":[{"network":"198.51.100.0/24","bgp":{"as_path":[64500],"large_communities":[[64999,1101,9],[64999,1101,13],[64999,1000,1],[1,1101,3]]}},{"network":"9.0.0.0/24","bgp":{"as_path":[64500],"large_communities":[[64999,1101,7]]}}]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		log = append(log, r.URL.EscapedPath()+"?"+r.URL.RawQuery)
		mu.Unlock()
		b, ok := answers[r.URL.EscapedPath()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(b))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/api", answers, func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(log, "\n") }
}

func TestRoutingLookingGlass(t *testing.T) {
	h := routingWorld(t)
	h.createSet()
	url, _, seen := routingBirdseye(t)
	down := httptest.NewServer(nil)
	down.Close()
	h.exec(`UPDATE routers SET looking_glass_url = ?, looking_glass_access = CASE id WHEN 1 THEN 'public' WHEN 2 THEN 'viewer' WHEN 3 THEN 'manager' ELSE 'operator' END`, url)
	h.exec(`INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,looking_glass_url,looking_glass_access,quarantine) VALUES
		(10,'quarantine',1,4,'server','Q','Q','192.0.2.20','192.0.2.20',64999,'bird2',?,'public',1),(11,'down',1,4,'collector','D','D','192.0.2.21','192.0.2.21',64999,'bird2',?,'public',0),(12,'none',1,4,'collector','N','N','192.0.2.22','192.0.2.22',64999,'bird2',NULL,'public',0)`, url, down.URL)
	for user, want := range map[string]string{"": "rs1-lan-ipv4 down", "view": "rs1-lan-ipv4 rs1-lan-ipv6 down", "mgr": "rs1-lan-ipv4 rs2-lan-ipv4 rs1-lan-ipv6 down", "op": "rs1-lan-ipv4 rs2-lan-ipv4 rs1-lan-ipv6 rs2-lan-ipv6 quarantine down"} {
		var p Page[map[string]any]
		h.must(user, "GET", "/looking-glass", nil, &p)
		var got []string
		for _, x := range p.Items {
			got = append(got, x["handle"].(string))
			if strings.Contains(fmt.Sprint(x), url) {
				t.Errorf("%q can see the address of the looking glass", user)
			}
		}
		slices.Sort(got)
		w := strings.Fields(want)
		if slices.Sort(w); !slices.Equal(got, w) {
			t.Errorf("list as %q: %v", user, got)
		}
	}
	// The parts below a router have the same access rule as the router.
	for _, part := range []string{"", "/tables", "/routes", "/routes?prefix=198.51.100.7"} {
		for path, want := range map[string]map[string]int{
			"rs1-lan-ipv4": {"": 200, "view": 200, "op": 200}, "rs2-lan-ipv4": {"": 401, "view": 403, "mgr": 200, "op": 200},
			"quarantine": {"": 404, "view": 404, "op": 200}, "none": {"": 404, "op": 404}, "missing": {"": 404, "op": 404}, "down": {"": 502, "op": 502},
		} {
			for user, code := range want {
				if got := h.call(user, "GET", "/looking-glass/"+path+part, nil, nil); got != code {
					t.Errorf("%s%s as %q: %d, want %d", path, part, user, got, code)
				}
			}
		}
	}
	h.exec(`UPDATE port_links SET state = 'quarantine' WHERE port_id = 1`)
	if c := h.call("view", "GET", "/looking-glass/quarantine", nil, nil); c != 200 {
		t.Errorf("a member under test may see the quarantine router: %d", c)
	}
	var one struct {
		Router   map[string]any
		Sessions []birdseye.Session
	}
	if h.must("", "GET", "/looking-glass/rs1-lan-ipv4", nil, &one); len(one.Sessions) != 2 || one.Router["master"] != "master4" {
		t.Errorf("sessions: %+v", one)
	}
	var bad failure
	for q, field := range map[string]string{"scope=secrets": "scope", "scope=table&name=a/../b": "name", "prefix=2001:db8::1": "prefix", "prefix=x": "prefix", "scope=protocol": "name"} {
		if c := h.call("", "GET", "/looking-glass/rs1-lan-ipv4/routes?"+q, nil, &bad); c != 422 || bad.Error.Fields[field] == "" {
			t.Errorf("%s: %d %+v", q, c, bad.Error)
		}
	}
	if c := h.call("", "GET", "/looking-glass/rs1-lan-ipv4/routes?scope=table&name=t_9", nil, nil); c != 404 {
		t.Errorf("unknown table: %d", c)
	}
	// Management addresses are for operators.
	for user, want := range map[string]bool{"": false, "view": false, "op": true} {
		var raw json.RawMessage
		h.call(user, "GET", "/looking-glass/down", nil, &raw)
		if got := strings.Contains(string(raw), "detail"); got != want {
			t.Errorf("detail for %q: %s", user, raw)
		}
	}
	// Visitors cannot get past the cache.
	h.call("", "GET", "/looking-glass/rs1-lan-ipv4?fresh=1", nil, nil)
	if strings.Contains(seen(), "use_cache") {
		t.Error("a visitor bypassed the cache")
	}
	h.call("view", "GET", "/looking-glass/rs1-lan-ipv4?fresh=1", nil, nil)
	if !strings.Contains(seen(), "use_cache=0") {
		t.Error("a member asked for a fresh answer and got a cached one")
	}
	var live struct {
		Items []struct {
			ID           int64
			Error        string
			Sessions, Up int
		}
	}
	h.must("op", "GET", "/routers/live", nil, &live)
	if len(live.Items) != 6 || live.Items[0].Sessions != 2 || live.Items[0].Up != 1 || live.Items[5].Error != "unreachable" {
		t.Errorf("live: %+v", live)
	}
}

func TestRoutingFiltered(t *testing.T) {
	h := routingWorld(t)
	h.createSet()
	url, answers, _ := routingBirdseye(t)
	down := httptest.NewServer(nil)
	down.Close()
	h.exec(`UPDATE routers SET looking_glass_url = CASE id WHEN 1 THEN ?1 WHEN 3 THEN ?2 ELSE NULL END`, url, down.URL)
	var out struct {
		Uses   bool `json:"usesRouteServers"`
		Asked  []routingAsked
		Routes []routingFilteredRoute
	}
	h.must("view", "GET", "/members/2/filtered-routes", nil, &out)
	codes := map[string]string{}
	for _, a := range out.Asked {
		codes[a.Router] = a.Code
	}
	if !out.Uses || len(out.Asked) != 4 || codes["Route server 1 IPv4"] != "" || codes["Route server 2 IPv4"] != "unreachable" || codes["Route server 1 IPv6"] != "no_looking_glass" {
		t.Errorf("asked: %+v", out.Asked)
	}
	if len(out.Routes) != 2 || out.Routes[0].Prefix != "9.0.0.0/24" || !slices.Equal(out.Routes[1].Reasons, []int64{9, 13}) || out.Routes[1].Seen[0].Address != "192.0.2.11" {
		t.Errorf("routes: %+v", out.Routes)
	}
	// Both servers saw the route: one line, two places.
	h.exec(`UPDATE routers SET looking_glass_url = ? WHERE id = 3`, strings.TrimSuffix(url, "/api")+"/second/api")
	answers["/second/api/routes/lc-zwild/protocol/pb_0001_as64500/64999/1101"] = `{"routes":[{"network":"198.51.100.0/24","bgp":{"large_communities":[[64999,1101,3],[64999,1001,1002]]}}]}`
	h.must("mgr", "GET", "/members/2/filtered-routes", nil, &out)
	if len(out.Routes) != 2 || len(out.Routes[1].Seen) != 2 || !slices.Equal(out.Routes[1].Reasons, []int64{3, 9, 13}) || !slices.Equal(out.Routes[1].Notes, []int64{1002}) || !slices.Equal(out.Routes[1].Seen[1].Reasons, []int64{3}) {
		t.Errorf("two routers: %+v", out.Routes)
	}
	// The page of the port leaves out what is only planned, and so does this. A
	// router with a configuration of its own is one that does not say what it
	// keeps back, not one that cannot be asked.
	h.exec(`UPDATE routers SET updated_at = '2026-12-01T10:00:00.000Z' WHERE id IN (1, 2)`)
	h.exec(`UPDATE routers SET software = 'frr', looking_glass_url = ? WHERE id = 2`, url)
	h.must("mgr", "GET", "/members/2/filtered-routes", nil, &out)
	if len(out.Asked) != 2 || out.Asked[0].Router != "Route server 1 IPv4" || out.Asked[0].Code != "" || out.Asked[1].Router != "Route server 1 IPv6" || out.Asked[1].Code != "not_managed" {
		t.Errorf("only those that run: %+v", out.Asked)
	}
	h.must("op", "GET", "/members/4/filtered-routes", nil, &out)
	if out.Uses || len(out.Asked) != 0 {
		t.Errorf("member without a session: %+v", out)
	}
	// The protocol names asked for must be those in the generated config.
	conf, err := routerconf.Load(t.Context(), h.DB, h.Box, "rs1-lan-ipv4", time.Now())
	if err != nil || !strings.Contains(conf, "protocol bgp "+routingProtocol("server", 4, 1, 64500)+" {") {
		t.Errorf("session names have changed: %v", err)
	}
}

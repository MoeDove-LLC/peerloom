package api

import (
	"slices"
	"strings"
	"testing"
)

// A function that is closed is refused by the server and missing from the
// menu, which asks /functions. Operators keep it.
func TestFunctionsClosed(t *testing.T) {
	h := peeringWorldLab(t)
	h.sampled(300) // or traffic between members is missing, see flows_test.go
	h.exec(`INSERT INTO rs_rules (member_id, stage, position, advertise) VALUES (3,'live',1,'deny');
		INSERT INTO settings (key,value) VALUES ('ports','{}') ON CONFLICT DO NOTHING`)
	closed := func(user string) string {
		var out struct{ Closed []string }
		if c := h.call(user, "GET", "/functions", nil, &out); c != 200 {
			t.Fatalf("functions as %q: %d", user, c)
		}
		slices.Sort(out.Closed)
		return strings.Join(out.Closed, " ")
	}
	set := func(key, value string) {
		h.exec(`INSERT OR REPLACE INTO settings (key,value) VALUES (?,?)`, key, value)
	}
	ask := func(what string, want map[string]int, method, path string, body any) {
		t.Helper()
		for user, code := range want {
			if got := h.call(user, method, path, body, nil); got != code {
				t.Errorf("%s: %s %s as %q: %d want %d", what, method, path, user, got, code)
			}
		}
	}
	for _, user := range []string{"", "view", "mgr", "op"} {
		// Logos are off at first, as in the older system, and so are the paths of
		// RIPE Atlas. The map shows core links, which are for operators at first.
		if got := closed(user); user == "op" && got != "" || user != "op" && strings.TrimSuffix(got, " traffic") != "atlas logos map" {
			t.Errorf("a new exchange closes %q to %q", got, user)
		}
	}
	set("members", `{"logos":true}`)
	set("atlas", `{"membersSee":true}`)
	rule := map[string]any{"advertise": "deny", "enabled": true}
	set("traffic", `{"core":"viewer"}`) // opens the map, see TestNetworkMapReaders

	// Nobody but operators sets rules. The page goes with them, except where
	// the exchange has set rules for the member.
	set("routing", `{"memberRules":"nobody"}`)
	ask("rules closed", map[string]int{"view": 403, "mgr": 403, "op": 200}, "GET", "/members/2/route-server-rules", nil)
	ask("rules closed", map[string]int{"view": 403, "mgr": 403, "op": 200}, "POST", "/members/2/route-server-rules", rule)
	if got := closed("mgr"); got != "editRules rules" {
		t.Errorf("closed to a manager: %s", got)
	}
	h.exec(`UPDATE rs_rules SET stage = 'live' WHERE member_id = 2`)
	ask("rules by the exchange", map[string]int{"view": 200, "mgr": 200}, "GET", "/members/2/route-server-rules", nil)
	ask("rules by the exchange", map[string]int{"view": 403, "mgr": 403}, "POST", "/members/2/route-server-rules", rule)
	var book routingRuleBook
	if h.call("mgr", "GET", "/members/2/route-server-rules", nil, &book); book.CanEdit || !book.ByStaff {
		t.Errorf("the page offers a manager to change rules: %+v", book)
	}
	if h.call("op", "GET", "/members/2/route-server-rules", nil, &book); !book.CanEdit || book.ByStaff {
		t.Errorf("the page does not let an operator change rules: %+v", book)
	}
	// What the exchange prepares is its own business until it is in force.
	h.exec(`INSERT INTO rs_rules (member_id,stage,position,receive,enabled) VALUES (2,'draft',1,'deny',1)`)
	if h.call("op", "GET", "/members/2/route-server-rules", nil, &book); !book.Changed || len(book.Draft) != 1 || len(book.Effect) == 0 {
		t.Errorf("an operator should see the draft: %+v", book)
	}
	for _, user := range []string{"mgr", "view"} {
		if h.call(user, "GET", "/members/2/route-server-rules", nil, &book); book.Changed || len(book.Live) == 0 || len(book.Draft) != len(book.Live) || len(book.Added)+len(book.Removed)+len(book.Effect) != 0 {
			t.Errorf("%s reads the draft of the exchange: %+v", user, book)
		}
	}

	set("routing", `{"filteredRoutes":false,"lookingGlass":false}`)
	ask("filtered routes", map[string]int{"mgr": 403, "op": 200}, "GET", "/members/2/filtered-routes", nil)
	ask("looking glass", map[string]int{"": 403, "mgr": 403, "op": 200}, "GET", "/looking-glass", nil)
	if got := closed(""); got != "filteredRoutes lookingGlass" {
		t.Errorf("closed to a visitor: %s", got)
	}

	set("peering", `{"manager":false,"matrixAccess":"manager"}`)
	ask("peering manager", map[string]int{"view": 403, "mgr": 403, "op": 200}, "GET", "/members/2/peering", nil)
	ask("peering manager", map[string]int{"mgr": 403}, "GET", "/members/2/peering/partners/3", nil)
	ask("matrix", map[string]int{"": 401, "view": 403, "mgr": 200, "op": 200}, "GET", "/public/peering-matrix", nil)
	if m, v, public := closed("mgr"), closed("view"), closed(""); strings.Contains(m, "peeringMatrix") || !strings.Contains(v, "peeringMatrix") || strings.Contains(public, "peeringMatrix") {
		t.Errorf("the matrix is closed to a manager %q, a viewer %q, a visitor %q", m, v, public)
	}

	h.exec(`INSERT INTO documents (id,name,min_role,updated_at) VALUES (1,'Rules of the house','public','2026-01-01T00:00:00Z'); INSERT INTO document_versions (document_id,number,storage_key,size,sha256,uploaded_at) VALUES (1,1,'k',3,'x','2026-01-01T00:00:00Z')`)
	found := func() (n int) {
		var home struct{ Documents []Document }
		h.call("mgr", "GET", "/home/member", nil, &home)
		var hits struct{ Groups []searchGroup }
		h.call("mgr", "GET", "/search?q=house", nil, &hits)
		return len(home.Documents)*10 + len(hits.Groups)
	}
	if n := found(); n != 11 {
		t.Errorf("home page and search find the document %d", n)
	}
	set("documents", `{"open":false}`)
	ask("documents", map[string]int{"": 403, "mgr": 403, "op": 200}, "GET", "/documents", nil)
	ask("documents", map[string]int{"": 403, "mgr": 403}, "GET", "/documents/1/download", nil)
	if n := found(); n != 0 {
		t.Errorf("home page and search still find the document: %d", n)
	}
	if got := closed("op"); got != "" {
		t.Errorf("closed to an operator: %s", got)
	}
	// Operators are told what members do not have, and nobody else is.
	for user, want := range map[string]string{"op": "documents filteredRoutes lookingGlass peeringManager", "mgr": "", "": ""} {
		var out struct{ ClosedToMembers []string }
		h.call(user, "GET", "/functions", nil, &out)
		if slices.Sort(out.ClosedToMembers); strings.Join(out.ClosedToMembers, " ") != want {
			t.Errorf("closed to members, as %q: %v", user, out.ClosedToMembers)
		}
	}
}

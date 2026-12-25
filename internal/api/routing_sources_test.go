package api

import (
	"slices"
	"testing"
)

// The first source works at once: it becomes the default, and the home page
// ticks its step off.
func TestFirstSourceIsTheDefault(t *testing.T) {
	h := routingWorld(t)
	set := func() (s routingSettings) { h.must("op", "GET", "/routing/settings", nil, &s); return s }
	step := func() bool {
		t.Helper()
		var done bool
		if err := h.DB.QueryRow(`SELECT ` + setupIRR).Scan(&done); err != nil {
			t.Fatal(err)
		}
		return done
	}
	if step() {
		t.Error("done without a source")
	}
	var out struct {
		ID    int64
		First bool
	}
	h.must("op", "POST", "/irr-sources", map[string]any{"host": "whois.radb.net", "sources": "RADB"}, &out)
	if !out.First || set().DefaultSourceID != out.ID || !step() {
		t.Errorf("first source: %+v, default %d", out, set().DefaultSourceID)
	}
	first := out.ID
	h.must("op", "POST", "/irr-sources", map[string]any{"host": "whois.radb.net", "sources": "RIPE"}, &out)
	if out.First || set().DefaultSourceID != first {
		t.Errorf("second source: %+v, default %d", out, set().DefaultSourceID)
	}
	var list struct {
		Total     int
		DefaultID int64
	}
	if h.must("op", "GET", "/irr-sources", nil, &list); list.Total != 2 || list.DefaultID != first {
		t.Errorf("list: %+v", list)
	}
	// Somebody who wants no default is not overruled by the next source.
	s := set()
	s.DefaultSourceID = 0
	h.must("op", "PUT", "/routing/settings", s, nil)
	if h.must("op", "POST", "/irr-sources", map[string]any{"host": "whois.radb.net", "sources": "ARIN"}, &out); out.First || step() {
		t.Error("the third source became the default")
	}
	// Members that all chose for themselves need no default.
	if h.exec(`UPDATE members SET irr_source_id = 1 WHERE id IN (2,3)`); !step() {
		t.Error("every member has a source")
	}
	if got := h.scalar(`SELECT count(*) FROM audit_log WHERE entity = 'routing_settings'`); got != "2" {
		t.Errorf("%s audit entries for the settings", got)
	}
}

// A refresh that cannot work is refused with its reason, and costs no pause.
func TestRefreshSaysWhatIsMissing(t *testing.T) {
	h := routingWorld(t)
	routingBGPQ4(t)
	var bad failure
	if c := h.call("view", "POST", "/members/2/irr/refresh", map[string]any{}, &bad); c != 409 || bad.Error.Code != "irr_no_source" {
		t.Errorf("without a source: %d %+v", c, bad.Error)
	}
	h.must("op", "POST", "/irr-sources", map[string]any{"host": "whois.radb.net", "sources": "RADB"}, nil)
	t.Setenv("PEERLOOM_BGPQ4", "/nonexistent/bgpq4")
	if c := h.call("view", "POST", "/members/2/irr/refresh", map[string]any{}, &bad); c != 409 || bad.Error.Code != "irr_no_tool" {
		t.Errorf("without bgpq4: %d %+v", c, bad.Error)
	}
	// The job tried a moment ago and found the same.
	h.exec(`INSERT INTO irr_jobs (member_id, finished_at, report) VALUES (2, ?, '{"items":[{"kind":"prefix","family":4,"code":"tool_missing"}]}')`, routingAgo(0))
	var st routingIRRState
	if h.must("view", "GET", "/members/2/irr", nil, &st); st.NextAt != "" {
		t.Errorf("the member waits for nothing until %s", st.NextAt)
	}
	routingBGPQ4(t)
	h.must("view", "POST", "/members/2/irr/refresh", map[string]any{}, nil)
	if st = h.settled(2); st.Lists[0].Entries != 2 || st.NextAt == "" {
		t.Errorf("after bgpq4 is back: %+v", st)
	}
}

// The guide says "test with an AS number", and everywhere else a number is one.
func TestSourceTestTakesANumber(t *testing.T) {
	h := routingWorld(t)
	routingBGPQ4(t)
	for object, want := range map[string]int{"112": 200, " 112 ": 200, "AS112": 200, "": 422, "0": 422, "1.2": 422} {
		if c := h.call("op", "POST", "/irr-sources/test", map[string]any{"host": "whois.radb.net", "sources": "RADB", "object": object}, nil); c != want {
			t.Errorf("%q: %d", object, c)
		}
	}
}

// A router that took a configuration and never confirmed it is not one that
// never asked. Both tabs of its page say the same.
func TestFetchedIsNotNever(t *testing.T) {
	h := routingWorld(t)
	h.createSet()
	h.exec(`INSERT INTO router_configs (router_id, body_enc, fetched_at) VALUES (1, 'x', ?)`, routingAgo(0))
	var list Page[routingRouter]
	h.must("op", "GET", "/routers?state=fetched", nil, &list)
	if list.Total != 1 || list.Items[0].ID != 1 {
		t.Errorf("fetched: %+v", list)
	}
	if h.must("op", "GET", "/routers?state=never", nil, &list); list.Total != 3 || slices.ContainsFunc(list.Items, func(x routingRouter) bool { return x.ID == 1 }) {
		t.Errorf("never: %+v", list)
	}
}

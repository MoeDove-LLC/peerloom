package birdseye

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClient(t *testing.T) {
	answers := map[string]string{
		"/api/status": `{"api":{"version":"1.2","from_cache":false},"status":{"version":"2.17.1","router_id":"192.0.2.8","last_reboot":"2026-01-01T00:00:00+00:00","last_reconfig":"2026-01-02T00:00:00+00:00"}}`,
		"/api/protocols/bgp": `{"api":{"max_routes":1000},"protocols":{
			"pb_0002_as64501":{"table":"t_0002_as64501","state":"start","bgp_state":"Active","neighbor_as":"64501","neighbor_address":"192.0.2.12"},
			"pb_0001_as64500":{"table":"t_0001_as64500","state":"up","bgp_state":"Established","state_changed":"2026-01-01","description":"AS64500 - A","neighbor_as":64500,"import_limit":"100","route_limit_at":85,"routes":{"imported":85,"exported":7,"preferred":3}}}}`,
		"/api/symbols":                                  `{"symbols":{"routing table":["t_1","master4","bad name;"],"protocol":["pb_1"]}}`,
		"/api/routes/protocol/pb_1":                     `{"routes":[{"network":"198.51.100.0/24","gateway":"192.0.2.11","age":"2026","primary":true,"bgp":{"as_path":[64500,"64999"],"next_hop":"192.0.2.11","med":0,"local_pref":"100","communities":[[0,64501],[1]],"large_communities":[[65500,1101,9]]}},{"network":"203.0.113.0/24"}]}`,
		"/api/routes/table/huge":                        ``,
		"/api/routes/table/odd":                         `<html>`,
		"/api/routes/table/nothing":                     `{"api":{}}`,
		"/api/routes/table/none":                        `{"routes":[]}`,
		"/api/route/198.51.100.0%2F24/table/master4":    `{"routes":[{"network":"198.51.100.0/24"}]}`,
		"/api/routes/lc-zwild/protocol/pb_1/65500/1101": `{"routes":[]}`,
	}
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.EscapedPath()+"?"+r.URL.RawQuery]++
		switch {
		case strings.HasSuffix(r.URL.Path, "/moved"):
			http.Redirect(w, r, "/api/status", 302)
		case strings.HasSuffix(r.URL.Path, "/broken"):
			http.Error(w, "oops", 500)
		default:
			b, ok := answers[r.URL.EscapedPath()]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(b))
		}
	}))
	defer srv.Close()
	base, ctx := srv.URL+"/api", t.Context()
	c := New()
	clock := time.Now()
	c.Now = func() time.Time { return clock }

	if s, err := c.Status(ctx, base, false); err != nil || s.Version != "2.17.1" || s.RouterID != "192.0.2.8" || s.APIVersion != "1.2" {
		t.Errorf("status: %+v %v", s, err)
	}
	list, limit, err := c.Sessions(ctx, base, false)
	if err != nil || limit != 1000 || len(list) != 2 || !list[0].Up || list[0].Imported != 85 || list[0].Limit != 100 || list[1].Up || list[1].State != "Active" || list[1].ASN != 64501 {
		t.Errorf("sessions: %+v %d %v", list, limit, err)
	}
	r, err := c.Routes(ctx, base, Protocol, "pb_1", false)
	if err != nil || len(r) != 2 || !slices.Equal(r[0].ASPath, []string{"64500", "64999"}) || len(r[0].Communities) != 1 || r[0].LargeCommunities[0][2] != 9 || r[0].MED != "0" || r[1].Communities == nil || r[1].ASPath == nil {
		t.Errorf("routes: %+v %v", r, err)
	}
	if r, err := c.Lookup(ctx, base, netip.MustParsePrefix("198.51.100.0/24"), Table, "master4", false); err != nil || len(r) != 1 {
		t.Errorf("one prefix: %+v %v", r, err)
	}
	if r, err := c.Tagged(ctx, base, "pb_1", 65500, 1101, false); err != nil || len(r) != 0 {
		t.Errorf("tagged: %+v %v", r, err)
	}
	if n, err := c.Tables(ctx, base); err != nil || !slices.Equal(n, []string{"master4", "t_1"}) {
		t.Errorf("tables: %v %v", n, err)
	}
	for name, want := range map[string]string{"huge": "too_many", "odd": "bad_answer", "nothing": "bad_answer", "gone": "unknown", "moved": "bad_answer", "broken": "bad_answer", "a/../../x": "unknown", "a b": "unknown", "": "unknown", "1x;": "unknown"} {
		var e *Error
		if _, err := c.Routes(ctx, base, Table, name, false); !errors.As(err, &e) || e.Code != want {
			t.Errorf("table %q: %v, want %s", name, err, want)
		}
	}
	if r, err := c.Routes(ctx, base, Table, "none", false); err != nil || len(r) != 0 {
		t.Errorf("an empty list is not an error: %v", err)
	}

	for range 3 {
		c.Status(ctx, base, false)
	}
	if n := hits["/api/status?"]; n != 1 {
		t.Errorf("status fetched %d times instead of cached", n)
	}
	c.Status(ctx, base, true)
	if hits["/api/status?use_cache=0"] != 1 {
		t.Error("a fresh answer should bypass both caches")
	}
	clock = clock.Add(DefaultTTL)
	if c.Status(ctx, base, false); hits["/api/status?"] != 2 {
		t.Error("the cache should expire")
	}

	srv.Close()
	clock = clock.Add(DefaultTTL)
	var e *Error
	if _, err := c.Status(ctx, base, false); !errors.As(err, &e) || e.Code != "unreachable" || strings.Contains(e.Detail, "/api/") {
		t.Errorf("router down: %v", err)
	}
}

// A router that does not answer costs one reader the wait, not every one.
func TestSilentRouterIsRemembered(t *testing.T) {
	asked := 0
	c := New()
	c.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { asked++; return nil, errors.New("no route to host") })}
	clock := time.Now()
	c.Now = func() time.Time { return clock }
	ask := func(fresh bool, want int) {
		t.Helper()
		_, _, err := c.Sessions(t.Context(), "http://192.0.2.1/api", fresh)
		if e := (*Error)(nil); !errors.As(err, &e) || e.Code != "unreachable" || asked != want {
			t.Errorf("%v after %d requests, want %d", err, asked, want)
		}
	}
	ask(false, 1)
	ask(false, 1)
	ask(true, 2) // somebody pressed the button
	clock = clock.Add(DefaultTTL + time.Second)
	ask(false, 3)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

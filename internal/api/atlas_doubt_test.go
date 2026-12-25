package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"testing"
	"time"

	"peerloom/internal/atlas"
)

type tripper func(*http.Request) (*http.Response, error)

func (f tripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// losing has RIPE take measurements while nobody hears its answer.
func (f *fakeRIPE) losing(err error) tripper {
	return func(r *http.Request) (*http.Response, error) {
		res, got := f.RoundTrip(r)
		if r.Method == "POST" {
			httptrace.ContextClientTrace(r.Context()).WroteRequest(httptrace.WroteRequestInfo{})
			return nil, err
		}
		return res, got
	}
}

func (h *harness) atlasStart(want int, vlan, family int, members ...int) (x AtlasRun) {
	h.t.Helper()
	if c := h.call("op", "POST", "/atlas/runs", obj{"vlanId": vlan, "family": family, "members": members}, &x); c != want {
		h.t.Fatalf("start: %d", c)
	}
	return x
}

func (h *harness) atlasStates(run int64) string {
	h.t.Helper()
	return h.atlasText(`SELECT coalesce(group_concat(state, ' '), '') FROM (SELECT state FROM atlas_measurements WHERE run_id = ? ORDER BY id)`, run)
}

// RIPE takes a measurement and the answer gets lost, or the server stops just
// then. Nothing may be started, and paid, a second time.
func TestAtlasUnclear(t *testing.T) {
	h, f := atlasLab(t)
	h.atlasKey()
	h.atlasJob("atlas-probes")
	lose := errors.New("read: connection reset by peer")
	h.Atlas = f.losing(lose)
	run := h.atlasStart(201, 1, 4, 2, 3)
	for range 8 {
		h.atlasJob("atlas-runs")
	}
	if len(f.started) != 2 {
		t.Errorf("started %d times for 2 measurements: %v", len(f.started), f.started)
	}
	h.Atlas = f
	h.atlasJob("atlas-runs")
	if got := h.atlasStates(run.ID); got != "sent sent" || h.atlasText(`SELECT group_concat(atlas_id, ' ') FROM atlas_measurements`) != "7001 7002" {
		t.Errorf("found again: %s", got)
	}
	f.state["7001"], f.state["7002"] = "Failed", "Failed"
	h.atlasJob("atlas-runs")

	// An outage takes nothing from a run that has just begun.
	run = h.atlasStart(201, 1, 4, 2, 3)
	f.fail = func(*http.Request) (int, string) { return 503, "" }
	for range 9 {
		h.atlasJob("atlas-runs")
	}
	f.fail = nil
	h.atlasJob("atlas-runs")
	if got := h.atlasStates(run.ID); got != "sent sent" || len(f.started) != 4 {
		t.Errorf("after an outage: %s, started %d", got, len(f.started))
	}
	f.state["7003"], f.state["7004"] = "Failed", "Failed"
	h.atlasJob("atlas-runs")

	// The server is shut down while RIPE is being asked.
	run = h.atlasStart(201, 1, 4, 2, 3)
	ctx, stop := context.WithCancel(t.Context())
	h.Atlas = tripper(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" {
			stop()
		}
		return f.losing(context.Canceled)(r)
	})
	for _, j := range h.AtlasJobs() {
		if j.Name == "atlas-runs" {
			if _, err := j.Run(ctx); err == nil {
				t.Error("a round that was cut off says nothing")
			}
		}
	}
	h.Atlas = f
	h.atlasJob("atlas-runs")
	if len(f.started) != 6 || h.atlasStates(run.ID) != "sent sent" {
		t.Errorf("after a shutdown: started %d, %s", len(f.started), h.atlasStates(run.ID))
	}
	f.state["7005"], f.state["7006"] = "Failed", "Failed"
	h.atlasJob("atlas-runs")

	// The run is stopped before anybody knows that RIPE has it.
	h.Atlas = f.losing(lose)
	run = h.atlasStart(201, 1, 4, 2, 3)
	h.atlasJob("atlas-runs")
	var x AtlasRun
	h.call("op", "POST", fmt.Sprint("/atlas/runs/", run.ID, "/stop"), nil, &x)
	h.atlasJob("atlas-runs")
	if strings.Join(f.stopped, " ") != "7007" || h.atlasStates(run.ID) != "cancelled cancelled" {
		t.Errorf("stopped at RIPE: %v, %s", f.stopped, h.atlasStates(run.ID))
	}
	// While RIPE is being asked, somebody stops the run.
	f.stopped = nil
	run = h.atlasStart(201, 1, 4, 2, 3)
	h.Atlas = tripper(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" {
			h.call("op", "POST", fmt.Sprint("/atlas/runs/", run.ID, "/stop"), nil, &x)
		}
		return f.RoundTrip(r)
	})
	h.atlasJob("atlas-runs")
	h.atlasJob("atlas-runs")
	if strings.Join(f.stopped, " ") != "7008" || h.atlasStates(run.ID) != "cancelled cancelled" || len(f.started) != 8 {
		t.Errorf("stopped while asking: %v, %s, started %d", f.stopped, h.atlasStates(run.ID), len(f.started))
	}
}

// Two people press at once, or one of them twice.
func TestAtlasAtOnce(t *testing.T) {
	h, f := atlasLab(t)
	h.atlasKey()
	h.atlasJob("atlas-probes")
	var wait sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wait.Go(func() {
			codes[i] = h.call("op", "POST", "/atlas/runs", obj{"vlanId": 1, "family": 4, "members": []int{2, 3, 4}}, nil)
		})
	}
	wait.Wait()
	made := 0
	for _, c := range codes {
		if c == 201 {
			made++
		} else if c != 422 {
			t.Errorf("answers %v", codes)
		}
	}
	h.atlasJob("atlas-runs")
	if made != 1 || len(f.started) != 6 {
		t.Errorf("%d runs with %d measurements: %v", made, len(f.started), codes)
	}
	// Another time or other members make another run.
	soon, later := platformStamp(platformNow().Add(time.Hour)), platformStamp(platformNow().Add(2*time.Hour))
	for _, c := range []struct {
		members []int
		at      string
		want    int
	}{{[]int{3, 2}, "", 201}, {[]int{2, 3}, "", 422}, {[]int{2, 3}, soon, 201}, {[]int{3, 2, 2}, soon, 422}, {[]int{2, 3}, later, 201}, {[]int{2, 4}, soon, 201}} {
		if got := h.call("op", "POST", "/atlas/runs", obj{"vlanId": 1, "family": 4, "members": c.members, "at": c.at}, nil); got != c.want {
			t.Errorf("%v at %q: %d, want %d", c.members, c.at, got, c.want)
		}
	}
}

// One measurement that RIPE has trouble with holds up no other, and none stays
// open for longer than two hours.
func TestAtlasOneOdd(t *testing.T) {
	h, f := atlasLab(t)
	h.atlasKey()
	h.atlasJob("atlas-probes")
	run := h.atlasStart(201, 1, 4, 2, 3, 4)
	h.atlasJob("atlas-runs")
	for id := range f.state {
		f.state[id], f.paths[f.of[id]] = "Stopped", trace("192.0.2.2")
	}
	f.fail = func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/7001/") {
			return 502, "Bad Gateway"
		}
		return 0, ""
	}
	h.atlasJob("atlas-runs")
	if got := h.atlasStates(run.ID); got != "sent done done done done done" {
		t.Errorf("one with a fault: %s", got)
	}
	// It is the last one, and RIPE is out of order altogether: that is said.
	if said := h.atlasJob("atlas-runs"); !strings.HasPrefix(said, `failed {"code":"atlas_unreached"`) || h.atlasText(`SELECT problem FROM atlas_runs`) != "trouble" {
		t.Errorf("a fault with the last one: %s", said)
	}
	f.fail = func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/7001/") && r.Method == "GET" {
			return 200, `{"status":"Stopped"}`
		}
		return 0, ""
	}
	if _, err := h.DB.Exec(`UPDATE atlas_measurements SET sent_at = '2026-01-01T00:00:00Z' WHERE atlas_id = 7001`); err != nil {
		t.Fatal(err)
	}
	h.atlasJob("atlas-runs")
	if got := h.atlasStates(run.ID); got != "abandoned done done done done done" || strings.Join(f.stopped, " ") != "7001" {
		t.Errorf("a state in another shape after two hours: %s, stopped %v", got, f.stopped)
	}
	// The key may start measurements, but not stop them.
	run = h.atlasStart(201, 1, 4, 2, 3)
	h.atlasJob("atlas-runs")
	f.fail = func(r *http.Request) (int, string) {
		if r.Method == "DELETE" {
			return 403, `{"error":{"detail":"You do not have permission"}}`
		}
		return 0, ""
	}
	f.state["7008"], f.paths[f.of["7008"]] = "Stopped", trace("192.0.2.2")
	if _, err := h.DB.Exec(`UPDATE atlas_measurements SET sent_at = '2026-01-01T00:00:00Z' WHERE atlas_id = 7007`); err != nil {
		t.Fatal(err)
	}
	h.atlasJob("atlas-runs")
	if got := h.atlasStates(run.ID); got != "abandoned done" {
		t.Errorf("one that may not be stopped: %s", got)
	}
}

// What a path says, checked by hand. Member 2 has 192.0.2.2 on the VLAN of the run
// and 192.0.2.140 on the second one, member 3 has 192.0.2.3 and 192.0.2.30 on the
// first, member 4 has 192.0.2.4, and the route server 192.0.2.120.
func TestAtlasJudgement(t *testing.T) {
	h, _ := atlasLab(t)
	for _, q := range []string{`INSERT INTO ports (id,member_id) VALUES (30,3),(31,2)`,
		`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (30,1,4,'192.0.2.30',randomblob(16)),(130,1,6,'2001:db8:1::30',randomblob(16)),(31,2,4,'192.0.2.140',randomblob(16))`,
		`INSERT INTO port_vlans (port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,ipv6_id) VALUES (30,1,1,30,1,130),(31,2,1,31,0,NULL)`,
		`INSERT INTO routers (handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software) VALUES ('rs1',1,4,'server','Route server 1','rs1','192.0.2.120','192.0.2.120',64999,'bird2'),('rs1-v6',1,6,'server','Route server 1','rs1','192.0.2.120','2001:db8:1::120',64999,'bird2')`} {
		if _, err := h.DB.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	const near, transit, there, probe = "198.51.100.1", "198.18.0.1", "203.0.113.1", "203.0.113.9"
	const near6, there6, probe6 = "2001:db8:a::1", "2001:db8:b::1", "2001:db8:b::9"
	for _, c := range []struct {
		what   string
		family int
		hops   []string
		want   string
	}{
		{"the port of the receiver", 4, []string{near, "192.0.2.3", probe}, "lan"},
		{"its other port", 4, []string{near, "192.0.2.30", there, probe}, "lan"},
		{"silence on both sides of it", 4, []string{"*", "192.0.2.3", "*", "*"}, "lan"},
		{"the near side answers", 4, []string{near, "192.0.2.2", there, probe}, "lan"},
		{"through a third member", 4, []string{near, "192.0.2.4", there, probe}, "exchange"},
		{"through a third member on the same LAN twice", 4, []string{near, "192.0.2.4", "192.0.2.3", probe}, "exchange"},
		{"a route server on the way", 4, []string{near, "192.0.2.120", there, probe}, "exchange"},
		{"over the second VLAN", 4, []string{near, "192.0.2.140", probe}, "exchange"},
		{"over the Internet", 4, []string{near, transit, there, probe}, "outside"},
		{"over the Internet with a gap", 4, []string{near, "*", there, probe}, "outside"},
		{"nobody but the probe answers", 4, []string{"*", "*", probe}, "silent"},
		{"nobody answers", 4, []string{"*", "*", "*"}, "silent"},
		{"IPv6 over the LAN", 6, []string{near6, "*", "2001:DB8:1:0::3", probe6}, "lan"},
		{"IPv6, the second port", 6, []string{near6, "2001:db8:1::30", probe6}, "lan"},
		{"IPv6 past the exchange", 6, []string{near6, "2001:db8:ffff::1", there6, probe6}, "outside"},
		{"IPv6 through a route server", 6, []string{near6, "2001:db8:1::120", probe6}, "exchange"},
	} {
		book, err := atlas.Open(t.Context(), h.DB, 1, c.family)
		if err != nil {
			t.Fatal(err)
		}
		found, err := atlas.Parse([]byte(trace(c.hops...)))
		if err != nil {
			t.Fatal(err)
		}
		target := map[int]string{4: probe, 6: probe6}[c.family]
		if got := book.Judge(found.Hops, 2, 3, target, "Other"); got != c.want {
			t.Errorf("%s: %s, want %s", c.what, got, c.want)
		}
		if b, _ := json.Marshal(found.Hops); strings.Contains(c.what, "a route server") && !strings.Contains(string(b), `"name":"Route server 1"`) {
			t.Errorf("%s: %s", c.what, b)
		}
	}
	// The same result twice, and one without a path before the real one.
	for _, raw := range []string{strings.TrimSuffix(trace(near, "192.0.2.3"), "]") + "," + strings.TrimPrefix(trace(near, "192.0.2.3"), "["), `[{"result":[{"error":"no route"}]},` + strings.TrimPrefix(trace(near, "192.0.2.3"), "[")} {
		if found, err := atlas.Parse([]byte(raw)); err != nil || len(found.Hops) != 2 {
			t.Errorf("more than one result: %+v %v", found, err)
		}
	}
}

// The key goes to RIPE and nowhere else, whatever RIPE answers.
func TestAtlasKeyStays(t *testing.T) {
	h, f := atlasLab(t)
	h.atlasKey()
	h.atlasJob("atlas-probes")
	run := h.atlasStart(201, 1, 4, 2, 3)
	for _, to := range []string{"https://atlas.ripe.net.example.org/api/v2/", "http://atlas.ripe.net/api/v2/", "https://atlas.ripe.net/api/v2/elsewhere/"} {
		h.Atlas = tripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == to || r.URL.Host != "atlas.ripe.net" || r.URL.Scheme != "https" {
				t.Errorf("followed to %s with %q", r.URL, r.Header.Get("Authorization"))
			}
			f.asked++
			return &http.Response{StatusCode: 307, Status: "307 Temporary Redirect", Header: http.Header{"Location": {to}}, Body: http.NoBody, Request: r}, nil
		})
		h.atlasJob("atlas-runs")
	}
	if got := h.atlasStates(run.ID); got != "request_failed request_failed" {
		t.Errorf("led elsewhere three times: %s", got)
	}
	var all []string
	for _, q := range []string{`SELECT group_concat(value) FROM settings`, `SELECT group_concat(coalesce(changes, '')) FROM audit_log`, `SELECT group_concat(detail || mark) FROM atlas_measurements`} {
		all = append(all, h.atlasText(q))
	}
	var shown json.RawMessage
	h.call("op", "GET", "/settings", nil, &shown)
	if s := strings.Join(all, " ") + string(shown); strings.Contains(s, "atlas-key") {
		t.Errorf("the key can be read: %s", s)
	}
}

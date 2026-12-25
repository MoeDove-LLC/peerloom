package api

import (
	"fmt"
	"math"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
)

// What goes over a private VLAN is for the members on it and the exchange. Sums
// must not tell others either, nor may it come to light when the VLAN is gone.
func TestFlowsPrivateSums(t *testing.T) {
	h := newFlowsLab(t)
	h.report(flowsEnd(5), flowsRow(1, 3, 4, 300*mega), FlowRow{Agent: "198.51.100.10", VLAN: 30, Src: flowsMac(33), Dst: flowsMac(31), Proto: 4, Bytes: 100 * mega, Packets: 100_000, Samples: 100})
	near := func(v trafficNumber, want float64) bool { return math.Abs(float64(v)-want*mega) < 1000 }
	for _, level := range []string{"viewer", "public"} {
		h.audience("pairs", level)
		h.audience("members", level)
		for user, want := range map[string][2]float64{"op": {400, 100}, "mgr": {300, 0}, "": {300, 0}} {
			if user == "" && level != "public" {
				continue
			}
			for _, period := range []string{"day", "year"} {
				var list struct{ Items []FlowsMember }
				h.must(200, user, "GET", "/traffic/partners?period="+period+"&q=other", nil, &list)
				if len(list.Items) != 1 || !near(list.Items[0].Sum, want[0]) {
					t.Errorf("%s, %q over a %s: %+v, want %g", level, user, period, list.Items, want[0])
				}
				var chart TrafficSeries
				h.must(200, user, "GET", "/traffic/members/3?protocol=ipv4&period="+period, nil, &chart)
				if chart.Stats == nil || !near(chart.Stats.Total.In, want[1]) || !near(chart.Stats.Total.Out, 300) || chart.Samples != int64(want[1]+300) {
					t.Errorf("%s, %q over a %s: %+v from %d samples", level, user, period, chart.Stats, chart.Samples)
				}
			}
		}
	}
	var chart TrafficSeries
	if h.must(200, "mgr", "GET", "/traffic/members/2?protocol=ipv4", nil, &chart); !near(chart.Stats.Total.Out, 100) || chart.Samples != 400 {
		t.Errorf("its own: %+v from %d samples", chart.Stats, chart.Samples)
	}
	h.exec(`DELETE FROM port_vlans WHERE vlan_id = 3; DELETE FROM learned_macs WHERE vlan_id = 3; DELETE FROM ip_addresses WHERE vlan_id = 3; DELETE FROM vlans WHERE id = 3`)
	for user, want := range map[string]string{"": "Example 300/0", "mgr": "Example 300/0", "op": "Example 300/100"} {
		for _, period := range []string{"day", "week", "year"} {
			var got flowsPartnersAnswer
			if h.must(200, user, "GET", "/traffic/members/3/partners?period="+period, nil, &got); got.String() != want {
				t.Errorf("without the VLAN, %q over a %s: %s, want %s", user, period, got, want)
			}
		}
	}
}

// A member learns nothing about records that are none of its business: members
// that are gone or suspended, and who is behind a number on a private VLAN.
func TestFlowsNamesNobody(t *testing.T) {
	h := newFlowsLab(t)
	h.exec(`INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (4,1,'Other private',40,'priv2',1,0); INSERT INTO port_vlans (id,port_id,vlan_id) VALUES (43,3,4)`)
	h.report(flowsEnd(5), flowsRow(1, 3, 4, 3*mega))
	try := func(user, path string, want int) string {
		t.Helper()
		w := h.raw(user, "GET", path, nil)
		if w.Code != want {
			t.Errorf("%q, %s: %d %.200s, want %d", user, path, w.Code, w.Body, want)
		}
		return w.Body.String()
	}
	for _, path := range []string{"/traffic/members/2/partners/%d", "/grapher/multip2p?scid=2&dcid=%d&type=svg"} {
		for id, name := range map[int]string{6: "Late", 7: "Former"} { // suspended, and left years ago
			if s := try("mgr", fmt.Sprintf(path, id), 404); strings.Contains(s, name) {
				t.Errorf("%s tells who %d is", path, id)
			}
			try("op", fmt.Sprintf(path, id), 200)
		}
		try("mgr", fmt.Sprintf(path, 99), 404)
		try("mgr", fmt.Sprintf(path, 8), 200) // in the directory, no traffic so far
	}
	try("mgr", "/grapher/p2p?svli=1&dvli=6&type=svg", 404)
	h.audience("pairs", "viewer")
	if to := h.raw("mgr", "GET", "/statistics/p2p/43/1", nil).Header().Get("Location"); to != "/traffic/partners" {
		t.Errorf("a private VLAN of somebody else leads to %s", to)
	}
	try("mgr", "/traffic/members/3/partners/7", 404)
	try("mgr", "/traffic/members/7/partners", 404)
	try("mgr", "/traffic/members/8/partners", 200)
	h.audience("pairs", "own")
	for _, path := range []string{"/grapher/p2p?svli=1&dvli=43&type=svg", "/grapher/p2p?svli=1&dvli=99&type=svg"} {
		try("mgr", path, 404)
	}
	try("op", "/grapher/p2p?svli=1&dvli=43&type=svg", 200)
	for path, want := range map[string]string{"/statistics/p2p/1/43": "/traffic/partners", "/statistics/p2p/1/3": "/traffic/partners/2/3?vlan=1"} {
		if to := h.raw("mgr", "GET", path, nil).Header().Get("Location"); to != want {
			t.Errorf("%s leads to %s", path, to)
		}
	}
	// Whoever had traffic with a suspended member knows it, and keeps seeing it.
	h.report(flowsEnd(10), flowsRow(6, 1, 4, 2*mega))
	try("mgr", "/traffic/members/2/partners/6", 200)
	try("mgr", "/grapher/p2p?svli=1&dvli=6&type=svg", 200)
}

// A switch port goes to somebody else: the next holder sees nothing from before,
// the one before keeps its past and sees nothing new.
func TestFlowsAfterAPortChangedHands(t *testing.T) {
	h := newFlowsLab(t)
	h.report(flowsEnd(10), flowsRow(1, 3, 4, 300*mega))
	h.exec(`DELETE FROM learned_macs WHERE port_id = 1; DELETE FROM port_vlans WHERE port_id = 1; DELETE FROM port_links WHERE port_id = 1; DELETE FROM ports WHERE id = 1; UPDATE ip_addresses SET held_since = NULL;
		INSERT INTO ports (id,member_id,created_at) VALUES (80,8,'2026-01-01T00:00:00Z'); INSERT INTO port_links (port_id,switch_port_id,state) VALUES (80,1,'connected'); INSERT INTO port_vlans (id,port_id,vlan_id) VALUES (80,80,1);
		INSERT INTO learned_macs (port_id,vlan_id,mac,first_seen,last_seen) VALUES (80,1,'020000000001','2026-01-01T00:00:00Z','2026-01-02T00:00:00Z')`)
	h.report(flowsEnd(5), flowsRow(1, 3, 4, 9*mega))
	who := &identity.Principal{UserID: 80, MemberID: 8, Role: identity.Manager}
	r := chi.NewRouter()
	h.Mount(r)
	h.MountLinks(r)
	far := func(path string) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil).WithContext(identity.With(t.Context(), who)))
		return w.Code, w.Body.String()
	}
	for _, x := range [][2]string{{"/traffic/members/8/partners", `"sum":{"in":0,"out":9000000}`}, {"/traffic/members/8/partners/3", `"total":{"in":0,"out":9000000}`}, {"/traffic/ports/80?protocol=ipv4", `"total":{"in":9000000,"out":0}`}, {"/traffic/members/8?protocol=ipv4", `"total":{"in":9000000,"out":0}`}, {"/grapher/vlaninterface?id=80&type=json", `"totalin":72000000`}, {"/grapher/p2p?svli=80&dvli=3&type=json", `"totalout":72000000`}} {
		if code, body := far(x[0]); code != 200 || !strings.Contains(body, x[1]) {
			t.Errorf("the new holder, %s: %d %s", x[0], code, body)
		}
	}
	for _, path := range []string{"/traffic/members/2/partners", "/traffic/ports/1?protocol=ipv4", "/grapher/vlaninterface?id=1&type=json", "/grapher/p2p?svli=1&dvli=3&type=json", "/grapher/multip2p?scid=2&dcid=3&type=json"} {
		if code, _ := far(path); code != 403 {
			t.Errorf("the new holder, %s: %d", path, code)
		}
	}
	var got flowsPartnersAnswer
	if h.must(200, "mgr", "GET", "/traffic/members/2/partners", nil, &got); got.String() != "Other 0/300" {
		t.Errorf("the holder before: %s", got)
	}
	if h.must(200, "op", "GET", "/traffic/members/3/partners", nil, &got); got.String() != "Example 300/0, Far 9/0" {
		t.Errorf("the other side: %s", got)
	}
}

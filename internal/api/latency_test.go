package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/latency"
	"peerloom/internal/traffic"
)

// newLatencyLab adds addresses to the members of newTrafficLab: Example (2) has
// both versions on the peering LAN, Other (3) one there and one on a private
// VLAN.
func newLatencyLab(t *testing.T) *trafficLab {
	l := newTrafficLab(t)
	l.exec(`DELETE FROM port_vlans; UPDATE members SET display_name = 'Example #1' WHERE id = 2`)
	for id, x := range []struct {
		vlan int64
		ip   string
	}{{1, "192.0.2.1"}, {1, "2001:db8::1"}, {1, "192.0.2.3"}, {2, "198.51.100.3"}, {1, "192.0.2.5"}} {
		l.address(int64(id+1), x.vlan, x.ip)
	}
	l.exec(`INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,ipv6_id) VALUES (11,1,1,1,1,1,2),(12,2,1,1,3,0,NULL),(13,2,2,1,4,0,NULL);
		UPDATE ip_addresses SET held_since = '2026-01-01T00:00:00Z'`)
	r := chi.NewRouter()
	l.LatencyLinks(r.With(l.ID.Load, l.ID.LoadKey))
	l.TrafficLinks(r.With(l.ID.Load, l.ID.LoadKey))
	r.Route("/admin/api/v4", func(r chi.Router) {
		r.Use(l.ID.Load, l.ID.LoadKey, identity.Require(identity.Operator))
		l.MountMachine(r)
	})
	r.Group(func(r chi.Router) { r.Use(l.ID.Load); l.Mount(r) })
	l.h = r
	return l
}

func ms(v float64) *float64 { return &v }

// period ends n rounds before the one that is going on.
func (l *trafficLab) period(n int64) int64 { return time.Now().Unix()/300*300 - n*300 }

type latencyAnswer struct {
	Accepted, Ignored int64
	Reasons           map[string]int64
}

func (l *trafficLab) report(at int64, results ...latency.Measured) latencyAnswer {
	l.t.Helper()
	var out latencyAnswer
	if c := l.call("op", "POST", "/admin/api/v4/latency/results", latency.Report{Time: at, Host: "probe1", Elsewhere: 1, Results: results}, &out); c != 200 {
		l.t.Fatalf("report: %d", c)
	}
	return out
}

func TestLatencyTargets(t *testing.T) {
	l := newLatencyLab(t)
	list := func() string {
		t.Helper()
		var out latency.Targets
		if c := l.call("op", "GET", "/admin/api/v4/latency/targets", nil, &out); c != 200 || time.Now().Unix()-out.Now > 5 {
			t.Fatalf("%d %+v", c, out)
		}
		s := ""
		for _, x := range out.Targets {
			s += fmt.Sprintf("%d/%d %s %s %s|", x.ID, x.Family, x.Address, x.Name, x.VLAN)
		}
		return s
	}
	const all = "11/4 192.0.2.1 Example #1 Peering LAN|12/4 192.0.2.3 Other Peering LAN|11/6 2001:db8::1 Example #1 Peering LAN|"
	if got := list(); got != all { // without the private VLAN
		t.Errorf("all: %s", got)
	}
	// Each of these takes the address away and gives it back afterwards.
	for what, x := range map[string][2]string{
		"no pings":            {`UPDATE port_vlans SET ipv4_ping = 0 WHERE id = 12`, `UPDATE port_vlans SET ipv4_ping = 1 WHERE id = 12`},
		"IPv4 is off":         {`UPDATE port_vlans SET ipv4_enabled = 0 WHERE id = 12`, `UPDATE port_vlans SET ipv4_enabled = 1 WHERE id = 12`},
		"no link":             {`UPDATE port_links SET state = 'quarantine' WHERE port_id = 2`, `UPDATE port_links SET state = 'connected' WHERE port_id = 2`},
		"the member left":     {`UPDATE members SET left_on = '2020-01-01' WHERE id = 3`, `UPDATE members SET left_on = NULL WHERE id = 3`},
		"the member is gone":  {`UPDATE members SET status = 'suspended' WHERE id = 3`, `UPDATE members SET status = 'normal' WHERE id = 3`},
		"an associate member": {`UPDATE members SET kind = 'associate' WHERE id = 3`, `UPDATE members SET kind = 'full' WHERE id = 3`},
	} {
		l.exec(x[0])
		if got := list(); strings.Contains(got, "192.0.2.3") {
			t.Errorf("%s: %s", what, got)
		}
		l.exec(x[1])
	}
	if got := list(); got != all {
		t.Errorf("afterwards: %s", got)
	}
	for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403} {
		if c := l.call(user, "GET", "/admin/api/v4/latency/targets", nil, nil); c != want {
			t.Errorf("%q: %d", user, c)
		}
	}
}

func TestLatencyReport(t *testing.T) {
	l := newLatencyLab(t)
	at := l.period(1)
	good := latency.Measured{ID: 11, Family: 4, Address: "192.0.2.1", Sent: 20, Received: 19, Lowest: ms(0.25), Median: ms(0.4), Highest: ms(7)}
	with := func(change func(*latency.Measured)) latency.Measured { x := good; change(&x); return x }
	l.exec(`UPDATE port_vlans SET ipv4_ping = 0 WHERE id = 12`)
	got := l.report(at, good,
		latency.Measured{ID: 11, Family: 6, Address: "2001:db8::1", Sent: 20},
		latency.Measured{ID: 12, Family: 4, Address: "192.0.2.3", Sent: 20},    // pings were switched off
		latency.Measured{ID: 13, Family: 4, Address: "198.51.100.3", Sent: 20}, // private
		with(func(x *latency.Measured) { x.Address = "192.0.2.9" }),            // another address by now
		with(func(x *latency.Measured) { x.ID = 99 }),                          // no such port
		with(func(x *latency.Measured) { x.Received = 21 }),                    // more than were sent
		with(func(x *latency.Measured) { x.Median = nil }),                     // answers without a time
		with(func(x *latency.Measured) { x.Lowest = ms(1) }),                   // above the median
		with(func(x *latency.Measured) { x.Sent, x.Received = 0, 0 }))          // not measured
	if want := (map[string]int64{"not_measured_here": 2, "unknown_address": 2, "invalid": 4}); got.Accepted != 2 || got.Ignored != 8 || fmt.Sprint(got.Reasons) != fmt.Sprint(want) {
		t.Errorf("%+v", got)
	}
	// Somebody else had the address while it was measured.
	l.exec(`UPDATE ip_addresses SET held_since = strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '-1 minute') WHERE id = 1`)
	if got := l.report(l.period(0), good); got.Accepted != 0 || got.Reasons["former_holder"] != 1 {
		t.Errorf("a new holder: %+v", got)
	}
	l.exec(`UPDATE ip_addresses SET held_since = NULL WHERE id = 1`)
	for what, when := range map[string]int64{"three days ago": l.period(3 * 288), "in an hour": l.period(-12)} {
		if got := l.report(when, good); got.Accepted != 0 || got.Reasons["time"] != 1 {
			t.Errorf("%s: %+v", what, got)
		}
	}
	// Shortly before the end of a period its report is already welcome.
	if got := l.report(l.period(0), good); got.Accepted != 1 {
		t.Errorf("on time: %+v", got)
	}
	var fields map[string]any
	if c := l.call("op", "POST", "/admin/api/v4/latency/results", latency.Report{Time: at + 7}, &fields); c != 422 {
		t.Errorf("an odd time: %d", c)
	}
	if c := l.call("mgr", "POST", "/admin/api/v4/latency/results", latency.Report{Time: at}, nil); c != 403 {
		t.Errorf("a manager: %d", c)
	}
	var probes struct {
		Items  []LatencyProbe
		Server string
	}
	l.call("op", "GET", "/latency/probes", nil, &probes)
	if len(probes.Items) != 1 || probes.Items[0].Host != "probe1" || probes.Items[0].Targets != 1 || probes.Items[0].Elsewhere != 1 || probes.Items[0].Username != "op" || probes.Items[0].Silent || probes.Server != "https://ixp.example.net" {
		t.Errorf("probes: %+v", probes)
	}
	// The same machine an hour ago from its other address, and one that is gone.
	for host, source := range map[string]string{"probe1": "2001:db8::99", "probe2": "192.0.2.77"} {
		if err := l.Traffic.AddLatency(t.Context(), l.period(12), traffic.Probe{Source: source, Host: host, LastAt: l.period(12)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	l.call("op", "GET", "/latency/probes", nil, &probes)
	if len(probes.Items) != 2 || probes.Items[0].Host != "probe1" || probes.Items[0].Silent || probes.Items[1].Host != "probe2" || !probes.Items[1].Silent {
		t.Errorf("another address of the same machine: %+v", probes)
	}
}

func TestLatencyPages(t *testing.T) {
	l := newLatencyLab(t)
	var port struct{ Items []map[string]any }
	// Where nobody measures anything, the page of the port does not speak of it.
	if l.call("mgr", "GET", "/latency/ports/1", nil, &port); len(port.Items) != 0 {
		t.Errorf("without a probe: %v", port.Items)
	}
	fine := latency.Measured{ID: 11, Family: 4, Address: "192.0.2.1", Sent: 20, Received: 20, Lowest: ms(0.2), Median: ms(0.4), Highest: ms(2)}
	slow := latency.Measured{ID: 11, Family: 4, Address: "192.0.2.1", Sent: 20, Received: 10, Lowest: ms(0.1), Median: ms(0.8), Highest: ms(9.5)}
	l.report(l.period(4), fine)
	l.report(l.period(3), fine)
	// One period is missing here.
	l.report(l.period(1), slow, latency.Measured{ID: 12, Family: 4, Address: "192.0.2.3", Sent: 20})
	if l.call("mgr", "GET", "/latency/ports/1", nil, &port); len(port.Items) != 2 || port.Items[0]["state"] != "loss" || port.Items[0]["lost"] != 0.5 || port.Items[0]["median"] != 0.8 || port.Items[1]["state"] != "unmeasured" || port.Items[1]["median"] != nil {
		t.Errorf("port: %v", port.Items)
	}
	// The private VLAN of member 3 is there for itself, with the reason.
	if l.call("op", "GET", "/latency/ports/2", nil, &port); len(port.Items) != 2 || port.Items[0]["state"] != "silent" || port.Items[0]["lost"] != 1.0 || port.Items[1]["why"] != "private" {
		t.Errorf("port of member 3: %v", port.Items)
	}
	var held struct{ Items []MemberHolding }
	l.call("op", "GET", "/members/2/offboarding", nil, &held)
	if last := held.Items[len(held.Items)-1]; last.Kind != "latency" || len(last.Items) != 1 || last.Items[0].State != "since" {
		t.Errorf("what goes with the member: %+v", held.Items)
	}
	var s LatencySeries
	var raw map[string]any
	if c := l.call("view", "GET", "/latency/addresses/11/ipv4", nil, &raw); c != 200 {
		t.Fatal(c)
	}
	b, _ := json.Marshal(raw)
	json.Unmarshal(b, &s)
	if len(s.Points) != 3 || s.Step != 300 || s.Points[0] != [5]trafficNumber{trafficNumber(l.period(4)), 0.2, 0.4, 2, 0} || s.Points[2][4] != 0.5 || s.Stale || s.Picture ||
		*s.Stats != (LatencyStats{0.1, 0.4, 9.5, trafficNumber(1.0 / 6), trafficNumber(0.01)}) && (s.Stats.Lost < 0.16 || s.Stats.Lost > 0.17 || s.Stats.Median != 0.4 || s.Stats.Highest != 9.5) {
		t.Errorf("series: %s", b)
	}
	// All requests of a period were lost: it is there, without times.
	l.call("op", "GET", "/latency/addresses/12/ipv4", nil, &raw)
	if points := raw["points"].([]any); len(points) != 1 || fmt.Sprint(points[0].([]any)[1:]) != "[<nil> <nil> <nil> 1]" {
		t.Errorf("silence: %v", raw["points"])
	}
	csv := l.page("view", "/latency/addresses/11/ipv4?format=csv")
	if lines := strings.Split(strings.TrimSpace(csv), "\n"); len(lines) != 4 || lines[0] != "time,unix_time,lowest_ms,median_ms,highest_ms,sent,received" || !strings.HasSuffix(lines[3], ",0.1,0.8,9.5,20,10") {
		t.Errorf("csv: %s", csv)
	}
	var list struct {
		Items  []LatencyAddress
		Total  int
		States map[string]int
	}
	order := func(path string) (out string) {
		t.Helper()
		raw := map[string]any{}
		if c := l.call("op", "GET", path, nil, &raw); c != 200 {
			t.Fatalf("%s: %d", path, c)
		}
		for _, x := range raw["items"].([]any) {
			out += x.(map[string]any)["address"].(string) + " "
		}
		b, _ := json.Marshal(raw)
		json.Unmarshal(b, &list)
		return out
	}
	if got := order("/latency/addresses"); got != "192.0.2.3 192.0.2.1 2001:db8::1 " || fmt.Sprint(list.States) != "map[loss:1 silent:1 unmeasured:1]" {
		t.Errorf("worst first: %s %v", got, list.States)
	}
	for path, want := range map[string]string{"?state=loss": "192.0.2.1 ", "?protocol=ipv6": "2001:db8::1 ", "?q=other": "192.0.2.3 ", "?vlan=2": "", "?sort=-median": "192.0.2.1 2001:db8::1 192.0.2.3 ", "?sort=-lost": "192.0.2.3 192.0.2.1 2001:db8::1 "} {
		if got := order("/latency/addresses" + path); got != want {
			t.Errorf("%s: %s", path, got)
		}
	}
	// Values that are too old are no state any more.
	l.exec(`UPDATE port_vlans SET ipv4_ping = 0 WHERE id = 11`)
	if l.call("mgr", "GET", "/latency/ports/1", nil, &port); port.Items[0]["why"] != "no_ping" || port.Items[0]["state"] != "unmeasured" || port.Items[0]["lastAt"] == 0.0 || port.Items[0]["median"] != nil {
		t.Errorf("pings switched off: %v", port.Items[0])
	}
}

func (l *trafficLab) page(user, path string) string {
	l.t.Helper()
	w := l.get(user, "", path)
	if w.Code != 200 {
		l.t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	return w.Body.String()
}

// The rules are those of the traffic of members, with a setting of their own.
func TestLatencyAccess(t *testing.T) {
	l := newLatencyLab(t)
	l.report(l.period(1), latency.Measured{ID: 11, Family: 4, Address: "192.0.2.1", Sent: 20}, latency.Measured{ID: 12, Family: 4, Address: "192.0.2.3", Sent: 20})
	// visitor, viewer and manager of member 2, operator
	for level, want := range map[string][4]int{"own": {401, 403, 403, 200}, "public": {200, 200, 200, 200}, "viewer": {401, 200, 200, 200}, "manager": {401, 403, 200, 200}} {
		l.audience("latency", level)
		for i, user := range []string{"", "view", "mgr", "op"} {
			for _, path := range []string{"/latency/ports/2", "/latency/addresses/12/ipv4"} {
				if c := l.call(user, "GET", path, nil, nil); c != want[i] {
					t.Errorf("%s: %q gets %d for %s", level, user, c, path)
				}
			}
			if c := l.get(user, "", "/grapher/latency?id=12&type=json").Code; c != map[int]int{401: 403, 403: 403, 200: 200}[want[i]] {
				t.Errorf("%s: %q gets %d for the graph", level, user, c)
			}
			if c := l.call(user, "GET", "/latency/addresses/11/ipv4", nil, nil); i > 0 && c != 200 {
				t.Errorf("%s: %q gets %d for the own address", level, user, c)
			}
			// Nobody but its member and operators sees a private VLAN. For others it
			// looks like a number that is free.
			if c := l.call(user, "GET", "/latency/addresses/13/ipv4", nil, nil); i < 3 && c != l.call(user, "GET", "/latency/addresses/99/ipv4", nil, nil) || i < 3 && c == 200 || i == 3 && c != 200 {
				t.Errorf("%s: %q gets %d for a private VLAN", level, user, c)
			}
			if c, all := l.call(user, "GET", "/latency/addresses", nil, nil), map[int]int{0: 401, 3: 200}[i]; all != 0 && c != all || all == 0 && c != 403 {
				t.Errorf("%q gets %d for the list", user, c)
			}
		}
	}
	// Which numbers are in use is no secret only where everything is open.
	l.audience("latency", "own")
	if c := l.call("mgr", "GET", "/latency/addresses/99/ipv4", nil, nil); c != 403 {
		t.Errorf("a number that is free: %d", c)
	}
	l.audience("latency", "public")
	if c := l.call("", "GET", "/latency/addresses/99/ipv4", nil, nil); c != 404 {
		t.Errorf("the same where all is open: %d", c)
	}
	for user, want := range map[string]string{"": "/traffic/members/3?of=port-2#latency", "op": "/ports/2#latency"} {
		if got := l.get(user, "", "/statistics/latency/12/ipv6").Header().Get("Location"); got != want {
			t.Errorf("the old page leads %q to %s", user, got)
		}
	}
	l.audience("latency", "own")
	for path, want := range map[string]string{"/statistics/latency/12/ipv4": "/ports", "/statistics/latency/11/ipv4": "/ports/1#latency", "/statistics/latency/x/ipv4": "/ports"} {
		if got := l.get("view", "", path).Header().Get("Location"); got != want {
			t.Errorf("%s leads a viewer to %s", path, got)
		}
	}
}

func TestLatencyGraph(t *testing.T) {
	l := newLatencyLab(t)
	l.report(l.period(1), latency.Measured{ID: 11, Family: 4, Address: "192.0.2.1", Sent: 20, Received: 20, Lowest: ms(0.2), Median: ms(0.4), Highest: ms(2)})
	for path, want := range map[string]int{"?id=99": 404, "?id=11&type=rrd": 501, "?id=11&strict=1&period=day": 422, "": 404, "?id=11&period=day&protocol=all": 200} {
		if w := l.get("op", "", "/grapher/latency"+path); w.Code != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	w := l.get("mgr", "", "/grapher/latency?id=11&period=30hours&scale=2&lang=zh")
	if img, err := png.Decode(bytes.NewReader(w.Body.Bytes())); err != nil || img.Bounds().Dx() != 1760 || w.Header().Get("Content-Disposition") != `inline; filename="grapher-ping-bits-30hours-ipv4.png"` || !strings.HasPrefix(w.Header().Get("Cache-Control"), "private") {
		t.Errorf("picture: %v %v", err, w.Header())
	}
	if s := l.page("mgr", "/grapher/latency?id=11&type=svg&theme=dark"); !strings.Contains(s, "192.0.2.1 · Peering LAN") {
		t.Errorf("svg: %.300s", s)
	}
	var log [][]float64
	if err := json.Unmarshal([]byte(l.page("mgr", "/grapher/latency?id=11&type=log")), &log); err != nil || len(log) != 1 || fmt.Sprint(log[0][1:]) != "[0.2 0.4 2 0]" {
		t.Errorf("log: %v %v", log, err)
	}
	var about map[string]any
	json.Unmarshal([]byte(l.page("mgr", "/grapher/latency?id=11&type=json")), &about)
	if about["identifier"] != "latency-vli11-ipv4" || about["backend"] != "ping" || about["statistics"].(map[string]any)["median"] != 0.4 {
		t.Errorf("json: %v", about)
	}
	if s := l.page("mgr", "/grapher/latency?id=11&protocol=ipv6&type=svg"); !strings.Contains(s, "No values yet") {
		t.Errorf("nothing measured: %.300s", s)
	}
}

// Smokeping fills in where there are no values, for whoever may see them.
func TestLatencySmokeping(t *testing.T) {
	l := newLatencyLab(t)
	asked, picture := []string{}, "\x89PNG\r\n\x1a\nold"
	at := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Host+r.URL.Path+"?"+r.URL.RawQuery)
		w.Write([]byte(picture))
	}))
	defer at.Close()
	host := strings.TrimPrefix(at.URL, "http://")
	if c := l.call("mgr", "GET", "/latency/addresses/11/ipv4/picture", nil, nil); c != 404 || len(asked) != 0 {
		t.Errorf("before an address is set: %d %v", c, asked)
	}
	l.audience("smokepingUrl", at.URL+"/smokeping")
	var s LatencySeries
	if l.call("mgr", "GET", "/latency/addresses/11/ipv4", nil, &s); !s.Picture || s.Source != "" {
		t.Errorf("offered to a member: %+v", s)
	}
	if l.call("op", "GET", "/latency/addresses/11/ipv4?period=week", nil, &s); s.Source != at.URL+"/smokeping/?displaymode=a;start=now-10days;end=now;target=infra_1.vlan_1.vlanint_11_ipv4" {
		t.Errorf("offered to an operator: %q", s.Source)
	}
	if len(asked) != 0 {
		t.Errorf("asked before anybody wanted a picture: %v", asked)
	}
	if got := l.page("mgr", "/latency/addresses/11/ipv4/picture?period=week"); got != picture {
		t.Errorf("picture: %q", got)
	}
	if got := l.get("mgr", "", "/grapher/latency?id=11&period=10days"); got.Body.String() != picture || got.Header().Get("Content-Disposition") != `inline; filename="grapher-smokeping-bits-10days-ipv4.png"` {
		t.Errorf("graph: %q %v", got.Body, got.Header())
	}
	if want := host + "/smokeping/?displaymode=a;start=now-10days;end=now;target=infra_1.vlan_1.vlanint_11_ipv4"; len(asked) != 1 || asked[0] != want {
		t.Errorf("asked for %v", asked)
	}
	if c := l.get("mgr", "", "/grapher/latency?id=11&type=json").Code; c != 501 {
		t.Errorf("values from Smokeping: %d", c)
	}
	if c := l.call("mgr", "GET", "/latency/addresses/12/ipv4/picture", nil, nil); c != 403 {
		t.Errorf("the picture of another member: %d", c)
	}
	// A VLAN can have a Smokeping of its own.
	var v struct{ VLAN map[string]any }
	l.call("op", "GET", "/vlans/1", nil, &v.VLAN)
	if inner, ok := v.VLAN["vlan"].(map[string]any); ok {
		v.VLAN = inner
	}
	for _, x := range []string{"ftp://x.example", "https://u:p@x.example", "https://x.example/?a=b"} {
		v.VLAN["smokepingUrl"] = x
		if c := l.call("op", "PUT", "/vlans/1", v.VLAN, nil); c != 422 {
			t.Errorf("%s was taken: %d", x, c)
		}
	}
	v.VLAN["smokepingUrl"] = at.URL + "/lan/"
	if c := l.call("op", "PUT", "/vlans/1", v.VLAN, nil); c != 200 {
		t.Fatalf("saving the VLAN: %d", c)
	}
	picture = "<html>no such target"
	if w := l.get("mgr", "", "/latency/addresses/11/ipv4/picture"); w.Code != 502 || !strings.HasPrefix(asked[1], host+"/lan/?displaymode=a;start=now-30hours;") {
		t.Errorf("an answer that is no picture: %d %v", w.Code, asked)
	}
	// Own values come first.
	l.report(l.period(1), latency.Measured{ID: 11, Family: 4, Address: "192.0.2.1", Sent: 20})
	if l.call("op", "GET", "/latency/addresses/11/ipv4", nil, &s); s.Picture || s.Source != "" {
		t.Errorf("with own values: %+v", s)
	}
}

func TestSmokepingTargets(t *testing.T) {
	l := newLatencyLab(t)
	// Two addresses of one member, and one whose name sorts before in lower case.
	l.exec(`UPDATE members SET name = 'Zeta' WHERE id = 3; UPDATE members SET name = 'beta' WHERE id = 2;
		INSERT INTO ports (id,member_id) VALUES (9,2); INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (9,9,6,'connected'); INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id) VALUES (9,9,1,1,5)`)
	body := func(text string) (out string) {
		for line := range strings.Lines(text) {
			if !strings.HasPrefix(line, "#") {
				out += line
			}
		}
		return out
	}
	const want = `
+++ vlanint_9_ipv4
menu = Example 1 (IPv4)
title =  Peering LAN :: Example 1 via 192.0.2.5
probe = FPing
host = 192.0.2.5

+++ vlanint_11_ipv4
menu = Example 1 (IPv4)
title =  Peering LAN :: Example 1 via 192.0.2.1
probe = FPing
host = 192.0.2.1

+++ vlanint_12_ipv4
menu = Other (IPv4)
title =  Peering LAN :: Other via 192.0.2.3
probe = FPing
host = 192.0.2.3
`
	const base = "/admin/api/v4/grapher/config?backend=smokeping"
	if got := body(l.page("op", base+"&vlanid=1&protocol=ipv4")); got != want {
		t.Errorf("IPv4:\n%s", got)
	}
	if got := body(l.page("op", base+"&vlanid=1&protocol=ipv6&probe=Ping6&level=%2B%2B&template=default")); got != "\n++ vlanint_11_ipv6\nmenu = Example 1 (IPv6)\ntitle =  Peering LAN :: Example 1 via 2001:db8::1\nprobe = Ping6\nhost = 2001:db8::1\n" {
		t.Errorf("IPv6:\n%s", got)
	}
	if got := l.page("op", base+"&vlanid=2&protocol=ipv4"); !strings.Contains(got, "vlanint_13_ipv4") {
		t.Errorf("a private VLAN that was asked for:\n%s", got)
	}
	l.exec(`UPDATE port_vlans SET ipv4_ping = 0 WHERE id = 11`)
	if got := l.page("op", base+"&vlanid=1&protocol=ipv4"); strings.Contains(got, "192.0.2.1\n") {
		t.Errorf("an address that may not be pinged:\n%s", got)
	}
	for path, want := range map[string]int{"&protocol=ipv4": 404, "&vlanid=1": 404, "&vlanid=99&protocol=ipv4": 404, "&vlanid=1&protocol=all": 404, "&vlanid=1&protocol=ipv4&template=own": 404, "&vlanid=1&protocol=ipv4&probe=a%0Ab": 422, "&vlanid=1&protocol=ipv4&level=x": 422} {
		if w := l.get("op", "", base+path); w.Code != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := l.get("op", "", "/admin/api/v4/grapher/config?backend=sflow"); w.Code != 404 {
		t.Errorf("a backend without configuration: %d", w.Code)
	}
}

func TestLatencyKeyUses(t *testing.T) {
	l := newLatencyLab(t)
	uses := func(user string) (out string) {
		var got struct{ Items []KeyUse }
		l.call(user, "GET", "/account/keys/uses", nil, &got)
		for _, u := range got.Items {
			if u.For == "latency" {
				out += u.Path + " " + u.About + "|"
			}
		}
		return out
	}
	if got := uses("mgr"); got != "" {
		t.Errorf("nothing is measured: %s", got)
	}
	l.report(l.period(1), latency.Measured{ID: 11, Family: 4, Address: "192.0.2.1", Sent: 20}, latency.Measured{ID: 12, Family: 4, Address: "192.0.2.3", Sent: 20})
	if got := uses("mgr"); got != "/grapher/latency?id=11&protocol=ipv4&type=json 192.0.2.1|" {
		t.Errorf("%s", got)
	}
}

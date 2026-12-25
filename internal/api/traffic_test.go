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

	"peerloom/internal/snmp"
	"peerloom/internal/snmp/snmptest"
	"peerloom/internal/traffic"
)

// Port n of the only switch receives trafficWeight[n] MB/s and sends half.
var trafficWeight = map[int]uint64{1: 10, 2: 20, 3: 40, 4: 80, 5: 120, 6: 0}

type trafficLab struct {
	*harness
	agent  *snmptest.Agent
	device snmptest.Device
	now    time.Time
	poller *traffic.Poller
}

// newTrafficLab has member 2 on a LAG of ports 1 and 2, member 3 on port 3 in
// a private VLAN, and a core link between ports 4 and 5.
func newTrafficLab(t *testing.T) *trafficLab {
	h := newHarness(t)
	h.BaseURL = "https://ixp.example.net"
	l := &trafficLab{harness: h, now: time.Now()}
	l.device = snmptest.Device{Descr: "test", ObjectID: "1.3.6.1.4.1.30065.1", Uptime: 400_000_000, EngineTime: -1, NoMAU: true, NoLAG: true, Counters: map[int]snmptest.Counters{}}
	for n := 1; n <= 6; n++ {
		l.device.Ports = append(l.device.Ports, snmptest.Port{Index: n, Descr: fmt.Sprintf("Et%d", n), Mbps: 1000})
		l.device.Counters[n] = snmptest.Counters{}
	}
	var err error
	if l.agent, err = snmptest.Start("127.0.0.1:0", "public-test", l.device.Values()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.agent.Close)
	l.poller = &traffic.Poller{DB: h.DB, Box: h.Box, Store: h.Traffic, Timeout: 200 * time.Millisecond, Now: func() time.Time { return l.now }}
	h.exec(`UPDATE members SET kind = 'internal' WHERE id = 1;
		INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (4,'Friend','friend','Friend','associate',NULL);
		INSERT INTO infrastructures (id,name,short_name,is_primary) VALUES (1,'LAN One','one',1); INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North House','nh','NH'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R 01');
		INSERT INTO vendors (id,name) VALUES (1,'Arista'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering LAN',10,'peering'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (2,1,'Between two',20,'two',1,0)`)
	h.exec(fmt.Sprintf(`INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,snmp_port,snmp_community_enc) VALUES (1,1,1,1,'sw1','127.0.0.1',%d,'%s'),(2,1,1,1,'sw2','127.0.0.1',161,'')`, l.agent.Port(), h.Box.Seal(snmp.CommunityPlace(1), "public-test")))
	for n := 1; n <= 6; n++ {
		h.exec(fmt.Sprintf(`INSERT INTO switch_ports (id,switch_id,role,name,if_index,speed_mbps) VALUES (%d,1,'%s','Et%[1]d',%[1]d,1000)`, n, map[bool]string{true: "core", false: "peering"}[n == 4 || n == 5]))
	}
	h.exec(`INSERT INTO ports (id,member_id,name,lag) VALUES (1,2,'Main port',1),(2,3,NULL,0),(3,1,NULL,0),(4,1,NULL,0);
		INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (1,1,1,'connected'),(2,1,2,'connected'),(3,2,3,'connected'),(4,3,4,'connected'),(5,4,5,'connected');
		INSERT INTO port_vlans (port_id,vlan_id) VALUES (1,1),(2,2);
		INSERT INTO core_bundles (id,kind,description,graph_title,enabled) VALUES (1,'ecmp','North to south','Core one',1); INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id,enabled) VALUES (1,1,4,5,1)`)
	r := chi.NewRouter()
	h.TrafficLinks(r.With(h.ID.Load, h.ID.LoadKey))
	r.Group(func(r chi.Router) { r.Use(h.ID.Load); h.Mount(r) })
	h.h = r
	return l
}

// measure reads the switch every five minutes from start, times readings, and
// ends at the last one.
func (l *trafficLab) measure(start time.Time, times int) {
	l.t.Helper()
	l.now = start
	for i := range times {
		if i > 0 {
			l.now = l.now.Add(5 * time.Minute)
			l.device.Uptime += 30_000
			for n, c := range l.device.Counters {
				c.Octets[0] += trafficWeight[n] * 1e6 * 300
				c.Octets[1] += trafficWeight[n] * 1e6 * 150
				l.device.Counters[n] = c
			}
		}
		l.agent.Serve(l.device.Values())
		if sum, err := l.poller.Run(l.t.Context()); err != nil || sum.Read != 1 {
			l.t.Fatalf("%v %v", sum, err)
		}
	}
}

func (l *trafficLab) audience(key, level string) {
	l.t.Helper()
	if c := l.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"traffic." + key: level}}, nil); c != 200 {
		l.t.Fatalf("setting %s to %s: %d", key, level, c)
	}
}

func TestTrafficSeries(t *testing.T) {
	l := newTrafficLab(t)
	var got TrafficSeries
	var raw map[string]any
	if c := l.call("mgr", "GET", "/traffic/members/2", nil, &raw); c != 200 || raw["empty"] != "waiting" || raw["stats"] != nil || raw["lastAt"] != 0.0 || raw["ports"] != 2.0 {
		t.Errorf("before the first reading: %d %v", c, raw)
	}
	if l.call("op", "GET", "/traffic/members/4", nil, &raw); raw["empty"] != "nothing" {
		t.Errorf("a member without ports: %v", raw["empty"])
	}
	l.measure(time.Now().Add(-25*time.Minute), 6)
	if c := l.call("mgr", "GET", "/traffic/members/2", nil, &raw); c != 200 {
		t.Fatal(c)
	}
	b, _ := json.Marshal(raw)
	json.Unmarshal(b, &got)
	const in, out = 240e6, 120e6 // 30 MB/s and 15 MB/s
	if len(got.Points) != 5 || got.Points[0][1] != in || got.Points[4][2] != out || got.Points[0][5] != 1 || got.Step != 300 || got.Period != "day" || got.Category != "bits" {
		t.Errorf("points: %s", b)
	}
	s := got.Stats
	if s.Current != (TrafficPair{in, out}) || s.Average != s.Current || s.Peak != s.Current || s.Percentile95 != s.Current || s.Total != (TrafficPair{30e6 * 1500, 15e6 * 1500}) || s.PercentileOf != 300 {
		t.Errorf("figures: %+v", s)
	}
	if got.Ports != 2 || got.Capacity != 2e9 || got.Stale || got.Empty != "" || got.LastAt == 0 || strings.Join(got.Categories, " ") != "bits packets broadcasts errors discards" {
		t.Errorf("%+v", got)
	}
	// Every length of time says the same about the same half hour.
	for _, q := range []string{"period=week", "period=month", "period=year", fmt.Sprintf("start=%d", time.Now().Unix()-7200), fmt.Sprintf("start=%d&end=%d", time.Now().Unix()-90*86400, time.Now().Unix())} {
		var got TrafficSeries
		if c := l.call("mgr", "GET", "/traffic/members/2?"+q, nil, &raw); c != 200 {
			t.Fatalf("%s: %d", q, c)
		}
		b, _ := json.Marshal(raw)
		json.Unmarshal(b, &got)
		if len(got.Points) == 0 || got.Stats.Average != s.Average || got.Stats.Total != s.Total || got.Stats.Peak != s.Peak {
			t.Errorf("%s: %s", q, b)
		}
	}
	for path, want := range map[string]float64{
		"/traffic/ports/1": 240e6, "/traffic/links/1": 80e6, "/traffic/links/2": 160e6, "/traffic/ports/2": 320e6, "/traffic/exchange": 560e6, "/traffic/infrastructures/1": 560e6, "/traffic/facilities/1": 560e6,
		"/traffic/switches/1": (10 + 20 + 40 + 80 + 120) * 8e6, "/traffic/core-links/1": 640e6, "/traffic/core-links/1?side=b": 960e6, "/traffic/core-links/1?link=1&side=b": 960e6, "/traffic/vlans/1": 240e6, "/traffic/vlans/2": 320e6, "/traffic/switch-ports/4": 640e6,
	} {
		var got TrafficSeries
		w := l.raw("op", "GET", path, nil)
		if json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || got.Stats == nil || float64(got.Stats.Average.In) != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	// Problems of a request have a code for the field.
	for q, want := range map[string]string{"period=hour": "period", "category=octets": "category", "start=x": "start", "start=100&end=200": "start", "end=5": "start", "start=99999999999999": "start"} {
		var f failure
		if c := l.call("mgr", "GET", "/traffic/members/2?"+q, nil, &f); c != 422 || f.Error.Fields[want] == "" {
			t.Errorf("%s: %d %v", q, c, f.Error)
		}
	}
	for path, want := range map[string]int{"/traffic/members/99": 404, "/traffic/links/99": 404, "/traffic/ports/x": 404, "/traffic/core-links/1?link=9": 404, "/traffic/switches/0": 404} {
		if c := l.call("op", "GET", path, nil, nil); c != want {
			t.Errorf("%s: %d want %d", path, c, want)
		}
	}
	w := l.raw("mgr", "GET", "/traffic/links/1?format=csv", nil)
	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if len(lines) != 6 || lines[0] != "time,unix_time,in_average_bits_per_second,out_average_bits_per_second,in_highest_bits_per_second,out_highest_bits_per_second" || !strings.HasSuffix(lines[1], ",80000000,40000000,80000000,40000000") ||
		w.Header().Get("Content-Disposition") != `attachment; filename="traffic-link-1-bits.csv"` {
		t.Errorf("CSV: %v\n%s", w.Header(), w.Body)
	}
}

func TestTrafficGapsAndStale(t *testing.T) {
	l := newTrafficLab(t)
	start := time.Now().Add(-3 * time.Hour)
	l.measure(start, 3)
	l.measure(start.Add(time.Hour), 3)
	var got struct {
		Points []([]float64)
		Stale  bool
		Stats  struct{ Measured float64 }
	}
	l.call("mgr", "GET", "/traffic/ports/1", nil, &got)
	if len(got.Points) != 4 || got.Points[2][0]-got.Points[1][0] < 3000 || !got.Stale {
		t.Errorf("%+v", got)
	}
	for _, p := range got.Points {
		if p[1] == 0 {
			t.Error("a gap became zero")
		}
	}
	var switches struct{ Items []TrafficSwitch }
	l.call("op", "GET", "/traffic/collection", nil, &switches)
	if len(switches.Items) != 2 || switches.Items[0].State != "stale" || switches.Items[1].State != "unset" || switches.Items[0].Ports != 6 {
		t.Errorf("%+v", switches)
	}
	var scopes TrafficScopes
	l.call("op", "GET", "/traffic/scopes", nil, &scopes)
	if scopes.Unread != 1 || !scopes.Exchange || !scopes.Ranking || len(scopes.VLANs) != 2 || len(scopes.CoreLinks) != 1 || len(scopes.Switches) != 2 {
		t.Errorf("%+v", scopes)
	}
}

// The table of section 3 of the specification: own and foreign graphs of
// members for each setting, by both ways to ask.
func TestTrafficAccess(t *testing.T) {
	l := newTrafficLab(t)
	users := []string{"", "view", "mgr", "op"}
	code := func(user, path string) int {
		c := l.raw(user, "GET", path, nil).Code
		if c == 401 && user == "" {
			c = 403
		}
		return c
	}
	member := func(id, port, link int) []string {
		return []string{fmt.Sprintf("/traffic/members/%d", id), fmt.Sprintf("/traffic/members/%d/ports", id), fmt.Sprintf("/traffic/ports/%d", port), fmt.Sprintf("/traffic/links/%d", link),
			fmt.Sprintf("/grapher/customer?type=json&id=%d", id), fmt.Sprintf("/grapher/virtualinterface?type=log&id=%d", port), fmt.Sprintf("/grapher/physicalinterface?type=csv&id=%d", link), fmt.Sprintf("/grapher/customer?type=png&id=%d", id)}
	}
	for level, want := range map[string][2][4]int{ // own, then foreign, for each user
		"public": {{200, 200, 200, 200}, {200, 200, 200, 200}}, "own": {{403, 200, 200, 200}, {403, 403, 403, 200}},
		"viewer": {{403, 200, 200, 200}, {403, 200, 200, 200}}, "manager": {{403, 200, 200, 200}, {403, 403, 200, 200}},
	} {
		l.audience("members", level)
		for i, user := range users {
			for foreign, paths := range [][]string{member(2, 1, 1), member(3, 2, 3)} {
				for _, path := range paths {
					if c := code(user, path); c != want[foreign][i] {
						t.Errorf("%s, %q: %s gives %d, want %d", level, user, path, c, want[foreign][i])
					}
				}
			}
			if c := code(user, "/traffic/ranking"); c != want[1][i] {
				t.Errorf("%s, %q: ranking gives %d", level, user, c)
			}
		}
	}
	shared := map[string][]string{
		"exchange": {"/traffic/exchange", "/grapher/ixp?type=json"}, "infrastructures": {"/traffic/infrastructures/1", "/grapher/infrastructure?id=1&type=json"}, "facilities": {"/traffic/facilities/1", "/grapher/location?id=1&type=json"},
		"switches": {"/traffic/switches/1", "/grapher/switch?id=1&type=json"}, "vlans": {"/traffic/vlans/1", "/grapher/vlan?id=1&type=json"}, "core": {"/traffic/core-links/1", "/traffic/core-links/1?side=b&link=1", "/grapher/corebundle?id=1&type=json"},
	}
	for level, want := range map[string][4]int{"public": {200, 200, 200, 200}, "viewer": {403, 200, 200, 200}, "manager": {403, 403, 200, 200}, "operator": {403, 403, 403, 200}} {
		for key, paths := range shared {
			l.audience(key, level)
			for i, user := range users {
				for _, path := range paths {
					if c := code(user, path); c != want[i] {
						t.Errorf("%s %s, %q: %s gives %d, want %d", key, level, user, path, c, want[i])
					}
				}
			}
		}
	}
	// Whatever is public, some things never are.
	for key := range shared {
		l.audience(key, "public")
	}
	for path, want := range map[string]int{
		"/traffic/vlans/2": 403, "/grapher/vlan?id=2&type=json": 403, "/traffic/exchange?category=errors": 403, "/traffic/exchange?category=broadcasts": 200, "/traffic/infrastructures/1?category=discards": 403, "/grapher/ixp?category=errs&type=json": 403, "/grapher/infrastructure?id=1&category=discs&type=log": 403,
		"/traffic/core-links/1?category=errors": 403, "/traffic/core-links/1?category=packets": 200, "/traffic/switches/1?category=errors": 200, "/traffic/switch-ports/1": 403, "/traffic/utilisation": 403, "/traffic/collection": 403,
	} {
		for _, user := range []string{"", "mgr"} {
			if c := code(user, path); c != want {
				t.Errorf("%q: %s gives %d, want %d", user, path, c, want)
			}
		}
		if c := code("op", path); c != 200 {
			t.Errorf("operator: %s gives %d", path, c)
		}
	}
	// The list to choose from holds the same and nothing more.
	var scopes TrafficScopes
	l.call("", "GET", "/traffic/scopes", nil, &scopes)
	if len(scopes.VLANs) != 1 || scopes.Member != 0 || scopes.Unread != 0 || !scopes.Exchange {
		t.Errorf("visitor: %+v", scopes)
	}
	l.audience("exchange", "operator")
	l.audience("switches", "operator")
	l.audience("members", "own")
	l.call("view", "GET", "/traffic/scopes", nil, &scopes)
	if scopes.Exchange || len(scopes.Switches) != 0 || scopes.Member != 2 || scopes.Ranking {
		t.Errorf("member: %+v", scopes)
	}
}

// Offboarding says that there is a history, which nobody can open afterwards.
func TestTrafficOffboarding(t *testing.T) {
	l := newTrafficLab(t)
	l.measure(time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC), 3)
	for member, want := range map[int]string{2: "2026-03-04 since false", 4: ""} {
		var out struct{ Items []MemberHolding }
		l.call("op", "GET", fmt.Sprintf("/members/%d/offboarding", member), nil, &out)
		got := ""
		for _, x := range out.Items {
			if x.Kind == "traffic" {
				got = fmt.Sprint(x.Items[0].Label, " ", x.Items[0].State, " ", x.Blocks)
			}
		}
		if got != want {
			t.Errorf("member %d: %q, want %q", member, got, want)
		}
	}
	// Closing a membership does not depend on the measurements.
	l.Traffic.Close()
	if c := l.call("op", "GET", "/members/2/offboarding", nil, nil); c != 200 {
		t.Errorf("without the file of the measurements: %d", c)
	}
}

func (l *trafficLab) get(user, key, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	if user != "" {
		r.AddCookie(&http.Cookie{Name: "peerloom", Value: l.cookie[user]})
	}
	if key != "" {
		r.Header.Set("X-IXP-Manager-API-Key", key)
	}
	w := httptest.NewRecorder()
	l.h.ServeHTTP(w, r)
	return w
}

func TestTrafficGrapher(t *testing.T) {
	l := newTrafficLab(t)
	if w := l.get("op", "", "/grapher/ixp?type=log"); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("no data: %d %s", w.Code, w.Body)
	}
	var j struct {
		Class, Identifier, Backend string
		BaseURL                    string `json:"base_url"`
		URLs                       map[string]string
		Statistics                 map[string]any
		Params                     map[string]any
		Supports                   map[string]map[string]string
	}
	if err := json.Unmarshal(l.get("op", "", "/grapher/ixp?type=json").Body.Bytes(), &j); err != nil || j.Statistics["totalin"] != 0.0 || j.Statistics["maxinat"] != nil {
		t.Errorf("no data: %v %v", j.Statistics, err)
	}
	l.measure(time.Now().Add(-20*time.Minute), 5)

	w := l.get("mgr", "", "/grapher/customer?type=log&period=nonsense") // the reader's own member
	var rows [][]float64
	if json.Unmarshal(w.Body.Bytes(), &rows); w.Code != 200 || len(rows) != 4 || len(rows[0]) != 5 || rows[0][1] != 240e6 || rows[3][4] != 120e6 || rows[0][0] >= rows[1][0] {
		t.Errorf("log: %d %s", w.Code, w.Body)
	}
	h := w.Header()
	if h.Get("Content-Type") != "application/json" || h.Get("Content-Disposition") != `inline; filename="grapher-snmp-bits-day-all.log"` || h.Get("Expires") == "" || h.Get("Cache-Control") != "private, max-age=300" {
		t.Errorf("headers: %v", h)
	}
	w = l.get("op", "", "/grapher/corebundle?id=1&side=b&type=json&category=bits&period=week")
	if err := json.Unmarshal(w.Body.Bytes(), &j); err != nil || j.Class != "corebundle" || j.Identifier != "cb-aggregate-00001-sideb" || j.Statistics["averagein"] != 960e6 || j.Statistics["totalin"] != 960e6*1200 || j.Params["side"] != "b" || j.Params["period"] != "week" ||
		j.URLs["log"] != "https://ixp.example.net/grapher/corebundle?category=bits&id=1&period=week&protocol=all&side=b&type=log" || j.Backend != "snmp" || j.Supports["types"]["png"] != "png" {
		t.Errorf("json: %v %s", err, w.Body)
	}
	// A link the answer names must work, for every kind of graph.
	for path, name := range map[string]string{"switch?id=1": "switch00001", "infrastructure?id=1": "infrastructure001", "ixp?id=7": "ixp001", "location?id=1": "location00001", "vlan?id=1": "vlan00001", "customer?id=2": "aggregate-00002", "physicalinterface?id=1": "pi00001", "virtualinterface?id=1": "vi00001",
		"virtualinterface?id=2": "pi00003"} { // one link only: the graph of that link
		if err := json.Unmarshal(l.get("op", "", "/grapher/"+strings.Replace(path, "?", "?type=json&", 1)).Body.Bytes(), &j); err != nil || j.Identifier != name {
			t.Errorf("%s: %s %v", path, j.Identifier, err)
			continue
		}
		for kind, url := range j.URLs {
			w := l.get("op", "", strings.TrimPrefix(url, "https://ixp.example.net"))
			if w.Code != 200 || w.Body.Len() == 0 {
				t.Errorf("%s as %s: %d", path, kind, w.Code)
			}
		}
	}
	w = l.get("op", "", "/grapher/ixp") // a picture unless something else is asked for
	if img, err := png.Decode(bytes.NewReader(w.Body.Bytes())); w.Header().Get("Content-Type") != "image/png" || err != nil || img.Bounds().Dx() != 880 {
		t.Errorf("png: %v %v", w.Header(), err)
	}
	if w = l.get("op", "", "/grapher/customer?id=2&type=svg&theme=dark"); w.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(w.Body.String(), "Example · ") || strings.Contains(w.Body.String(), "NaN") {
		t.Errorf("svg: %v %s", w.Header(), w.Body)
	}

	if w = l.get("op", "", "/grapher/ixp?type=svg&lang=zh"); !strings.Contains(w.Body.String(), "峰值") || strings.Contains(w.Body.String(), "Highest") {
		t.Errorf("Chinese picture: %s", w.Body)
	}

	for path, want := range map[string]int{
		"/grapher/customer?id=99": 404, "/grapher/switch": 404, "/grapher/nothing?id=1": 404, "/grapher/customer": 404, "/grapher/corebundle?id=1&side=c": 404, "/grapher/p2p?svli=1&dvli=99": 404, "/grapher/trunk?id=x": 501, "/grapher/latency?id=1": 404,
		"/grapher/ixp?protocol=ipv6": 501, "/grapher/ixp?period=hour&type=json": 200, "/grapher/ixp?period=hour&strict=1": 422, "/grapher/ixp?type=rrd&strict=1": 501, "/grapher/ixp?type=rrd": 501, "/grapher/ixp?start=5&end=6&strict=1": 422,
		fmt.Sprintf("/grapher/ixp?type=json&strict=1&start=%d", time.Now().Unix()-7200): 200,
	} {
		w := l.get("op", "", path)
		if w.Code != want || want >= 400 && !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Errorf("%s: %d want %d", path, w.Code, want)
		}
	}
	// Keys stand for their owner; a wrong one is not a visitor.
	if w := l.get("", l.apiKey(2), "/grapher/customer?type=log"); w.Code != 200 {
		t.Errorf("own graph by key: %d %s", w.Code, w.Body)
	}
	if w := l.get("", l.apiKey(2), "/grapher/customer?type=log&id=3"); w.Code != 403 {
		t.Errorf("another member's graph by key: %d", w.Code)
	}
	l.audience("exchange", "public")
	if w := l.get("", "wrong-key", "/grapher/ixp"); w.Code != 401 {
		t.Errorf("wrong key: %d", w.Code)
	}
	if w := l.get("", "", "/grapher/ixp?type=json"); w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Errorf("public graph: %d %v", w.Code, w.Header())
	}
	// A second factor that is still missing makes nobody a member.
	l.exec(`INSERT INTO totp (user_id, secret_enc, enabled) VALUES (2, 'x', 1); UPDATE sessions SET second_factor = 0`)
	if w := l.get("mgr", "", "/grapher/customer?type=log&id=2"); w.Code != 403 {
		t.Errorf("half signed in: %d", w.Code)
	}
}

func TestTrafficRanking(t *testing.T) {
	l := newTrafficLab(t)
	var got struct {
		Page[TrafficRank]
		Days       []string
		Day, First string
		Sum        struct{ In, Out float64 }
	}
	if c := l.call("op", "GET", "/traffic/ranking", nil, &got); c != 200 || got.Day != "" || got.Items == nil {
		t.Errorf("no day yet: %d %+v", c, got)
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	l.measure(today.Add(-40*time.Hour), 5)
	trafficWeight[3] = 5
	defer func() { trafficWeight[3] = 40 }()
	l.measure(today.Add(-16*time.Hour), 5)
	if _, err := l.Traffic.Maintain(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	l.call("op", "GET", "/traffic/ranking", nil, &got)
	day := today.AddDate(0, 0, -1).Format("2006-01-02")
	if got.Day != day || got.First != day || got.Total != 2 || len(got.Days) != 2 || got.Items[0].MemberID != 2 || got.Items[0].Rank != 1 || got.Items[0].Total != (TrafficPair{30e6 * 1200, 15e6 * 1200}) || got.Items[0].Before != got.Items[0].Sum || got.Items[1].MemberID != 3 ||
		got.Items[0].Average.In != 240e6 || got.Items[0].Peak.In != 240e6 || got.Sum.In != 35e6*1200 || got.Items[0].Share < 0.85 || got.Items[0].Share > 0.86 {
		t.Errorf("%+v", got)
	}
	l.call("op", "GET", "/traffic/ranking?day="+today.AddDate(0, 0, -2).Format("2006-01-02")+"&sort=in", nil, &got)
	if got.Items[0].MemberID != 2 || got.Items[0].Rank != 2 || got.Items[1].MemberID != 3 {
		t.Errorf("the day before, smallest first: %+v", got.Items)
	}
	l.call("op", "GET", "/traffic/ranking?period=week&q=as64501", nil, &got)
	if got.Total != 1 || got.Items[0].MemberID != 3 || got.Items[0].Total.In != 45e6*1200 || got.Items[0].Rank != 2 {
		t.Errorf("week: %+v", got.Items)
	}
	for q, field := range map[string]string{"day=yesterday": "day", "period=x": "period", "category=x": "category"} {
		var f failure
		if c := l.call("op", "GET", "/traffic/ranking?"+q, nil, &f); c != 422 || f.Error.Fields[field] == "" {
			t.Errorf("%s: %d", q, c)
		}
	}
	l.call("op", "GET", "/traffic/ranking?category=errors&size=1", nil, &got)
	if len(got.Items) != 1 || got.Total != 2 || got.Items[0].Sum != 0 {
		t.Errorf("errors: %+v", got)
	}
}

func TestTrafficUtilisation(t *testing.T) {
	l := newTrafficLab(t)
	l.measure(time.Now().Add(-20*time.Minute), 5)
	var got Page[TrafficUse]
	if c := l.call("op", "GET", "/traffic/utilisation?period=day", nil, &got); c != 200 || got.Total != 4 {
		t.Fatalf("%d %+v", c, got)
	}
	list := func(query string) string {
		t.Helper()
		if c := l.call("op", "GET", "/traffic/utilisation?period=day"+query, nil, &got); c != 200 {
			t.Fatalf("%s: %d", query, c)
		}
		names := []string{}
		for _, v := range got.Items {
			names = append(names, fmt.Sprintf("%s%d%s %v", v.Kind, v.ID, v.Side, v.Percent))
		}
		return strings.Join(names, ", ")
	}
	// The two links of port 1 count together, against both speeds together.
	if s := list(""); s != "core1b 96, core1a 64, port2 32, port1 12" {
		t.Errorf("order: %s", s)
	}
	lag := got.Items[3]
	if lag.Capacity != 2e9 || lag.Peak.In != 240e6 || lag.Current.In != 240e6 || lag.Busiest != "sw1 Et2" || lag.BusiestUse != 16 || lag.Name != "Example" || len(lag.Links) != 2 || lag.Facility != "North House" {
		t.Errorf("LAG: %+v", lag)
	}
	l.exec(`UPDATE port_links SET rate_limit_mbps = 400 WHERE id = 3`) // an agreed limit is what counts
	for query, want := range map[string]string{"&kind=port": "port2 80, port1 12", "&least=70": "core1b 96, port2 80", "&least=15&sort=percent": "port1 12, core1a 64, port2 80, core1b 96", "&q=other": "port2 80", "&q=et4": "core1a 64", "&size=1&page=2": "port2 80"} {
		if s := list(query); s != want {
			t.Errorf("%s: %s, want %s", query, s, want)
		}
	}
	for q, field := range map[string]string{"period=x": "period", "kind=x": "kind", "least=-1": "least", "least=NaN": "least"} {
		var f failure
		if c := l.call("op", "GET", "/traffic/utilisation?"+q, nil, &f); c != 422 || f.Error.Fields[field] == "" {
			t.Errorf("%s: %d", q, c)
		}
	}
}

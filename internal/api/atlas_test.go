package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"peerloom/internal/atlas"
	"peerloom/internal/jobs"
)

// fakeRIPE behaves like RIPE Atlas as far as Peerloom uses it.
type fakeRIPE struct {
	t      *testing.T
	probes map[string]string // by query, such as "asn_v4=64500"; what the list holds
	paths  map[string]string // by target address; the results
	page   int               // probes on one page, 0 for all

	started  []string // "asn target family"
	state    map[string]string
	of       map[string]string
	about    map[string]string // descriptions
	stopped  []string
	asked    int
	fail     func(*http.Request) (int, string) // answers instead, unless it returns 0
	offline  bool
	finished bool // what is started is over at once
}

func (f *fakeRIPE) RoundTrip(r *http.Request) (*http.Response, error) {
	f.asked++
	if f.offline {
		return nil, errors.New("connect: network is unreachable")
	}
	if r.URL.Scheme+"://"+r.URL.Host != "https://atlas.ripe.net" || r.Header.Get("User-Agent") != "Peerloom" {
		f.t.Errorf("asked %s as %q", r.URL, r.Header.Get("User-Agent"))
	}
	if strings.Contains(r.URL.RawQuery, "key") {
		f.t.Error("the key is part of an address")
	}
	answer := func(status int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Status: fmt.Sprint(status, " ", http.StatusText(status)), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}
	if f.fail != nil {
		if status, body := f.fail(r); status != 0 {
			return answer(status, body)
		}
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v2")
	keyed := r.Method != "GET"
	if got := r.Header.Get("Authorization"); keyed && got != "Key atlas-key" || !keyed && got != "" {
		f.t.Errorf("%s %s with %q", r.Method, path, got)
	}
	id := strings.Trim(strings.TrimSuffix(strings.TrimPrefix(path, "/measurements/"), "results/"), "/")
	switch {
	case r.Method == "GET" && path == "/probes/":
		q := r.URL.Query()
		name := "asn_v4=" + q.Get("asn_v4")
		if q.Get("asn_v4") == "" {
			name = "asn_v6=" + q.Get("asn_v6")
		}
		if q.Get("is_public") != "true" || q.Get("status") != "1" {
			f.t.Errorf("asked for %s", r.URL.RawQuery)
		}
		var all []json.RawMessage
		if s := f.probes[name]; s != "" {
			if err := json.Unmarshal([]byte("["+s+"]"), &all); err != nil {
				f.t.Fatal(err)
			}
		}
		count, next := len(all), "null"
		if f.page > 0 {
			var n int
			fmt.Sscan(q.Get("page"), &n)
			from := min((n-1)*f.page, count)
			all = all[from:min(from+f.page, count)]
			if n*f.page < count {
				next = `"https://atlas.ripe.net/api/v2/probes/?page=` + fmt.Sprint(n+1) + `"`
			}
		}
		b, _ := json.Marshal(append([]json.RawMessage{}, all...))
		return answer(200, fmt.Sprintf(`{"count":%d,"next":%s,"previous":null,"results":%s}`, count, next, b))
	case r.Method == "POST" && path == "/measurements/":
		var in struct {
			Definitions []struct {
				Type, Protocol, Target, Description string
				AF                                  int
				OneOff                              bool `json:"is_oneoff"`
				Public                              bool `json:"is_public"`
			}
			Probes []struct {
				Requested int
				Type      string
				Value     int64
			}
			OneOff bool `json:"is_oneoff"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Definitions) != 1 || len(in.Probes) != 1 {
			f.t.Fatalf("started with %+v %v", in, err)
		}
		d, p := in.Definitions[0], in.Probes[0]
		if d.Type != "traceroute" || d.Protocol != "ICMP" || !d.OneOff || !in.OneOff || !d.Public || p.Requested != 1 || p.Type != "asn" || strings.Contains(d.Description, "Test IX") {
			f.t.Errorf("started %+v %+v", d, p)
		}
		f.started = append(f.started, fmt.Sprint(p.Value, " ", d.Target, " ", d.AF))
		n := fmt.Sprint(7000 + len(f.started))
		f.state[n], f.of[n], f.about[n] = "Specified", d.Target, d.Description
		if f.finished {
			f.state[n] = "Stopped"
		}
		return answer(201, `{"measurements":[`+n+`]}`)
	case r.Method == "GET" && path == "/measurements/":
		found := []string{}
		for n, about := range f.about {
			if strings.Contains(about, r.URL.Query().Get("search")) {
				found = append(found, fmt.Sprintf(`{"id":%s,"description":%q}`, n, about))
			}
		}
		return answer(200, fmt.Sprintf(`{"count":%d,"next":null,"results":[%s]}`, len(found), strings.Join(found, ",")))
	case f.state[id] == "":
		return answer(404, `{"error":{"status":404,"title":"Not Found","detail":"Not found."}}`)
	case r.Method == "DELETE":
		f.stopped = append(f.stopped, id)
		f.state[id] = "Forced to stop"
		return answer(204, "")
	case strings.HasSuffix(path, "/results/"):
		if s, ok := f.paths[f.of[id]]; ok {
			return answer(200, s)
		}
		return answer(200, "[]")
	}
	return answer(200, `{"id":`+id+`,"status":{"id":1,"name":"`+f.state[id]+`"}}`)
}

// trace is what a probe reports about a path over these routers. "*" is one
// that does not answer.
func trace(hops ...string) string {
	out := []string{}
	for i, ip := range hops {
		three := `{"x":"*"},{"x":"*"},{"x":"*"}`
		if ip != "*" {
			three = fmt.Sprintf(`{"from":%q,"rtt":%d.5,"ttl":64,"size":28},{"x":"*"},{"from":%q,"rtt":%d.25,"ttl":64,"size":28}`, ip, i+1, ip, i+1)
		}
		out = append(out, fmt.Sprintf(`{"hop":%d,"result":[%s]}`, i+1, three))
	}
	return `[{"prb_id":1001,"from":"198.51.100.7","af":4,"proto":"ICMP","result":[` + strings.Join(out, ",") + `]}]`
}

func fakeProbe(id int, v4, v6 string, more string) string {
	quoted := func(s string) string {
		if s == "" {
			return "null"
		}
		return `"` + s + `"`
	}
	if more == "" {
		more = `"is_anchor":false,"tags":[]`
	}
	return fmt.Sprintf(`{"id":%d,"address_v4":%s,"address_v6":%s,"is_public":true,"status":{"id":1,"name":"Connected"},"last_connected":1767225600,%s}`, id, quoted(v4), quoted(v6), more)
}

// atlasLab has four members on a peering LAN and one on another; all but member 5
// have a probe for IPv4.
func atlasLab(t *testing.T) (*harness, *fakeRIPE) {
	h := newHarness(t)
	if _, err := h.DB.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (4,'Third Net','third','Third','full',64502),(5,'Bare Net','bare','Bare','full',64503),(6,'Far Net','far','Far','full',64504),(7,'Left Net','left','Left','full',64505),(8,'Assoc','assoc','Assoc','associate',64506);
		UPDATE members SET left_on = '2020-01-01' WHERE id = 7;
		INSERT INTO infrastructures (id,name,short_name,is_primary) VALUES (1,'One','one',1); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering LAN',10,'lan'),(2,1,'Second LAN',20,'lan2'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (3,1,'Private LAN',30,'p',1,0);
		INSERT INTO subnets (vlan_id,family,prefix) VALUES (1,4,'192.0.2.0/25'),(2,4,'192.0.2.128/25'),(3,4,'10.9.0.0/24'),(1,6,'2001:db8:1::/64');
		INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','f'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R'); INSERT INTO vendors (id,name) VALUES (1,'V'); INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'s','s');
		INSERT INTO switch_ports (id,switch_id,name) VALUES (1,1,'1'),(2,1,'2');
		INSERT INTO jobs (name, every_seconds, next_run_at) VALUES ('atlas-probes',604800,'2099-01-01T00:00:00.000Z'),('atlas-runs',300,'2099-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ port, member, vlan, host int }{{2, 2, 1, 2}, {3, 3, 1, 3}, {4, 4, 1, 4}, {5, 5, 1, 5}, {6, 6, 2, 130}, {7, 7, 1, 7}, {8, 3, 2, 131}, {9, 6, 3, 0}} {
		ip, six := fmt.Sprintf("192.0.2.%d", x.host), fmt.Sprintf("2001:db8:%d::%d", x.vlan, x.host)
		if x.vlan == 3 {
			ip = "10.9.0.6"
		}
		for _, q := range []string{fmt.Sprintf(`INSERT INTO ports (id,member_id) VALUES (%d,%d)`, x.port, x.member),
			fmt.Sprintf(`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (%d,%d,4,'%s',randomblob(16)),(%d,%d,6,'%s',randomblob(16))`, x.port, x.vlan, ip, 100+x.port, x.vlan, six),
			fmt.Sprintf(`INSERT INTO port_vlans (port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,ipv6_id) VALUES (%d,%d,1,%d,%d,%d)`, x.port, x.vlan, x.port, x.port%2, 100+x.port)} {
			if _, err := h.DB.Exec(q); err != nil {
				t.Fatal(q, err)
			}
		}
	}
	if _, err := h.DB.Exec(`INSERT INTO port_links (port_id,switch_port_id,state) VALUES (2,1,'connected'),(3,2,'awaitingxconnect')`); err != nil {
		t.Fatal(err)
	}
	f := &fakeRIPE{t: t, state: map[string]string{}, of: map[string]string{}, about: map[string]string{}, paths: map[string]string{}, probes: map[string]string{
		"asn_v4=64500": fakeProbe(1001, "198.51.100.7", "2001:db8:a::7", "") + "," + fakeProbe(1002, "198.51.100.8", "", `"is_anchor":true,"tags":[{"slug":"home"}]`),
		"asn_v6=64500": fakeProbe(1001, "198.51.100.7", "2001:db8:a::7", ""),
		"asn_v4=64501": fakeProbe(1003, "203.0.113.9", "2001:db8:b::9", ""),
		"asn_v6=64501": fakeProbe(1003, "203.0.113.9", "2001:db8:b::9", `"is_anchor":false,"tags":[{"slug":"system-ipv6-doesnt-work"}]`),
		"asn_v4=64502": fakeProbe(1004, "198.18.0.4", "", ""),
		"asn_v4=64503": fakeProbe(1005, "198.18.0.5", "", `"is_anchor":false,"tags":[{"slug":"system-ipv4-doesnt-work"}]`),
		"asn_v4=64504": fakeProbe(1006, "198.18.0.6", "", ""),
	}}
	h.Atlas = f
	return h, f
}

func (h *harness) atlasKey() {
	h.t.Helper()
	if c := h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"atlas.apiKey": "atlas-key"}}, nil); c != 200 {
		h.t.Fatalf("store the key: %d", c)
	}
}

// job runs one job and returns what it says, or the code of its failure.
func (h *harness) atlasJob(name string) string {
	h.t.Helper()
	for _, j := range h.AtlasJobs() {
		if j.Name == name {
			said, err := j.Run(h.t.Context())
			if p := (*jobs.Problem)(nil); errors.As(err, &p) {
				return "failed " + p.String()
			} else if err != nil {
				h.t.Fatal(err)
			}
			return said
		}
	}
	h.t.Fatal("no job", name)
	return ""
}

func (h *harness) atlasText(query string, args ...any) (s string) {
	h.t.Helper()
	if err := h.DB.QueryRow(query, args...).Scan(&s); err != nil {
		h.t.Fatal(query, err)
	}
	return s
}

const atlasKept = `SELECT coalesce(group_concat(x, ' '), '') FROM (SELECT member_id || ':' || probe || iif(ipv4, '/4', '') || iif(ipv6, '/6', '') || iif(anchor, 'a', '') AS x FROM atlas_probes ORDER BY member_id, probe)`

// Which probes stand in the networks of members, and what happens when RIPE
// does not say.
func TestAtlasProbes(t *testing.T) {
	h, f := atlasLab(t)
	if said := h.atlasJob("atlas-probes"); !strings.Contains(said, "atlas_off") || f.asked != 0 {
		t.Fatalf("without a key: %s, asked %d times", said, f.asked)
	}
	var state AtlasState
	if h.call("op", "GET", "/atlas/state", nil, &state); state.Ready || state.ReadAt != "" {
		t.Errorf("without a key: %+v", state)
	}
	h.atlasKey()
	f.page = 1 // every list comes in pages
	if said := h.atlasJob("atlas-probes"); !strings.Contains(said, `{"code":"atlas_probes_read","counts":[{"name":"probes","n":6},{"name":"members","n":5},{"name":"asked","n":5},{"name":"failed","n":0}]}`) {
		t.Error(said)
	}
	const all = "2:1001/4/6 2:1002/4a 3:1003/4 4:1004/4 5:1005 6:1006/4" // nobody who has left, no associate
	if got := h.atlasText(atlasKept); got != all {
		t.Errorf("probes: %s", got)
	}
	var list Page[AtlasProbe]
	if h.call("op", "GET", "/atlas/probes?works=6", nil, &list); list.Total != 1 || list.Items[0].Probe != 1001 || list.Items[0].Member != "Example" || list.Items[0].LastSeen != "2026-01-01T00:00:00Z" {
		t.Errorf("with IPv6: %+v", list)
	}
	for q, want := range map[string]int{"AS64501": 1, "Example": 2, "1004": 1, "198.51": 2, "zzz": 0} {
		if h.call("op", "GET", "/atlas/probes?sort=-probe&q="+q, nil, &list); list.Total != want {
			t.Errorf("search %s: %d", q, list.Total)
		}
	}
	if h.call("op", "GET", "/atlas/state", nil, &state); !state.Ready || state.Probes != 6 || state.Members != 5 || state.Asked != 5 || state.ReadAt == "" || state.Price != 60 {
		t.Errorf("state: %+v", state)
	}

	// One of several is gone, another member gets one. An answer for one network
	// that makes no sense leaves that member as it was.
	f.probes["asn_v4=64500"], f.probes["asn_v4=64504"] = fakeProbe(1002, "198.51.100.8", "", ""), ""
	f.fail = func(r *http.Request) (int, string) {
		if r.URL.Query().Get("asn_v4") == "64501" {
			return 200, `<html>`
		}
		return 0, ""
	}
	if said := h.atlasJob("atlas-probes"); !strings.Contains(said, `{"name":"failed","n":1}`) {
		t.Error(said)
	}
	if got := h.atlasText(atlasKept); got != "2:1001/6 2:1002/4 3:1003/4 4:1004/4 5:1005" {
		t.Errorf("after a change: %s", got)
	}
	// Half a list would look as if somebody had taken probes away.
	f.fail = func(r *http.Request) (int, string) { return 200, `{"count":2,"next":null,"results":[]}` }
	if said := h.atlasJob("atlas-probes"); !strings.HasPrefix(said, `failed {"code":"atlas_unread"`) || !strings.Contains(said, "not complete") {
		t.Errorf("half a list: %s", said)
	}
	f.fail, f.offline, f.asked = nil, true, 0
	if said := h.atlasJob("atlas-probes"); !strings.HasPrefix(said, `failed {"code":"atlas_unread"`) || f.asked != 1 {
		t.Errorf("offline: %s after %d requests", said, f.asked)
	}
	if got := h.atlasText(atlasKept); got != "2:1001/6 2:1002/4 3:1003/4 4:1004/4 5:1005" {
		t.Errorf("after failures: %s", got)
	}
	// Probes belong to the AS number.
	if _, err := h.DB.Exec(`UPDATE members SET asn = 64999 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if got := h.atlasText(atlasKept); got != "3:1003/4 4:1004/4 5:1005" {
		t.Errorf("another AS number: %s", got)
	}
	for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403} {
		if c := h.call(user, "GET", "/atlas/probes", nil, nil); c != want {
			t.Errorf("as %q: %d", user, c)
		}
	}
}

// A run from the form to the matrix: who can take part, what it costs, what is
// sent, and what the paths say.
func TestAtlasRun(t *testing.T) {
	h, f := atlasLab(t)
	in := map[string]any{"vlanId": 1, "family": 4, "members": []int{2, 3, 4}}
	if c := h.call("op", "POST", "/atlas/runs", in, nil); c != 409 {
		t.Errorf("without a key: %d", c)
	}
	h.atlasKey()
	h.atlasJob("atlas-probes")
	var options struct {
		VLANs   []struct{ ID int64 }
		Members []AtlasMember
		Without int
	}
	h.call("op", "GET", "/atlas/options?vlan=1&family=4", nil, &options)
	if got := fmt.Sprint(options); got != "{[{1} {2}] [{2 Example example 64500 2 false} {3 Other other 64501 1 true} {4 Third third 64502 1 true}] 1}" {
		t.Errorf("options: %s", got)
	}
	h.call("op", "GET", "/atlas/options?vlan=1&family=6", nil, &options)
	if len(options.Members) != 0 || options.Without != 2 { // 3 has IPv6 there, but its probe has none that works; 2 has the probe only
		t.Errorf("options for IPv6: %+v", options)
	}
	if h.call("op", "GET", "/atlas/options?vlan=3&family=4", nil, &options); len(options.Members) != 0 {
		t.Errorf("a private VLAN: %+v", options)
	}
	for _, c := range []struct {
		change map[string]any
		field  string
		code   string
	}{
		{obj{"members": []int{2}}, "members", "atlas_two"}, {obj{"members": []int{}}, "members", "atlas_two"}, {obj{"members": []int{2, 3, 5}}, "members", "atlas_no_probe"}, {obj{"vlanId": 3}, "vlanId", "required"}, {obj{"family": 5}, "family", "required"},
		{obj{"at": "2020-01-01T00:00:00Z"}, "at", "atlas_past"}, {obj{"at": "tomorrow"}, "at", "atlas_time"}, {obj{"at": "2999-01-01T00:00:00Z"}, "at", "atlas_far"},
	} {
		var bad failure
		if got := h.call("op", "POST", "/atlas/runs", portsWith(in, c.change), &bad); got != 422 || bad.Error.Fields[c.field] != c.code {
			t.Errorf("%v: %d %+v", c.change, got, bad)
		}
	}
	h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"atlas.maxCredits": 359}}, nil)
	var bad failure
	if c := h.call("op", "POST", "/atlas/runs", in, &bad); c != 422 || bad.Error.Fields["members"] != "atlas_expensive" {
		t.Errorf("over the limit: %d %+v", c, bad)
	}
	h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"atlas.maxCredits": 360}}, nil)

	// A round of the job is under way, and has to be followed by another.
	if _, err := h.DB.Exec(`UPDATE jobs SET lease_until = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '+50 seconds') WHERE name = 'atlas-runs'`); err != nil {
		t.Fatal(err)
	}
	f.asked = 0
	var run AtlasRun
	if c := h.call("op", "POST", "/atlas/runs", in, &run); c != 201 || run.State != "waiting" || run.Total != 6 || run.Members != 3 || run.CreatedBy != "op" || run.VLAN != "Peering LAN" || f.asked != 0 {
		t.Fatalf("start: %d %+v, asked %d", c, run, f.asked)
	}
	if h.atlasText(`SELECT requested_at IS NOT NULL FROM jobs WHERE name = 'atlas-runs'`) != "1" {
		t.Error("the job was not asked for")
	}
	if log := h.atlasText(`SELECT summary || changes FROM audit_log WHERE entity = 'atlas_run'`); !strings.Contains(log, "Peering LAN, IPv4") || !strings.Contains(log, `"credits":[null,360]`) || !strings.Contains(log, `"members":[null,["Example","Other","Third"]]`) {
		t.Errorf("audit: %s", log)
	}

	if said := h.atlasJob("atlas-runs"); !strings.Contains(said, `{"name":"sent","n":6}`) {
		t.Error(said)
	}
	// Both directions of a pair follow each other, and the anchor is the target.
	if got := strings.Join(f.started, ", "); got != "64500 203.0.113.9 4, 64501 198.51.100.8 4, 64501 198.18.0.4 4, 64502 203.0.113.9 4, 64502 198.51.100.8 4, 64500 198.18.0.4 4" {
		t.Errorf("started: %s", got)
	}
	f.state["7001"] = "Ongoing"
	h.atlasJob("atlas-runs")
	if got := h.atlasText(`SELECT group_concat(state, ' ') FROM atlas_measurements`); got != "running sent sent sent sent sent" || len(f.started) != 6 {
		t.Errorf("states: %s, started %d", got, len(f.started))
	}
	var bads failure
	if c := h.call("op", "DELETE", fmt.Sprint("/atlas/runs/", run.ID), nil, &bads); c != 409 || bads.Error.Code != "atlas_running" {
		t.Errorf("delete a run that is not over: %d %+v", c, bads)
	}
	if c := h.call("op", "DELETE", "/vlans/1", nil, &bads); c != 409 {
		t.Errorf("delete its VLAN: %d", c)
	}

	// 2 to 3 over the LAN, 3 to 2 around it, 3 to 4 through another VLAN of the
	// exchange, 4 to 3 over an address there that nobody has, 4 to 2 in silence,
	// 2 to 4 without a report.
	ways := map[string]string{"7001": trace("198.51.100.1", "*", "192.0.2.3", "203.0.113.9"), "7002": trace("203.0.113.1", "10.9.0.6", "198.51.100.8"), "7003": trace("203.0.113.1", "192.0.2.130", "198.18.0.4"),
		"7004": trace("198.18.0.1", "192.0.2.77"), "7005": trace("*", "*"), "7006": `[]`}
	for id, way := range ways {
		f.state[id] = "Stopped"
		f.of[id], f.paths[id] = id, way
	}
	f.state["7004"] = "Forced to stop"
	if said := h.atlasJob("atlas-runs"); !strings.Contains(said, `{"name":"ended","n":5},{"name":"sent","n":0},{"name":"runs","n":0}`) {
		t.Error(said)
	}
	const verdicts = `SELECT group_concat(source_id || '>' || target_id || ' ' || coalesce(verdict, state), ', ') FROM atlas_measurements`
	if got := h.atlasText(verdicts); got != "2>3 lan, 3>2 outside, 3>4 exchange, 4>3 exchange, 4>2 silent, 2>4 sent" {
		t.Errorf("verdicts: %s", got)
	}
	// Results may be late, but not for ever.
	if _, err := h.DB.Exec(`UPDATE atlas_measurements SET ended_at = '2026-01-01T00:00:00Z' WHERE state = 'sent' AND ended_at IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	if said := h.atlasJob("atlas-runs"); !strings.Contains(said, `{"name":"ended","n":1},{"name":"sent","n":0},{"name":"runs","n":1}`) {
		t.Error(said)
	}
	f.asked = 0
	if said := h.atlasJob("atlas-runs"); !strings.Contains(said, "atlas_idle") || f.asked != 0 {
		t.Errorf("nothing to do: %s, asked %d", said, f.asked)
	}
	var page struct {
		AtlasRun
		With         []AtlasMember
		Measurements []AtlasMeasurement
	}
	h.call("op", "GET", fmt.Sprint("/atlas/runs/", run.ID), nil, &page)
	if page.State != "finished" || page.Both != 1 || page.OneWay != 1 || page.Outside != 0 || page.Unknown != 1 || page.Over != 6 || len(page.With) != 3 || len(page.Measurements) != 6 {
		t.Errorf("page: %+v", page)
	}
	var runs Page[AtlasRun]
	if h.call("op", "GET", "/atlas/runs", nil, &runs); runs.Total != 1 || runs.Items[0].OneWay != 1 {
		t.Errorf("list: %+v", runs)
	}
	var way struct {
		AtlasPath
		Back *AtlasPath
	}
	h.call("op", "GET", fmt.Sprint("/atlas/paths/", page.Measurements[0].ID), nil, &way)
	if len(way.Hops) != 4 || way.Back == nil || way.Back.Verdict != "outside" || way.AtlasID != 7001 {
		t.Fatalf("path: %+v", way)
	}
	want := `[{"n":1,"from":[{"ip":"198.51.100.1","rtt":1.25}]},{"n":2,"from":[]},{"n":3,"from":[{"ip":"192.0.2.3","rtt":3.25,"where":"lan","name":"Other","vlan":"Peering LAN"}]},{"n":4,"from":[{"ip":"203.0.113.9","rtt":4.25,"where":"target","name":"Other"}]}]`
	if b, _ := json.Marshal(way.Hops); string(b) != want {
		t.Errorf("hops:\n got %s\nwant %s", b, want)
	}
	// Who is on a private VLAN stays private.
	if b, _ := json.Marshal(way.Back.Hops); strings.Contains(string(b), "Private") || strings.Contains(string(b), "Far") {
		t.Errorf("the way back names a private VLAN: %s", b)
	}

	// Members see nothing until the exchange lets them, and then only their own.
	see := func(user, path string) int { return h.call(user, "GET", path, nil, nil) }
	mine, other := fmt.Sprint("/atlas/paths/", page.Measurements[0].ID), fmt.Sprint("/atlas/paths/", page.Measurements[2].ID)
	if a, b := see("mgr", mine), see("view", "/members/2/atlas-paths"); a != 403 || b != 403 {
		t.Errorf("members while it is off: %d %d", a, b)
	}
	h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"atlas.membersSee": true}}, nil)
	if a, b, c, d := see("mgr", mine), see("mgr", other), see("view", "/members/3/atlas-paths"), see("view", "/atlas/runs"); a != 200 || b != 404 || c != 403 || d != 403 {
		t.Errorf("members: own %d, of others %d, list of others %d, runs %d", a, b, c, d)
	}
	var own struct{ Items []AtlasPartner }
	h.call("view", "GET", "/members/2/atlas-paths", nil, &own)
	if len(own.Items) != 2 || own.Items[0].Partner.Name != "Other" || own.Items[0].Out.Verdict != "lan" || own.Items[0].Back.Verdict != "outside" || own.Items[1].Out.State != "no_result" || own.Items[1].Back.Verdict != "silent" {
		b, _ := json.Marshal(own)
		t.Errorf("own paths: %s", b)
	}

	if c := h.call("op", "POST", fmt.Sprint("/atlas/runs/", run.ID, "/stop"), nil, &bads); c != 409 || bads.Error.Code != "atlas_over" {
		t.Errorf("stop a run that is over: %d %+v", c, bads)
	}
	if c := h.call("op", "DELETE", fmt.Sprint("/atlas/runs/", run.ID), nil, nil); c != 204 || h.atlasText(`SELECT count(*) FROM atlas_measurements`) != "0" {
		t.Errorf("delete: %d", c)
	}
}

// What goes wrong at RIPE, and that no run stays open for ever.
func TestAtlasTrouble(t *testing.T) {
	h, f := atlasLab(t)
	h.atlasKey()
	h.atlasJob("atlas-probes")
	start := func(members ...int) (id int64) {
		t.Helper()
		var run AtlasRun
		if c := h.call("op", "POST", "/atlas/runs", obj{"vlanId": 1, "family": 4, "members": members}, &run); c != 201 {
			t.Fatalf("start: %d", c)
		}
		return run.ID
	}
	look := func(id int64) (x AtlasRun) {
		t.Helper()
		if c := h.call("op", "GET", fmt.Sprint("/atlas/runs/", id), nil, &x); c != 200 {
			t.Fatal(c)
		}
		return x
	}
	states := func(id int64) string {
		return h.atlasText(`SELECT coalesce(group_concat(state || attempts, ' '), '') FROM (SELECT state, attempts FROM atlas_measurements WHERE run_id = ? ORDER BY id)`, id)
	}
	older := func(id int64, hours int) {
		t.Helper()
		by := fmt.Sprintf("-%d hours", hours)
		for _, q := range []string{`UPDATE atlas_runs SET started_at = strftime('%Y-%m-%dT%H:%M:%SZ', started_at, ?2) WHERE id = ?1`, `UPDATE atlas_measurements SET sent_at = strftime('%Y-%m-%dT%H:%M:%SZ', sent_at, ?2) WHERE run_id = ?1`} {
			if _, err := h.DB.Exec(q, id, by); err != nil {
				t.Fatal(err)
			}
		}
	}

	// A wrong key: the run waits and says why, and goes on with a good one.
	id := start(2, 3)
	f.fail = func(*http.Request) (int, string) {
		return 403, `{"error":{"status":403,"title":"Forbidden","detail":"The provided API key atlas-key does not exist"}}`
	}
	f.asked = 0
	if said := h.atlasJob("atlas-runs"); !strings.HasPrefix(said, `failed {"code":"atlas_denied"`) || !strings.Contains(said, "does not exist") || f.asked != 1 {
		t.Errorf("a wrong key: %s, asked %d", said, f.asked)
	}
	if x := look(id); x.Problem != "denied" || x.Detail != "The provided API key ••• does not exist" || x.State != "running" || states(id) != "waiting0 waiting0" {
		t.Errorf("a wrong key: %+v %s", x, states(id))
	}
	f.fail = nil
	h.atlasJob("atlas-runs")
	if x := look(id); x.Problem != "" || x.Sent != 2 {
		t.Errorf("with a good key: %+v", x)
	}
	// RIPE cannot be reached: nothing is lost, also after two hours.
	older(id, 3)
	f.offline = true
	if said := h.atlasJob("atlas-runs"); !strings.HasPrefix(said, `failed {"code":"atlas_unreached"`) || states(id) != "sent0 sent0" || look(id).Problem != "unreachable" {
		t.Errorf("offline: %s %s", said, states(id))
	}
	// It answers again, and says that nothing has come of them in two hours.
	f.offline = false
	h.atlasJob("atlas-runs")
	if x := look(id); states(id) != "abandoned0 abandoned0" || x.State != "finished" || strings.Join(f.stopped, " ") != "7001 7002" || x.Unknown != 1 {
		t.Errorf("after two hours: %s %+v, stopped %v", states(id), x, f.stopped)
	}

	// Refusals count, three for each. A row of them holds the others back, but
	// what RIPE has already is read.
	before := start(2, 3)
	h.atlasJob("atlas-runs")
	id = start(2, 3, 4)
	f.fail = func(r *http.Request) (int, string) {
		if r.Method == "POST" {
			return 400, `{"error":{"status":400,"title":"Bad Request","detail":"","errors":[{"detail":"You do not have enough credits"}]}}`
		}
		return 0, ""
	}
	f.asked = 0
	if said := h.atlasJob("atlas-runs"); !strings.HasPrefix(said, `failed {"code":"atlas_refused"`) || !strings.Contains(said, "not have enough credits") || f.asked != 2+3 || states(id) != "waiting1 waiting1 waiting1 waiting0 waiting0 waiting0" {
		t.Errorf("no credits: %s %s after %d", said, states(id), f.asked)
	}
	next := start(2, 4)
	f.state["7003"], f.state["7004"] = "Failed", "Failed"
	for range 5 {
		h.atlasJob("atlas-runs")
	}
	if states(before) != "failed0 failed0" || states(next) != "waiting0 waiting0" {
		t.Errorf("beside a run that is refused: %s, %s", states(before), states(next))
	}
	if _, err := h.DB.Exec(`DELETE FROM atlas_runs WHERE id = ?`, next); err != nil {
		t.Fatal(err)
	}
	if x := look(id); x.State != "finished" || states(id) != strings.TrimSpace(strings.Repeat("request_failed3 ", 6)) || h.atlasText(`SELECT DISTINCT detail FROM atlas_measurements WHERE run_id = ?`, id) != "You do not have enough credits" {
		t.Errorf("refused for good: %s %+v", states(id), x)
	}

	// Failed over there, unknown there, and no probe there or here any more.
	f.fail = nil
	id = start(2, 3, 4)
	h.atlasJob("atlas-runs")
	first := 7000 + len(f.started) - 5
	f.state[fmt.Sprint(first)], f.state[fmt.Sprint(first+1)] = "Failed", "No suitable probes"
	delete(f.state, fmt.Sprint(first+2))
	h.atlasJob("atlas-runs")
	if got := states(id); got != "failed0 no_probes0 failed0 sent0 sent0 sent0" {
		t.Errorf("ends at RIPE: %s", got)
	}

	// Stopped: what waits is not sent, what runs is stopped at RIPE.
	f.stopped = nil
	var x AtlasRun
	if c := h.call("op", "POST", fmt.Sprint("/atlas/runs/", id, "/stop"), nil, &x); c != 200 || x.State != "stopping" || len(f.stopped) != 0 {
		t.Errorf("stop: %d %+v %v", c, x, f.stopped)
	}
	h.atlasJob("atlas-runs")
	if x = look(id); x.State != "stopped" || states(id) != "failed0 no_probes0 failed0 cancelled0 cancelled0 cancelled0" || len(f.stopped) != 3 {
		t.Errorf("stopped: %+v %s %v", x, states(id), f.stopped)
	}
	id = start(2, 3)
	if h.call("op", "POST", fmt.Sprint("/atlas/runs/", id, "/stop"), nil, &x); x.State != "stopped" || x.FinishedAt == "" {
		t.Errorf("stopped before anything was sent: %+v", x)
	}
	if log := h.atlasText(`SELECT count(*) FROM audit_log WHERE entity = 'atlas_run' AND action = 'stop'`); log != "2" {
		t.Errorf("audit: %s stops", log)
	}

	// A probe that went with the last reading, and a member that was deleted.
	id = start(2, 3, 4)
	if _, err := h.DB.Exec(`DELETE FROM atlas_probes WHERE member_id = 4`); err != nil {
		t.Fatal(err)
	}
	h.atlasJob("atlas-runs")
	if got := states(id); got != "sent0 sent0 no_probes0 no_probes0 no_probes0 no_probes0" {
		t.Errorf("without a probe: %s", got)
	}
	// The key is taken away: nothing is asked any more, and the run ends after a day.
	h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"atlas.apiKey": nil}}, nil)
	f.asked = 0
	if said := h.atlasJob("atlas-runs"); !strings.Contains(said, "atlas_no_key") || f.asked != 0 || look(id).Problem != "off" {
		t.Errorf("without a key: %s, asked %d", said, f.asked)
	}
	older(id, 25)
	if _, err := h.DB.Exec(`UPDATE atlas_measurements SET finished_at = '2020-01-01T00:00:00Z' WHERE run_id = ? AND finished_at IS NOT NULL`, id); err != nil {
		t.Fatal(err)
	}
	h.atlasJob("atlas-runs")
	if x := look(id); x.State != "finished" || !strings.HasPrefix(states(id), "abandoned0 abandoned0 ") {
		t.Errorf("a day later: %+v %s", x, states(id))
	}
}

// Only some are at RIPE at the same time, and a run waits for its hour.
func TestAtlasPortions(t *testing.T) {
	h, f := atlasLab(t)
	h.atlasKey()
	h.atlasJob("atlas-probes")
	for i := range 8 { // with the three there are, 110 measurements
		id := 20 + i
		if _, err := h.DB.Exec(fmt.Sprintf(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (%[1]d,'N%[1]d','n%[1]d','N%[1]d','full',%[2]d); INSERT INTO ports (id,member_id) VALUES (%[1]d,%[1]d); INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (%[1]d,1,4,'192.0.2.%[1]d',randomblob(16));
			INSERT INTO port_vlans (port_id,vlan_id,ipv4_enabled,ipv4_id) VALUES (%[1]d,1,1,%[1]d); INSERT INTO atlas_probes (member_id,probe,asn,address_v4,ipv4,read_at) VALUES (%[1]d,%[1]d,%[2]d,'100.64.0.%[1]d',1,'2026-01-01T00:00:00Z')`, id, 65000+id)); err != nil {
			t.Fatal(err)
		}
	}
	later := platformStamp(platformNow().Add(time.Hour))
	var run AtlasRun
	if c := h.call("op", "POST", "/atlas/runs", obj{"vlanId": 1, "family": 4, "members": []int{2, 3, 4, 20, 21, 22, 23, 24, 25, 26, 27}, "at": later}, &run); c != 201 || run.Total != 110 || run.State != "scheduled" || run.ScheduledAt != later {
		t.Fatalf("%d %+v", c, run)
	}
	if said := h.atlasJob("atlas-runs"); !strings.Contains(said, "atlas_idle") || len(f.started) != 0 {
		t.Errorf("before its time: %s", said)
	}
	if _, err := h.DB.Exec(`UPDATE atlas_runs SET scheduled_at = '2026-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	f.finished = true
	h.atlasJob("atlas-runs")
	if len(f.started) != atlasAtOnce {
		t.Errorf("%d at once", len(f.started))
	}
	most, seen := 0, map[string]int{}
	for _, s := range f.started {
		to := strings.Fields(s)[1]
		seen[to]++
		most = max(most, seen[to])
	}
	if most > 6 {
		t.Errorf("one network gets %d paths at once", most)
	}
	for to := range seen {
		f.paths[to] = trace("192.0.2.2", to)
	}
	h.atlasJob("atlas-runs")
	if len(f.started) != 2*atlasAtOnce {
		t.Errorf("%d after the second round", len(f.started))
	}
	for range 4 {
		for _, s := range f.started {
			f.paths[strings.Fields(s)[1]] = trace("192.0.2.2")
		}
		h.atlasJob("atlas-runs")
	}
	h.call("op", "GET", fmt.Sprint("/atlas/runs/", run.ID), nil, &run)
	if run.State != "finished" || run.Total != 110 || run.Sent != 110 || run.Both != 55 {
		t.Errorf("in the end: %+v", run)
	}
	seenPairs := h.atlasText(`SELECT count(*) || ' ' || count(DISTINCT source_id || '-' || target_id) FROM atlas_measurements`)
	if seenPairs != "110 110" {
		t.Errorf("pairs: %s", seenPairs)
	}
}

func TestAtlasIPv6(t *testing.T) {
	h, f := atlasLab(t)
	h.atlasKey()
	f.probes["asn_v6=64501"], f.probes["asn_v6=64503"] = fakeProbe(1003, "203.0.113.9", "2001:db8:b::9", ""), fakeProbe(1005, "", "2001:DB8:C:0::5", "")
	h.atlasJob("atlas-probes")
	var run AtlasRun
	if c := h.call("op", "POST", "/atlas/runs", obj{"vlanId": 1, "family": 6, "members": []int{3, 5}}, &run); c != 201 || run.Total != 2 {
		t.Fatalf("%d %+v", c, run)
	}
	f.finished = true
	f.paths["2001:db8:c::5"], f.paths["2001:db8:b::9"] = trace("2001:db8:b::1", "2001:db8:1:0::5", "2001:db8:c::5"), trace("2001:db8:c::1", "2001:db8:1::99")
	h.atlasJob("atlas-runs")
	h.atlasJob("atlas-runs")
	if got := strings.Join(f.started, ", "); got != "64503 2001:db8:b::9 6, 64501 2001:db8:c::5 6" {
		t.Errorf("started: %s", got)
	}
	if got := h.atlasText(`SELECT group_concat(source_id || ' ' || verdict, ', ') FROM atlas_measurements`); got != "5 exchange, 3 lan" {
		t.Errorf("verdicts: %s", got)
	}
}

// Every pair once in each direction, whatever the number of members.
func TestAtlasPairs(t *testing.T) {
	for n := range 14 {
		var all []AtlasMember
		for i := range n {
			all = append(all, AtlasMember{ID: int64(i), ASN: int64(100 + i)})
		}
		got := map[string]bool{}
		for i, p := range atlasPairs(all) {
			got[fmt.Sprint(p[0].ID, p[1].ID)] = true
			if i%2 == 1 && atlasPairs(all)[i-1] != [2]AtlasMember{p[1], p[0]} {
				t.Errorf("%d members: the way back does not follow", n)
			}
		}
		if len(got) != n*max(n-1, 0) || len(atlasPairs(all)) != len(got) {
			t.Errorf("%d members: %d pairs, %d different", n, len(atlasPairs(all)), len(got))
		}
	}
	twice := atlasPairs([]AtlasMember{{ID: 1, ASN: 5}, {ID: 2, ASN: 5}, {ID: 3, ASN: 6}})
	if len(twice) != 4 {
		t.Errorf("two members with one AS number: %v", twice)
	}
}

func TestAtlasReadsResults(t *testing.T) {
	for in, want := range map[string]string{
		`[]`: atlas.ErrNoResult.Error(), `{"error":{}}`: "read the results", `nonsense`: "read the results",
		`[{"result":[{"error":"connect failed: Network is unreachable"}]}]`:                                                               "[] connect failed: Network is unreachable",
		`[{"result":[{"hop":1,"result":[{"x":"*"},{"from":"::ffff:192.0.2.1","rtt":"*"}]},{"hop":255,"error":"sendto failed"}]}]`:         "[{1 [{192.0.2.1 0   }]} {255 []}] sendto failed",
		`[{"result":[{"hop":2,"result":[{"from":"2001:DB8::1","rtt":3},{"from":"192.0.2.9","late":2},{"from":"2001:db8::1","rtt":1}]}]}]`: "[{2 [{2001:db8::1 1   } {192.0.2.9 0   }]}] ",
	} {
		found, err := atlas.Parse([]byte(in))
		got := fmt.Sprint(found.Hops) + " " + found.Said
		if err != nil {
			got = err.Error()
		}
		if !strings.HasPrefix(got, want) {
			t.Errorf("%s:\n got %s\nwant %s", in, got, want)
		}
	}
}

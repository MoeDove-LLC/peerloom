package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/traffic"
)

// sampled says that samples arrived in a period, without any traffic in them.
func (h *harness) sampled(end int64) {
	h.t.Helper()
	if _, _, err := h.Traffic.AddFlows(h.t.Context(), traffic.FlowPortion{Run: "test", Time: end, Number: 1, Source: "192.0.2.200", Agents: []traffic.FlowAgent{{Address: "198.51.100.200", Infrastructure: 1}}}, time.Unix(end, 0)); err != nil {
		h.t.Fatal(err)
	}
}

type flowsLab struct {
	*peeringLab
	runs int
}

// newFlowsLab adds switches and MAC addresses to the world of the peering tests:
// port VLAN n has 0200000000nn in hexadecimal digits that look decimal. sw1 and
// sw2 are on the infrastructures 1 and 2. Interface 9 of sw1 leads to a core
// link, and so does the LAG 109. Ports are from 2026-01-01.
func newFlowsLab(t *testing.T) *flowsLab {
	h := &flowsLab{peeringLab: peeringWorldLab(t)}
	h.exec(`INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North House','nh','NH'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R 01'); INSERT INTO vendors (id,name) VALUES (1,'Arista');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,mgmt_ipv4,mgmt_ipv6,loopback_ip) VALUES (1,1,1,1,'sw1','sw1.example.net','198.51.100.10','2001:db8:f::10',NULL),(2,2,1,1,'sw2','198.51.100.20',NULL,NULL,'10.0.0.2'),(3,1,1,1,'sw3','sw3.example.net','198.51.100.30',NULL,NULL);
		INSERT INTO switch_ports (id,switch_id,role,name,if_index,lag_if_index) VALUES (1,1,'peering','Et1',1,NULL),(2,1,'peering','Et2',2,NULL),(3,1,'peering','Et3',3,NULL),(9,1,'core','Et9',9,109),(31,3,'peering','Et1',1,NULL);
		UPDATE port_links SET switch_port_id = port_id WHERE port_id IN (1,2,3); INSERT INTO port_links (port_id,switch_port_id,state) VALUES (6,31,'connected');
		UPDATE ports SET created_at = '2026-01-01T00:00:00Z'; UPDATE members SET created_at = '2026-01-01T00:00:00Z'`)
	for _, pv := range []int{1, 2, 3, 6, 21, 23, 31, 33} {
		h.exec(`INSERT INTO learned_macs (port_id,vlan_id,mac,first_seen,last_seen) SELECT port_id, vlan_id, ?, '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z' FROM port_vlans WHERE id = ?`, flowsMac(pv), pv)
	}
	r := chi.NewRouter()
	h.MountLinks(r.With(h.ID.Load, h.ID.LoadKey))
	r.Route("/admin/api/v4", func(r chi.Router) {
		r.Use(h.ID.Load, h.ID.LoadKey, identity.Require(identity.Operator))
		h.MountMachine(r)
	})
	r.Group(func(r chi.Router) { r.Use(h.ID.Load); h.Mount(r) })
	h.h = r
	return h
}

func (h *flowsLab) must(want int, user, method, path string, body, out any) {
	h.t.Helper()
	h.harness.must(want, user, method, path, body, out)
}

func flowsMac(pv int) string { return fmt.Sprintf("0200000000%02d", pv) }

func flowsRow(from, to int, proto int, bytes int64) FlowRow {
	return FlowRow{Agent: "198.51.100.10", Port: 1, VLAN: 10, Src: flowsMac(from), Dst: flowsMac(to), Proto: proto, Bytes: bytes, Packets: bytes / 1000, Samples: bytes / 1_000_000}
}

const flowsURL = "/admin/api/v4/sflow/traffic"

// report sends one period in one portion.
func (h *flowsLab) report(end time.Time, rows ...FlowRow) (out FlowAnswer) {
	h.t.Helper()
	h.runs++
	h.must(200, "op", "POST", flowsURL, FlowReport{Run: fmt.Sprint("run", h.runs), End: end.UTC().Format(time.RFC3339), Portion: 1, Last: true, Rows: rows}, &out)
	return out
}

// flowsEnd is the end of a period some minutes ago.
func flowsEnd(minutes int) time.Time {
	return time.Now().UTC().Truncate(5 * time.Minute).Add(-time.Duration(minutes) * time.Minute)
}

const mega = 1_000_000

func TestFlowsReportFindsPorts(t *testing.T) {
	h := newFlowsLab(t)
	row := func(change func(*FlowRow)) FlowRow {
		x := flowsRow(1, 3, 4, 7*mega)
		change(&x)
		return x
	}
	for what, x := range map[string]struct {
		row  FlowRow
		want string // reason, or the port VLANs
	}{
		"as it is":                 {row(func(*FlowRow) {}), "1>3"},
		"IPv6 address of a switch": {row(func(x *FlowRow) { x.Agent = "2001:DB8:F::10" }), "1>3"},
		"written another way":      {row(func(x *FlowRow) { x.Src = "02:00:00:00:00:01"; x.Dst = "0200.0000.0003" }), "1>3"},
		// Both infrastructures use tag 10. Only the switch tells which one is meant.
		"other infrastructure":      {row(func(x *FlowRow) { x.Agent = "10.0.0.2"; x.Src, x.Dst = flowsMac(21), flowsMac(23) }), "21>23"},
		"hostname is an address":    {row(func(x *FlowRow) { x.Agent = "198.51.100.20"; x.Src, x.Dst = flowsMac(21), flowsMac(23) }), "21>23"},
		"address of another LAN":    {row(func(x *FlowRow) { x.Agent = "10.0.0.2" }), flowsMAC},
		"no tag":                    {row(func(x *FlowRow) { x.VLAN = 0 }), "1>3"},
		"private VLAN":              {row(func(x *FlowRow) { x.VLAN = 30; x.Src, x.Dst = flowsMac(31), flowsMac(33) }), "31>33"},
		"unknown VLAN":              {row(func(x *FlowRow) { x.VLAN = 11 }), flowsVLAN},
		"unknown switch":            {row(func(x *FlowRow) { x.Agent = "203.0.113.1" }), flowsAgent},
		"core port":                 {row(func(x *FlowRow) { x.Port = 9 }), flowsCore},
		"LAG of core ports":         {row(func(x *FlowRow) { x.Port = 109 }), flowsCore},
		"same number, other switch": {row(func(x *FlowRow) { x.Agent = "198.51.100.30"; x.Port = 9 }), "1>3"},
		"to everybody":              {row(func(x *FlowRow) { x.Dst = "ffffffffffff" }), flowsGroup},
		"to a group":                {row(func(x *FlowRow) { x.Dst = "333300000001" }), flowsGroup},
		"unknown sender":            {row(func(x *FlowRow) { x.Src = "02aaaaaaaaaa" }), flowsMAC},
		"unknown receiver":          {row(func(x *FlowRow) { x.Dst = "02aaaaaaaaaa" }), flowsMAC},
		"one port":                  {row(func(x *FlowRow) { x.Dst = x.Src }), flowsSame},
		"no address":                {row(func(x *FlowRow) { x.Src = "zz" }), flowsInvalid},
		"no switch":                 {row(func(x *FlowRow) { x.Agent = "sw1" }), flowsInvalid},
		"no protocol":               {row(func(x *FlowRow) { x.Proto = 0 }), flowsInvalid},
		"nothing":                   {row(func(x *FlowRow) { x.Bytes = 0 }), flowsInvalid},
		"negative":                  {row(func(x *FlowRow) { x.Bytes = -5 }), flowsInvalid},
		"far too much":              {row(func(x *FlowRow) { x.Bytes = math.MaxInt64 }), flowsInvalid},
		"sent by a group":           {row(func(x *FlowRow) { x.Src = "ffffffffffff" }), flowsInvalid},
	} {
		places, err := h.flowsPlaces(t.Context(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var p traffic.FlowPortion
		out := FlowAnswer{Reasons: map[string]int64{}}
		places.portion(FlowReport{Rows: []FlowRow{x.row}}, &p, &out)
		got := ""
		for reason := range out.Reasons {
			got = reason
		}
		if len(p.Pairs) > 0 {
			got = fmt.Sprintf("%d>%d", p.Pairs[0].From.Ref, p.Pairs[0].To.Ref)
			if p.Pairs[0].Private != (x.row.VLAN == 30) {
				t.Errorf("%s: private %v", what, p.Pairs[0].Private)
			}
		}
		if got != x.want || out.Accepted+out.Ignored != max(x.row.Samples, 1) {
			t.Errorf("%s: %q, want %q (%+v)", what, got, x.want, out)
		}
	}
	// With one infrastructure there is no question where an unknown address
	// belongs.
	h.exec(`DELETE FROM port_vlans WHERE vlan_id = 2; DELETE FROM ip_addresses WHERE vlan_id = 2; DELETE FROM vlans WHERE id = 2; DELETE FROM switches WHERE id = 2; DELETE FROM infrastructures WHERE id = 2`)
	if out := h.report(flowsEnd(5), row(func(x *FlowRow) { x.Agent = "203.0.113.1" })); out.Accepted != 7 {
		t.Errorf("one infrastructure: %+v", out)
	}
}

func TestFlowsReportUsesTheRightAddresses(t *testing.T) {
	h := newFlowsLab(t)
	h.exec(`INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (4,1,'020000000004'),(6,1,'020000000003')`) // the second one was learned on port VLAN 3
	try := func(which string, dst int) string {
		t.Helper()
		if which != "" {
			h.audience("flowMacs", which)
		}
		places, err := h.flowsPlaces(t.Context(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var p traffic.FlowPortion
		out := FlowAnswer{Reasons: map[string]int64{}}
		places.portion(FlowReport{Rows: []FlowRow{flowsRow(1, dst, 4, mega)}}, &p, &out)
		if len(p.Pairs) == 0 {
			return "-"
		}
		return fmt.Sprint(p.Pairs[0].To.Ref)
	}
	for _, x := range [][3]string{{"", "4", "3"}, {"learned", "-", "3"}, {"configured", "-", "-"}} { // with configured ones the sender is unknown
		if a, b := try(x[0], 4), try("", 3); a != x[1] || b != x[2] {
			t.Errorf("%q: %s and %s, want %s and %s", x[0], a, b, x[1], x[2])
		}
	}
	h.exec(`INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (1,1,'020000000001')`)
	if a, b := try("configured", 4), try("", 3); a != "4" || b != "6" {
		t.Errorf("configured: %s and %s", a, b)
	}
	// An address that moved belongs to the port where it was seen last.
	h.audience("flowMacs", "learned")
	h.exec(`INSERT INTO learned_macs (port_id,vlan_id,mac,first_seen,last_seen) VALUES (6,1,'020000000003','2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`)
	if s := try("", 3); s != "6" {
		t.Errorf("moved: %s", s)
	}
	// A port that was made after the period had somebody else before.
	h.exec(`UPDATE ports SET created_at = ? WHERE id = 3`, platformStamp(time.Now().Add(-10*time.Minute)))
	h.exec(`DELETE FROM learned_macs WHERE port_id = 6 AND mac = '020000000003'`)
	if out := h.report(flowsEnd(30), flowsRow(1, 3, 4, mega)); out.Accepted != 0 || out.Reasons[flowsMAC] != 1 {
		t.Errorf("before the port was made: %+v", out)
	}
	if out := h.report(flowsEnd(0), flowsRow(1, 3, 4, mega)); out.Accepted != 1 {
		t.Errorf("afterwards: %+v", out)
	}
}

func (h *flowsLab) audience(key, level string) {
	h.t.Helper()
	h.must(200, "op", "PUT", "/settings", map[string]any{"changes": map[string]any{"traffic." + key: level}}, nil)
}

func TestFlowsReportCall(t *testing.T) {
	h := newFlowsLab(t)
	end := flowsEnd(5)
	stamp := end.Format(time.RFC3339)
	in := FlowReport{Run: "abc", End: stamp, Portion: 1, Last: true, Agents: []string{"198.51.100.10", "198.51.100.30"}, Lost: 4, Rows: []FlowRow{flowsRow(1, 3, 4, 7*mega)}}
	for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403, "op": 200} {
		if c := h.raw(user, "POST", flowsURL, in).Code; c != want {
			t.Errorf("%q: %d, want %d", user, c, want)
		}
	}
	var out FlowAnswer
	h.must(200, "op", "POST", flowsURL, in, &out)
	if !out.Repeated || out.Accepted != 7 {
		t.Errorf("sent again: %+v", out)
	}
	if n := h.sum(2, end); n != "7000000 0" {
		t.Errorf("counted twice: %s", n)
	}
	in.Portion = 2
	h.must(200, "op", "POST", flowsURL, in, &out)
	if out.Repeated || h.sum(2, end) != "14000000 0" {
		t.Errorf("the second portion: %+v, %s", out, h.sum(2, end))
	}
	for what, change := range map[string]func(*FlowReport){"end": func(x *FlowReport) { x.End = "2026-01-01T00:01:00Z" }, "run": func(x *FlowReport) { x.Run = "" }, "portion": func(x *FlowReport) { x.Portion = 0 }} {
		bad := in
		change(&bad)
		var f failure
		h.must(422, "op", "POST", flowsURL, bad, &f)
		if f.Error.Fields[what] == "" {
			t.Errorf("%s: %+v", what, f)
		}
	}
	for what, at := range map[string]time.Time{"too old": end.Add(-25 * time.Hour), "in the future": end.Add(time.Hour)} {
		late := in
		late.Run, late.End = what, at.Format(time.RFC3339)
		h.must(200, "op", "POST", flowsURL, late, &out)
		if out.Accepted != 0 || out.Reasons[flowsTime] != 7 {
			t.Errorf("%s: %+v", what, out)
		}
	}
	// The page of the samples has to show that somebody calls all the same.
	var state struct{ Collectors []FlowsCollector }
	if h.must(200, "op", "GET", "/traffic/samples", nil, &state); len(state.Collectors) != 1 || state.Collectors[0].Calls != 4 {
		t.Errorf("collectors: %+v", state.Collectors)
	}
	h.must(413, "op", "POST", flowsURL, FlowReport{Run: "x", End: stamp, Portion: 1, Rows: make([]FlowRow, flowsBatch+1)}, nil)
	h.must(200, "op", "POST", flowsURL, FlowReport{}, &out)
	if out.Accepted+out.Ignored != 0 {
		t.Errorf("hello: %+v", out)
	}
}

// sum is what a member sent to and received from everybody in the period.
func (h *flowsLab) sum(member int64, end time.Time) string {
	h.t.Helper()
	all, err := h.Traffic.Partners(h.t.Context(), traffic.FlowView{Member: member}, traffic.Window{From: end.Unix() - 300, To: end.Unix(), Step: 300}, false)
	if err != nil {
		h.t.Fatal(err)
	}
	var out, in int64
	for _, x := range all {
		out, in = out+x.Bytes.Out, in+x.Bytes.In
	}
	return fmt.Sprint(out, " ", in)
}

type flowsPartnersAnswer struct {
	Page[FlowsPartner]
	Sum       TrafficPair
	Measured  float64
	ByFamily  bool
	VLANs     []TrafficScope
	MayChoose bool
	Own       bool
	Since     int64
}

func (x flowsPartnersAnswer) String() string {
	var out []string
	for _, p := range x.Items {
		out = append(out, fmt.Sprintf("%s %g/%g", p.Name, p.In/mega, p.Out/mega))
	}
	return strings.Join(out, ", ")
}

// Units: a constant 100 Mbit/s for a day are 1.08 TB, in the list as in the
// chart. The older pages showed eight times as much.
func TestFlowsPartnersAndPair(t *testing.T) {
	h := newFlowsLab(t)
	var none flowsPartnersAnswer
	if c := h.call("mgr", "GET", "/traffic/members/2/partners", nil, &none); c != 200 || none.Items == nil || none.Since != 0 {
		t.Errorf("before the first samples: %d %+v", c, none)
	}
	for i := range 4 {
		h.report(flowsEnd(5*i), flowsRow(1, 3, 4, 300*mega), flowsRow(3, 1, 4, 30*mega), flowsRow(3, 2, 6, 10*mega), flowsRow(6, 1, 4, 5*mega),
			FlowRow{Agent: "198.51.100.10", VLAN: 30, Src: flowsMac(31), Dst: flowsMac(33), Proto: 4, Bytes: 100 * mega, Packets: 1000, Samples: 100})
	}
	var got flowsPartnersAnswer
	h.must(200, "mgr", "GET", "/traffic/members/2/partners", nil, &got)
	if got.String() != "Other 160/1600, Late 20/0" || got.Sum != (TrafficPair{180 * mega, 1600 * mega}) || !got.ByFamily || got.MayChoose || !got.Own || len(got.VLANs) != 3 || got.Items[0].Share < 0.98 {
		t.Errorf("%s %+v", got, got)
	}
	x := got.Items[0]
	if x.IPv4 != (TrafficPair{120 * mega, 1600 * mega}) || x.IPv6 != (TrafficPair{40 * mega, 0}) || math.Abs(float64(x.Error)-1.96/math.Sqrt(4*(300+30+10+100))) > 0.001 || x.ASN != 64501 {
		t.Errorf("%+v", x)
	}
	if math.Abs(got.Measured-4.0/288) > 0.004 {
		t.Errorf("measured %g", got.Measured)
	}
	// The other side sees the same from its side, and an operator either.
	h.must(200, "op", "GET", "/traffic/members/3/partners", nil, &got)
	if got.String() != "Example 1600/160" || !got.MayChoose || got.Own {
		t.Errorf("%s %+v", got, got)
	}
	for q, want := range map[string]string{"?sort=member": "Late 20/0, Other 160/1600", "?sort=in": "Late 20/0, Other 160/1600", "?q=as64501": "Other 160/1600", "?q=nobody": "", "?size=1&page=2": "Late 20/0", "?vlan=3": "Other 0/400", "?vlan=2": "", "?category=packets": "Other 0.16/1.204, Late 0.02/0",
		"?period=week": "Other 160/1600, Late 20/0", "?period=month": "Other 160/1600, Late 20/0", "?period=year": "Other 160/1600, Late 20/0", fmt.Sprintf("?start=%d&end=%d", time.Now().Unix()-900*86400, time.Now().Unix()): "Other 160/1600, Late 20/0"} {
		h.must(200, "mgr", "GET", "/traffic/members/2/partners"+q, nil, &got)
		if got.String() != want {
			t.Errorf("%s: %s, want %s", q, got, want)
		}
	}
	w := h.raw("mgr", "GET", "/traffic/members/2/partners?format=csv&q=other&size=1", nil)
	rows, err := csv.NewReader(w.Body).ReadAll()
	if err != nil || len(rows) != 2 || strings.Join(rows[0][:5], ",") != "\ufeffmember,asn,received_bytes,sent_bytes,total_bytes" || strings.Join(rows[1], ",") != "Other,64501,160000000,1600000000,1760000000,0.98876,120000000,1600000000,40000000,0,1760" || !strings.Contains(w.Header().Get("Content-Disposition"), "traffic-partners-2-bytes.csv") {
		t.Errorf("CSV: %v %v", err, rows)
	}

	var pair TrafficSeries
	h.must(200, "mgr", "GET", "/traffic/members/2/partners/3", nil, &pair)
	if pair.Subject.Kind != "pair" || pair.Subject.Name != "Other" || pair.Subject.Detail != "Example" || len(pair.Points) != 4 || math.Abs(float64(pair.Points[0][1])-40*mega*8/300.0) > 1 || math.Abs(float64(pair.Points[0][2])-400*mega*8/300.0) > 1 || pair.Stats.Total != (TrafficPair{160 * mega, 1600 * mega}) ||
		!pair.Sampled || pair.Samples != 1760 || pair.AtLeast || pair.Stale || len(pair.VLANs) != 2 || strings.Join(pair.Protocols, " ") != "ipv4 ipv6" || strings.Join(pair.Categories, " ") != "bits packets" {
		t.Errorf("%+v %+v", pair, pair.Stats)
	}
	for q, want := range map[string]TrafficPair{"?protocol=ipv6": {40 * mega, 0}, "?protocol=ipv4&vlan=1": {120 * mega, 1200 * mega}, "?vlan=3": {0, 400 * mega}, "?category=packets&protocol=ipv4&vlan=1": {120_000, 1_200_000}, "?period=year&vlan=3": {0, 400 * mega}} {
		h.must(200, "mgr", "GET", "/traffic/members/2/partners/3"+q, nil, &pair)
		if pair.Stats == nil || pair.Stats.Total != want {
			t.Errorf("%s: %+v, want %+v", q, pair.Stats, want)
		}
	}
	h.must(200, "mgr", "GET", "/traffic/members/2/partners/3?period=year", nil, &pair)
	if !pair.AtLeast || len(pair.Points) == 0 || float64(pair.Stats.Peak.Out) < 300*mega*8/300 || float64(pair.Stats.Peak.Out) > 400*mega*8/300+1 {
		t.Errorf("a year: %+v %+v", pair.AtLeast, pair.Stats)
	}
	if w := h.raw("mgr", "GET", "/traffic/members/2/partners/3?format=csv&protocol=ipv4", nil); !strings.HasPrefix(w.Body.String(), "time,unix_time,received_average_bits_per_second,sent_average_bits_per_second,") || !strings.Contains(w.Header().Get("Content-Disposition"), "traffic-pair-3-bits-ipv4.csv") {
		t.Errorf("CSV: %v %s", w.Header(), w.Body)
	}
	for path, want := range map[string]int{"/traffic/members/2/partners/99": 404, "/traffic/members/2/partners/2": 404, "/traffic/members/2/partners/x": 404, "/traffic/members/2/partners/3?vlan=99": 404, "/traffic/members/2/partners?category=errors": 403, "/traffic/members/2/partners/3?protocol=ipv5": 422, "/traffic/members/2/partners?period=hour": 422} {
		if c := h.call("mgr", "GET", path, nil, nil); c != want {
			t.Errorf("%s: %d, want %d", path, c, want)
		}
	}
	// The peering manager says next to each partner how much there was.
	var list struct {
		Items   []PeeringRow
		Sampled bool
	}
	h.must(200, "mgr", "GET", "/members/2/peering?sort=-traffic", nil, &list)
	if !list.Sampled || len(list.Items) < 2 || list.Items[0].ID != 3 || *list.Items[0].Traffic != (TrafficPair{160 * mega, 1600 * mega}) || *list.Items[len(list.Items)-1].Traffic != (TrafficPair{}) {
		t.Errorf("%+v", list)
	}
	var partner PeeringDetail
	h.must(200, "mgr", "GET", "/members/2/peering/partners/3", nil, &partner)
	if partner.Traffic == nil || partner.Traffic.In != 160*mega {
		t.Errorf("%+v", partner.Traffic)
	}
}

// The page of the API keys names the address with numbers that work.
func TestFlowsInKeyUses(t *testing.T) {
	h := newFlowsLab(t)
	pairs := func() (path string) {
		var out struct{ Items []KeyUse }
		h.must(200, "mgr", "GET", "/account/keys/uses", nil, &out)
		for _, x := range out.Items {
			if x.For == "pairs" {
				path = x.Path + " " + x.About
			}
		}
		return path
	}
	if s := pairs(); s != "" {
		t.Errorf("without samples: %s", s)
	}
	h.report(flowsEnd(5), flowsRow(1, 3, 4, 3*mega), flowsRow(1, 6, 4, mega))
	path, about, _ := strings.Cut(pairs(), " ")
	if path != "/grapher/multip2p?scid=2&dcid=3&type=json" || about != "Other" {
		t.Errorf("%s %s", path, about)
	}
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("X-IXP-Manager-API-Key", h.apiKey(2))
	w := httptest.NewRecorder()
	if h.h.ServeHTTP(w, r); w.Code != 200 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// The table in section 3 of the specification for "p2p": who sees the pairs of
// which member, by the pages and by the graph addresses.
func TestFlowsAccess(t *testing.T) {
	h := newFlowsLab(t)
	h.report(flowsEnd(5), flowsRow(1, 3, 4, 3*mega), FlowRow{Agent: "198.51.100.10", VLAN: 30, Src: flowsMac(31), Dst: flowsMac(33), Proto: 4, Bytes: 100 * mega, Packets: 1000, Samples: 100}, FlowRow{Agent: "10.0.0.2", VLAN: 10, Src: flowsMac(23), Dst: flowsMac(21), Proto: 4, Bytes: 9 * mega, Packets: 1000, Samples: 100})
	users := []string{"", "view", "mgr", "op"}
	code := func(user, path string) int {
		c := h.raw(user, "GET", path, nil).Code
		if c == 401 && user == "" {
			c = 403
		}
		return c
	}
	own := []string{"/traffic/members/2/partners", "/traffic/members/2/partners/3", "/grapher/p2p?svli=1&dvli=3&type=json", "/grapher/multip2p?scid=2&dcid=3&type=log", "/grapher/p2p?svli=1&dvli=3"}
	foreign := []string{"/traffic/members/3/partners", "/traffic/members/3/partners/2", "/grapher/p2p?svli=3&dvli=1&type=json", "/grapher/multip2p?scid=3&dcid=2&type=log", "/traffic/partners"}
	for level, want := range map[string][2][4]int{
		"public": {{200, 200, 200, 200}, {200, 200, 200, 200}}, "own": {{403, 200, 200, 200}, {403, 403, 403, 200}},
		"viewer": {{403, 200, 200, 200}, {403, 200, 200, 200}}, "manager": {{403, 200, 200, 200}, {403, 403, 200, 200}},
	} {
		h.audience("pairs", level)
		for i, user := range users {
			for side, paths := range [][]string{own, foreign} {
				for _, path := range paths {
					if c := code(user, path); c != want[side][i] {
						t.Errorf("%s, %q: %s gives %d, want %d", level, user, path, c, want[side][i])
					}
				}
			}
			// A number that is not in use says no more than one that is.
			if c := code(user, "/grapher/p2p?svli=99&dvli=3&type=json"); want[1][i] == 403 && c != 403 || want[1][i] == 200 && c != 404 {
				t.Errorf("%s, %q: a number that is not in use gives %d", level, user, c)
			}
		}
	}
	// The private VLAN is for its members and the exchange, however open the rest is.
	h.audience("pairs", "public")
	h.audience("members", "public")
	h.audience("vlans", "public")
	for _, period := range []string{"day", "year"} {
		for user, want := range map[string]string{"": "Example 3/9", "mgr": "Example 3/9", "op": "Example 103/9"} {
			var got flowsPartnersAnswer
			h.must(200, user, "GET", "/traffic/members/3/partners?period="+period, nil, &got)
			if got.String() != want || len(got.VLANs) != map[string]int{"op": 3}[user]+map[bool]int{true: 2}[user != "op"] {
				t.Errorf("%q over a %s: %s with %v, want %s", user, period, got, got.VLANs, want)
			}
			var pair TrafficSeries
			h.must(200, user, "GET", "/traffic/members/3/partners/2?period="+period, nil, &pair)
			if in := pair.Stats.Total.In / mega; in != map[bool]trafficNumber{true: 103, false: 3}[user == "op"] {
				t.Errorf("%q over a %s: %g", user, period, in)
			}
		}
		var got flowsPartnersAnswer
		h.must(200, "mgr", "GET", "/traffic/members/2/partners?period="+period, nil, &got)
		if got.String() != "Other 9/103" {
			t.Errorf("its own over a %s: %s", period, got)
		}
	}
	// The list of members does not give the private VLAN away in its sums either.
	for user, want := range map[string]string{"": "Example 12, Other 12", "mgr": "Example 112, Other 12", "op": "Example 112, Other 112"} {
		var got struct{ Items []FlowsMember }
		h.must(200, user, "GET", "/traffic/partners?sort=member", nil, &got)
		var sums []string
		for _, x := range got.Items {
			sums = append(sums, fmt.Sprintf("%s %g", x.Name, math.Round(float64(x.Sum/mega))))
		}
		if s := strings.Join(sums, ", "); s != want {
			t.Errorf("%q: %s, want %s", user, s, want)
		}
	}
	// Days between members reach back for good and know no VLANs. They still
	// keep private ones apart.
	var pair TrafficSeries
	h.must(200, "", "GET", fmt.Sprintf("/traffic/members/3/partners/2?start=%d", time.Now().Unix()-900*86400), nil, &pair)
	if pair.Stats.Total.In != 3*mega {
		t.Errorf("over years: %+v", pair.Stats)
	}
	for path, want := range map[string]int{
		"/traffic/members/3/partners/2?vlan=3": 404, "/traffic/members/3/partners?vlan=3": 200, "/grapher/p2p?svli=33&dvli=31&type=json": 403, "/grapher/vlaninterface?id=33&type=json": 403, "/grapher/vlan?id=3&protocol=ipv4&type=json": 403, "/grapher/vlaninterface?id=3&type=json": 200,
		"/traffic/vlans/3?protocol=ipv4": 403, "/traffic/samples": 403,
	} {
		if c := code("mgr", path); c != want {
			t.Errorf("%s: %d, want %d", path, c, want)
		}
		if c := code("op", path); c != 200 {
			t.Errorf("operator, %s: %d", path, c)
		}
	}
	if w := h.raw("mgr", "GET", "/grapher/vlaninterface?id=31&type=json", nil); w.Code != 200 {
		t.Errorf("its own private VLAN: %d", w.Code)
	}
	var got flowsPartnersAnswer
	if h.must(200, "mgr", "GET", "/traffic/members/3/partners?vlan=3", nil, &got); len(got.Items) != 0 {
		t.Errorf("a private VLAN asked for: %s", got)
	}
	// It stays so when the VLAN is given up, although nothing says any more that it
	// was private.
	h.exec(`DELETE FROM port_vlans WHERE vlan_id = 3; DELETE FROM ip_addresses WHERE vlan_id = 3; DELETE FROM learned_macs WHERE vlan_id = 3; DELETE FROM vlans WHERE id = 3`)
	for user, want := range map[string]string{"": "Example 3/9", "mgr": "Example 3/9", "op": "Example 103/9"} {
		if h.must(200, user, "GET", "/traffic/members/3/partners", nil, &got); got.String() != want {
			t.Errorf("%q after the VLAN has gone: %s, want %s", user, got, want)
		}
	}
	// What visitors get may be kept by a proxy, what holds more may not.
	for user, want := range map[string]string{"": "public, max-age=300", "op": "private, max-age=300"} {
		if s := h.raw(user, "GET", "/grapher/p2p?svli=3&dvli=1&type=json", nil).Header().Get("Cache-Control"); s != want {
			t.Errorf("%q: %s", user, s)
		}
	}
}

// Section 7.3 of the specification: which way "in" is depends on the graph.
func TestFlowsGrapher(t *testing.T) {
	h := newFlowsLab(t)
	for i := range 3 { // member 2 sends 100 Mbit/s of IPv4 to member 3
		h.report(flowsEnd(5*i), flowsRow(1, 3, 4, 3750*mega), flowsRow(3, 1, 4, 375*mega), flowsRow(2, 3, 6, 75*mega))
	}
	var j struct {
		Class, Identifier, Backend string
		URLs                       map[string]string
		Statistics                 map[string]float64
		Params                     map[string]any
		Supports                   map[string]map[string]string
	}
	for path, want := range map[string]struct {
		in, out float64 // Mbit/s
		name    string
	}{
		"p2p?svli=1&dvli=3":                   {10, 100, "p2p-svli00001-dvli00003"},
		"p2p?svli=3&dvli=1":                   {100, 10, "p2p-svli00003-dvli00001"},
		"p2p?svli=2&dvli=3&protocol=ipv6":     {0, 2, "p2p-svli00002-dvli00003"},
		"p2p?svli=2&dvli=3":                   {0, 0, "p2p-svli00002-dvli00003"}, // IPv4 unless said otherwise
		"multip2p?scid=2&dcid=3":              {10, 102, "multip2p-scid00002-dcid00003"},
		"multip2p?scid=3&dcid=2":              {102, 10, "multip2p-scid00003-dcid00002"},
		"vlaninterface?id=1":                  {100, 10, "vli00001"}, // as switches see it
		"vlaninterface?id=2&protocol=ipv6":    {2, 0, "vli00002"},
		"vlan?id=1&protocol=ipv4":             {110, 110, "vlan00001"},
		"vlan?id=1&protocol=ipv6":             {2, 2, "vlan00001"},
		"customer?id=2&protocol=ipv6":         {2, 0, "aggregate-00002"},
		"virtualinterface?id=1&protocol=ipv4": {100, 10, "vi00001"},
	} {
		w := h.raw("op", "GET", "/grapher/"+path+"&type=json", nil)
		if err := json.Unmarshal(w.Body.Bytes(), &j); err != nil || w.Code != 200 {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
			continue
		}
		if j.Statistics["averagein"] != want.in*mega || j.Statistics["averageout"] != want.out*mega || j.Statistics["totalout"] != want.out*mega*900 || j.Identifier != want.name || j.Backend != "sflow" || j.Supports["protocols"]["ipv6"] == "" || j.Supports["categories"]["errs"] != "" {
			t.Errorf("%s: %s", path, w.Body)
		}
		for kind, url := range j.URLs { // the addresses it names work
			w := h.raw("op", "GET", strings.TrimPrefix(url, "https://ixp.example.net"), nil)
			if w.Code != 200 || w.Body.Len() == 0 || !strings.Contains(w.Header().Get("Content-Disposition"), "grapher-sflow-bits-day-") {
				t.Errorf("%s as %s: %d %v", path, kind, w.Code, w.Header())
			}
		}
	}
	var rows [][]float64
	json.Unmarshal(h.raw("op", "GET", "/grapher/p2p?svli=1&dvli=3&type=log&category=pkts&period=week", nil).Body.Bytes(), &rows)
	if len(rows) == 0 || len(rows[0]) != 5 || rows[0][2] != 12_500 || rows[0][4] != 12_500 {
		t.Errorf("packets: %v", rows)
	}
	if s := h.raw("op", "GET", "/grapher/p2p?svli=1&dvli=3&type=svg&protocol=ipv4", nil).Body.String(); !strings.Contains(s, "Example – Other") || !strings.Contains(s, "Received from Other") || !strings.Contains(s, "IPv4, estimated from samples") {
		t.Errorf("picture: %.600s", s)
	}
	if s := h.raw("op", "GET", "/grapher/vlan?id=1&type=svg&protocol=ipv6&lang=zh", nil).Body.String(); !strings.Contains(s, "IPv6，由采样估算") {
		t.Errorf("Chinese picture: %.600s", s)
	}
	for path, want := range map[string]int{"p2p?svli=1&dvli=99": 404, "p2p": 404, "p2p?svli=1&dvli=3&type=rrd": 501, "p2p?svli=1&dvli=3&category=errs": 501, "p2p?svli=1&dvli=3&protocol=ipv9&strict=1": 422, "multip2p?scid=2&dcid=99": 404, "vlaninterface?id=99": 404, "ixp?protocol=ipv4": 501, "switch?id=1&protocol=ipv6": 501,
		"physicalinterface?id=1&protocol=ipv4": 501, "p2p?svli=1&dvli=3&type=json&strict=1&protocol=all": 200, "vlan?id=1&type=json": 200, fmt.Sprintf("p2p?svli=1&dvli=3&type=json&start=%d&end=%d", time.Now().Unix()-86400*20, time.Now().Unix()): 200} {
		if w := h.raw("op", "GET", "/grapher/"+path, nil); w.Code != want {
			t.Errorf("%s: %d %s, want %d", path, w.Code, w.Body, want)
		}
	}
	// Without a protocol a VLAN is still what switches count.
	json.Unmarshal(h.raw("op", "GET", "/grapher/vlan?id=1&type=json", nil).Body.Bytes(), &j)
	if j.Backend != "snmp" {
		t.Errorf("a VLAN without a protocol comes from %s", j.Backend)
	}
}

// The choice between IPv4 and IPv6 beside the usual charts.
func TestFlowsByFamily(t *testing.T) {
	h := newFlowsLab(t)
	var got TrafficSeries
	h.must(200, "mgr", "GET", "/traffic/members/2", nil, &got)
	if len(got.Protocols) != 0 || got.Sampled || got.Protocol != "all" {
		t.Errorf("without samples there is nothing to choose: %+v", got)
	}
	for i := range 3 {
		h.report(flowsEnd(5*i), flowsRow(1, 3, 4, 300*mega), flowsRow(3, 1, 4, 30*mega), flowsRow(3, 2, 6, 10*mega), FlowRow{Agent: "198.51.100.10", VLAN: 30, Src: flowsMac(31), Dst: flowsMac(33), Proto: 4, Bytes: 100 * mega, Packets: 1000, Samples: 100})
	}
	for path, want := range map[string]TrafficPair{"/traffic/members/2?protocol=ipv4": {1200 * mega, 90 * mega}, "/traffic/members/2?protocol=ipv6": {0, 30 * mega}, "/traffic/ports/1?protocol=ipv4": {1200 * mega, 90 * mega}, "/traffic/ports/1?protocol=ipv4&vlan=1": {900 * mega, 90 * mega}, "/traffic/vlans/1?protocol=ipv4": {990 * mega, 990 * mega},
		"/traffic/members/2?protocol=ipv4&category=packets": {903_000, 90_000}, "/traffic/ports/1?protocol=ipv4&period=month": {1200 * mega, 90 * mega}} {
		h.must(200, "mgr", "GET", path, nil, &got)
		near := func(a, b trafficNumber) bool { return math.Abs(float64(a-b)) < 1000 }
		if got.Stats == nil || !near(got.Stats.Total.In, want.In) || !near(got.Stats.Total.Out, want.Out) || !got.Sampled || len(got.Categories) != 2 || len(got.Protocols) != 2 || got.Samples == 0 || got.Error <= 0 || got.Capacity != 0 {
			t.Errorf("%s: %+v %+v, want %+v", path, got, got.Stats, want)
		}
	}
	// Somebody else sees a port without its private VLANs.
	h.audience("members", "viewer")
	h.must(200, "mgr", "GET", "/traffic/ports/3?protocol=ipv4", nil, &got)
	if got.Stats.Total.Out != 900*mega {
		t.Errorf("another member's port: %+v", got.Stats)
	}
	if h.must(200, "mgr", "GET", "/traffic/members/3?protocol=ipv4", nil, &got); got.Stats.Total != (TrafficPair{90 * mega, 900 * mega}) || got.Samples != 990 {
		t.Errorf("another member: %+v from %d samples", got.Stats, got.Samples)
	}
	if h.must(200, "op", "GET", "/traffic/members/3?protocol=ipv4", nil, &got); got.Stats.Total.Out < 1199*mega || got.Samples != 1290 {
		t.Errorf("the same for an operator: %+v from %d samples", got.Stats, got.Samples)
	}
	var ports struct{ Items []TrafficPort }
	h.must(200, "mgr", "GET", "/traffic/members/2/ports?protocol=ipv4", nil, &ports)
	if len(ports.Items) != 3 || ports.Items[0].Stats == nil || math.Abs(float64(ports.Items[0].Stats.Total.In)-1200*mega) > 1000 || ports.Items[0].Links[0].Stats != nil || ports.Items[1].Stats != nil { // the second one had IPv6 only
		t.Errorf("%+v", ports.Items)
	}
	for path, want := range map[string]int{"/traffic/exchange?protocol=ipv4": 422, "/traffic/links/1?protocol=ipv4": 422, "/traffic/members/2?protocol=ipx": 422, "/traffic/members/2?protocol=ipv4&category=errors": 403, "/traffic/members/2/ports?protocol=ipv4&category=errors": 403} {
		if c := h.call("mgr", "GET", path, nil, nil); c != want {
			t.Errorf("%s: %d, want %d", path, c, want)
		}
	}
	var members struct{ Items []FlowsMember }
	h.must(200, "op", "GET", "/traffic/partners?sort=-ipv6", nil, &members)
	if len(members.Items) != 2 || math.Abs(float64(members.Items[0].Sum)-1320*mega) > 2000 || math.Abs(float64(members.Items[0].IPv6)-30*mega) > 1000 || members.Items[0].Share != 0.5 {
		t.Errorf("%+v", members.Items)
	}
}

// Days from the older system are there before any samples are, by the day, in
// the list, the pages of a pair and the menu, and go together with what comes
// after them.
func TestFlowsFromTheOlderSystem(t *testing.T) {
	h := newFlowsLab(t)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	in, err := h.Traffic.ImportDays(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	of := func(member int64) traffic.Subject {
		s, err := traffic.Resolve(t.Context(), h.DB, traffic.Member4, member)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for d := range 5 { // the last one ended two days ago
		if err := in.Add(t.Context(), traffic.FlowDay{End: today.AddDate(0, 0, -2-d).Unix(), Of: of(2), With: of(3), In: 10 * mega, Out: 100 * mega, MaxIn: 1000, MaxOut: 2000}); err != nil {
			t.Fatal(err)
		}
	}
	if err := in.Commit(); err != nil {
		t.Fatal(err)
	}
	if !h.flowsHave(t.Context()) {
		t.Error("the menu leaves out what was imported")
	}
	look := func(q string, wantIn, wantOut trafficNumber, points int) {
		t.Helper()
		var list flowsPartnersAnswer
		h.must(200, "mgr", "GET", "/traffic/members/2/partners?"+q, nil, &list)
		var pair TrafficSeries
		h.must(200, "mgr", "GET", "/traffic/members/2/partners/3?"+q, nil, &pair)
		if list.Sum != (TrafficPair{wantIn * mega, wantOut * mega}) || len(pair.Points) != points || points > 0 && pair.Stats.Total != list.Sum {
			t.Errorf("%s: %+v, %d points, %+v", q, list.Sum, len(pair.Points), pair.Stats)
		}
	}
	day := func(d int) string {
		at := today.AddDate(0, 0, -d)
		return fmt.Sprintf("start=%d&end=%d", at.Unix(), at.Unix()+86400)
	}
	look("period=week", 50, 500, 5)
	look("period=year", 50, 500, 5)
	look(day(3), 10, 100, 1)
	look(day(30), 0, 0, 0) // nothing is known about that day
	var pair TrafficSeries
	if h.must(200, "mgr", "GET", "/traffic/members/2/partners/3?"+day(3), nil, &pair); pair.Stats.Peak != (TrafficPair{8000, 16000}) || pair.Error != 0 || !pair.Stale { // null, because nobody knows the number of samples
		t.Errorf("%+v, error %v", pair.Stats, pair.Error)
	}
	// Their packets are not known, which is not the same as none.
	var list flowsPartnersAnswer
	if h.must(200, "mgr", "GET", "/traffic/members/2/partners?category=packets&"+day(3), nil, &list); len(list.Items) != 0 || list.Measured != 0 {
		t.Errorf("packets of partners: %s, measured %g", list, list.Measured)
	}
	if h.must(200, "mgr", "GET", "/traffic/members/2/partners/3?category=packets&"+day(3), nil, &pair); len(pair.Points) != 0 {
		t.Errorf("packets of a pair: %v", pair.Points)
	}
	h.report(flowsEnd(5), flowsRow(1, 3, 4, 7*mega))
	look("period=week", 50, 507, 6)
	look("period=day", 0, 7, 1)
	var members struct{ Items []FlowsMember }
	h.must(200, "op", "GET", "/traffic/partners?period=week", nil, &members)
	if len(members.Items) != 2 || math.Abs(float64(members.Items[0].Sum)-557*mega) > 1000 {
		t.Errorf("%+v", members.Items)
	}
}

func TestFlowsOldPages(t *testing.T) {
	h := newFlowsLab(t)
	vlan := func(path, want string) {
		t.Helper()
		if to := h.raw("mgr", "GET", path, nil).Header().Get("Location"); to != want {
			t.Errorf("%s leads to %q, want %q", path, to, want)
		}
	}
	vlan("/statistics/vlan/2/ipv6/pkts", "/traffic?of=vlan-2") // no samples yet
	h.sampled(flowsEnd(5).Unix())
	vlan("/statistics/vlan/2/ipv6/pkts", "/traffic?of=vlan-2&protocol=ipv6&category=packets")
	vlan("/statistics/vlan/2/ipv4", "/traffic?of=vlan-2&protocol=ipv4")
	vlan("/statistics/vlan/2", "/traffic?of=vlan-2")
	vlan("/statistics/vlan/x/ipv4", "/traffic")
	for path, want := range map[string]string{
		"/statistics/p2p-table": "/traffic/partners", "/statistics/p2p-table?custid=3&day=2026-03-04": "/traffic/partners/3?end=1772668800&start=1772582400", "/statistics/p2p-table?day=nonsense": "/traffic/partners",
		"/statistics/p2p-totals/2/3?protocol=ipv6&category=pkts": "/traffic/partners/2/3?category=packets&protocol=ipv6", "/statistics/p2p-per-vlan/2/3?period=month&protocol=all&category=bits": "/traffic/partners/2/3?period=month",
		"/statistics/p2p-totals/2": "/traffic/partners", "/statistics/p2ps": "/traffic/partners", "/statistics/p2ps/2?svli=1&protocol=ipv4&category=pkts": "/traffic/partners/2?category=packets",
		"/statistics/p2p/1/3?protocol=ipv4&category=bits": "/traffic/partners/2/3?protocol=ipv4&vlan=1", "/statistics/p2p/1/23": "/traffic/partners/2/3", "/statistics/p2p/3/1": "/traffic/partners", "/statistics/p2p/99/1": "/traffic/partners", "/statistics/p2p": "/traffic",
	} {
		w := h.raw("mgr", "GET", path, nil)
		if w.Code != 302 || w.Header().Get("Location") != want {
			t.Errorf("%s: %d to %q, want %q", path, w.Code, w.Header().Get("Location"), want)
		}
	}
	// Whose a number is stays between those who may see it.
	if w := h.raw("", "GET", "/statistics/p2p/1/3", nil); w.Header().Get("Location") != "/traffic/partners" {
		t.Errorf("a visitor is told: %q", w.Header().Get("Location"))
	}
	if w := h.raw("op", "GET", "/statistics/p2p/3/1", nil); w.Header().Get("Location") != "/traffic/partners/3/2?vlan=1" {
		t.Errorf("an operator: %q", w.Header().Get("Location"))
	}
}

func TestFlowsAreMissingUntilThereAreAny(t *testing.T) {
	h := newFlowsLab(t)
	closed := func(user string) bool {
		var out struct{ Closed []string }
		h.must(200, user, "GET", "/functions", nil, &out)
		return slices.Contains(out.Closed, "pairs")
	}
	for _, user := range []string{"", "view", "op"} {
		if !closed(user) {
			t.Errorf("%q finds pages without anything in them in the menu", user)
		}
	}
	h.must(200, "op", "POST", flowsURL, FlowReport{}, nil) // a collector that has nothing yet
	if !closed("op") {
		t.Error("a greeting is no traffic")
	}
	h.report(flowsEnd(5), flowsRow(1, 3, 4, mega))
	for _, user := range []string{"", "view", "op"} {
		if closed(user) {
			t.Errorf("%q does not get the pages", user)
		}
	}
	h.Traffic.Close()
	h.must(200, "mgr", "GET", "/members/2/peering", nil, nil)
	if !closed("op") {
		t.Error("a damaged file should hide these pages and nothing else")
	}
}

func TestFlowsSamplesPage(t *testing.T) {
	h := newFlowsLab(t)
	type page struct {
		Since, LastAt int64
		Stale         bool
		Placed        *float64
		Collectors    []FlowsCollector
		Senders       []FlowsSender
		Missing       []TrafficScope
		Reasons       []FlowsReason
		Strangers     []FlowsStranger
		MACs          string
		Address       string
	}
	var got page
	h.must(200, "op", "GET", "/traffic/samples", nil, &got)
	if got.Since != 0 || got.Placed != nil || len(got.Senders) != 0 || len(got.Missing) != 0 || got.MACs != "both" || got.Address != "https://ixp.example.net"+flowsURL {
		t.Errorf("before the first call: %+v", got)
	}
	// Samples from an address that nobody entered must not look like none at all.
	other := flowsRow(1, 3, 4, 10*mega)
	other.Agent = "203.0.113.1"
	h.report(flowsEnd(5), other)
	if h.must(200, "op", "GET", "/traffic/samples", nil, &got); got.Since == 0 || len(got.Senders) != 1 || got.Senders[0].SwitchID != 0 || len(got.Reasons) != 1 {
		t.Errorf("an unknown switch only: %+v", got)
	}
	h.exec(`INSERT INTO oui (prefix, organisation) VALUES ('02aaaa','Example Works')`)
	strange := flowsRow(1, 3, 4, 30*mega)
	strange.Src, strange.Port = "02aaaaaaaaaa", 3
	gone := flowsRow(1, 3, 4, 2*mega)
	gone.Dst = "02bbbbbbbbbb"
	core := flowsRow(1, 3, 4, 8*mega)
	core.Port = 9
	h.runs++
	h.must(200, "op", "POST", flowsURL, FlowReport{Run: "x", End: flowsEnd(5).Format(time.RFC3339), Portion: 1, Last: true, Lost: 5, Rows: []FlowRow{flowsRow(1, 3, 4, 50*mega), strange, gone, core}}, nil)
	h.must(200, "op", "GET", "/traffic/samples", nil, &got)
	if got.Placed == nil || *got.Placed != 0.5 || got.Since != flowsEnd(5).Unix()-300 || got.Stale || len(got.Collectors) != 1 || got.Collectors[0].Lost != 5 || got.Collectors[0].Username != "op" {
		t.Errorf("%+v", got)
	}
	reasons := []string{}
	for _, x := range got.Reasons {
		reasons = append(reasons, fmt.Sprintf("%s %g", x.Reason, math.Round(float64(x.Share)*100)))
	}
	if strings.Join(reasons, ", ") != "unknown_mac 32, unknown_agent 10, core_port 8" {
		t.Errorf("reasons: %v", reasons)
	}
	if len(got.Senders) != 2 || got.Senders[0].Switch != "sw1" || got.Senders[0].Rate != 1000 || got.Senders[1].SwitchID != 0 || got.Senders[1].Address != "203.0.113.1" || got.Senders[1].Placed != 0 {
		t.Errorf("switches: %+v", got.Senders)
	}
	if len(got.Missing) != 1 || got.Missing[0].Name != "sw3" {
		t.Errorf("silent switches: %+v", got.Missing)
	}
	if len(got.Strangers) != 2 || got.Strangers[0].MAC != "02:aa:aa:aa:aa:aa" || got.Strangers[0].Vendor != "Example Works" || got.Strangers[0].Port != "Et3" || got.Strangers[0].Member != "Other" || got.Strangers[0].PortID != 3 || got.Strangers[1].Port != "" || got.Strangers[1].Bytes != 2*mega {
		t.Errorf("strangers: %+v", got.Strangers)
	}
	// Once somebody has entered the address, it is no riddle any more.
	h.exec(`INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (3,1,'02aaaaaaaaaa')`)
	if h.must(200, "op", "GET", "/traffic/samples", nil, &got); len(got.Strangers) != 1 {
		t.Errorf("%+v", got.Strangers)
	}
}

// What a member has here is said before it leaves, and pairs are part of it.
func TestFlowsInOffboarding(t *testing.T) {
	h := newFlowsLab(t)
	h.report(flowsEnd(5), flowsRow(1, 3, 4, mega))
	var out struct{ Items []MemberHolding }
	h.must(200, "op", "GET", "/members/3/offboarding", nil, &out)
	if !slices.ContainsFunc(out.Items, func(x MemberHolding) bool { return x.Kind == "traffic" }) {
		t.Errorf("%+v", out.Items)
	}
}

// All members on one page, by IP version: every member as a whole, and for a
// part of the exchange its ports with what went over the VLANs there.
func TestAllMembersByFamily(t *testing.T) {
	h := newFlowsLab(t)
	type card struct {
		ReportsMember
		In  []*float64 `json:"in"`
		Out []*float64 `json:"out"`
	}
	type answer struct {
		Items          []card
		Protocols      []string
		Pairs, AtLeast bool
	}
	get := func(user, query string) (a answer) {
		t.Helper()
		h.must(200, user, "GET", "/traffic/members?"+query, nil, &a)
		return a
	}
	if a := get("op", ""); len(a.Protocols) != 0 || a.Pairs {
		t.Errorf("without samples: %+v", a)
	}
	// Port 1 is on VLAN 1, and on the private VLAN 3 with port 3.
	at := flowsEnd(5)
	h.report(at, flowsRow(1, 3, 4, 300*mega), flowsRow(3, 1, 4, 600*mega), flowsRow(1, 3, 6, 30*mega),
		FlowRow{Agent: "198.51.100.10", Port: 1, VLAN: 30, Src: flowsMac(31), Dst: flowsMac(33), Proto: 4, Bytes: 900 * mega, Packets: 900, Samples: 90})
	of := func(a answer, member int64) (found []card) {
		for _, x := range a.Items {
			if x.MemberID == member {
				found = append(found, x)
			}
		}
		return found
	}
	near := func(what string, got TrafficPair, in, out float64) {
		t.Helper()
		if math.Abs(float64(got.In)-in) > 1000 || math.Abs(float64(got.Out)-out) > 1000 {
			t.Errorf("%s: %+v, want %v and %v", what, got, in, out)
		}
	}
	a := get("op", "protocol=ipv4")
	if len(a.Protocols) != 2 || !a.Pairs || len(of(a, 2)) != 1 || of(a, 2)[0].ID != 2 {
		t.Fatalf("%+v", a)
	}
	near("a member", of(a, 2)[0].Total, 1200*mega, 600*mega)
	near("its latest rate", of(a, 2)[0].Now, 1200*mega*8/300, 600*mega*8/300)
	if last := of(a, 2)[0].In; last[len(last)-1] == nil && last[len(last)-2] == nil {
		t.Error("no value in the chart")
	}
	near("packets", of(get("op", "protocol=ipv4&category=packets"), 2)[0].Total, 300_900, 600_000)
	if a = get("op", "protocol=ipv4&vlan=1"); len(of(a, 2)) != 2 || of(a, 2)[0].ID != 1 || of(a, 2)[0].VLANs != 0 || of(a, 2)[0].Detail != "sw1 Et1" {
		t.Fatalf("%+v", a.Items)
	}
	near("a VLAN", of(a, 2)[0].Total, 300*mega, 600*mega)
	near("IPv6", of(get("op", "protocol=ipv6&vlan=1"), 3)[0].Total, 0, 30*mega)
	near("the private VLAN", of(get("op", "protocol=ipv4&vlan=3"), 2)[0].Total, 900*mega, 0)
	near("all VLANs of a port here", of(get("op", "protocol=ipv4&infrastructure=1"), 2)[0].Total, 1200*mega, 600*mega)
	// Others may see the traffic of all members, but not what is on a private VLAN.
	h.exec(`INSERT INTO settings (key, value) VALUES ('traffic', '{"members":"viewer"}') ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	for _, scope := range []string{"", "&infrastructure=1"} {
		a = get("view", "protocol=ipv4"+scope)
		if near("another member"+scope, of(a, 3)[0].Total, 600*mega, 300*mega); a.Pairs {
			t.Error("whom others exchange traffic with is not open to members")
		}
		near("the own one"+scope, of(a, 2)[0].Total, 1200*mega, 600*mega)
	}
	h.exec(`UPDATE settings SET value = '{"members":"public"}' WHERE key = 'traffic'`)
	near("for a visitor", of(get("", "protocol=ipv4"), 2)[0].Total, 300*mega, 600*mega)
	h.exec(`UPDATE settings SET value = '{"members":"viewer"}' WHERE key = 'traffic'`)
	for query, want := range map[string]int{"protocol=ipx": 422, "protocol=ipv4&category=errors": 403, "protocol=ipv4&vlan=3": 404} {
		if c := h.call("view", "GET", "/traffic/members?"+query, nil, nil); c != want {
			t.Errorf("%s: %d, want %d", query, c, want)
		}
	}
	// Who does not use an IP version is not in its list.
	if a = get("op", "protocol=ipv6&vlan=1"); len(of(a, 2)) != 1 || of(a, 2)[0].ID != 2 || len(of(a, 3)) != 1 {
		t.Errorf("%+v", a.Items)
	}
}

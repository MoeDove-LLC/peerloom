package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"peerloom/internal/flowread"
)

// flowsWire is the way from sflowtool to the server: the real reader with a clock
// that the test moves, and the real call behind a connection that can break.
type flowsWire struct {
	*flowsLab
	*httptest.Server
	mu    sync.Mutex
	now   time.Time
	away  bool // nobody answers
	calls int
	out   *io.PipeWriter
	end   context.CancelFunc
	done  chan error
	x     *flowread.Reader
	key   string
	lost  int64 // samples that readers gave up
}

func newFlowsWire(h *flowsLab) *flowsWire {
	f := &flowsWire{flowsLab: h, key: h.apiKey(1)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		away := f.away
		f.calls++
		lose := f.calls%7 == 0
		f.mu.Unlock()
		if away {
			w.WriteHeader(503)
			return
		}
		answer := httptest.NewRecorder()
		h.h.ServeHTTP(answer, r)
		if lose { // counted, and nobody hears about it
			w.WriteHeader(502)
			return
		}
		w.WriteHeader(answer.Code)
		_, _ = w.Write(answer.Body.Bytes())
	}))
	h.t.Cleanup(f.Close)
	return f
}

func (f *flowsWire) clock() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }

func (f *flowsWire) at(t time.Time) { f.mu.Lock(); f.now = t; f.mu.Unlock() }

func (f *flowsWire) gone(away bool) { f.mu.Lock(); f.away = away; f.mu.Unlock() }

func (f *flowsWire) start() {
	in, out := io.Pipe()
	ctx, end := context.WithCancel(context.Background())
	f.x = &flowread.Reader{Traffic: f.URL + flowsURL, Key: f.key, Interval: 2 * time.Millisecond, Now: f.clock}
	f.out, f.end, f.done = out, end, make(chan error, 1)
	go func() { err := f.x.Run(ctx, in); in.Close(); f.done <- err }()
}

func (f *flowsWire) stop() {
	f.t.Helper()
	f.end()
	if err := <-f.done; err != nil {
		f.t.Error("the reader:", err)
	}
	f.lost += f.x.Dropped
}

// Lines wait in two places inside the reader. These push them through.
var flowsPadding = strings.Repeat("-\n", 4200) + strings.Repeat(strings.Repeat("-", 1000)+"\n", 70)

// feed returns when the reader has taken the lines at the time of its clock.
func (f *flowsWire) feed(lines string) {
	if _, err := io.WriteString(f.out, lines+flowsPadding); err != nil {
		f.t.Fatal(err, <-f.done)
	}
}

// flowsLine is what sflowtool prints for n frames of the same kind.
func flowsLine(agent string, port, tag int, src, dst string, family, size, rate, n int) string {
	kind, a, b := "0x0800", "192.0.2.1", "192.0.2.3"
	if family == 6 {
		kind, a, b = "0x86dd", "2001:db8:1::1", "2001:db8:1::3"
	}
	return strings.Repeat(fmt.Sprintf("FLOW,%s,%d,0,%s,%s,%s,%d,%d,%s,%s,6,0x00,64,40000,443,0x10,%d,%d,%d\n", agent, port, src, dst, kind, tag, tag, a, b, size, size-18, rate), n)
}

// A day of known traffic, from the lines of sflowtool to every address that
// shows it. 100 Mbit/s for a day are 1.08 TB.
func TestFlowsOfADay(t *testing.T) {
	h := newFlowsLab(t)
	// Both infrastructures use tag 10, and members 2 and 3 have the same router on
	// both, so only the switch tells which LAN a frame was on.
	h.exec(`DELETE FROM learned_macs WHERE port_id IN (11, 13); INSERT INTO learned_macs (port_id,vlan_id,mac,first_seen,last_seen) VALUES (11,2,?,'2026-01-01T00:00:00Z','2026-01-02T00:00:00Z'),(13,2,?,'2026-01-01T00:00:00Z','2026-01-02T00:00:00Z')`, flowsMac(1), flowsMac(3))
	f := newFlowsWire(h)
	const periods = 288
	last := flowsEnd(0)
	if next := time.Until(last.Add(5 * time.Minute)); next < 10*time.Second {
		time.Sleep(next) // the server takes nothing that is older than a day
		last = flowsEnd(0)
	}
	first := last.Add(-(periods - 1) * 5 * time.Minute)
	// 1500 bytes for 25,000 frames are 1 Mbit/s when a sample comes in a period.
	mbit := func(agent string, port, tag, from, to, family, n int) string {
		return flowsLine(agent, port, tag, flowsMac(from), flowsMac(to), family, 1500, 25_000, n)
	}
	const sw1, sw2, sw3 = "198.51.100.10", "10.0.0.2", "198.51.100.30"
	same := mbit(sw1, 1, 10, 1, 3, 4, 100) + mbit(sw1, 3, 10, 3, 1, 4, 10) + // member 2 and 3 on LAN One
		mbit(sw1, 2, 10, 2, 3, 6, 20) + mbit(sw1, 3, 10, 3, 2, 6, 5) + // IPv6 on another port of member 2
		mbit(sw2, 1, 10, 1, 3, 4, 40) + // LAN Two
		mbit(sw1, 1, 30, 31, 33, 4, 8) + // the private VLAN on the same port
		mbit(sw1, 1, 10, 1, 2, 4, 3) + // from one port of member 2 to the other one
		mbit(sw1, 9, 10, 6, 1, 4, 7) + // came in over the core and was counted before
		mbit(sw3, 1, 10, 6, 1, 4, 7) + // where it entered: member 6
		"CNTR,198.51.100.10,1,6,10000000000,1,3,1,2,3\n"
	half := strings.Index(same, "FLOW,"+sw2)
	f.at(first.Add(-time.Minute))
	f.start()
	for i := range periods {
		end := first.Add(time.Duration(i) * 5 * time.Minute)
		f.at(end.Add(-3 * time.Minute))
		switch i {
		case 60: // the server is away for an hour
			f.gone(true)
		case 72:
			f.gone(false)
		case 100: // the reader is started again in the middle of a period
			f.feed(same[:half])
			f.settle()
			f.stop()
			f.start()
			f.feed(same[half:])
			continue
		case 144: // the router of member 6 now belongs to member 4
			f.settle()
			h.exec(`INSERT INTO learned_macs (port_id,vlan_id,mac,first_seen,last_seen) VALUES (4,1,?,'2026-01-03T00:00:00Z','2026-01-03T00:00:00Z')`, flowsMac(6))
		}
		f.feed(same)
	}
	f.at(last)
	f.settle()
	f.stop()
	if f.lost != 0 {
		t.Errorf("%d samples were given up", f.lost)
	}

	const tera = 1e12
	perMbit := 300.0 * periods / 8 * mega // bytes of 1 Mbit/s in the whole time
	if got := 100 * perMbit; got != 1.08*tera {
		t.Fatal(got)
	}
	type sides struct{ in, out float64 } // Mbit/s over the whole time
	years := fmt.Sprintf("start=%d&end=%d", last.Unix()-900*86400, last.Unix())
	near := func(a trafficNumber, b float64) bool { return math.Abs(float64(a)-b) <= 1e-6*math.Abs(b) }
	for _, q := range []string{fmt.Sprintf("start=%d&end=%d", last.Unix()-86400, last.Unix()), "period=week", "period=month", "period=year", years} {
		for member, partners := range map[int]map[int64]sides{
			2: {3: {15, 168}, 6: {3.5, 0}, 4: {3.5, 0}}, 3: {2: {168, 15}}, 4: {2: {0, 3.5}}, 6: {2: {0, 3.5}},
		} {
			var got flowsPartnersAnswer
			h.must(200, "op", "GET", fmt.Sprintf("/traffic/members/%d/partners?%s", member, q), nil, &got)
			if len(got.Items) != len(partners) {
				t.Errorf("%s: member %d has %d partners: %s", q, member, len(got.Items), got)
			}
			for _, x := range got.Items {
				want := partners[x.MemberID]
				if !near(x.In, want.in*perMbit) || !near(x.Out, want.out*perMbit) || !near(x.Sum, (want.in+want.out)*perMbit) {
					t.Errorf("%s: member %d with %s: %g and %g, want %g and %g", q, member, x.Name, x.In/trafficNumber(perMbit), x.Out/trafficNumber(perMbit), want.in, want.out)
				}
				var pair TrafficSeries
				h.must(200, "op", "GET", fmt.Sprintf("/traffic/members/%d/partners/%d?%s", member, x.MemberID, q), nil, &pair)
				if pair.Stats == nil || !near(pair.Stats.Total.In, want.in*perMbit) || !near(pair.Stats.Total.Out, want.out*perMbit) {
					t.Errorf("%s: chart of member %d with %s: %+v, want %g and %g", q, member, x.Name, pair.Stats, want.in*perMbit, want.out*perMbit)
				}
			}
		}
		for path, want := range map[string]sides{
			"/traffic/members/2/partners/3?protocol=ipv4": {10, 148}, "/traffic/members/2/partners/3?protocol=ipv6": {5, 20}, "/traffic/members/2/partners/3?vlan=1": {15, 120}, "/traffic/members/2/partners/3?vlan=2": {0, 40}, "/traffic/members/2/partners/3?vlan=3": {0, 8},
			"/traffic/members/2?protocol=ipv4": {151, 20}, "/traffic/members/2?protocol=ipv6": {20, 5}, "/traffic/members/3?protocol=ipv4": {10, 148}, "/traffic/ports/1?protocol=ipv4": {111, 17}, "/traffic/ports/1?protocol=ipv4&vlan=1": {103, 17}, "/traffic/ports/1?protocol=ipv4&vlan=3": {8, 0}, "/traffic/ports/2?protocol=ipv4": {0, 3},
			"/traffic/vlans/1?protocol=ipv4": {120, 120}, "/traffic/vlans/1?protocol=ipv6": {25, 25}, "/traffic/vlans/2?protocol=ipv4": {40, 40}, "/traffic/vlans/3?protocol=ipv4": {8, 8},
		} {
			if q == years && strings.Contains(path, "vlan=") && strings.Contains(path, "partners") {
				continue // days between members know no VLANs; the window begins later
			}
			var got TrafficSeries
			h.must(200, "op", "GET", path+"&"+q, nil, &got)
			if got.Stats == nil || !near(got.Stats.Total.In, want.in*perMbit) || !near(got.Stats.Total.Out, want.out*perMbit) {
				t.Errorf("%s&%s: %+v, want %g and %g", path, q, got.Stats, want.in*perMbit, want.out*perMbit)
			}
			// One sample stands for 25,000 frames.
			h.must(200, "op", "GET", path+"&category=packets&"+q, nil, &got)
			if got.Stats == nil || !near(got.Stats.Total.In, want.in*periods*25_000) || !near(got.Stats.Total.Out, want.out*periods*25_000) {
				t.Errorf("%s&%s: %+v packets, want %g and %g", path, q, got.Stats, want.in*periods*25_000, want.out*periods*25_000)
			}
		}
		var all struct{ Items []FlowsMember }
		h.must(200, "op", "GET", "/traffic/partners?"+q, nil, &all)
		for _, x := range all.Items {
			if want := map[int64]float64{2: 196, 3: 183, 4: 3.5, 6: 3.5}[x.MemberID]; !near(x.Sum, want*perMbit) {
				t.Errorf("%s: %s has %g, want %g", q, x.Name, x.Sum/trafficNumber(perMbit), want)
			}
		}
	}
	for path, want := range map[string]sides{
		"p2p?svli=1&dvli=3": {10, 100}, "p2p?svli=3&dvli=1": {100, 10}, "p2p?svli=2&dvli=3&protocol=ipv6": {5, 20}, "p2p?svli=21&dvli=23": {0, 40}, "p2p?svli=31&dvli=33": {0, 8}, "multip2p?scid=2&dcid=3": {15, 168}, "multip2p?scid=3&dcid=2&protocol=ipv4": {148, 10},
		"vlaninterface?id=1": {103, 17}, "vlaninterface?id=21": {40, 0}, "vlan?id=1&protocol=ipv4": {120, 120}, "vlan?id=2&protocol=ipv4": {40, 40}, "customer?id=2&protocol=ipv4": {151, 20}, "virtualinterface?id=1&protocol=ipv4": {111, 17},
	} {
		for _, period := range []string{"day", "week", "month", "year"} {
			var got struct{ Statistics map[string]float64 }
			w := h.raw("op", "GET", "/grapher/"+path+"&type=json&period="+period, nil)
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			// These totals are bits, as they always were.
			if s := got.Statistics; math.Abs(s["maxin"]-want.in*mega) > 10 || math.Abs(s["maxout"]-want.out*mega) > 10 || period == "day" && math.Abs(s["totalout"]-want.out*mega*300*periods) > 1e6 {
				t.Errorf("%s over a %s: %v, want %g and %g", path, period, s, want.in, want.out)
			}
		}
	}
	st, err := h.Traffic.FlowState(t.Context(), last)
	if err != nil {
		t.Fatal(err)
	}
	n := map[string]int64{}
	for reason, c := range st.Reasons {
		n[reason] = c.Samples
	}
	if n[""] != periods*193 || n[flowsCore] != periods*7 || len(n) != 2 {
		t.Errorf("samples: %v", n)
	}
}

// settle waits until everything that is over has arrived.
func (f *flowsWire) settle() {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		var n int64
		_, n, _ = f.Traffic.FlowSpan(f.t.Context(), false)
		if n >= f.clock().Truncate(5*time.Minute).Unix() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.t.Error("the reports do not arrive")
}

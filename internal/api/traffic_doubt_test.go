package api

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// A switch port keeps its history when it is given to somebody else. What the
// one before did there is not for whoever comes next, and not for the public.
func TestTrafficOfAPortThatChangedHands(t *testing.T) {
	l := newTrafficLab(t)
	l.audience("core", "public")
	// Member 3 has been on port 4, which becomes one end of the core link.
	l.exec(`DELETE FROM core_links; DELETE FROM port_links WHERE id = 4; UPDATE port_links SET switch_port_id = 4 WHERE id = 3`)
	l.measure(time.Now().Add(-40*time.Minute), 4)
	l.exec(`UPDATE port_links SET switch_port_id = 3 WHERE id = 3; INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (6,3,4,'connected'); INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id,enabled) VALUES (2,1,6,5,1)`)
	var got TrafficSeries
	if c := l.call("", "GET", "/traffic/core-links/1?link=2", nil, &got); c != 200 || len(got.Points) != 0 || got.LastAt != 0 {
		t.Errorf("a visitor sees %d values of the member who had the port: %d", len(got.Points), c)
	}
	l.measure(l.now.Add(5*time.Minute), 3)
	if c := l.call("", "GET", "/traffic/core-links/1?link=2", nil, &got); c != 200 || len(got.Points) != 2 || got.Stats.Average.In != 640e6 || got.Ports != 1 || got.Capacity != 1e9 || got.Subject.Name != "sw1 Et4" {
		t.Errorf("the link itself: %d %+v %+v", c, got, got.Stats)
	}
	// Port 2 has been full for somebody else. The LAG that has it now is not.
	trafficWeight[2] = 0
	defer func() { trafficWeight[2] = 20 }()
	l.exec(`DELETE FROM port_links WHERE id = 2; INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (7,1,2,'connected')`)
	l.measure(l.now.Add(5*time.Minute), 2)
	var use Page[TrafficUse]
	l.call("op", "GET", "/traffic/utilisation?period=day&kind=port&q=example", nil, &use)
	if len(use.Items) != 1 || use.Items[0].Busiest != "sw1 Et1" || use.Items[0].BusiestUse != 8 {
		t.Errorf("busiest link: %+v", use.Items)
	}
}

// Values further back stand for longer periods. An hour in the middle of one
// must not look as if nothing had been measured.
func TestTrafficFreeRangeInThePast(t *testing.T) {
	l := newTrafficLab(t)
	then := time.Now().UTC().AddDate(0, 0, -100).Truncate(24 * time.Hour).Add(10 * time.Hour)
	l.measure(then, 25) // two hours
	at := then.Add(30 * time.Minute).Unix()
	for path, step := range map[string]int64{"/traffic/members/2": 7200, "/grapher/customer?id=2&type=json": 7200} {
		w := l.get("op", "", path+map[bool]string{true: "&", false: "?"}[strings.Contains(path, "?")]+fmt.Sprintf("start=%d&end=%d", at, at+3600))
		var got struct {
			TrafficSeries
			Params     map[string]any
			Statistics map[string]float64
		}
		if strings.HasPrefix(path, "/traffic") {
			w = l.raw("op", "GET", path+fmt.Sprintf("?start=%d&end=%d", at, at+3600), nil)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		if got.Statistics != nil {
			if got.Statistics["averagein"] != 240e6 || got.Params["period_start"] != float64(then.Unix()) || got.Params["period_end"] != float64(then.Unix()+step) {
				t.Errorf("%s: %s", path, w.Body)
			}
		} else if len(got.Points) != 1 || got.Start != then.Unix() || got.End != then.Unix()+step || got.Stats.Measured != 1 {
			t.Errorf("%s: %s", path, w.Body)
		}
	}
	// A range that is still going on ends now.
	var got TrafficSeries
	now := time.Now().Unix()
	l.call("op", "GET", fmt.Sprintf("/traffic/members/2?start=%d", now-200*86400), nil, &got)
	if got.End > time.Now().Unix() || got.End < now || got.Start%got.Step != 0 {
		t.Errorf("%d to %d", got.Start, got.End)
	}
}

type trafficRanks struct {
	Items []struct {
		MemberID       int64
		Name           string
		Sum, Share     *float64
		Before         *float64
		Total, Average struct{ In, Out *float64 }
	}
	Sum   struct{ In, Out *float64 }
	Twice bool
}

// Growth is about traffic, not about how much of it was measured.
func TestTrafficRankingAgainstAShorterPeriod(t *testing.T) {
	l := newTrafficLab(t)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	l.measure(today.Add(-26*time.Hour), 61) // two hours of one day and three of the next
	if _, err := l.Traffic.Maintain(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	var got trafficRanks
	l.call("op", "GET", "/traffic/ranking", nil, &got)
	if len(got.Items) != 2 {
		t.Fatalf("%+v", got)
	}
	for _, v := range got.Items {
		if v.Before == nil || v.Sum == nil || math.Abs(*v.Before / *v.Sum - 1) > 0.001 {
			t.Errorf("%s: the same traffic as the day before shows as a change", v.Name)
		}
	}
	if got.Twice {
		t.Error("nobody resells here")
	}
	l.exec(`UPDATE switch_ports SET role = 'fanout' WHERE id = 1`)
	// Two hours say nothing about a week.
	got = trafficRanks{}
	l.measure(today.Add(-21*time.Hour+5*time.Minute), 100)
	if _, err := l.Traffic.Maintain(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	l.call("op", "GET", "/traffic/ranking", nil, &got)
	if !got.Twice {
		t.Error("traffic that goes through a reseller counts twice, and nobody says so")
	}
	if len(got.Items) != 2 || got.Items[0].Before != nil {
		t.Errorf("two hours are compared with eleven: %+v", got)
	}
}

// One member without a usable counter must not empty the sums of the others.
func TestTrafficRankingWithUnknownValues(t *testing.T) {
	l := newTrafficLab(t)
	errors := func(port int, n uint32) {
		c := l.device.Counters[port]
		c.Errors = [2]uint32{n, n}
		l.device.Counters[port] = c
	}
	errors(3, 1000)
	yesterday := time.Now().UTC().Truncate(24 * time.Hour).Add(-12 * time.Hour)
	l.measure(yesterday, 1)
	errors(3, 0) // cleared
	errors(1, 300)
	l.device.Uptime += 30_000
	l.agent.Serve(l.device.Values())
	l.now = l.now.Add(5 * time.Minute)
	if _, err := l.poller.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Traffic.Maintain(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	var got trafficRanks
	l.call("op", "GET", "/traffic/ranking?category=errors", nil, &got)
	if len(got.Items) != 2 || got.Items[0].MemberID != 2 || got.Items[0].Sum == nil || *got.Items[0].Sum != 600 || got.Items[0].Share == nil || *got.Items[0].Share != 1 || got.Sum.In == nil || *got.Sum.In != 300 {
		t.Errorf("a member whose errors are known: %+v", got)
	}
	if len(got.Items) == 2 && (got.Items[1].Sum != nil || got.Items[1].Average.In != nil) {
		t.Errorf("unknown errors became a number: %+v", got.Items[1])
	}
}

// Somebody else's port and one that does not exist look the same, whichever way
// it is asked for.
func TestTrafficNumbersOfOthers(t *testing.T) {
	l := newTrafficLab(t)
	for _, user := range []string{"", "view", "mgr"} {
		for _, paths := range [][2]string{{"/traffic/ports/2", "/traffic/ports/99"}, {"/traffic/links/3", "/traffic/links/99"}, {"/traffic/ports/2?category=errors", "/traffic/ports/99?category=errors"}, {"/grapher/physicalinterface?id=3", "/grapher/physicalinterface?id=99"}, {"/grapher/virtualinterface?id=2", "/grapher/virtualinterface?id=99"}} {
			a, b := l.get(user, "", paths[0]), l.get(user, "", paths[1])
			if !strings.HasPrefix(paths[0], "/grapher") {
				a, b = l.raw(user, "GET", paths[0], nil), l.raw(user, "GET", paths[1], nil)
			}
			if a.Code != b.Code || a.Body.String() != b.Body.String() || a.Code == 200 {
				t.Errorf("%q: %s gives %d %s, %s gives %d %s", user, paths[0], a.Code, a.Body, paths[1], b.Code, b.Body)
			}
		}
	}
}

// Only what every visitor gets from the same address may be kept by a proxy.
func TestTrafficGraphsInProxies(t *testing.T) {
	l := newTrafficLab(t)
	for _, k := range []string{"exchange", "vlans", "members"} {
		l.audience(k, "public")
	}
	for path, want := range map[string]string{"/grapher/ixp": "public", "/grapher/ixp?category=errs": "private", "/grapher/vlan?id=1": "public", "/grapher/vlan?id=2": "private", "/grapher/customer?id=2": "public", "/grapher/physicalinterface?id=1": "public"} {
		if w := l.get("op", "", path); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Cache-Control"), want+",") {
			t.Errorf("%s: %d %q, want %s", path, w.Code, w.Header().Get("Cache-Control"), want)
		}
	}
	if w := l.get("mgr", "", "/grapher/customer"); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Cache-Control"), "private,") { // depends on who asks
		t.Errorf("the reader's own graph: %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
}

package flowread

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	running = "FLOW,192.0.2.250,3,9,001122334455,66778899aabb,0x0800,10,10,192.0.2.1,192.0.2.3,6,0x00,64,45012,179,0x18,85,67,512"
	reverse = "FLOW,192.0.2.250,9,3,66778899aabb,001122334455,0x0800,10,10,192.0.2.3,192.0.2.1,6,0x00,64,179,45012,0x10,70,52,512"
	second  = "FLOW,192.0.2.250,3,9,001122334455,66778899aabb,0x86dd,10,10,2001:DB8:0:0::1,2001:db8::3,6,0x00,64,179,40000,0x10,85,67,512"
)

func TestParse(t *testing.T) {
	r, ok := Parse(running + "\r\n")
	if !ok || r != (Report{Src: "192.0.2.1", Dst: "192.0.2.3", Proto: 4, VLAN: 10, Agent: "192.0.2.250", Count: 1}) {
		t.Errorf("IPv4: %v %+v", ok, r)
	}
	if r, ok = Parse(second); !ok || r.Src != "2001:db8::1" || r.Proto != 6 {
		t.Errorf("IPv6: %v %+v", ok, r)
	}
	if r, ok = Parse(strings.Replace(running, ",10,10,", ",0,0,", 1)); !ok || r.VLAN != 0 {
		t.Errorf("no tag: %v %+v", ok, r)
	}
	if r, ok = Parse(strings.Replace(running, "FLOW,192.0.2.250", "FLOW,?", 1)); !ok || r.Agent != "" {
		t.Errorf("an unreadable agent should not cost the sample: %v %+v", ok, r)
	}
	for what, line := range map[string]string{
		"empty": "", "counters": "CNTR,192.0.2.250,3,6,10000000000,1,3,1,2,3,4,5,6,7,8,9,10", "cut off": running[:80],
		"UDP": strings.Replace(running, ",6,0x00", ",17,0x00", 1), "another port": strings.Replace(running, ",179,", ",443,", 1),
		"a connection attempt": strings.Replace(running, "0x18", "0x02", 1), "its answer": strings.Replace(running, "0x18", "0x12", 1), "a refusal": strings.Replace(running, "0x18", "0x14", 1),
		"a goodbye": strings.Replace(running, "0x18", "0x11", 1), "no flags": strings.Replace(running, "0x18", "-", 1), "ARP": strings.Replace(running, "0x0800", "0x0806", 1),
		"mixed families": strings.Replace(running, "192.0.2.3", "2001:db8::3", 1), "one address twice": strings.Replace(running, "192.0.2.3", "192.0.2.1", 1), "no address": strings.Replace(running, "192.0.2.3", "-", 1),
	} {
		if r, ok := Parse(line); ok {
			t.Errorf("%s was taken for a session: %+v", what, r)
		}
	}
}

// taker answers like the server and remembers the calls.
type taker struct {
	*httptest.Server
	mu     sync.Mutex
	calls  [][]Report
	keys   []string
	status []int // answers to give first
	came   chan int
}

func newTaker(t *testing.T, status ...int) *taker {
	s := &taker{status: status, came: make(chan int, 100)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got []Report
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got == nil {
			t.Errorf("body: %v %v", got, err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		defer func() { s.came <- len(got) }()
		s.keys = append(s.keys, r.Header.Get("Authorization"))
		if len(s.status) > 0 {
			code := s.status[0]
			if s.status = s.status[1:]; code != 200 {
				w.WriteHeader(code)
				return
			}
		}
		s.calls = append(s.calls, got)
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": len(got), "ignored": 0, "reasons": map[string]int{}})
	}))
	t.Cleanup(s.Close)
	return s
}

func TestRunToTheEnd(t *testing.T) {
	s := newTaker(t)
	x := &Reader{URL: s.URL, Key: "secret", Interval: time.Hour}
	in := strings.Join([]string{running, "CNTR,1", reverse, running, strings.Repeat("x", 200_000), second, "garbage"}, "\n")
	if err := x.Run(t.Context(), strings.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	if len(s.calls) != 2 || len(s.calls[0]) != 0 || len(s.calls[1]) != 2 || s.keys[0] != "Bearer secret" {
		t.Fatalf("calls: %+v %v", s.calls, s.keys)
	}
	for _, r := range s.calls[1] {
		if r.Proto == 4 && r.Count != 3 || r.Proto == 6 && r.Count != 1 {
			t.Errorf("both directions should be one entry: %+v", r)
		}
		if at, err := time.Parse(time.RFC3339, r.SeenAt); err != nil || time.Since(at) > time.Minute {
			t.Errorf("time: %q", r.SeenAt)
		}
	}
	if x.Packets != 4 || x.Accepted != 2 || x.Lost != 0 {
		t.Errorf("counters: %+v", x)
	}
}

func TestRunKeepsReportsWhileTheServerIsAway(t *testing.T) {
	s := newTaker(t, 200, 503, 502)
	in, feed := io.Pipe()
	done := make(chan error, 1)
	x := &Reader{URL: s.URL, Interval: 20 * time.Millisecond}
	ctx, stop := context.WithCancel(t.Context())
	go func() { done <- x.Run(ctx, in) }()
	_, _ = io.WriteString(feed, running+"\n")
	for range 4 { // the greeting, two failures, the delivery
		select {
		case <-s.came:
		case <-time.After(5 * time.Second):
			t.Fatal("no call came")
		}
	}
	// A signal ends it although the input stays open, and nothing is lost.
	_, _ = io.WriteString(feed, second+"\n"+second+"\n")
	time.Sleep(5 * time.Millisecond)
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it does not stop")
	}
	var v4, v6 int64
	for _, c := range s.calls {
		for _, r := range c {
			if r.Proto == 4 {
				v4 += r.Count
			} else {
				v6 += r.Count
			}
		}
	}
	if v4 != 1 || v6 != x.Packets-1 || x.Lost != 0 {
		t.Errorf("delivered %d and %d of %d packets, lost %d", v4, v6, x.Packets, x.Lost)
	}
}

func TestRunStopsWhenRefused(t *testing.T) {
	for _, status := range []int{401, 403, 404} {
		s := newTaker(t, status)
		in, _ := io.Pipe() // stays open: the refusal alone must end it
		if err := (&Reader{URL: s.URL}).Run(t.Context(), in); !errors.Is(err, ErrRefused) {
			t.Errorf("%d: %v", status, err)
		}
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") }))
	defer page.Close()
	if err := (&Reader{URL: page.URL}).Run(t.Context(), strings.NewReader("")); !errors.Is(err, ErrRefused) {
		t.Errorf("some other site: %v", err)
	}
	s := newTaker(t, 200)
	away := httptest.NewServer(http.RedirectHandler(strings.Replace(s.URL, "127.0.0.1", "localhost", 1), http.StatusTemporaryRedirect))
	defer away.Close()
	if err := (&Reader{URL: away.URL}).Run(t.Context(), strings.NewReader("")); !errors.Is(err, ErrRefused) || len(s.calls) != 0 {
		t.Errorf("a redirect to another host: %v, %d calls there", err, len(s.calls))
	}
}

func TestPrint(t *testing.T) {
	var out bytes.Buffer
	if err := (&Reader{Out: &out}).Run(t.Context(), strings.NewReader(running+"\n")); err != nil {
		t.Fatal(err)
	}
	var got []Report
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got) != 1 || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("%q %v", out.String(), err)
	}
}

func TestWaitingIsLimited(t *testing.T) {
	x, held := &Reader{}, map[pair]*Report{}
	for i := range waiting + 5 {
		x.hold(held, Report{Src: "a", Dst: "b", VLAN: i, Count: 1})
	}
	x.hold(held, Report{Src: "b", Dst: "a", VLAN: 0, Count: 1})
	if len(held) != waiting || x.Lost != 5 || held[pair{"a", "b", "", 0}].Count != 2 {
		t.Errorf("%d held, %d lost", len(held), x.Lost)
	}
}

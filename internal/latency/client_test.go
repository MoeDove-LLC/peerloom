package latency

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSum(t *testing.T) {
	r, at, ms := Round{Requests: 5, Late: time.Second}, time.Now(), time.Millisecond
	for _, x := range []struct {
		name string
		in   []echo
		want Result
	}{
		{"all came back", []echo{{at, 3 * ms}, {at, ms}, {at, 9 * ms}}, Result{3, 3, ms, 3 * ms, 9 * ms}},
		{"one was lost and one came too late", []echo{{at, 4 * ms}, {at, 0}, {at, 2 * ms}, {at, 2 * time.Second}}, Result{4, 2, 2 * ms, 3 * ms, 4 * ms}},
		{"nobody answered", []echo{{at, 0}, {at, 0}}, Result{Sent: 2}},
		{"nothing could be sent", []echo{{}, {}}, Result{}},
	} {
		if got := r.sum(x.in); got != x.want {
			t.Errorf("%s: %+v", x.name, got)
		}
	}
}

// usable skips a test where the kernel or the machine lets nobody measure.
func usable(t *testing.T, addresses ...string) (out []netip.Addr) {
	reach, err := near()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range addresses {
		a := netip.MustParseAddr(s)
		c, err := listen(a.Is6())
		if err != nil || !reach(a) {
			t.Skipf("%s cannot be measured here: %v", a, err)
		}
		c.Close()
		out = append(out, a)
	}
	return out
}

func TestRound(t *testing.T) {
	targets := usable(t, "127.0.0.1", "::1", "127.0.0.2")
	begun := time.Now()
	got, err := Round{Requests: 5, Gap: 30 * time.Millisecond, Late: 100 * time.Millisecond}.Run(t.Context(), targets)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range got {
		if r.Sent != 5 || r.Received != 5 || r.Lowest <= 0 || r.Median < r.Lowest || r.Highest < r.Median || r.Highest > 100*time.Millisecond {
			t.Errorf("%s: %+v", targets[i], r)
		}
	}
	if took := time.Since(begun); took < 220*time.Millisecond { // 4 gaps and the wait
		t.Errorf("the requests were not spread: %s", took)
	}
	// Broadcasts are refused by the kernel. That is no silence of the other side.
	broadcast := netip.MustParseAddr("127.255.255.255")
	if got, err = (Round{Requests: 2, Gap: time.Millisecond, Late: time.Millisecond}).Run(t.Context(), []netip.Addr{targets[0], broadcast}); err != nil || got[0].Sent != 2 || got[1] != (Result{}) {
		t.Errorf("an address that cannot be asked: %+v %v", got, err)
	}
	if _, err = (Round{Requests: 2, Gap: time.Millisecond, Late: time.Millisecond}).Run(t.Context(), []netip.Addr{broadcast}); err == nil {
		t.Error("nothing could be sent, and that was no error")
	}
}

// server stands in for Peerloom. answer decides about each report.
type server struct {
	mu      sync.Mutex
	reports []Report
	calls   int
	behind  int64
	answer  func(call int) int
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer secret" {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":{"code":"unauthorized","message":"Sign in to continue"}}`))
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /admin/api/v4/latency/targets":
		json.NewEncoder(w).Encode(Targets{Now: time.Now().Unix() - s.behind, Targets: []Target{{7, 4, "127.0.0.1", "Example", "LAN"}, {9, 4, "198.51.100.7", "Far away", "LAN"}}})
	case "POST /admin/api/v4/latency/results":
		s.calls++
		if code := s.answer(s.calls); code != 200 {
			w.WriteHeader(code)
			return
		}
		var in Report
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			w.WriteHeader(400)
			return
		}
		s.reports = append(s.reports, in)
		w.Write([]byte(`{"accepted":1,"ignored":0,"reasons":{}}`))
	default:
		w.WriteHeader(404)
	}
}

func trial(url, key string) *Client {
	return &Client{URL: url + "/", Key: key, Host: "probe", Period: time.Second, Round: Round{Requests: 3, Gap: 50 * time.Millisecond, Late: 50 * time.Millisecond}}
}

// A server that is away for a moment gets everything later, in order, and the
// periods follow its clock.
func TestReports(t *testing.T) {
	usable(t, "127.0.0.1")
	s := &server{behind: 3600, answer: func(call int) int { return map[bool]int{true: 503, false: 200}[call == 2 || call == 3] }}
	at := httptest.NewServer(s)
	defer at.Close()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- trial(at.URL, "secret").Run(ctx) }()
	for begun := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		n := len(s.reports)
		s.mu.Unlock()
		if n >= 4 {
			break
		}
		if time.Since(begun) > 20*time.Second {
			t.Fatalf("%d reports arrived", n)
		}
	}
	stop()
	if err := <-done; err != nil {
		t.Errorf("stopping: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.reports {
		if behind := time.Now().Unix() - r.Time; behind < 3590 || behind > 3630 || i > 0 && r.Time < s.reports[i-1].Time { // whole seconds, so one may come twice
			t.Errorf("report %d is for %d, %d seconds behind", i, r.Time, behind)
		}
		if len(r.Results) != 1 || r.Elsewhere != 1 || r.Host != "probe" || r.Results[0].ID != 7 || r.Results[0].Received != 3 || r.Results[0].Median == nil || *r.Results[0].Median <= 0 {
			t.Errorf("report %d: %+v", i, r)
		}
	}
	if s.calls < 6 {
		t.Errorf("%d calls: the refused ones were not repeated", s.calls)
	}
}

func TestRefused(t *testing.T) {
	at := httptest.NewServer(&server{})
	defer at.Close()
	if err := trial(at.URL, "wrong").Run(t.Context()); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "Sign in") {
		t.Errorf("a wrong key: %v", err)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) }))
	defer other.Close()
	if err := trial(other.URL, "secret").Run(t.Context()); !errors.Is(err, ErrRefused) {
		t.Errorf("another website: %v", err)
	}
	// The host "localhost" stands for somebody else's.
	asked := 0
	other2 := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer other2.Close()
	away := httptest.NewServer(http.RedirectHandler(strings.Replace(other2.URL, "127.0.0.1", "localhost", 1), http.StatusTemporaryRedirect))
	defer away.Close()
	if err := trial(away.URL, "secret").Run(t.Context()); !errors.Is(err, ErrRefused) || asked != 0 {
		t.Errorf("a redirect to another host: %v, asked %d times", err, asked)
	}
}

func TestOnce(t *testing.T) {
	usable(t, "127.0.0.1")
	at := httptest.NewServer(&server{})
	defer at.Close()
	var out strings.Builder
	if err := trial(at.URL, "secret").Once(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "127.0.0.1  3 of 3") || !strings.Contains(s, "Example") || !strings.Contains(s, "1 of 2 addresses are in networks") {
		t.Error(s)
	}
}

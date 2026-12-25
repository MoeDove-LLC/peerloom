package latency

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Readers who come at the same moment share one picture, and one who leaves does
// not take it from the others.
func TestSmokepingTogether(t *testing.T) {
	var asked atomic.Int32
	proceed := make(chan struct{})
	at := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		<-proceed
		w.Write([]byte("\x89PNG\r\n\x1a\n"))
	}))
	defer at.Close()
	s := &Smokeping{}
	left, leave := context.WithCancel(t.Context())
	first := make(chan error)
	go func() { _, err := s.Get(left, at.URL); first <- err }()
	for asked.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	leave()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("the one who left: %v", err)
	}
	others := make(chan error)
	for range 5 {
		go func() { _, err := s.Get(t.Context(), at.URL); others <- err }()
	}
	time.Sleep(20 * time.Millisecond)
	close(proceed)
	for range 5 {
		if err := <-others; err != nil {
			t.Errorf("one of the others: %v", err)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times for one picture", n)
	}
}

func TestSmokeping(t *testing.T) {
	const png = "\x89PNG\r\n\x1a\nrest"
	asked := map[string]int{}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked["other"]++
		w.Write([]byte(png))
	}))
	defer other.Close()
	at := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked[r.URL.Path]++
		if r.Header.Get("User-Agent") != "Peerloom" {
			t.Errorf("sent as %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/smokeping/":
			if r.URL.RawQuery != "displaymode=a;start=now-3hours;end=now;target=infra_1.vlan_2.vlanint_30_ipv6" {
				t.Errorf("asked for %s", r.URL.RawQuery)
			}
			w.Write([]byte(png))
		case "/here/":
			http.Redirect(w, r, "/smokeping/?displaymode=a;start=now-3hours;end=now;target=infra_1.vlan_2.vlanint_30_ipv6", 302)
		case "/away/":
			http.Redirect(w, r, other.URL, 302)
		case "/page/":
			w.Write([]byte("<html>no such target</html>"))
		case "/large/":
			w.Write([]byte(png))
			w.Write(bytes.Repeat([]byte{0}, pictureSize))
		default:
			w.WriteHeader(500)
		}
	}))
	defer at.Close()
	s := &Smokeping{}
	for range 3 {
		if got, err := s.Get(t.Context(), Picture(at.URL+"/smokeping/?target=LAN", 1, 2, 30, 6, "3hours")); err != nil || string(got) != png {
			t.Fatalf("%q %v", got, err)
		}
	}
	if asked["/smokeping/"] != 1 {
		t.Errorf("asked %d times for one picture", asked["/smokeping/"])
	}
	if _, err := s.Get(t.Context(), at.URL+"/here/"); err != nil {
		t.Errorf("a redirect on the same host: %v", err)
	}
	for path, want := range map[string]string{"/away/": "it leads to", "/page/": "no PNG", "/large/": "too large", "/broken/": "500"} {
		for range 2 {
			if _, err := s.Get(t.Context(), at.URL+path); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v", path, err)
			}
		}
		if asked[path] != 1 {
			t.Errorf("%s was asked for %d times", path, asked[path])
		}
	}
	if asked["other"] != 0 {
		t.Error("followed to another host")
	}
}

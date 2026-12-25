package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

type busy struct{}

func (busy) Error() string { return "database is locked" }
func (busy) Busy() bool    { return true }

// Saving again may help after a queue that was too long, unlike after a bug.
func TestFail(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{NotFound("Port"), 404, "not_found"},
		{errors.New("oops"), 500, "internal"},
		{busy{}, 503, "busy"},
		{fmt.Errorf("save: %w", busy{}), 503, "busy"},
	} {
		w := httptest.NewRecorder()
		Handler(func(http.ResponseWriter, *http.Request) error { return c.err }).ServeHTTP(w, httptest.NewRequest("PUT", "/x", nil))
		var out struct{ Error Error }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if w.Code != c.status || out.Error.Code != c.code || (w.Header().Get("Retry-After") != "") != (c.status == 503) {
			t.Errorf("%v: %d %+v %v", c.err, w.Code, out, w.Header())
		}
	}
}

func TestSameHost(t *testing.T) {
	for _, c := range []struct {
		from, to string
		follow   bool
	}{
		{"http://ix.example.net/a", "https://ix.example.net/a", true}, {"https://ix.example.net/a", "https://ix.example.net/b/", true},
		{"https://ix.example.net/a", "http://ix.example.net/a", false}, {"https://ix.example.net/a", "https://www.ix.example.net/a", false}, {"http://ix.example.net/a", "http://ix.example.net:8080/a", false},
	} {
		from, to := httptest.NewRequest("GET", c.from, nil), httptest.NewRequest("GET", c.to, nil)
		if got := SameHost(to, []*http.Request{from}) == nil; got != c.follow {
			t.Errorf("from %s to %s: %v", c.from, c.to, got)
		}
	}
}

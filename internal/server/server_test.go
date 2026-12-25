package server

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"peerloom/internal/db"
	"peerloom/internal/identity"
)

func TestRouting(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	h := (&Server{DB: d, ID: &identity.HTTP{Service: &identity.Service{DB: d}}, UI: fstest.MapFS{"index.html": {Data: []byte("APP")}, "assets/a.js": {Data: []byte("JS")}}}).Routes()
	for _, c := range []struct {
		path, body string
		status     int
	}{
		{"/healthz", `"ok"`, 200}, {"/", "APP", 200}, {"/members/12", "APP", 200},
		{"/assets/a.js", "JS", 200}, {"/assets/gone.js", "", 404}, {"/api/nope", `"not_found"`, 404}, {"/admin/api/v4/router/updated", `"signed_out"`, 401}, {"/admin/api/v4/nope", `"signed_out"`, 401},
		{"/../../etc/passwd", "invalid", 400}, // the standard library refuses dot-dot paths
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", c.path, nil))
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.body) {
			t.Errorf("%s: got %d %q", c.path, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, httptest.NewRequest("GET", "/patch-panel-port/1/loa/verify/x", nil)); w.Header().Get("X-Robots-Tag") != "noindex" {
		t.Error("search engines may list the page of a letter")
	}
	if w.Header().Get("Strict-Transport-Security") != "" {
		t.Error("without https, browsers must not be told to use nothing else")
	}
	for site, want := range map[string]int{"cross-site": 403, "same-origin": 404, "": 404} {
		r := httptest.NewRequest("POST", "/api/nope", nil)
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("POST with Sec-Fetch-Site %q: got %d want %d", site, w.Code, want)
		}
		// Another site must not lead anybody into another account.
		r = httptest.NewRequest("POST", "/api/session/peeringdb", strings.NewReader("{}"))
		r.Header.Set("Sec-Fetch-Site", site)
		w = httptest.NewRecorder()
		if h.ServeHTTP(w, r); (w.Code == 403) != (site == "cross-site") || w.Code < 400 {
			t.Errorf("the way to PeeringDB with Sec-Fetch-Site %q: got %d", site, w.Code)
		}
	}
}

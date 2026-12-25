package server

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"peerloom/internal/config"
	"peerloom/internal/db"
	"peerloom/internal/identity"
)

// Paths that other systems call must reach their handlers, not the interface.
func TestPlatformPaths(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	h := (&Server{Cfg: config.Config{BaseURL: "https://ixp.example.net", DataDir: t.TempDir()}, DB: d, ID: &identity.HTTP{Service: &identity.Service{DB: d}}, UI: fstest.MapFS{"index.html": {Data: []byte("APP")}}}).Routes()
	for path, want := range map[string]struct {
		status int
		body   string
	}{
		"/api/v4/ping": {200, `"software":"Peerloom"`}, "/api/v4/test": {200, "Authenticated: No"}, "/api/v4/test-auth": {401, "signed_out"},
		"/api/v4/member-export/ixf": {200, `"version": "1.0"`}, "/api/v4/member-export/ixf/0.6": {200, `"version": "0.6"`},
		"/apiv1/member-list/list": {200, `"version": "1.0"`}, "/apiv1/member-list/list/version/0.7": {200, `"version": "0.7"`},
		"/participants.json": {302, ""}, "/licenses.txt": {200, "SIL OPEN FONT LICENSE"}, "/docstore/file/download/1": {401, "signed_out"},
		"/admin/api/v4/nagios/birdseye-daemons": {401, "signed_out"}, "/admin/api/v4/sflow-receivers/pretag.map": {401, "signed_out"},
		"/admin/api/v4/router/updated": {401, "signed_out"}, "/api/search": {401, "signed_out"}, "/api/documents": {200, `"items":[]`}, "/api/settings": {401, "signed_out"},
		"/admin/api/v4/dns/arpa/1/4": {401, "signed_out"}, "/admin/api/v4/dns/arpa/1/4/bind": {401, "signed_out"},
		"/documents": {200, "APP"}, "/settings/jobs": {200, "APP"}, "/login": {200, "APP"},
		// The interface shows its "not found" page here. The status says the
		// same to search engines and scripts.
		"/public-content/support": {302, ""}, "/static/support": {302, ""}, "/public-content/a/b": {404, "APP"}, "/content/members/0/list.json": {200, "{}"},
		"/content/0/fees": {302, ""}, "/content/members/1/list": {404, "APP"}, "/content/5/fees": {404, "APP"}, "/weather-map/1": {404, "APP"}, "/statistics/p2p/1/2": {302, ""}, "/statistics/latency/1/ipv4": {302, ""}, "/statistics/ixp": {302, ""}, "/lg/rs1": {302, ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want.status || !strings.Contains(w.Body.String(), want.body) {
			t.Errorf("%s: %d %.200s", path, w.Code, w.Body)
		}
		w = httptest.NewRecorder()
		if h.ServeHTTP(w, httptest.NewRequest("HEAD", path, nil)); w.Code != want.status {
			t.Errorf("HEAD %s: %d", path, w.Code)
		}
	}
	for old, now := range map[string]string{"/auth/login": "/login", "/auth/logout": "/login", "/auth/lost-username": "/password/forgot", "/auth/lost-password": "/password/forgot"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", old, nil))
		if w.Code != 301 || w.Header().Get("Location") != now {
			t.Errorf("%s: %d to %q, want %q", old, w.Code, w.Header().Get("Location"), now)
		}
	}
	// Weather maps that exist again under their number. One that is not for
	// visitors looks like one that does not exist.
	if _, err := d.Exec(`INSERT INTO external_maps (id,name,url,height,min_role) VALUES (1,'LAN 1','https://maps.example.net/',600,'public'),(2,'LAN 2','https://maps.example.net/2',600,'viewer')`); err != nil {
		t.Fatal(err)
	}
	for old, want := range map[string]struct {
		status int
		to     string
	}{"/weather-map/1": {302, "/traffic/maps/1"}, "/weather-map/2": {404, ""}, "/weather-map/3": {404, ""}, "/weather-map/lan1": {404, ""}, "/weather-map/1/x": {404, ""}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", old, nil))
		if w.Code != want.status || w.Header().Get("Location") != want.to || want.status == 404 && w.Body.String() != "APP" {
			t.Errorf("%s: %d to %q %.100s", old, w.Code, w.Header().Get("Location"), w.Body)
		}
	}
	// Pages may frame this site's own addresses and nothing else. Only the small
	// page around a map lets itself be framed, see mapFrame.
	page, frame := httptest.NewRecorder(), httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest("GET", "/traffic/maps/1", nil))
	h.ServeHTTP(frame, httptest.NewRequest("GET", "/api/maps/1/frame", nil))
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self';") || strings.Contains(csp, "maps.example.net") || page.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("the page: %v", page.Header())
	}
	if csp := frame.Header().Get("Content-Security-Policy"); frame.Code != 200 || !strings.Contains(csp, "frame-src https://maps.example.net;") || frame.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("the frame: %d %v", frame.Code, frame.Header())
	}
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v4/ping", nil)); w.Header().Get("Strict-Transport-Security") != "max-age=31536000" {
		t.Errorf("behind https, browsers should hear that there is nothing else: %v", w.Header())
	}
	// A wrong key is an error everywhere a key is accepted.
	for _, path := range []string{"/admin/api/v4/nagios/birdseye-daemons", "/admin/api/v4/router/updated", "/api/v4/member-export/ixf", "/docstore/file/download/1"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-IXP-Manager-API-Key", "wrong")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 || strings.Contains(w.Body.String(), "signed_out") {
			t.Errorf("wrong key on %s: %d %s", path, w.Code, w.Body)
		}
	}
}

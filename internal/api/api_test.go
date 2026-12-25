package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/identity"
	"peerloom/internal/traffic"
)

// harness gives each test its own database and signed-in users: "op" runs the
// exchange, "mgr" and "view" belong to member 2, "" is anonymous.
type harness struct {
	*API
	t      *testing.T
	h      http.Handler
	cookie map[string]string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Close()
		// Mail that leaves in the background may be writing for a moment longer.
		for i := 0; os.RemoveAll(dir) != nil && i < 100; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	})
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{9}, 32))
	id := &identity.HTTP{Service: &identity.Service{DB: d, Box: box}}
	if err := id.Bootstrap(ctx, "Test IX", "op", "op@example.net", "test password one", identity.Locale{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (2,'Example Net','example','Example','full',64500),(3,'Other Net','other','Other','full',64501);
		INSERT INTO users (id,username,email,password_hash) SELECT 2,'mgr','m@example.net',password_hash FROM users WHERE id=1; INSERT INTO users (id,username,email,password_hash) SELECT 3,'view','v@example.net',password_hash FROM users WHERE id=1;
		INSERT INTO memberships (user_id,member_id,role) VALUES (2,2,'manager'),(3,2,'viewer')`); err != nil {
		t.Fatal(err)
	}
	measured, err := traffic.Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { measured.Close() })
	h := &harness{API: &API{DB: d, Box: box, ID: id, Traffic: measured}, t: t, cookie: map[string]string{}}
	r := chi.NewRouter()
	r.Use(id.Load)
	h.Mount(r)
	h.h = r
	for _, u := range []string{"op", "mgr", "view"} {
		tok, _, err := id.Login(ctx, identity.Attempt{Username: u, Password: "test password one", IP: "192.0.2.1"})
		if err != nil {
			t.Fatal(err)
		}
		h.cookie[u] = tok
	}
	return h
}

// call sends a request and decodes the reply into out when it is not nil.
func (h *harness) call(user, method, path string, body, out any) int {
	h.t.Helper()
	b := &bytes.Buffer{}
	if body = h.opened(method, path, body); body != nil {
		json.NewEncoder(b).Encode(body)
	}
	r := httptest.NewRequest(method, path, b)
	if user != "" {
		r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie[user]})
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			h.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
	}
	return w.Code
}

type failure struct {
	Error struct {
		Code    string
		Fields  map[string]string
		Details []Blocker
	}
}

func TestFacilities(t *testing.T) {
	h := newHarness(t)
	for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403, "op": 200} {
		if got := h.call(user, "GET", "/facilities", nil, nil); got != want {
			t.Errorf("list as %q: %d want %d", user, got, want)
		}
	}
	var bad failure
	if c := h.call("op", "POST", "/facilities", map[string]any{"name": " ", "nocEmail": "nope", "country": "Ireland"}, &bad); c != 422 ||
		bad.Error.Fields["name"] != "required" || bad.Error.Fields["nocEmail"] != "email" || bad.Error.Fields["country"] != "country" {
		t.Errorf("validation: %d %+v", c, bad)
	}
	var f Facility
	in := map[string]any{"name": "100% North_1", "shortName": "n1", "tag": "N1", "city": "Dublin", "country": "ie"}
	if c := h.call("op", "POST", "/facilities", in, &f); c != 200 || f.ID == 0 || f.Country != "IE" {
		t.Fatalf("create: %d %+v", c, f)
	}
	if c := h.call("op", "POST", "/facilities", in, &bad); c != 422 || bad.Error.Fields["shortName"] != "taken" {
		t.Errorf("duplicate: %d %+v", c, bad)
	}
	for q, want := range map[string]int{"%25": 1, "_1": 1, "zzz": 0, "": 1} {
		var p Page[Facility]
		if h.call("op", "GET", "/facilities?q="+q+"&sort=-racks", nil, &p); p.Total != want || p.Items == nil {
			t.Errorf("search %q: %+v", q, p)
		}
	}
	in["name"] = "North"
	if c := h.call("op", "PUT", "/facilities/1", in, &f); c != 200 || f.Name != "North" {
		t.Errorf("update: %d %+v", c, f)
	}
	if c := h.call("op", "PUT", "/facilities/99", in, nil); c != 404 {
		t.Errorf("update of a missing record: %d", c)
	}
	h.DB.Exec(`INSERT INTO racks (id,facility_id,name) VALUES (5,1,'R5')`)
	if c := h.call("op", "DELETE", "/facilities/1", nil, &bad); c != 409 || len(bad.Error.Details) != 1 || bad.Error.Details[0].Label != "R5" {
		t.Errorf("delete while used: %d %+v", c, bad)
	}
	h.DB.Exec(`DELETE FROM racks`)
	if c := h.call("op", "DELETE", "/facilities/1", nil, nil); c != 204 {
		t.Errorf("delete: %d", c)
	}
	var log string
	h.DB.QueryRow(`SELECT group_concat(action || ':' || actor_id, ' ') || ' ' || (SELECT changes FROM audit_log WHERE action='update') FROM audit_log`).Scan(&log)
	if !strings.HasPrefix(log, `create:1 update:1 delete:1 {"name":["100% North_1","North"]}`) {
		t.Errorf("audit trail: %s", log)
	}
}

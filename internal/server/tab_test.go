package server

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"peerloom/internal/config"
	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/identity"
	"peerloom/internal/traffic"
)

// testExchange has a member 2 with the manager "both", who also manages member
// 3, and the operator "op".
func testExchange(t *testing.T) (*sql.DB, *identity.HTTP, http.Handler) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{9}, 32))
	id := &identity.HTTP{Service: &identity.Service{DB: d, Box: box}}
	if err := id.Bootstrap(t.Context(), "Test IX", "op", "op@example.net", "test password one", identity.Locale{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (2,'Example Net','example','Example','full',64500),(3,'Other Net','other','Other','full',64501);
		INSERT INTO users (id,username,email,password_hash,default_member_id) SELECT 2,'both','b@example.net',password_hash,2 FROM users WHERE id=1;
		INSERT INTO memberships (user_id,member_id,role) VALUES (2,2,'manager'),(2,3,'manager')`); err != nil {
		t.Fatal(err)
	}
	measured, err := traffic.Open(t.Context(), filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { measured.Close() })
	return d, id, (&Server{Traffic: measured, Cfg: config.Config{DataDir: t.TempDir(), BaseURL: "https://ixp.example.net"}, DB: d, Box: box, ID: id, UI: fstest.MapFS{"index.html": {}}}).Routes()
}

// All tabs of a browser share one session. A tab that still shows one member
// must not save into, or read from, the member another tab switched to.
func TestTabBelongsToItsMember(t *testing.T) {
	d, id, h := testExchange(t)
	signIn := func(user string) string {
		t.Helper()
		token, _, err := id.Login(t.Context(), identity.Attempt{Username: user, Password: "test password one", IP: "192.0.2.1"})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	call := func(token, as, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if r.AddCookie(&http.Cookie{Name: "peerloom", Value: token}); as != "" {
			r.Header.Set(identity.TabHeader, as)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	stored := func() (out string) {
		t.Helper()
		if err := d.QueryRow(`SELECT (SELECT group_concat(coalesce(noc_email,'-'), ' ') FROM members WHERE id > 1) || ' ' || (SELECT count(*) FROM invitations)`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const company, colleague = `{"nocEmail":"noc@example.net","nocPhone":"+353 1 555 0100","version":1}`, `{"email":"new@example.net","name":"","role":"manager","language":"en"}`
	both := signIn("both")
	if c, b := call(both, "2/2", "PUT", "/api/session/member", `{"memberId":3}`); c != 204 {
		t.Fatalf("another tab switches: %d %s", c, b)
	}
	before := stored()
	for _, r := range [][3]string{{"PATCH", "/api/portal/member", company}, {"POST", "/api/invitations", colleague}, {"GET", "/api/portal/member", ""}, {"GET", "/api/documents", ""}} {
		if c, b := call(both, "2/2", r[0], r[1], r[2]); c != 409 || !strings.Contains(b, `"member_changed"`) {
			t.Errorf("%s %s from the tab of the member before: %d %s", r[0], r[1], c, b)
		}
	}
	if now := stored(); now != before {
		t.Errorf("stored %q, was %q", now, before)
	}
	// The tab may learn what happened, and go back.
	if c, b := call(both, "2/2", "GET", "/api/session", ""); c != 200 || !strings.Contains(b, `"memberId":3`) {
		t.Errorf("session: %d %s", c, b)
	}
	if c, b := call(both, "2/2", "PUT", "/api/session/member", `{"memberId":2}`); c != 204 {
		t.Errorf("switching back: %d %s", c, b)
	}
	if c, b := call(both, "2/2", "PATCH", "/api/portal/member", company); c != 200 {
		t.Errorf("save after switching back: %d %s", c, b)
	}
	// Scripts and links from before send no header.
	if c, b := call(both, "", "GET", "/api/portal/member", ""); c != 200 {
		t.Errorf("without the header: %d %s", c, b)
	}
	// An operator who uses the account in one tab and goes back in another.
	op := signIn("op")
	if c, b := call(op, "1/1", "POST", "/api/users/2/act-as", `{"memberId":2,"reason":"test"}`); c != 204 {
		t.Fatalf("act as: %d %s", c, b)
	}
	if c, b := call(op, "1/1", "GET", "/api/portal/member", ""); c != 409 {
		t.Errorf("own tab while acting: %d %s", c, b)
	}
	if c, b := call(op, "2/2", "DELETE", "/api/session/acting", ""); c != 204 {
		t.Fatalf("stop: %d %s", c, b)
	}
	if c, b := call(op, "2/2", "PATCH", "/api/portal/member", company); c != 409 {
		t.Errorf("save from the tab of the account: %d %s", c, b)
	}
	if c, _ := call(op, "2/2", "DELETE", "/api/session", ""); c != 204 {
		t.Errorf("signing out: %d", c)
	}
}

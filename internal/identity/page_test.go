package identity

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// What the interface learns and tells at sign-in.

func (f *fixture) routes() func(token, method, path, body string, header ...string) *httptest.ResponseRecorder {
	h := &HTTP{Service: f.Service}
	r := chi.NewRouter()
	r.Use(h.Load)
	h.Mount(r)
	r.With(Require(Viewer)).Get("/account", func(http.ResponseWriter, *http.Request) {})
	return func(token, method, path, body string, header ...string) *httptest.ResponseRecorder {
		q := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			q.AddCookie(&http.Cookie{Name: "peerloom", Value: token})
		}
		for i := 0; i+1 < len(header); i += 2 {
			q.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		return w
	}
}

func (f *fixture) text(t *testing.T, query string) (out string) {
	t.Helper()
	if err := f.DB.QueryRow(`SELECT coalesce((` + query + `), '')`).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Letters go out in the language somebody signs in with, until they choose one.
func TestLanguageOfTheFirstSignIn(t *testing.T) {
	f := setup(t)
	call := f.routes()
	const stored = `SELECT json_extract(prefs, '$.language') FROM users WHERE id = 1`
	in := func(language string) {
		t.Helper()
		if w := call("", "POST", "/session", `{"username":"ada","password":"correct horse","language":"`+language+`"}`); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if in("fr"); f.text(t, stored) != "" {
		t.Error("stored a language that no letter has")
	}
	if in("zh"); f.text(t, stored) != "zh" {
		t.Errorf("language %q", f.text(t, stored))
	}
	if in("en"); f.text(t, stored) != "zh" {
		t.Error("a later sign-in changed the choice")
	}
}

// Whoever switches to a member works there, so the list of its people says so.
// An operator who uses the account does not count as the person.
func TestSwitchingCountsAsSignIn(t *testing.T) {
	f := setup(t)
	_, p, err := f.try("ada", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	const last = `SELECT last_login_at || ' ' || last_login_ip FROM memberships WHERE user_id = 1 AND member_id = 2`
	f.DB.Exec(`UPDATE sessions SET actor_id = 2`)
	if err := f.SwitchMember(t.Context(), &Principal{UserID: 1, ActorID: 2, digest: p.digest}, 2); err != nil || f.text(t, last) != "" {
		t.Errorf("acting: %v %q", err, f.text(t, last))
	}
	f.DB.Exec(`UPDATE sessions SET actor_id = NULL`)
	f.clock = f.clock.Add(time.Hour)
	if err := f.SwitchMember(t.Context(), p, 2); err != nil || f.text(t, last) != stamp(f.clock)+" 192.0.2.9" {
		t.Errorf("last sign-in: %v %q", err, f.text(t, last))
	}
}

// A key works for scripts and not on the addresses of the interface. Saying
// "sign in" there reads as if the key were wrong.
func TestKeyWhereNoneIsTaken(t *testing.T) {
	f := setup(t)
	call := f.routes()
	for _, header := range [][]string{{"X-IXP-Manager-API-Key", "plm_x"}, {"Authorization", "Bearer plm_x"}} {
		if w := call("", "GET", "/account", "", header...); w.Code != 403 || !strings.Contains(w.Body.String(), `"key_not_here"`) {
			t.Errorf("%s: %d %s", header[0], w.Code, w.Body)
		}
	}
	// A proxy in front may add a token of its own to what the interface sends.
	if w := call("", "GET", "/account", "", "Authorization", "Bearer x", TabHeader, "1/1"); w.Code != 401 || !strings.Contains(w.Body.String(), `"signed_out"`) {
		t.Errorf("from a page: %d %s", w.Code, w.Body)
	}
	if w := call("", "GET", "/account", ""); w.Code != 401 || !strings.Contains(w.Body.String(), `"signed_out"`) {
		t.Errorf("without a key: %d %s", w.Code, w.Body)
	}
}

// The pages before signing in name the exchange and say what is locked.
func TestSessionForVisitors(t *testing.T) {
	f := setup(t)
	call := f.routes()
	if w := call("", "GET", "/session", ""); !strings.Contains(w.Body.String(), `"principal":null`) || !strings.Contains(w.Body.String(), `"site":"IX"`) {
		t.Errorf("visitor: %s", w.Body)
	}
	f.DB.Exec(`INSERT INTO settings (key, value) VALUES ('exchange', '{"siteName":"Example-IX 示例"}'); INSERT INTO totp (user_id, secret_enc, enabled, failures) VALUES (1, 'x', 1, 4)`)
	token, _, err := f.try("ada", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if w := call(token, "GET", "/session", ""); !strings.Contains(w.Body.String(), "Example-IX 示例") || !strings.Contains(w.Body.String(), `"secondFactorPending":true`) || strings.Contains(w.Body.String(), "secondFactorLocked") {
		t.Errorf("half-way: %s", w.Body)
	}
	f.DB.Exec(`UPDATE totp SET failures = 5`)
	if w := call(token, "GET", "/session", ""); !strings.Contains(w.Body.String(), `"secondFactorLocked":true`) {
		t.Errorf("locked: %s", w.Body)
	}
}

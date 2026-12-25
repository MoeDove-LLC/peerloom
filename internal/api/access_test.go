package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/auth"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
)

// accessHarness has a clock, mail and the addresses for scripts. "op" and "two"
// are operators, "mgr" and "view" belong to member 2. Requests as "key" carry
// the API key of op.
type accessHarness struct {
	*peopleHarness
	key string
}

func newAccess(t *testing.T) *accessHarness {
	t.Helper()
	t.Parallel()
	h := &accessHarness{peopleHarness: &peopleHarness{harness: newHarness(t), mail: &mail.Recorder{}, clock: time.Now().UTC().Truncate(time.Second)}}
	h.API.Mail, h.API.BaseURL = h.mail, "https://ix.example.net"
	h.ID.Now = func() time.Time { h.mu.Lock(); defer h.mu.Unlock(); return h.clock }
	h.exec(`INSERT INTO users (id,username,name,email,password_hash,default_member_id) SELECT 4,'two','Second Operator','two@example.net',password_hash,1 FROM users WHERE id=1; INSERT INTO memberships (id,user_id,member_id,role) VALUES (20,4,1,'operator'),(21,4,3,'viewer')`)
	var err error
	if h.key, err = h.ID.CreateKey(t.Context(), 1, "radius", h.clock.AddDate(0, 6, 0), nil); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Group(func(r chi.Router) { r.Use(h.ID.Load); h.Mount(r) })
	r.Route("/admin/api/v4", func(r chi.Router) {
		r.Use(h.ID.Load, h.ID.LoadKey, identity.Require(identity.Operator))
		h.MountMachine(r)
	})
	h.h = r
	h.signIn("two", "two")
	return h
}

func (h *accessHarness) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.DB.Exec(q, args...); err != nil {
		h.t.Fatalf("%s: %v", q, err)
	}
}

// script calls like a program with a key. A body that begins with "{" is JSON,
// another one a form.
func (h *accessHarness) script(method, path, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequest(method, "/admin/api/v4"+path, strings.NewReader(body))
	r.Header.Set("X-IXP-Manager-API-Key", h.key)
	if body != "" && !strings.HasPrefix(body, "{") {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

// newApp makes a password for a signed-in operator.
func (h *accessHarness) newApp(user, description string, days int, devices bool) (string, AppPassword) {
	h.t.Helper()
	var out struct {
		Password string
		Item     AppPassword
	}
	h.want(200, "", user, "POST", "/account/app-passwords", object{"description": description, "lastDay": h.clock.AddDate(0, 0, days).Format(time.DateOnly), "devices": devices}, &out)
	return out.Password, out.Item
}

func TestAppPasswordsOfAnOperator(t *testing.T) {
	h := newAccess(t)
	for _, user := range []string{"mgr", "view"} {
		h.want(403, "forbidden", user, "GET", "/account/app-passwords", nil, nil)
	}
	day := func(n int) string { return h.clock.AddDate(0, 0, n).Format(time.DateOnly) }
	for _, c := range []struct {
		in   object
		want string
	}{
		{object{"description": " ", "lastDay": ""}, "invalid description=required lastDay=required"}, {object{"description": "x", "lastDay": day(0)}, "invalid lastDay=within_year"},
		{object{"description": "x", "lastDay": day(400)}, "invalid lastDay=within_year"}, {object{"description": "a\nb", "lastDay": "soon"}, "invalid description=one_line lastDay=invalid"}, {object{"description": strings.Repeat("x", 256), "lastDay": day(1)}, "invalid description=too_long"},
	} {
		h.want(422, c.want, "op", "POST", "/account/app-passwords", c.in, nil)
	}
	first, one := h.newApp("op", "Wiki", 365, false)
	_, two := h.newApp("op", "Switches", 10, true)
	if one.Kind != "bcrypt" || one.Devices || one.LastDay != day(365) || !two.Devices || one.LastUsedAt != nil {
		t.Errorf("%+v %+v", one, two)
	}
	var list struct {
		Page[AppPassword]
		BlockedUntil string
	}
	h.want(200, "", "op", "GET", "/account/app-passwords", nil, &list)
	if list.Total != 2 || list.Items[0].ID != two.ID || list.BlockedUntil != "" {
		t.Errorf("list %+v", list)
	}
	// Those of others do not exist, whatever somebody tries.
	one1 := fmt.Sprintf("/account/app-passwords/%d", one.ID)
	h.want(404, "not_found", "two", "PUT", one1, object{"description": "mine"}, nil)
	h.want(404, "not_found", "two", "GET", one1+"/uses", nil, nil)
	h.want(404, "not_found", "two", "DELETE", one1, nil, nil)

	// The mark moves, because a list has one password for each name.
	h.want(200, "", "op", "PUT", one1, object{"description": "Wiki and switches", "devices": true}, &one)
	if got := h.scalar(`SELECT group_concat(id || ':' || devices) FROM app_passwords`); !one.Devices || one.Description != "Wiki and switches" || got != "1:1,2:0" {
		t.Errorf("after moving the mark: %+v %s", one, got)
	}
	h.exec(`INSERT INTO app_passwords (id,user_id,description,kind,hash,salt,expires_at,created_at) VALUES (8,1,'old','sha256','ab','cd','2099-01-01T00:00:00Z','2026-01-01T00:00:00Z'),(9,1,'over','bcrypt','$2y$x','','2020-01-01T00:00:00Z','2019-01-01T00:00:00Z')`)
	h.want(422, "invalid devices=needs_bcrypt", "op", "PUT", "/account/app-passwords/8", object{"description": "old", "devices": true}, nil)
	h.want(422, "invalid devices=expired", "op", "PUT", "/account/app-passwords/9", object{"description": "over", "devices": true}, nil)

	// Nothing about the password itself is ever written down.
	hash := h.scalar(`SELECT hash FROM app_passwords WHERE id = 1`)
	if ok, err := auth.VerifyApp(t.Context(), "bcrypt", hash, "", first); !ok || err != nil {
		t.Errorf("stored as %s: %v", hash, err)
	}
	if got := h.scalar(`SELECT group_concat(action || ' ' || summary || ' ' || changes, '; ') FROM audit_log WHERE entity = 'app_password'`); strings.Contains(got, hash) || strings.Contains(got, first) || !strings.Contains(got, `"devices":[true,false]`) {
		t.Errorf("audit log: %s", got)
	}
	h.want(204, "", "op", "DELETE", one1, nil, nil)

	for i := h.count(`SELECT count(*) FROM app_passwords WHERE user_id = 1`); i < accessMaxApps; i++ {
		h.exec(`INSERT INTO app_passwords (user_id,description,kind,hash,expires_at,created_at) VALUES (1,'more','bcrypt','x','2020-01-01T00:00:00Z','2019-01-01T00:00:00Z')`)
	}
	h.want(409, "too_many_app_passwords", "op", "POST", "/account/app-passwords", object{"description": "one more", "lastDay": day(5)}, nil)

	// Nobody makes one in the name of somebody else.
	h.want(204, "", "op", "POST", "/users/4/act-as", object{"memberId": 1, "reason": "a test"}, nil)
	h.want(403, "owner_only", "op", "POST", "/account/app-passwords", object{"description": "x", "lastDay": day(5)}, nil)
}

func (h *accessHarness) count(q string) (n int) {
	h.t.Helper()
	if err := h.DB.QueryRow(q).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

// Whoever loses the role loses the passwords with it, whichever way it happens.
func TestAppPasswordsEndWithTheRole(t *testing.T) {
	h := newAccess(t)
	for way, end := range map[string]func(){
		"another role":          func() { h.want(200, "", "op", "PUT", "/memberships/20", object{"role": "viewer"}, nil) },
		"no membership":         func() { h.want(204, "", "op", "DELETE", "/memberships/20", nil, nil) },
		"a sign-in elsewhere":   func() { h.exec(`DELETE FROM memberships WHERE id = 20`) },
		"the account is erased": func() { h.exec(`DELETE FROM users WHERE id = 4`) },
	} {
		h.exec(`INSERT OR IGNORE INTO users (id,username,email) VALUES (4,'two','two@example.net'); INSERT OR REPLACE INTO memberships (id,user_id,member_id,role) VALUES (20,4,1,'operator'),(21,4,3,'viewer');
			DELETE FROM app_passwords; DELETE FROM audit_log; INSERT INTO app_passwords (user_id,description,kind,hash,expires_at,created_at) VALUES (4,'Switches','bcrypt','x','2099-01-01T00:00:00Z','2026-01-01T00:00:00Z'),(1,'mine','bcrypt','x','2099-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
		h.exec(`UPDATE memberships SET role = 'manager' WHERE id = 21`) // of another member, which changes nothing
		if n := h.count(`SELECT count(*) FROM app_passwords`); n != 2 {
			t.Fatalf("%s: %d passwords before", way, n)
		}
		end()
		if got := h.scalar(`SELECT group_concat(description) FROM app_passwords`); got != "mine" {
			t.Errorf("%s: still there: %s", way, got)
		}
		// With an account everything goes, and its own entry says so.
		if got := h.scalar(`SELECT group_concat(summary) FROM audit_log WHERE entity = 'app_password' AND action = 'delete'`); got != "Switches" && way != "the account is erased" {
			t.Errorf("%s: the log says %q", way, got)
		}
	}
}

func TestCheckAppPassword(t *testing.T) {
	h := newAccess(t)
	password, app := h.newApp("op", "Switches", 30, true)
	form := func(user, pw string) string {
		return url.Values{"username": {user}, "password": {pw}, "from": {"sw1.example.net"}, "service": {"tacacs"}}.Encode()
	}
	check := func(want int, body string) *httptest.ResponseRecorder {
		t.Helper()
		began := time.Now()
		w := h.script("POST", "/app-passwords/check", body)
		if w.Code != want {
			t.Errorf("%.60s: %d %s, want %d", body, w.Code, w.Body, want)
		}
		// Neither the answer nor the time tells who has passwords here.
		if took := time.Since(began); want != 422 && took < accessAnswer {
			t.Errorf("%.60s was answered after %s", body, took)
		}
		return w
	}
	if w := check(200, form("OP", password)); !strings.Contains(w.Body.String(), `"valid":true`) || !strings.Contains(w.Body.String(), `"username":"op"`) {
		t.Errorf("a right one: %s", w.Body)
	}
	raw, _ := json.Marshal(map[string]string{"username": "op", "password": password})
	check(200, string(raw))
	// It opens nothing here.
	if _, p, err := h.ID.Login(t.Context(), identity.Attempt{Username: "op", Password: password, IP: "192.0.2.1"}); err == nil {
		t.Errorf("an application password signs in: %+v", p)
	}
	var uses Page[AppPasswordUse]
	h.want(200, "", "op", "GET", fmt.Sprintf("/account/app-passwords/%d/uses", app.ID), nil, &uses)
	if uses.Total != 2 || uses.Items[1].From != "sw1.example.net" || uses.Items[1].Service != "tacacs" {
		t.Errorf("history %+v", uses)
	}
	// The password for signing in is not one of them, and nobody else's is.
	no := check(401, form("op", peoplePassword)).Body.String()
	for _, body := range []string{form("two", password), form("nobody", password), form("view", peoplePassword), form("op", strings.ReplaceAll(password, "-", ""))} {
		if got := check(401, body).Body.String(); got != no || !strings.Contains(got, `"valid":false`) {
			t.Errorf("another answer: %s", got)
		}
	}
	for state, sql := range map[string][2]string{
		"blocked":            {`UPDATE users SET disabled = 1 WHERE id = 1`, `UPDATE users SET disabled = 0 WHERE id = 1`},
		"exchange suspended": {`UPDATE members SET status = 'suspended' WHERE id = 1`, `UPDATE members SET status = 'normal' WHERE id = 1`},
		"run out":            {`UPDATE app_passwords SET expires_at = '2020-01-01T00:00:00Z'`, `UPDATE app_passwords SET expires_at = '2099-01-01T00:00:00Z'`},
	} {
		h.exec(sql[0])
		if found, err := h.accessTry(t.Context(), "op", map[string]string{"password": password}); found != nil || err != nil {
			t.Errorf("%s: %+v %v", state, found, err)
		}
		h.exec(sql[1])
	}
	h.exec(`DELETE FROM app_password_throttle`)

	// Wrong ones slow a name down, known or not, and leave the sign-in page alone.
	for _, name := range []string{"op", "nobody"} {
		for i := range 5 {
			if found, err := h.accessTry(t.Context(), name, map[string]string{"password": "wrong"}); found != nil || err != nil {
				t.Fatalf("%s, try %d: %+v %v", name, i, found, err)
			}
		}
		if w := check(429, form(name, password)); !strings.Contains(w.Body.String(), `"throttled"`) {
			t.Errorf("after five failures: %s", w.Body)
		}
	}
	var list struct{ BlockedUntil string }
	if h.want(200, "", "op", "GET", "/account/app-passwords", nil, &list); list.BlockedUntil == "" {
		t.Error("the page does not say that checks are paused")
	}
	h.signIn("again", "op")
	h.wait(2 * time.Minute)
	check(200, form("op", password))
	if n := h.count(`SELECT count(*) FROM app_password_throttle WHERE username = 'op'`); n != 0 {
		t.Error("a right password does not end the count")
	}
	for _, body := range []string{`{"username":"op"}`, `{"username":7,"password":"x"}`, "username=op&password="} {
		if w := h.script("POST", "/app-passwords/check", body); w.Code != 422 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	// Many devices at once with the right password must not count as guessing.
	done := make(chan int)
	for range 20 {
		go func() { done <- h.script("POST", "/app-passwords/check", form("op", password)).Code }()
	}
	for range 20 {
		if code := <-done; code != 200 {
			t.Errorf("one of twenty at once: %d", code)
		}
	}
}

// Guesses at the same time wait for each other, and the time must not tell that
// some of them took a hash: who is turned away because of the others waits as well.
func TestGuessesShowNoNames(t *testing.T) {
	h := newAccess(t)
	h.newApp("op", "Switches", 30, true)
	for _, name := range []string{"op", "nobody"} {
		took, codes := make(chan time.Duration), make(chan int, 10)
		for range 10 {
			go func() {
				at := time.Now()
				codes <- h.script("POST", "/app-passwords/check", url.Values{"username": {name}, "password": {"wrong"}}.Encode()).Code
				took <- time.Since(at)
			}()
		}
		seen := map[int]int{}
		for range 10 {
			if d := <-took; d < accessAnswer {
				t.Errorf("a guess at %s was answered after %s", name, d)
			}
			seen[<-codes]++
		}
		if seen[401] < identity.MaxFailures || seen[401] >= identity.MaxFailures+accessAtOnce || seen[401]+seen[429] != 10 {
			t.Errorf("guesses at %s: %v", name, seen)
		}
	}
}

// Programs that check by themselves read the hashes and report the uses.
func TestAppPasswordHashes(t *testing.T) {
	h := newAccess(t)
	password, app := h.newApp("op", "Switches", 30, true)
	h.newApp("two", "Wiki", 30, false)
	h.exec(`INSERT INTO app_passwords (id,user_id,description,kind,hash,salt,expires_at,created_at) VALUES (50,1,'from before','sha256','ab','cd','2099-01-01T00:00:00Z','2026-01-01T00:00:00Z'),(51,1,'over','sha256','ab','cd','2020-01-01T00:00:00Z','2019-01-01T00:00:00Z')`)
	read := func() (list []accessHash) {
		t.Helper()
		if w := h.script("GET", "/app-passwords", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return list
	}
	list := read()
	if len(list) != 3 || list[0].Username != "op" || list[0].Role != "operator" || !list[0].Devices || list[1].Kind != "sha256" || list[1].Salt != "cd" || list[2].Username != "two" {
		t.Errorf("%+v", list)
	}
	if ok, _ := auth.VerifyApp(t.Context(), list[0].Kind, list[0].Hash, list[0].Salt, password); !ok {
		t.Error("the hash does not fit the password")
	}
	h.exec(`UPDATE users SET disabled = 1 WHERE id = 4`)
	if list := read(); len(list) != 2 {
		t.Errorf("with a blocked person: %+v", list)
	}
	// A browser shows them to nobody.
	if h.want(200, "", "op", "GET", "/admin/api/v4/app-passwords", nil, &list); list[0].Hash != accessHidden || list[1].Salt != "" {
		t.Errorf("in a browser: %+v", list)
	}

	used := fmt.Sprintf("/app-passwords/%d/used", app.ID)
	at := h.clock.Add(-time.Hour)
	for _, body := range []string{`{"from":"192.0.2.7"}`, url.Values{"from": {"sw\x07itch"}, "at": {at.Format(time.RFC3339)}, "service": {strings.Repeat("x", 500)}}.Encode()} {
		if w := h.script("POST", used, body); w.Code != 204 {
			t.Errorf("%.40s: %d %s", body, w.Code, w.Body)
		}
	}
	// A report that comes late does not hide a later use.
	if got := h.scalar(`SELECT last_used_from || ' ' || last_used_at FROM app_passwords WHERE id = ?`, app.ID); got != "192.0.2.7 "+peopleStamp(h.clock) {
		t.Errorf("last use %s", got)
	}
	if got := h.scalar(`SELECT group_concat(source || length(service), ' ') FROM (SELECT * FROM app_password_uses ORDER BY at)`); got != "sw itch100 192.0.2.70" {
		t.Errorf("history %q", got)
	}
	for path, body := range map[string]string{used: `{"at":"2099-01-01T00:00:00Z"}`, "/app-passwords/99/used": `{}`} {
		if w := h.script("POST", path, body); w.Code != map[bool]int{true: 422, false: 404}[path == used] {
			t.Errorf("%s %s: %d", path, body, w.Code)
		}
	}
}

func TestAppPasswordsSwitchedOff(t *testing.T) {
	h := newAccess(t)
	password, _ := h.newApp("op", "Switches", 30, true)
	h.exec(`INSERT INTO settings (key,value) VALUES ('security','{"appPasswords":false}')`)
	h.want(403, "function_off", "op", "GET", "/account/app-passwords", nil, nil)
	for path, body := range map[string]string{"/app-passwords/check": url.Values{"username": {"op"}, "password": {password}}.Encode(), "/user/formatted": "users=op"} {
		if w := h.script("POST", path, body); w.Code != 403 || !strings.Contains(w.Body.String(), "function_off") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := h.script("GET", "/user/json/3", ""); w.Code != 200 || strings.Contains(w.Body.String(), "$2") {
		t.Errorf("user/json: %d %s", w.Code, w.Body)
	}
	var out struct{ Closed []string }
	if h.want(200, "", "op", "GET", "/functions", nil, &out); !slices.Contains(out.Closed, fnAppPasswords) {
		t.Errorf("the menu still has it: %v", out.Closed)
	}
}

func TestAppPasswordReminder(t *testing.T) {
	h := newAccess(t)
	h.newApp("op", "Switches", 33, true)
	h.newApp("op", "Wiki", 29, false)
	h.newApp("op", "Later", 60, false)
	h.newApp("two", "Mine", 25, false)
	h.exec(`UPDATE users SET prefs = '{"language":"zh"}' WHERE id = 4`)
	h.wait(20 * 24 * time.Hour)
	h.signIn("two", "two")
	// One that was made for a few days is no news to its owner.
	h.newApp("two", "Short", 5, false)
	remind := func() {
		t.Helper()
		if err := h.PeopleMaintenance(t.Context()); err != nil {
			t.Fatal(err)
		}
		h.drain()
	}
	// Nobody has to renew what is switched off.
	h.exec(`INSERT INTO settings (key,value) VALUES ('security','{"appPasswords":false}')`)
	if remind(); len(h.mail.Sent()) != 0 {
		t.Errorf("a reminder of a page that is gone: %+v", h.mail.Sent())
	}
	h.exec(`DELETE FROM settings WHERE key = 'security'`)
	for range 2 {
		remind()
	}
	m := h.letter("op@example.net", "Application passwords about to expire")
	if a, b := strings.Index(m.Text, "Wiki, last day "), strings.Index(m.Text, "Switches, last day "+h.clock.AddDate(0, 0, 13).Format(time.DateOnly)+" (this one is for network devices)"); a < 0 || b < a || strings.Contains(m.Text, "Later") {
		t.Errorf("%s", m.Text)
	}
	if m := h.letter("two@example.net", "应用密码即将过期"); !strings.Contains(m.Text, "Mine，最后有效日 ") || strings.Contains(m.Text, "Short") {
		t.Errorf("%s", m.Text)
	}
	if n := len(h.mail.Sent()); n != 2 {
		t.Errorf("%d mails, one for each person was due", n)
	}

	// They go four weeks after their last day, the history after 90 days.
	h.exec(`UPDATE app_passwords SET expires_at = ? WHERE description = 'Wiki'`, peopleStamp(time.Now().AddDate(0, 0, -29)))
	h.exec(`UPDATE app_passwords SET expires_at = ? WHERE description = 'Mine'`, peopleStamp(time.Now().AddDate(0, 0, -27)))
	h.exec(`DELETE FROM app_passwords WHERE description = 'Short'; INSERT INTO app_password_uses (app_password_id, at) SELECT id, ? FROM app_passwords WHERE description = 'Later'`, peopleStamp(time.Now().AddDate(0, 0, -91)))
	h.exec(`INSERT INTO app_password_uses (app_password_id, at) SELECT id, ? FROM app_passwords WHERE description = 'Later'`, peopleStamp(time.Now().AddDate(0, 0, -89)))
	if _, err := h.housekeeping(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := h.scalar(`SELECT group_concat(description) || ' ' || (SELECT count(*) FROM app_password_uses) FROM (SELECT description FROM app_passwords ORDER BY description)`); got != "Later,Mine,Switches 1" {
		t.Errorf("left: %s", got)
	}
}

// The text goes into the configuration of tac_plus, so it is compared as a whole.
func TestUserListForTacacs(t *testing.T) {
	h := newAccess(t)
	password, app := h.newApp("op", "Switches", 30, true)
	hash := h.scalar(`SELECT substr(hash, 4) FROM app_passwords WHERE id = ?`, app.ID)
	get := func(path string) (int, string) {
		w := h.script("GET", "/user/formatted"+path, "")
		return w.Code, w.Body.String()
	}
	code, body := get("?users=op&bcrypt=2a&group=netops")
	before, rest, _ := strings.Cut(body, "# Generated on: ")
	_, rest, _ = strings.Cut(rest, "\n")
	if want := "#\n# ============= BEGIN IXP MANAGER GENERATED SECTION =============\n#\n" + `#
# Parameters:
#
#   - group:  netops
#   - bcrypt: 2a
#   - priv:   
#   - users:  op
#


user=op {
    member=netops
    login = des "$2a` + hash + `"
    # some devices still require PAP authentication
    pap = des "$2a` + hash + `"
}



#
# =============== END IXP MANAGER GENERATED SECTION =============
#
`; code != 200 || before+rest != want {
		t.Errorf("%d\n%s\nwant\n%s", code, body, want)
	}
	if ok, _ := auth.VerifyApp(t.Context(), "bcrypt", "$2a"+hash, "", password); !ok {
		t.Error("the hash does not fit the password")
	}
	if strings.Contains(body, h.scalar(`SELECT password_hash FROM users WHERE id = 1`)) {
		t.Error("the password for signing in left the house")
	}
	// The same as a form, and with the group and the kind of hash that count without a word.
	if w := h.script("POST", "/user/formatted", "users=op"); w.Code != 200 || !strings.Contains(w.Body.String(), "    member=admin\n    login = des \"$2y") || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("as a form: %d %s", w.Code, w.Body)
	}
	// Whoever has none is left out and named. The address counts before the parameter.
	for _, path := range []string{"/3?priv=1", "?priv=3", "", "/3/default", "/0?template=default"} {
		if code, body := get(path); code != 200 || strings.Count(body, "\nuser=") != 1 || !strings.Contains(body, "\n# Left out: two: has no application password for network devices\n") {
			t.Errorf("%q: %d %s", path, code, body)
		}
	}
	if code, _ := get("/3/mine"); code != 404 {
		t.Errorf("an unknown template: %d", code)
	}
	h.exec(`UPDATE users SET disabled = 1 WHERE id = 3`)
	type refusal struct {
		Error struct {
			Code, Message string
			Details       []accessMissing
		}
	}
	for path, want := range map[string]string{
		"?users=op,two": "two no_password", "?users=op,%20ghost%20": "ghost missing", "?users=view": "view blocked", "?users=mgr": "mgr no_password", "/2": "", "/1": "two no_password", "/7": "",
	} {
		code, body := get(path)
		var no refusal
		_ = json.Unmarshal([]byte(body), &no)
		got := ""
		for _, m := range no.Error.Details {
			got += m.Username + " " + m.Reason
		}
		if code != 422 || no.Error.Code != "list_incomplete" || got != want || !strings.Contains(no.Error.Message, "allow_empty=1") || want != "" && !strings.Contains(no.Error.Message, strings.Fields(want)[0]) {
			t.Errorf("%s: %d %s", path, code, body)
		}
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		if code, body := get(path + sep + "allow_empty=1"); code != 200 || strings.Contains(body, "\nuser=op") != strings.Contains(path, "users=op") {
			t.Errorf("%s, empty allowed: %d %s", path, code, body)
		}
	}
	// Nothing may get into the file but what belongs there.
	for _, path := range []string{"?group=a%20b", "?group=x%7D", "?group=", "?bcrypt=1", "/all", "/-1"} {
		if code, body := get(path); code != 422 || !strings.Contains(body, `"invalid"`) {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if code, body := get("?users=op,two&allow_empty=1&priv=3%0Auser=x"); code != 422 {
		t.Errorf("a line break: %d %s", code, body)
	}
	h.newApp("two", "Switches", 30, true)
	h.exec(`UPDATE users SET username = 'a b' WHERE id = 4`)
	if code, body := get("/3"); code != 200 || strings.Contains(body, "user=a b") || !strings.Contains(body, "# Left out: a b: the name cannot be written in such a file") {
		t.Errorf("a name with a space: %d %s", code, body)
	}
	var w = httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/admin/api/v4/user/formatted?users=op", nil)
	r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie["op"]})
	if h.h.ServeHTTP(w, r); w.Code != 200 || strings.Contains(w.Body.String(), "$2") || !strings.Contains(w.Body.String(), accessHidden) {
		t.Errorf("in a browser: %d %s", w.Code, w.Body)
	}
}

func TestUserJSON(t *testing.T) {
	h := newAccess(t)
	_, app := h.newApp("op", "Switches", 30, true)
	h.exec(`UPDATE users SET disabled = 1, phone = '+4712345678' WHERE id = 3`)
	read := func(path string) (out []map[string]any) {
		t.Helper()
		if w := h.script("GET", "/user/json"+path, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return out
	}
	all := read("")
	if len(all) != 4 || all[0]["password"] != h.scalar(`SELECT hash FROM app_passwords WHERE id = ?`, app.ID) || all[1]["password"] != nil || all[2]["disabled"] != true || all[2]["authorisedMobile"] != "+4712345678" {
		t.Errorf("%v", all)
	}
	var shown []accessListed
	if h.want(200, "", "op", "GET", "/admin/api/v4/user/json/3", nil, &shown); len(shown) != 2 || *shown[0].Hash != accessHidden || shown[1].Hash != nil {
		t.Errorf("in a browser: %+v", shown)
	}
	// Named fields only: whatever else an account has stays here.
	for name := range all[0] {
		if !strings.Contains(" id custid username name email authorisedMobile disabled password created_at updated_at ", " "+name+" ") {
			t.Errorf("the list has the field %s", name)
		}
	}
	if got := read("/2"); len(got) != 1 || got[0]["username"] != "mgr" {
		t.Errorf("managers: %v", got)
	}
	h.exec(`DELETE FROM memberships WHERE role = 'manager'`)
	if w := h.script("GET", "/user/json/2", ""); w.Code != 422 {
		t.Errorf("nobody: %d %s", w.Code, w.Body)
	}
	if got := read("/2?allow_empty=1"); len(got) != 0 {
		t.Errorf("nobody, and that is fine: %v", got)
	}
}

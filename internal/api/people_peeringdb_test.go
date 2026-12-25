package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"go/ast"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/settings"
	"peerloom/internal/totp"
)

// fakePDB is PeeringDB as far as sign-in goes there, on a TLS server of this
// machine. It is strict about everything the real one is strict about.
type fakePDB struct {
	t      *testing.T
	server *httptest.Server
	asked  atomic.Int64 // requests for a token

	mu     sync.Mutex
	codes  map[string][2]string // code → challenge and profile
	tokens map[string]string    // token → profile
	n      int
	secret string
	token  func(http.ResponseWriter) bool // answers instead when it returns true
}

func newFakePDB(t *testing.T) *fakePDB {
	f := &fakePDB{t: t, codes: map[string][2]string{}, tokens: map[string]string{}, secret: "pdb-client-secret"}
	f.server = httptest.NewTLSServer(f)
	t.Cleanup(f.server.Close)
	return f
}

// RoundTrip brings a request for PeeringDB here and refuses every other.
func (f *fakePDB) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != "auth.peeringdb.com" {
		f.t.Errorf("asked %s", r.URL)
	}
	r = r.Clone(r.Context())
	r.Host, r.URL.Host = r.URL.Host, strings.TrimPrefix(f.server.URL, "https://")
	return f.server.Client().Transport.RoundTrip(r)
}

func (f *fakePDB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	refuse := func(status int, code string) { w.WriteHeader(status); fmt.Fprintf(w, `{"error": %q}`, code) }
	switch r.Method + " " + r.URL.Path {
	case "POST /oauth2/token/":
		f.asked.Add(1)
		if f.token != nil && f.token(w) {
			return
		}
		code, ok := f.codes[r.PostFormValue("code")]
		delete(f.codes, r.PostFormValue("code"))
		sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		switch {
		case r.PostFormValue("client_id") != "pdb-client" || r.PostFormValue("client_secret") != f.secret:
			refuse(401, "invalid_client")
		case !ok, r.PostFormValue("grant_type") != "authorization_code", r.PostFormValue("redirect_uri") != "https://ix.example.net/auth/login/peeringdb/callback",
			code[0] != base64.RawURLEncoding.EncodeToString(sum[:]), r.URL.RawQuery != "":
			refuse(400, "invalid_grant")
		default:
			f.n++
			token := fmt.Sprintf("pdb-token-%d", f.n)
			f.tokens[token] = code[1]
			fmt.Fprintf(w, `{"access_token": %q, "expires_in": 36000, "token_type": "Bearer", "scope": "profile email networks", "refresh_token": "pdb-refresh"}`, token)
		}
	case "GET /profile/v1":
		profile, ok := f.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok {
			refuse(401, "invalid_token")
			return
		}
		fmt.Fprint(w, profile)
	default:
		f.t.Errorf("PeeringDB has no address %s %s", r.Method, r.URL)
		w.WriteHeader(404)
	}
}

// agree is what happens at PeeringDB: the person signs in there and lets this
// site read the profile. It returns the query that the browser comes back with.
func (f *fakePDB) agree(q url.Values, profile string) url.Values {
	f.t.Helper()
	if q.Get("client_id") != "pdb-client" || q.Get("redirect_uri") != "https://ix.example.net/auth/login/peeringdb/callback" || q.Get("scope") != "profile email networks" || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || len(q.Get("state")) != 43 {
		f.t.Errorf("sent to PeeringDB with %v", q)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	code := fmt.Sprintf("pdb-code-%d", f.n)
	f.codes[code] = [2]string{q.Get("code_challenge"), profile}
	return url.Values{"code": {code}, "state": {q.Get("state")}}
}

// ada is a profile. nets are written like "64500" or "64500:15" with the rights.
func ada(id int, nets ...string) string {
	return pdbProfileOf(id, "Ada Example", fmt.Sprintf("ada%d@pdb.example", id), nets...)
}
func pdbProfileOf(id int, name, email string, nets ...string) string {
	list := []map[string]int{}
	for i, n := range nets {
		var asn, perms int
		fmt.Sscanf(strings.ReplaceAll(n, ":", " "), "%d %d", &asn, &perms)
		list = append(list, map[string]int{"id": i + 1, "asn": asn, "perms": perms})
	}
	b, _ := json.Marshal(map[string]any{"id": id, "name": name, "given_name": "x", "family_name": "y", "email": email, "verified_user": true, "verified_email": true, "networks": list})
	return string(b)
}

type pdbHarness struct {
	*peopleHarness
	pdb *fakePDB
}

func newPDB(t *testing.T) *pdbHarness {
	t.Helper()
	h := &pdbHarness{newPeople(t), newFakePDB(t)}
	h.API.PeeringDB = h.pdb
	h.set("signIn", true)
	h.set("clientId", "pdb-client")
	h.set("clientSecretEnc", h.Box.Seal("settings:peeringdb:clientSecret", h.pdb.secret))
	r := chi.NewRouter()
	r.Use(h.ID.Load)
	h.PeeringDBLinks(r)
	r.NotFound(h.h.ServeHTTP)
	h.h = r
	return h
}

func (h *pdbHarness) set(name string, v any) {
	h.t.Helper()
	b, _ := json.Marshal(v)
	h.exec(`INSERT INTO settings (key, value) VALUES ('peeringdb', json_object(?1, json(?2))) ON CONFLICT (key) DO UPDATE SET value = json_set(value, '$.' || ?1, json(?2))`, name, string(b))
}
func (h *pdbHarness) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.DB.Exec(q, args...); err != nil {
		h.t.Fatalf("%s: %v", q, err)
	}
}

// is compares the single text a query returns.
func (h *pdbHarness) is(want, query string, args ...any) {
	h.t.Helper()
	var got string
	if err := h.DB.QueryRow(`SELECT coalesce((`+query+`), '-')`, args...).Scan(&got); err != nil || got != want {
		h.t.Errorf("%s: got %q %v, want %q", query, got, err, want)
	}
}

// access lists who acts for whom as "user:member:role", with * for PeeringDB.
func (h *pdbHarness) access(user string) string {
	h.t.Helper()
	var out string
	if err := h.DB.QueryRow(`SELECT coalesce(group_concat(x, ' '), '') FROM (SELECT ms.member_id || ':' || ms.role || iif(ms.source = 'peeringdb', '*', '') AS x FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE u.username = ? ORDER BY ms.member_id)`, user).Scan(&out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// visitor is one browser with its cookies.
type visitor struct {
	h    *pdbHarness
	jar  map[string]string
	last *http.Response
}

func (h *pdbHarness) visitor() *visitor { return &visitor{h: h, jar: map[string]string{}} }

func (v *visitor) open(path string) string {
	v.h.t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	for name, value := range v.jar {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	w := httptest.NewRecorder()
	v.h.h.ServeHTTP(w, r)
	v.last = w.Result()
	if w.Code != http.StatusFound || w.Header().Get("Cache-Control") != "no-store" {
		v.h.t.Errorf("%s: %d %v %s", path, w.Code, w.Header(), w.Body)
	}
	for _, c := range v.last.Cookies() {
		if v.jar[c.Name] = c.Value; c.MaxAge < 0 {
			delete(v.jar, c.Name)
		}
	}
	return w.Header().Get("Location")
}

// depart sets out for PeeringDB and returns what the browser takes there.
func (v *visitor) depart(next string) url.Values {
	v.h.t.Helper()
	to, err := url.Parse(v.open("/auth/login/peeringdb?next=" + url.QueryEscape(next)))
	if err != nil || to.Scheme+"://"+to.Host+to.Path != "https://auth.peeringdb.com/oauth2/authorize/" {
		v.h.t.Fatalf("led to %v %v", to, err)
	}
	return to.Query()
}
func (v *visitor) back(q url.Values) string {
	v.h.t.Helper()
	return v.open("/auth/login/peeringdb/callback?" + q.Encode())
}
func (v *visitor) signIn(profile string) string {
	v.h.t.Helper()
	return v.back(v.h.pdb.agree(v.depart("/"), profile))
}

// connect asks for the way like the account page does.
func (v *visitor) connect() url.Values {
	v.h.t.Helper()
	b, _ := json.Marshal(map[string]string{"password": peoplePassword})
	r := httptest.NewRequest("POST", "/account/peeringdb", bytes.NewReader(b))
	r.AddCookie(&http.Cookie{Name: "peerloom", Value: v.jar["peerloom"]})
	w := httptest.NewRecorder()
	v.h.h.ServeHTTP(w, r)
	var out struct{ URL string }
	if json.Unmarshal(w.Body.Bytes(), &out); w.Code != 200 || len(w.Result().Cookies()) != 1 {
		v.h.t.Fatalf("%d %s", w.Code, w.Body)
	}
	v.jar["peerloom-pdb"] = w.Result().Cookies()[0].Value
	to, _ := url.Parse(out.URL)
	return to.Query()
}

// me is who the browser is signed in as, or nil.
func (v *visitor) me() *identity.Principal {
	p, err := v.h.ID.Resolve(context.Background(), v.jar["peerloom"])
	if err != nil {
		return nil
	}
	return p
}

// as lets h.want use the session of this browser.
func (v *visitor) as(name string) string { v.h.cookie[name] = v.jar["peerloom"]; return name }

func refusedWith(code string) string { return "/login?peeringdb=" + code }

func TestPeeringDBNewPerson(t *testing.T) {
	h := newPDB(t)
	v := h.visitor()
	q := v.depart("/ports?member=2")
	c := v.last.Cookies()[0]
	if c.Name != "peerloom-pdb" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 600 || c.Path != "/" || strings.Contains(c.Value, q.Get("state")) {
		t.Errorf("the cookie of the way there: %+v", c)
	}
	var stored int
	if h.DB.QueryRow(`SELECT count(*) FROM users WHERE id > 6`).Scan(&stored); stored != 0 || h.pdb.asked.Load() != 0 {
		t.Errorf("%d accounts and %d questions before anybody came back", stored, h.pdb.asked.Load())
	}
	if to := v.back(h.pdb.agree(q, ada(7, "64500:15", "65000:15"))); to != "/ports?member=2" {
		t.Fatalf("led to %q", to)
	}
	if _, left := v.jar["peerloom-pdb"]; left {
		t.Error("the cookie of the way there is still there")
	}
	if c := v.last.Cookies(); len(c) != 2 || c[1].Name != "peerloom" || c[1].MaxAge != 0 || !c[1].HttpOnly {
		t.Errorf("cookies %+v", c)
	}
	p := v.me()
	if p == nil || p.Username != "ada.example" || p.Name != "Ada Example" || p.MemberID != 2 || p.Role != identity.Viewer || !p.Settled() {
		t.Fatalf("signed in as %+v", p)
	}
	h.is("ada7@pdb.example||7|1|zh", `SELECT email || '|' || password_hash || '|' || peeringdb_id || '|' || follows_peeringdb || '|' || json_extract(prefs,'$.language') FROM users WHERE username = 'ada.example'`)
	if got := h.access("ada.example"); got != "2:viewer*" {
		t.Errorf("access %s", got)
	}
	h.is("peeringdb", `SELECT group_concat(method) FROM login_events WHERE user_id = ?`, p.UserID)
	h.is("peeringdb_account:user:ada.example peeringdb_access:membership:ada.example @ Example", `SELECT group_concat(action || ':' || entity || ':' || summary, ' ') FROM (SELECT * FROM audit_log WHERE actor_id = ? ORDER BY id)`, p.UserID)
	if n := len(h.mail.Sent()); n != 0 {
		t.Errorf("%d letters to somebody who has just arrived", n)
	}

	// The same person again is the same account, in another browser as well.
	w := h.visitor()
	if to := w.signIn(ada(7, "64500:15")); to != "/" || w.me().UserID != p.UserID {
		t.Errorf("led to %q as %+v", to, w.me())
	}
	// Somebody else of that name gets a number.
	if to := h.visitor().signIn(ada(8, "64500")); to != "/" || h.access("ada.example2") != "2:viewer*" {
		t.Errorf("namesake: %q %q", to, h.access("ada.example2"))
	}
	var list Page[User]
	h.want(200, "", "op", "GET", "/users?q=ada", nil, &list)
	if len(list.Items) != 2 || !list.Items[0].PeeringDB || list.Items[0].HasPassword || !list.Items[0].Memberships[0].FromPeeringDB {
		t.Errorf("the list shows %+v", list.Items)
	}
}

func TestPeeringDBRoles(t *testing.T) {
	h := newPDB(t)
	h.exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (4,'Shared','shared','Shared','probono',64500)`)
	for i, c := range []struct{ setting, nets, want string }{
		{"viewer", "64500:15 64501:2", "2:viewer* 3:viewer* 4:viewer*"},
		{"manager", "64500:15 64501:1", "2:manager* 3:viewer* 4:manager*"}, // two members share a number, and only one network may be changed
		{"manager", "64501:3", "3:manager*"},
		{"manager", "64501 64501:2", "3:manager*"}, // listed twice
		{"manager", "64501:13", "3:viewer*"},       // create, read and delete, but not update
	} {
		h.set("newPeople", c.setting)
		who := pdbProfileOf(20+i, fmt.Sprintf("Role %d", i), fmt.Sprintf("r%d@pdb.example", i), strings.Fields(c.nets)...)
		if to := h.visitor().signIn(who); to != "/" || h.access(fmt.Sprintf("role.%d", i)) != c.want {
			t.Errorf("%+v: %q %q", c, to, h.access(fmt.Sprintf("role.%d", i)))
		}
	}
	// A role that somebody chose here stays, as long as PeeringDB lists the network.
	var id int64
	h.DB.QueryRow(`SELECT ms.id FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE u.username = 'role.2'`).Scan(&id)
	h.want(200, "", "op", "PUT", fmt.Sprintf("/memberships/%d", id), map[string]any{"role": "viewer"}, nil)
	h.visitor().signIn(pdbProfileOf(22, "Role 2", "r2@pdb.example", "64501:3"))
	if got := h.access("role.2"); got != "3:viewer*" {
		t.Errorf("after a change by hand %s", got)
	}
}

// Nothing may be created and nobody signed in when a check fails.
func TestPeeringDBRefusals(t *testing.T) {
	h := newPDB(t)
	h.exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn,status,joined_on,left_on,allow_peeringdb_login) VALUES (11,'Associate','a','A','associate',65011,'normal',NULL,NULL,1),(12,'Suspended','b','B','full',65012,'suspended',NULL,NULL,1),
		(13,'Waiting','c','C','full',65013,'not_connected',NULL,NULL,1),(14,'Gone','d','D','full',65014,'normal','2020-01-01','2021-01-01',1),(15,'Soon','e','E','full',65015,'normal','2099-01-01',NULL,1),(16,'Closed','f','F','full',65016,'normal',NULL,NULL,0);
		UPDATE members SET asn = 65001 WHERE id = 1`)
	var before string
	count := `SELECT (SELECT count(*) FROM users) || ' ' || (SELECT count(*) FROM memberships) || ' ' || (SELECT count(*) FROM audit_log) || ' ' || (SELECT count(*) FROM sessions)`
	h.DB.QueryRow(count).Scan(&before)
	refused := func(what, profile, code string) {
		t.Helper()
		v := h.visitor()
		if to := v.signIn(profile); to != refusedWith(code) || v.me() != nil || v.jar["peerloom"] != "" {
			t.Errorf("%s: %q, signed in as %+v, want %s", what, to, v.me(), code)
		}
		h.is(before, count)
	}
	refused("person not verified", strings.Replace(ada(7, "64500"), `"verified_user":true`, `"verified_user":false`, 1), "unverified")
	refused("address not verified", strings.Replace(ada(7, "64500"), `"verified_email":true`, `"verified_email":false`, 1), "unverified")
	refused("nothing said about it", strings.Replace(ada(7, "64500"), `"verified_email":true`, `"x":1`, 1), "unverified")
	refused("no networks", ada(7), "no_network")
	refused("unknown network", ada(7, "65535", "0", "-5"), "no_network")
	for asn, what := range map[string]string{"65001": "the exchange itself", "65011": "associate", "65012": "suspended", "65013": "not connected", "65014": "left", "65015": "not joined yet", "65016": "option off"} {
		refused(what, ada(7, asn+":15"), "no_network")
	}
	refused("address known", pdbProfileOf(7, "Ada", "M@example.net", "64500"), "known_address")
	h.set("newPeople", "none")
	refused("no new accounts", ada(7, "64500"), "no_new_accounts")
	refused("address known, no new accounts", pdbProfileOf(7, "Ada", "m@example.net", "64500"), "known_address")

	// Somebody who is known is refused like with a password.
	h.exec(`UPDATE users SET peeringdb_id = 7 WHERE username = 'both'`)
	h.want(200, "", "op", "POST", "/users/5/block", nil, nil)
	h.DB.QueryRow(count).Scan(&before)
	refused("blocked", ada(7, "64500"), "disabled")
	h.exec(`UPDATE users SET disabled = 0; UPDATE members SET status = 'suspended' WHERE id IN (2,3)`)
	if v := h.visitor(); v.signIn(ada(7, "64500")) != refusedWith("no_member") || v.me() != nil {
		t.Error("signed in for a suspended member")
	}
	h.is("5", `SELECT id FROM users WHERE username = 'both'`)
}

// People who only set out, or come back with something wrong, make the server ask
// nobody.
func TestPeeringDBState(t *testing.T) {
	h := newPDB(t)
	again := refusedWith("again")
	nobody := func(what, to string, v *visitor) {
		t.Helper()
		if to != again || v.me() != nil || h.pdb.asked.Load() != 0 {
			t.Errorf("%s: %q as %+v after %d questions", what, to, v.me(), h.pdb.asked.Load())
		}
	}
	v := h.visitor()
	nobody("no cookie", v.back(url.Values{"code": {"x"}, "state": {"y"}}), v)
	nobody("nothing at all", v.open("/auth/login/peeringdb/callback"), v)

	good := h.pdb.agree(v.depart("/"), ada(7, "64500"))
	nobody("no state", v.back(url.Values{"code": good["code"]}), v)
	nobody("the cookie works for one return only", v.back(good), v)

	good = h.pdb.agree(v.depart("/"), ada(7, "64500"))
	nobody("wrong state", v.back(url.Values{"code": good["code"], "state": {strings.Repeat("A", 43)}}), v)

	good = h.pdb.agree(v.depart("/"), ada(7, "64500"))
	other := h.visitor()
	nobody("another browser", other.back(good), other)
	other.depart("/")
	nobody("another browser that set out itself", other.back(good), other)

	good = h.pdb.agree(v.depart("/"), ada(7, "64500"))
	h.wait(10 * time.Minute)
	nobody("too late", v.back(good), v)

	for _, forged := range []string{"", "x", "v1:AAAA", h.Box.Seal("settings:peeringdb:clientSecret", `{"s":"a","e":99999999999}`), h.Box.Seal(pdbPlace, `{"s":"","e":99999999999}`), h.Box.Seal(pdbPlace, `null`)} {
		v.jar["peerloom-pdb"] = forged
		nobody("forged "+forged, v.back(url.Values{"code": {"x"}, "state": {"a"}}), v)
		v.jar["peerloom-pdb"] = forged
		nobody("forged without a state "+forged, v.back(url.Values{"code": {"x"}}), v)
	}

	// Whoever kept a copy of the cookie cannot use it twice.
	good = h.pdb.agree(v.depart("/"), ada(7, "64500"))
	copied := h.visitor()
	copied.jar["peerloom-pdb"] = v.jar["peerloom-pdb"]
	if to := v.back(good); to != "/" || h.pdb.asked.Load() != 1 {
		t.Fatalf("the right one: %q", to)
	}
	if to := copied.back(good); to != again || copied.me() != nil || h.pdb.asked.Load() != 1 {
		t.Errorf("used twice: %q, asked %d times", to, h.pdb.asked.Load())
	}

	// Changing one's mind over there.
	q := h.visitor()
	if to := q.back(url.Values{"error": {"access_denied"}, "state": {q.depart("/ports").Get("state")}}); to != "/login?next=%2Fports&peeringdb=cancelled" {
		t.Errorf("cancelled: %q", to)
	}
	if to := q.back(url.Values{"error": {"invalid_scope"}, "state": {q.depart("/").Get("state")}}); to != refusedWith("rejected") {
		t.Errorf("refused there: %q", to)
	}
	for _, code := range []string{"", strings.Repeat("x", 100000)} {
		if to := q.back(url.Values{"code": {code}, "state": {q.depart("/").Get("state")}}); to != again {
			t.Errorf("a code of %d characters: %q", len(code), to)
		}
	}
	if h.pdb.asked.Load() != 1 {
		t.Error("asked PeeringDB although there was no code")
	}
}

func TestPeeringDBSwitchedOff(t *testing.T) {
	h := newPDB(t)
	v := h.visitor()
	good := h.pdb.agree(v.depart("/"), ada(7, "64500"))
	h.set("signIn", false)
	if to := v.back(good); to != refusedWith("off") || v.me() != nil {
		t.Errorf("switched off meanwhile: %q", to)
	}
	off := func(what string) {
		t.Helper()
		if to := v.open("/auth/login/peeringdb"); to != refusedWith("off") || len(v.last.Cookies()) != 0 {
			t.Errorf("%s: start leads to %q", what, to)
		}
		if to := v.open("/auth/login/peeringdb/callback?code=x&state=y"); to != refusedWith("off") {
			t.Errorf("%s: return leads to %q", what, to)
		}
		var ways struct{ PeeringDB bool }
		h.want(200, "", "", "GET", "/session/ways", nil, &ways)
		if ways.PeeringDB {
			t.Errorf("%s: the sign-in page offers it", what)
		}
		h.want(409, "pdb_off", "view", "POST", "/account/peeringdb", map[string]any{"password": peoplePassword}, nil)
	}
	off("switch")
	h.set("signIn", true)
	h.set("clientId", "")
	off("no ID")
	h.set("clientId", "pdb-client")
	h.set("clientSecretEnc", "")
	off("no secret")
	h.set("clientSecretEnc", h.Box.Seal("elsewhere", "x"))
	off("a secret that cannot be opened")
	h.set("clientSecretEnc", h.Box.Seal("settings:peeringdb:clientSecret", h.pdb.secret))
	h.API.BaseURL = "http://ix.example.net"
	off("no https")
	h.API.BaseURL = "https://ix.example.net"
	if h.pdb.asked.Load() != 0 {
		t.Errorf("asked PeeringDB %d times", h.pdb.asked.Load())
	}
	var ways struct{ PeeringDB bool }
	if h.want(200, "", "", "GET", "/session/ways", nil, &ways); !ways.PeeringDB {
		t.Error("everything is there and still off")
	}
}

func TestPeeringDBAnswers(t *testing.T) {
	h := newPDB(t)
	try := func(what, code, profile string) {
		t.Helper()
		v := h.visitor()
		want := refusedWith(code)
		if code == "" {
			want = "/"
		}
		if to := v.signIn(profile); to != want || (v.me() != nil) != (code == "") {
			t.Errorf("%s: %q as %+v, want %q", what, to, v.me(), want)
		}
		h.pdb.mu.Lock()
		h.pdb.token, h.pdb.secret = nil, "pdb-client-secret"
		h.pdb.mu.Unlock()
		h.exec(`DELETE FROM users WHERE id > 6`)
		h.wait(time.Minute)
	}
	answer := func(status int, body string) {
		h.pdb.token = func(w http.ResponseWriter) bool { w.WriteHeader(status); fmt.Fprint(w, body); return true }
	}
	h.pdb.secret = "another"
	try("secret refused", "rejected", ada(7, "64500"))
	answer(400, `{"error":"invalid_grant"}`)
	try("code refused", "again", ada(7, "64500"))
	answer(503, `<html>`)
	try("away", "unavailable", ada(7, "64500"))
	answer(200, `{"access_token":""}`)
	try("no token", "unavailable", ada(7, "64500"))
	answer(200, `{"access_token":"a\r\nb"}`)
	try("token with a line break", "unavailable", ada(7, "64500"))
	answer(200, `{"access_token":"`+strings.Repeat("a", 70<<10)+`"}`)
	try("endless token", "unavailable", ada(7, "64500"))
	h.pdb.token = func(w http.ResponseWriter) bool {
		w.Header().Set("Location", "https://elsewhere.example/")
		w.WriteHeader(307)
		return true
	}
	try("sent elsewhere", "unavailable", ada(7, "64500")) // the fake refuses other hosts

	// What nobody can work with is refused, everything else is taken as it is.
	good := ada(7, "64500")
	try("no number", "unavailable", strings.Replace(good, `"id":7`, `"x":7`, 1))
	try("zero", "unavailable", ada(0, "64500"))
	try("negative", "unavailable", ada(-7, "64500"))
	try("number as text", "unavailable", strings.Replace(good, `"id":7`, `"id":"7"`, 1))
	try("no whole number", "unavailable", strings.Replace(good, `"id":7`, `"id":7.5`, 1))
	try("number too large", "unavailable", strings.Replace(good, `"id":7`, `"id":99999999999999999999`, 1))
	try("networks not listed", "unavailable", strings.Replace(good, `"networks"`, `"x"`, 1))
	try("networks null", "unavailable", regexp.MustCompile(`"networks":\[.*?\]`).ReplaceAllString(good, `"networks":null`))
	try("no object", "unavailable", `[]`)
	try("nothing", "unavailable", ``)
	try("cut off", "unavailable", good[:len(good)-5])
	try("endless", "unavailable", strings.Replace(good, `"id":7`, `"x":"`+strings.Repeat("a", 5<<20)+`","id":7`, 1))
	try("address with a line break", "unavailable", pdbProfileOf(7, "Ada", "ada@pdb.example\nBcc: x@example.org", "64500"))
	try("no address", "unavailable", pdbProfileOf(7, "Ada", "", "64500"))
	try("address with a name", "unavailable", pdbProfileOf(7, "Ada", "Ada <ada@pdb.example>", "64500"))
	many := make([]string, 20000)
	for i := range many {
		many[i] = fmt.Sprint(100000+i, ":15")
	}
	try("very many networks", "", ada(7, append(many, "64500")...))

	for i, c := range []struct{ name, username, shown string }{
		{"李雷", "peeringdb-300", "李雷"}, {"", "peeringdb-301", ""}, {"José  Núñez", "jos...n..ez", "José  Núñez"}, {"...Al-Bo_1...", "al-bo_1", "...Al-Bo_1..."},
		{"Eve\nEvil", "peeringdb-304", ""}, {strings.Repeat("x", 300), "peeringdb-305", ""}, {strings.Repeat("y", 255), strings.Repeat("y", 200), strings.Repeat("y", 255)}, {"Al", "peeringdb-307", "Al"},
	} {
		if to := h.visitor().signIn(pdbProfileOf(300+i, c.name, fmt.Sprintf("n%d@pdb.example", i), "64500")); to != "/" {
			t.Errorf("%q: %q", c.name, to)
		}
		h.is(c.username+"|"+c.shown, `SELECT username || '|' || name FROM users WHERE peeringdb_id = ?`, 300+i)
	}
}

func TestPeeringDBFollowsNameAndAddress(t *testing.T) {
	h := newPDB(t)
	v := h.visitor()
	v.signIn(pdbProfileOf(7, "Ada One", "one@pdb.example", "64500"))
	id := v.me().UserID
	is := func(want string) {
		t.Helper()
		h.is(want, `SELECT username || '|' || name || '|' || email || '|' || follows_peeringdb FROM users WHERE id = ?`, id)
	}
	is("ada.one|Ada One|one@pdb.example|1")
	v.signIn(pdbProfileOf(7, "Ada Two", "Two@PDB.example", "64500"))
	is("ada.one|Ada Two|two@pdb.example|1")
	h.letter("one@pdb.example", "") // the old address hears of it
	h.is("update", `SELECT action FROM audit_log WHERE entity = 'user' AND entity_id = ? ORDER BY id DESC LIMIT 1`, id)
	v.signIn(pdbProfileOf(7, "", "no address\n", "64500")) // what cannot be used changes nothing
	is("ada.one|Ada Two|two@pdb.example|1")

	// Another phone number is no reason to stop, another name is.
	h.want(200, "", v.as("ada"), "PUT", "/account", map[string]any{"name": "Ada Two", "phone": "1", "version": 2}, nil)
	is("ada.one|Ada Two|two@pdb.example|1")
	h.want(200, "", "ada", "PUT", "/account", map[string]any{"name": "Ada Own", "version": 3}, nil)
	v.signIn(pdbProfileOf(7, "Ada Three", "three@pdb.example", "64500"))
	is("ada.one|Ada Own|two@pdb.example|0")

	// The same goes for a change by an operator.
	h.visitor().signIn(pdbProfileOf(8, "Bob", "bob@pdb.example", "64500"))
	h.DB.QueryRow(`SELECT id FROM users WHERE peeringdb_id = 8`).Scan(&id)
	h.want(200, "", "op", "PUT", fmt.Sprintf("/users/%d", id), map[string]any{"username": "bobby", "name": "Bob", "email": "bob@pdb.example"}, nil)
	is("bobby|Bob|bob@pdb.example|1")
	h.want(200, "", "op", "PUT", fmt.Sprintf("/users/%d", id), map[string]any{"username": "bobby", "name": "Bob", "email": "bob@other.example"}, nil)
	is("bobby|Bob|bob@other.example|0")
}

func TestPeeringDBAccessFollowsNetworks(t *testing.T) {
	h := newPDB(t)
	v := h.visitor()
	v.signIn(ada(7, "64500", "64501"))
	id := v.me().UserID
	if got := h.access("ada.example"); got != "2:viewer* 3:viewer*" {
		t.Fatal(got)
	}
	// The option of a member counts wherever its network stands in the list. The
	// older system overlooked the first one.
	h.exec(`UPDATE members SET allow_peeringdb_login = 0 WHERE id = 2`)
	w := h.visitor()
	w.signIn(ada(7, "64500", "64501"))
	if got := h.access("ada.example"); got != "3:viewer*" || w.me().MemberID != 3 {
		t.Errorf("option off: %s, acts for %+v", got, w.me())
	}
	if v.me() != nil {
		t.Error("the session for the member that is gone goes on")
	}
	h.exec(`UPDATE members SET allow_peeringdb_login = 1 WHERE id = 2`)
	w.signIn(ada(7, "64500", "64501"))
	h.is("2", `SELECT count(*) FROM memberships WHERE user_id = ?`, id)
	h.letter("ada7@pdb.example", "Example") // the usual letter about another member

	// Access by hand stays although PeeringDB knows nothing of it, and so does its role.
	h.exec(`UPDATE memberships SET source = 'manual', role = 'manager' WHERE user_id = ? AND member_id = 3`, id)
	h.exec(`UPDATE memberships SET role = 'manager' WHERE user_id = ? AND member_id = 2`, id)
	h.exec(`INSERT INTO invitations (id,member_id,email,role,digest,invited_by,created_at,sent_at,expires_at) VALUES (1,2,'home@example.org','manager','a',?1,'2026-01-01','2026-01-01','2099-01-01'),(2,3,'c@example.org','viewer','b',?1,'2026-01-01','2026-01-01','2099-01-01')`, id)
	h.exec(`UPDATE users SET default_member_id = 2 WHERE id = ?`, id)
	w.signIn(ada(7))
	if got := h.access("ada.example"); got != "3:manager" || w.me().MemberID != 3 {
		t.Errorf("left the network: %s", got)
	}
	h.is("2", `SELECT group_concat(id) FROM invitations`) // no way back in for a former colleague
	h.is("-", `SELECT default_member_id FROM users WHERE id = ?`, id)
	h.is("peeringdb_access_ended", `SELECT action FROM audit_log WHERE entity = 'membership' AND member_id = 2 ORDER BY id DESC LIMIT 1`)

	// With nothing left the account goes, as when its last member is deleted.
	h.exec(`UPDATE memberships SET source = 'peeringdb' WHERE user_id = ?`, id)
	if to := w.signIn(ada(7, "65535")); to != refusedWith("no_member") || w.me() != nil {
		t.Errorf("nothing left: %q", to)
	}
	h.is("0", `SELECT count(*) FROM users WHERE id = ?`, id)
	h.is("peeringdb_account_ended ada.example", `SELECT action || ' ' || actor_username FROM audit_log ORDER BY id DESC LIMIT 1`)

	// Operators and the exchange's own member are no business of PeeringDB.
	h.exec(`UPDATE users SET peeringdb_id = 9 WHERE username = 'staff'; UPDATE memberships SET source = 'peeringdb' WHERE user_id = 6 AND role = 'operator'`)
	s := h.visitor()
	if to := s.signIn(ada(9)); to != "/" || h.access("staff") != "1:operator* 2:viewer" || s.me().Role != identity.Operator {
		t.Errorf("operator: %q %q", to, h.access("staff"))
	}
	h.is("staff@example.net|0", `SELECT email || '|' || follows_peeringdb FROM users WHERE id = 6`) // connected, not created
}

// What somebody took away by hand does not come back with the next sign-in.
func TestPeeringDBKeepsAway(t *testing.T) {
	h := newPDB(t)
	membership := func(member int) (id int64) {
		h.DB.QueryRow(`SELECT ms.id FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE u.peeringdb_id = 7 AND ms.member_id = ?`, member).Scan(&id)
		return id
	}
	h.visitor().signIn(ada(7, "64500", "64501"))
	h.want(204, "", "mgr", "DELETE", fmt.Sprintf("/memberships/%d", membership(2)), nil, nil)
	h.visitor().signIn(ada(7, "64500", "64501"))
	if got := h.access("ada.example"); got != "3:viewer*" {
		t.Fatalf("came back: %s", got)
	}
	var id int64
	h.DB.QueryRow(`SELECT id FROM users WHERE peeringdb_id = 7`).Scan(&id)

	// Given by hand again it stays, whatever PeeringDB says.
	h.want(200, "", "op", "POST", fmt.Sprintf("/users/%d/memberships", id), map[string]any{"memberId": 2, "role": "manager"}, nil)
	h.visitor().signIn(ada(7, "64501"))
	if got := h.access("ada.example"); got != "2:manager 3:viewer*" {
		t.Errorf("given again: %s", got)
	}
	h.is("0", `SELECT count(*) FROM peeringdb_refused`)

	// Taking away the only member means deleting the account. A new one would be
	// the same access again.
	h.want(204, "", "op", "DELETE", fmt.Sprintf("/users/%d", id), nil, nil)
	if to := h.visitor().signIn(ada(7, "64500", "64501")); to != refusedWith("no_network") {
		t.Errorf("a new account after the old one was deleted: %q", to)
	}
	h.exec(`DELETE FROM peeringdb_refused WHERE member_id = 3`)
	h.visitor().signIn(ada(7, "64500", "64501"))
	if got := h.access("ada.example"); got != "3:viewer*" {
		t.Errorf("another member: %s", got)
	}

	// A role that was lowered by hand does not rise again when the access ends for a while.
	h.set("newPeople", "manager")
	h.visitor().signIn(ada(8, "64500:15", "64501:15"))
	h.DB.QueryRow(`SELECT ms.id FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE u.peeringdb_id = 8 AND ms.member_id = 2`).Scan(&id)
	lapse := func(want string) {
		t.Helper()
		h.visitor().signIn(ada(8, "64501:15"))
		h.visitor().signIn(ada(8, "64500:15", "64501:15"))
		if got := h.access("ada.example2"); got != want {
			t.Errorf("after coming back: %s, want %s", got, want)
		}
	}
	h.want(200, "", "op", "PUT", fmt.Sprintf("/memberships/%d", id), map[string]any{"role": "viewer"}, nil)
	h.visitor().signIn(ada(8, "64500:15", "64501:15"))
	lapse("2:viewer* 3:manager*")
	h.DB.QueryRow(`SELECT ms.id FROM memberships ms JOIN users u ON u.id = ms.user_id WHERE u.peeringdb_id = 8 AND ms.member_id = 2`).Scan(&id)
	h.want(200, "", "op", "PUT", fmt.Sprintf("/memberships/%d", id), map[string]any{"role": "manager"}, nil)
	h.visitor().signIn(ada(8, "64500:15", "64501:15"))
	lapse("2:manager* 3:manager*")
}

// Disconnecting must not be the way around what others decided about a person.
func TestPeeringDBDisconnectedPerson(t *testing.T) {
	h := newPDB(t)
	h.set("newPeople", "manager")
	person := func(id int) (user int64) {
		t.Helper()
		v := h.visitor()
		v.signIn(ada(id, "64500:15", "64501:15"))
		user = v.me().UserID
		h.exec(`UPDATE users SET password_hash = (SELECT password_hash FROM users WHERE id = 1), email = ? WHERE id = ?`, fmt.Sprintf("own%d@example.org", id), user)
		h.want(200, "", v.as("ada"), "DELETE", "/account/peeringdb", nil, nil)
		return user
	}
	membership := func(user int64) (path string) {
		var id int64
		h.DB.QueryRow(`SELECT id FROM memberships WHERE user_id = ? AND member_id = 2`, user).Scan(&id)
		return fmt.Sprintf("/memberships/%d", id)
	}
	again := func(id int, code string) {
		t.Helper()
		v := h.visitor()
		if to := v.signIn(ada(id, "64500:15", "64501:15")); to != refusedWith(code) || v.me() != nil {
			t.Errorf("%d signs in after disconnecting: %q %+v, want %s", id, to, v.me(), code)
		}
	}
	connect := func(id int, username string) {
		t.Helper()
		h.signIn("again", username)
		v := h.visitor()
		v.jar["peerloom"] = h.cookie["again"]
		if to := v.back(h.pdb.agree(v.connect(), ada(id, "64500:15", "64501:15"))); to != "/account/security?peeringdb=connected" {
			t.Errorf("%s connects again: %q", username, to)
		}
	}

	// Access that was taken away meanwhile stays away, also from a new account.
	user := person(7)
	again(7, "disconnected") // and no second account
	h.want(204, "", "mgr", "DELETE", membership(user), nil, nil)
	connect(7, "ada.example")
	if got := h.access("ada.example"); got != "3:manager*" {
		t.Errorf("came back by connecting again: %s", got)
	}
	user = person(8)
	h.want(204, "", "op", "DELETE", fmt.Sprintf("/users/%d", user), nil, nil)
	again(8, "no_network")

	// So does the role, even with another account.
	user = person(9)
	h.want(200, "", "mgr", "PUT", membership(user), map[string]any{"role": "viewer"}, nil)
	h.exec(`DELETE FROM memberships WHERE user_id = 5 AND member_id = 2`)
	connect(9, "both")
	if got := h.access("both"); got != "2:viewer* 3:viewer" {
		t.Errorf("manager again through another account: %s", got)
	}

	// Whoever is blocked stays out.
	user = person(10)
	h.want(200, "", "op", "POST", fmt.Sprintf("/users/%d/block", user), nil, nil)
	again(10, "disconnected")

	// A return that was under way finds the account disconnected.
	if _, p, err := h.ID.LoginPeeringDB(t.Context(), 3, identity.Attempt{IP: "192.0.2.1"}); err == nil {
		t.Errorf("signed in through PeeringDB without a connection: %+v", p)
	}
}

func (h *pdbHarness) twoStep(user int64) (secret string) {
	h.t.Helper()
	secret, _ = identity.NewSecret()
	h.exec(`INSERT INTO totp (user_id, secret_enc, enabled) VALUES (?,?,1)`, user, h.Box.Seal(peopleSealTOTP(user), secret))
	return secret
}

// As in the older system, PeeringDB stands in for the second step. Only for this
// session: the password of the same person needs the code as before.
func TestPeeringDBSkipsTwoStep(t *testing.T) {
	h := newPDB(t)
	password := func(username string) *identity.Principal {
		t.Helper()
		_, p, err := h.ID.Login(t.Context(), identity.Attempt{Username: username, Password: peoplePassword, IP: "192.0.2.1"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for i, u := range []struct {
		id   int64
		name string
	}{{6, "staff"}, {2, "mgr"}, {3, "view"}} {
		h.exec(`UPDATE users SET peeringdb_id = ? WHERE id = ?`, 40+i, u.id)
	}
	check := func(what string, pending, setup bool) {
		t.Helper()
		for i, name := range []string{"staff", "mgr", "view"} {
			v := h.visitor()
			if to := v.signIn(ada(40+i, "64500")); to != "/" || v.me() == nil || !v.me().Settled() || v.me().Username != name {
				t.Errorf("%s: %s with PeeringDB: %q %+v", what, name, to, v.me())
			}
			if p := password(name); p.Pending != pending || p.Setup != setup {
				t.Errorf("%s: %s with a password: %+v", what, name, p)
			}
			if !v.me().Settled() {
				t.Errorf("%s: %s with PeeringDB, after a sign-in with a password: %+v", what, name, v.me())
			}
			h.want(200, "", v.as("x"), "GET", "/account", nil, nil)
		}
	}
	h.exec(`INSERT INTO settings (key,value) VALUES ('security','{"twoStepOperator":true,"twoStepManager":true,"twoStepViewer":true}')`)
	check("required", false, true)
	secret := h.twoStep(3)
	h.twoStep(2)
	h.twoStep(6)
	check("on and required", true, false)
	h.exec(`DELETE FROM settings WHERE key = 'security'`)
	check("on", true, false)
	h.is("3", `SELECT count(*) FROM totp WHERE enabled = 1`)
	h.is("0", `SELECT count(*) FROM sessions WHERE peeringdb_until IS NOT NULL AND second_factor = 1`) // nobody pretends that a code was given
	h.is("0", `SELECT count(*) FROM login_events WHERE method = 'peeringdb' AND user_id NOT IN (2,3,6)`)
	h.is("3", `SELECT count(*) FROM login_events WHERE method = 'peeringdb' AND user_id = 3`)

	// Turning it off in such a session needs what it always needs, and leaves the
	// session alone.
	v := h.visitor()
	v.signIn(ada(42, "64500"))
	h.want(422, "invalid password=required", v.as("v"), "POST", "/account/second-factor/remove", map[string]any{"code": "1"}, nil)
	code, _ := totp.At(secret, h.peopleNow())
	h.want(200, "", "v", "POST", "/account/second-factor/remove", map[string]any{"password": peoplePassword, "code": code}, nil)
	if p := password("view"); p.Pending || !v.me().Settled() {
		t.Error("two-step sign-in is still asked for after it was turned off")
	}
	h.want(200, "", "v", "POST", "/account/second-factor", map[string]any{"password": peoplePassword}, nil)
	if p := password("view"); p.Pending {
		t.Error("asked for a code that was never confirmed")
	}
}

// Only a new sign-in shows that the person still belongs to the network.
func TestPeeringDBSessionEnds(t *testing.T) {
	h := newPDB(t)
	h.exec(`UPDATE users SET peeringdb_id = 9 WHERE username = 'staff'`)
	v, idle, acting, quiet := h.visitor(), h.visitor(), h.visitor(), h.visitor()
	v.signIn(ada(9))
	idle.signIn(ada(9))
	acting.signIn(ada(9))
	quiet.signIn(ada(9))
	h.want(204, "", quiet.as("quiet"), "POST", "/users/3/act-as", map[string]any{"memberId": 2, "reason": "test"}, nil)
	h.want(204, "", acting.as("acting"), "POST", "/users/3/act-as", map[string]any{"memberId": 2, "reason": "test"}, nil)
	for range 23 {
		h.wait(30 * time.Minute)
		if v.me() == nil || acting.me() == nil || quiet.me() == nil {
			t.Fatal("ended while in use")
		}
	}
	if idle.me() != nil {
		t.Error("goes on although nobody used it")
	}
	h.want(204, "", "quiet", "DELETE", "/session/acting", nil, nil) // and is not used again before the end
	h.want(204, "", "acting", "DELETE", "/session/acting", nil, nil)
	if p := acting.me(); p == nil || p.Username != "staff" || !p.Settled() {
		t.Errorf("back in the own account: %+v", p)
	}
	h.wait(29 * time.Minute)
	if v.me() == nil || acting.me() == nil {
		t.Error("ended too early")
	}
	h.wait(2 * time.Minute)
	if v.me() != nil || acting.me() != nil || quiet.me() != nil {
		t.Error("goes on after twelve hours")
	}
}

func TestPeeringDBTwoAtOnce(t *testing.T) {
	h := newPDB(t)
	const n = 4
	visitors, codes, led := make([]*visitor, n), make([]url.Values, n), make([]string, n)
	for i := range n {
		visitors[i] = h.visitor()
		codes[i] = h.pdb.agree(visitors[i].depart("/"), ada(7, "64500", "64501"))
	}
	var all sync.WaitGroup
	for i := range n {
		all.Go(func() { led[i] = visitors[i].back(codes[i]) })
	}
	all.Wait()
	for i, v := range visitors {
		if led[i] != "/" || v.me() == nil || v.me().Username != "ada.example" {
			t.Errorf("%d: %q %+v", i, led[i], v.me())
		}
	}
	h.is("1 2", `SELECT (SELECT count(*) FROM users WHERE peeringdb_id = 7) || ' ' || (SELECT count(*) FROM memberships WHERE source = 'peeringdb')`)
}

// A return must not mix up two people in one browser.
func TestPeeringDBOtherSession(t *testing.T) {
	h := newPDB(t)
	h.exec(`UPDATE users SET peeringdb_id = 9 WHERE username = 'both'`)
	refused := func(what, code, to string, v *visitor, still string) {
		t.Helper()
		if to != "/account/security?peeringdb="+code || v.me() == nil || v.me().Username != still {
			t.Errorf("%s: %q as %+v", what, to, v.me())
		}
	}
	v := h.visitor()
	good := h.pdb.agree(v.depart("/"), ada(9, "64500"))
	v.jar["peerloom"] = h.cookie["view"] // signs in with a password in another tab
	refused("signed in meanwhile", "other_session", v.back(good), v, "view")
	if h.pdb.asked.Load() != 0 {
		t.Error("asked PeeringDB for nothing")
	}
	refused("another person over there", "not_yours", v.signIn(ada(9, "64500")), v, "view")
	refused("nobody known over there", "not_yours", v.signIn(ada(10, "64500")), v, "view")
	h.is("0", `SELECT count(*) FROM users WHERE peeringdb_id = 10`)

	// An operator who uses the account of somebody else.
	h.want(204, "", "op", "POST", "/users/5/act-as", map[string]any{"memberId": 2, "reason": "test"}, nil)
	v.jar["peerloom"] = h.cookie["op"]
	if to := v.open("/auth/login/peeringdb"); to != "/account/security?peeringdb=other_session" {
		t.Errorf("while acting: %q", to)
	}

	// The own session is replaced, so that no second one stays behind.
	h.signIn("both", "both")
	v.jar["peerloom"] = h.cookie["both"]
	if to := v.signIn(ada(9, "64500")); to != "/" || v.jar["peerloom"] == h.cookie["both"] || v.me().Username != "both" {
		t.Errorf("again: %q", to)
	}
	if _, err := h.ID.Resolve(t.Context(), h.cookie["both"]); err != identity.ErrSignedOut {
		t.Errorf("the former session: %v", err)
	}

	// Who owes a code is a visitor.
	h.twoStep(3)
	tok, p, err := h.ID.Login(t.Context(), identity.Attempt{Username: "view", Password: peoplePassword})
	if err != nil || !p.Pending {
		t.Fatal(p, err)
	}
	w := h.visitor()
	w.jar["peerloom"] = tok
	if to := w.signIn(ada(9, "64500")); to != "/" || w.me().Username != "both" {
		t.Errorf("after half a sign-in: %q as %+v", to, w.me())
	}
}

// again asks for the way like a page whose session has ended.
func (v *visitor) again(user, member int64) url.Values {
	v.h.t.Helper()
	var out struct{ URL string }
	b, _ := json.Marshal(map[string]int64{"userId": user, "memberId": member})
	r := httptest.NewRequest("POST", "/session/peeringdb", bytes.NewReader(b))
	r.AddCookie(&http.Cookie{Name: "peerloom", Value: v.jar["peerloom"]})
	w := httptest.NewRecorder()
	v.h.h.ServeHTTP(w, r)
	if json.Unmarshal(w.Body.Bytes(), &out); w.Code != 200 || len(w.Result().Cookies()) != 1 {
		v.h.t.Fatalf("%d %s", w.Code, w.Body)
	}
	v.jar["peerloom-pdb"] = w.Result().Cookies()[0].Value
	to, _ := url.Parse(out.URL)
	return to.Query()
}

// The same person goes on for the same member, whichever comes first otherwise.
func TestPeeringDBKeepsTheMember(t *testing.T) {
	h := newPDB(t)
	v := h.visitor()
	v.signIn(ada(7, "64500", "64501"))
	id := v.me().UserID
	acts := func(what string, v *visitor, want int64) {
		t.Helper()
		if p := v.me(); p == nil || p.UserID != id || p.MemberID != want {
			t.Errorf("%s: acts as %+v, want member %d", what, p, want)
		}
	}
	h.exec(`UPDATE users SET default_member_id = 2 WHERE id = ?`, id)
	h.wait(time.Minute)
	if err := h.ID.SwitchMember(t.Context(), v.me(), 3); err != nil {
		t.Fatal(err)
	}
	v.back(h.pdb.agree(v.depart("/account"), ada(7, "64500", "64501")))
	acts("the link on a page", v, 3)
	w := h.visitor()
	w.signIn(ada(7, "64500", "64501"))
	acts("a new session begins with the default member", w, 2)
	w.jar["peerloom"] = "" // the session of the page has ended
	w.back(h.pdb.agree(w.again(id, 3), ada(7, "64500", "64501")))
	acts("a page that stayed", w, 3)
	w.back(h.pdb.agree(w.again(id, 1), ada(7, "64500", "64501")))
	acts("a member that is not theirs", w, 2)
	v.back(h.pdb.agree(v.depart("/account"), ada(7, "64500")))
	acts("no longer allowed for that member", v, 2)
}

// A page may take the place of another person's session, but only for its own person,
// and only once PeeringDB has said who that is. No link can ask for that.
func TestPeeringDBTakesOver(t *testing.T) {
	h := newPDB(t)
	h.exec(`UPDATE users SET peeringdb_id = 9 WHERE username = 'both'`)
	v := h.visitor()
	still := func(what, to, want string) {
		t.Helper()
		if p := v.me(); to != want || p == nil || p.Username != "view" {
			t.Errorf("%s: %q as %+v, want %q", what, to, p, want)
		}
	}
	v.jar["peerloom"] = h.cookie["view"]
	const own = "/account/security?peeringdb="
	to, _ := url.Parse(v.open("/auth/login/peeringdb?instead=true&i=true&u=5&userId=5&memberId=3"))
	still("a link that asks for it", v.back(h.pdb.agree(to.Query(), ada(9, "64500"))), own+"not_yours")
	h.want(422, "invalid userId=required", "view", "POST", "/session/peeringdb", object{"memberId": 3}, nil) // nobody named would mean anybody

	q := v.again(5, 3)
	still("on the way", "", "")
	still("given up over there", v.back(url.Values{"error": {"access_denied"}, "state": q["state"]}), own+"cancelled")
	still("another person over there", v.back(h.pdb.agree(v.again(5, 3), ada(10, "64500"))), own+"not_yours")
	h.is("0", `SELECT count(*) FROM users WHERE peeringdb_id = 10`)
	h.exec(`UPDATE users SET disabled = 1 WHERE id = 5`)
	still("blocked", v.back(h.pdb.agree(v.again(5, 3), ada(9, "64500"))), own+"disabled")
	h.exec(`UPDATE users SET disabled = 0 WHERE id = 5`)

	if to := v.back(h.pdb.agree(v.again(5, 3), ada(9, "64500"))); to != "/" || v.me() == nil || v.me().Username != "both" || v.me().MemberID != 3 {
		t.Errorf("the person of the page: %q as %+v", to, v.me())
	}
	if _, err := h.ID.Resolve(t.Context(), h.cookie["view"]); err != identity.ErrSignedOut {
		t.Errorf("the session it took over: %v", err)
	}

	// The same over the account that an operator uses.
	h.want(204, "", "op", "POST", "/users/3/act-as", object{"memberId": 2, "reason": "test"}, nil)
	v.jar["peerloom"] = h.cookie["op"]
	if to := v.back(h.pdb.agree(v.again(5, 2), ada(9, "64500"))); to != "/" || v.me() == nil || v.me().Username != "both" || v.me().ActorID != 0 {
		t.Errorf("while somebody acts as another: %q as %+v", to, v.me())
	}
	h.set("signIn", false)
	h.want(409, "pdb_off", "", "POST", "/session/peeringdb", object{"userId": 5, "memberId": 3}, nil)
}

// Letters come in the language of the page from the first sign-in on. Imported
// accounts have none.
func TestPeeringDBKeepsLanguage(t *testing.T) {
	h := newPDB(t)
	h.exec(`UPDATE users SET peeringdb_id = 9, prefs = '{}' WHERE username = 'both'`)
	language := func(what, link, want string) {
		t.Helper()
		v := h.visitor()
		to, _ := url.Parse(v.open(link))
		v.back(h.pdb.agree(to.Query(), ada(9, "64500")))
		h.is(want, `SELECT json_extract(prefs, '$.language') FROM users WHERE username = 'both'`)
	}
	language("that of the page", "/auth/login/peeringdb?lang=en", "en")
	language("stays", "/auth/login/peeringdb?lang=zh", "en")
	h.exec(`UPDATE users SET prefs = '{}' WHERE username = 'both'`)
	language("that of the browser", "/auth/login/peeringdb?lang=xx", "zh")
}

func TestPeeringDBWayBack(t *testing.T) {
	h := newPDB(t)
	for next, want := range map[string]string{"/ports?q=a%2Fb": "/ports?q=a%2Fb", "/": "/", "": "/", "//evil.example": "/", `/\evil.example`: "/", `/./\evil.example`: "/", `/a/../\evil.example/x`: "/", `/x#/../../\evil.example`: "/", "/\t/evil.example": "/", "/\n/evil.example": "/", "https://evil.example/": "/",
		"javascript:alert(1)": "/", "ports": "/", "/" + strings.Repeat("a", 700): "/", "/x\r\nSet-Cookie: a=b": "/"} {
		if got := pdbNext(next); got != want {
			t.Errorf("%q leads to %q", next, got)
		}
		v := h.visitor()
		if to := v.back(h.pdb.agree(v.depart(next), ada(7, "64500"))); to != want {
			t.Errorf("%q leads to %q after signing in", next, to)
		}
		h.wait(time.Minute)
	}
	// The browser stays where it is when it gets a file, so the interface opens a page first.
	v := h.visitor()
	if to := v.back(h.pdb.agree(v.depart("/docstore/file/download/1"), ada(7, "64500"))); to != "/login?next=%2Fdocstore%2Ffile%2Fdownload%2F1" {
		t.Errorf("a document leads to %q after signing in", to)
	}
}

// Everybody counts as one address here, as behind a proxy that is not named.
func TestPeeringDBPace(t *testing.T) {
	h := newPDB(t)
	h.pdb.token = func(w http.ResponseWriter) bool { w.WriteHeader(500); return true }
	for i := range 31 {
		want := "unavailable"
		if i == 30 {
			want = "busy"
		}
		if to := h.visitor().signIn(ada(7, "64500")); to != refusedWith(want) {
			t.Fatalf("%d: %q", i, to)
		}
	}
	if h.pdb.asked.Load() != 30 {
		t.Errorf("asked %d times", h.pdb.asked.Load())
	}
	h.wait(10 * time.Minute)
	h.pdb.token = nil
	if to := h.visitor().signIn(ada(7, "64500")); to != "/" {
		t.Errorf("later: %q", to)
	}
}

// Without a password the sign-in with PeeringDB is the proof, as long as it is
// fresh.
func TestPeeringDBWithoutPassword(t *testing.T) {
	h := newPDB(t)
	v := h.visitor()
	v.signIn(ada(7, "64500"))
	ada7 := v.as("ada")
	var a Account
	h.want(200, "", ada7, "GET", "/account", nil, &a)
	if a.HasPassword || !a.PeeringDB {
		t.Errorf("account %+v", a)
	}
	h.want(409, "no_password", ada7, "DELETE", "/account/peeringdb", nil, nil)
	home := func(user string) string {
		r := httptest.NewRequest("GET", "/home/member", nil)
		r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie[user]})
		w, all := httptest.NewRecorder(), chi.NewRouter()
		all.Use(h.ID.Load)
		h.Mount(all)
		all.ServeHTTP(w, r)
		return w.Body.String()
	}
	if s := home(ada7); !strings.Contains(s, "tasks") || strings.Contains(s, "second_factor") || !strings.Contains(home("view"), "second_factor") {
		t.Errorf("the home page speaks of codes that nobody would ask for: %s", s)
	}
	h.want(200, "", ada7, "PUT", "/account/username", map[string]any{"username": "ada"}, nil)
	h.wait(14 * time.Minute)
	h.want(200, "", ada7, "PUT", "/account/username", map[string]any{"username": "ada1"}, nil)
	h.wait(2 * time.Minute)
	for _, c := range []struct {
		method, path string
		body         map[string]any
	}{{"PUT", "/account/username", map[string]any{"username": "ada2"}}, {"PUT", "/account/password", map[string]any{"newPassword": "seven green bottles"}}, {"POST", "/account/email", map[string]any{"email": "x@example.org"}},
		{"POST", "/account/second-factor", map[string]any{}}, {"POST", "/account/second-factor/recovery-codes", map[string]any{}}, {"POST", "/account/second-factor/remove", map[string]any{"code": "1"}}, {"PUT", "/account/username", map[string]any{"username": "ada2", "password": "anything"}}} {
		h.want(403, "sign_in_again", ada7, c.method, c.path, c.body, nil)
	}
	h.is("ada1", `SELECT username FROM users WHERE peeringdb_id = 7`)

	// Signing in again renews it, and a first password can be chosen.
	v.signIn(ada(7, "64500"))
	v.as("ada")
	h.want(422, "invalid newPassword=too_short", "ada", "PUT", "/account/password", map[string]any{"newPassword": "short"}, nil)
	h.want(200, "", "ada", "POST", "/account/second-factor", map[string]any{}, nil)
	h.want(204, "", "ada", "PUT", "/account/password", map[string]any{"newPassword": "seven green bottles"}, nil)
	if v.me() == nil {
		t.Error("choosing a password ended the session")
	}
	// From now on only the password counts, however fresh the sign-in is.
	h.want(422, "invalid password=required", "ada", "PUT", "/account/username", map[string]any{"username": "ada3"}, nil)
	h.want(200, "", "ada", "PUT", "/account/username", map[string]any{"username": "ada3", "password": "seven green bottles"}, nil)
	h.want(200, "", "ada", "DELETE", "/account/peeringdb", nil, &a)
	if a.PeeringDB || !a.HasPassword {
		t.Errorf("after disconnecting %+v", a)
	}
	if got := h.access("ada3"); got != "2:viewer*" {
		t.Errorf("access after disconnecting %s", got)
	}
	if to := h.visitor().signIn(ada(7, "64500")); to != refusedWith("known_address") {
		t.Errorf("after disconnecting: %q", to)
	}

	// A sign-in with a password is no proof for somebody who has none any more.
	h.signIn("view", "view")
	h.exec(`UPDATE users SET password_hash = '' WHERE id = 3`)
	h.want(403, "sign_in_again", "view", "PUT", "/account/username", map[string]any{"username": "viewer"}, nil)
}

func TestPeeringDBConnect(t *testing.T) {
	h := newPDB(t)
	h.exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (4,'Third','third','Third','full',64502)`)
	h.want(401, "signed_out", "", "POST", "/account/peeringdb", map[string]any{"password": peoplePassword}, nil)
	h.want(422, "invalid password=required", "view", "POST", "/account/peeringdb", map[string]any{}, nil)
	h.want(422, "invalid password=wrong_password", "view", "POST", "/account/peeringdb", map[string]any{"password": "wrong"}, nil)
	h.want(409, "not_connected", "view", "DELETE", "/account/peeringdb", nil, nil)

	v := h.visitor()
	v.jar["peerloom"] = h.cookie["view"]
	const page = "/account/security?peeringdb="
	if to := v.back(h.pdb.agree(v.connect(), pdbProfileOf(9, "Vera", "vera@pdb.example", "64500:15", "64502:15"))); to != page+"connected" {
		t.Fatalf("led to %q", to)
	}
	h.is("9|0||v@example.net", `SELECT peeringdb_id || '|' || follows_peeringdb || '|' || name || '|' || email FROM users WHERE id = 3`) // keeps its own name and address
	if got := h.access("view"); got != "2:viewer 4:viewer*" {
		t.Errorf("access %s", got)
	}
	h.is("connect_peeringdb", `SELECT action FROM audit_log WHERE entity = 'user' AND entity_id = 3 ORDER BY id DESC LIMIT 1`)
	if m := h.letter("v@example.net", "connected to PeeringDB"); !strings.Contains(m.Text, "/account/security") {
		t.Errorf("the owner reads: %s", m.Text)
	}
	w := h.visitor()
	if to := w.signIn(ada(9, "64500", "64502")); to != "/" || w.me().Username != "view" {
		t.Errorf("signed in with it: %q %+v", to, w.me())
	}
	if to := v.back(h.pdb.agree(v.connect(), ada(11))); to != page+"already" {
		t.Errorf("a second one: %q", to)
	}

	// One account there belongs to one here.
	m := h.visitor()
	m.jar["peerloom"] = h.cookie["mgr"]
	if to := m.back(h.pdb.agree(m.connect(), ada(9, "64500"))); to != page+"taken" {
		t.Errorf("taken: %q", to)
	}
	h.is("-", `SELECT peeringdb_id FROM users WHERE id = 2`)
	if to := m.back(h.pdb.agree(m.connect(), strings.Replace(ada(12), `"verified_user":true`, `"verified_user":false`, 1))); to != page+"unverified" {
		t.Errorf("unverified: %q", to)
	}

	// Whoever set out comes back, and nobody else.
	good := h.pdb.agree(m.connect(), ada(12, "64500"))
	m.jar["peerloom"] = h.cookie["mgr3"]
	if to := m.back(good); to != page+"other_session" {
		t.Errorf("somebody else signed in meanwhile: %q", to)
	}
	m.jar["peerloom"] = h.cookie["mgr"]
	good = h.pdb.agree(m.connect(), ada(12, "64500"))
	delete(m.jar, "peerloom")
	if to := m.back(good); to != "/login?next=%2Faccount%2Fsecurity&peeringdb=again" || m.me() != nil { // and the page does not claim later that it worked
		t.Errorf("signed out meanwhile: %q", to)
	}
	h.is("0", `SELECT count(*) FROM users WHERE peeringdb_id = 12`)

	// What an earlier connection had given ends with the new one, and what the person
	// had started there as well, whichever member the session acts for.
	h.exec(`UPDATE memberships SET source = 'peeringdb' WHERE user_id = 5 AND member_id = 3`)
	h.exec(`INSERT INTO invitations (id,member_id,email,role,digest,invited_by,created_at,sent_at,expires_at) VALUES (1,3,'home@example.org','manager','a',5,'2026-01-01','2026-01-01','2099-01-01')`)
	b := h.visitor()
	b.jar["peerloom"] = h.cookie["both"]
	if to := b.back(h.pdb.agree(b.connect(), ada(13, "64500"))); to != page+"connected" || h.access("both") != "2:viewer" {
		t.Errorf("after connecting: %q %s", to, h.access("both"))
	}
	h.is("0", `SELECT count(*) FROM invitations`)
	// An account is not left without any member.
	h.exec(`UPDATE users SET peeringdb_id = NULL WHERE id = 5; UPDATE memberships SET source = 'peeringdb' WHERE user_id = 5`)
	if to := b.back(h.pdb.agree(b.connect(), ada(13, "65535"))); to != page+"no_network" || h.access("both") != "2:viewer*" || b.me() == nil {
		t.Errorf("nothing left after connecting: %q %s", to, h.access("both"))
	}

	// Operators can separate somebody, which ends the sessions that came from there.
	h.want(403, "forbidden", "mgr", "DELETE", "/users/3/peeringdb", nil, nil)
	h.want(409, "own_account", "op", "DELETE", "/users/1/peeringdb", nil, nil)
	h.want(404, "not_found", "op", "DELETE", "/users/99/peeringdb", nil, nil)
	var u User
	h.want(200, "", "op", "DELETE", "/users/3/peeringdb", nil, &u)
	if u.PeeringDB || w.me() != nil || v.me() == nil || h.access("view") != "2:viewer 4:viewer*" {
		t.Errorf("after an operator: %+v, sessions %+v and %+v", u, w.me(), v.me())
	}
	h.want(409, "not_connected", "op", "DELETE", "/users/3/peeringdb", nil, nil)
	h.want(403, "owner_only", acting(h), "POST", "/account/peeringdb", map[string]any{"password": peoplePassword}, nil)
	h.want(403, "owner_only", "acting", "DELETE", "/account/peeringdb", nil, nil)
}

func acting(h *pdbHarness) string {
	h.t.Helper()
	h.signIn("acting", "op")
	h.want(204, "", "acting", "POST", "/users/3/act-as", map[string]any{"memberId": 2, "reason": "test"}, nil)
	return "acting"
}

func TestPeeringDBSettings(t *testing.T) {
	h := newHarness(t)
	h.API.BaseURL = "https://ix.example.net"
	save := func(want string, changes map[string]any) {
		t.Helper()
		var bad failure
		status := h.call("op", "PUT", "/settings", map[string]any{"changes": changes}, &bad)
		got := []string{}
		for k, v := range bad.Error.Fields {
			got = append(got, strings.TrimPrefix(k, "peeringdb.")+"="+v)
		}
		slices.Sort(got)
		if strings.Join(got, " ") != want || (status == 200) != (want == "") {
			t.Errorf("%v: %d %v, want %q", changes, status, got, want)
		}
	}
	save("clientId=required clientSecret=required", map[string]any{"peeringdb.signIn": true})
	save("clientSecret=required", map[string]any{"peeringdb.signIn": true, "peeringdb.clientId": "abc"})
	save("clientSecret=hashed_secret", map[string]any{"peeringdb.clientSecret": " pbkdf2_sha256$720000$salt$hash="})
	save("newPeople=choice", map[string]any{"peeringdb.newPeople": "operator"})
	save("", map[string]any{"peeringdb.signIn": true, "peeringdb.clientId": "abc", "peeringdb.clientSecret": " s3cret ", "peeringdb.newPeople": "manager"})
	if key, err := settings.OpenSecret(t.Context(), h.DB, h.Box, "peeringdb.clientSecret"); key != "s3cret" {
		t.Errorf("stored %q %v, want it without the spaces that were copied along", key, err)
	}
	save("clientSecret=required", map[string]any{"peeringdb.clientSecret": nil})
	save("clientId=required", map[string]any{"peeringdb.clientId": ""})
	save("", map[string]any{"peeringdb.enabled": true}) // lookups are another matter
	h.API.BaseURL = "http://ix.example.net"
	save("signIn=needs_https", map[string]any{"peeringdb.clientId": "abcd"})
	save("", map[string]any{"peeringdb.signIn": false})
	save("", map[string]any{"peeringdb.clientSecret": nil})
	var page struct{ PeeringDBReturn string }
	if h.call("op", "GET", "/settings", nil, &page); page.PeeringDBReturn != "http://ix.example.net/auth/login/peeringdb/callback" {
		t.Errorf("to register: %+v", page)
	}
	var log string
	if h.DB.QueryRow(`SELECT group_concat(changes) FROM audit_log`).Scan(&log); strings.Contains(log, "s3cret") {
		t.Error("the log shows the secret")
	}
}

// Codes, tokens and the secret must not reach the server log, whatever goes wrong.
// Not parallel, because the log belongs to the whole program.
func TestPeeringDBLogsNoSecrets(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(old)
	f := newFakePDB(t)
	p := &peopleHarness{harness: newHarness(t), mail: &mail.Recorder{}, clock: time.Now().UTC().Truncate(time.Second)}
	h := &pdbHarness{p, f}
	h.API.PeeringDB, h.API.BaseURL, h.API.Mail = f, "https://ix.example.net", p.mail
	h.set("signIn", true)
	h.set("clientId", "pdb-client")
	h.set("clientSecretEnc", h.Box.Seal("settings:peeringdb:clientSecret", f.secret))
	r := chi.NewRouter()
	r.Use(h.ID.Load)
	h.PeeringDBLinks(r)
	h.h = r
	for i, body := range []string{`{"access_token":12345678901234567890}`, `{"access_token":"pdb-token-x\n"}`, `{"access_token":"pdb-token-x"`, `{"error":"pdb-token-x!"}`, `pdb-token-x`, `{"access_token":"pdb-token-x"}`} {
		f.token = func(w http.ResponseWriter) bool { w.WriteHeader(200 + 200*(i%2)); fmt.Fprint(w, body); return true }
		h.visitor().signIn(ada(7, "64500"))
	}
	f.token = nil
	h.visitor().signIn(`{"id":7,"email":"private@pdb.example","verified_user":1}`)
	f.server.Close()
	h.visitor().signIn(ada(7, "64500"))
	h.visitor().open("/auth/login/peeringdb/callback?code=pdb-code-9&state=x&error=pdb-code-9")
	if s := log.String(); !strings.Contains(s, "PeeringDB") || regexp.MustCompile(`pdb-(code|token|client-secret|refresh)|1234567890|private@|v1:`).MatchString(s) {
		t.Errorf("the log says\n%s", s)
	}
}

// The refusals travel as codes in an address. The page knows exactly those.
func TestPeeringDBRefusalsHaveTexts(t *testing.T) {
	codes := []string{"no_member", "disabled", "connected"}
	readSource(t, ".").calls("pdbRefusal", func(_ *ast.FuncDecl, args []ast.Expr) {
		if code, ok := literal(args[0]); ok {
			codes = append(codes, code)
		}
	})
	slices.Sort(codes)
	codes = slices.Compact(codes)
	if len(codes) < 18 {
		t.Fatalf("found only %v", codes)
	}
	for _, language := range []string{"en", "zh"} {
		all := texts(t, "people", language)
		for _, c := range codes {
			if all["people.pdb.outcome."+c] == "" {
				t.Errorf("%s: no text for %s", language, c)
			}
		}
	}
	page, err := os.ReadFile("../../web/src/pages/people/pdb.tsx")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(page), "outcomes = [")
	list, _, _ = strings.Cut(list, "]")
	known := []string{}
	for _, m := range regexp.MustCompile(`'(\w+)'`).FindAllStringSubmatch(list, -1) {
		known = append(known, m[1])
	}
	slices.Sort(known)
	if !slices.Equal(known, codes) {
		t.Errorf("the page knows %v\nthe server sends %v", known, codes)
	}
}

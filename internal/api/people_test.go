package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/totp"
)

const peoplePassword = "test password one"

// peopleHarness adds people to the shared harness: "mgr3" manages member 3,
// "both" belongs to members 2 and 3, "staff" is an operator who can also see
// member 2. The clock moves only when a test moves it.
type peopleHarness struct {
	*harness
	mail  *mail.Recorder
	mu    sync.Mutex
	clock time.Time
}

func newPeople(t *testing.T) *peopleHarness {
	t.Helper()
	t.Parallel()
	h := &peopleHarness{harness: newHarness(t), mail: &mail.Recorder{}, clock: time.Now().UTC().Truncate(time.Second)}
	h.API.Mail, h.API.BaseURL = h.mail, "https://ix.example.net"
	h.ID.Now = func() time.Time { h.mu.Lock(); defer h.mu.Unlock(); return h.clock }
	if _, err := h.DB.Exec(`INSERT INTO users (id,username,name,email,password_hash) SELECT 4,'mgr3','Third Manager','m3@example.net',password_hash FROM users WHERE id=1; INSERT INTO users (id,username,email,password_hash) SELECT 5,'both','both@example.net',password_hash FROM users WHERE id=1;
		INSERT INTO users (id,username,email,password_hash,default_member_id) SELECT 6,'staff','staff@example.net',password_hash,1 FROM users WHERE id=1;
		INSERT INTO memberships (id,user_id,member_id,role) VALUES (10,4,3,'manager'),(11,5,2,'viewer'),(12,5,3,'viewer'),(13,6,1,'operator'),(14,6,2,'viewer')`); err != nil {
		t.Fatal(err)
	}
	// Mounted here, not through Mount, so these tests stand on their own.
	r := chi.NewRouter()
	r.Use(h.ID.Load)
	h.peopleRoutes(r.With(identity.Require(identity.Operator)), r.With(identity.Require(identity.Manager)), r.With(identity.Require(identity.Viewer)), r)
	h.h = r
	h.signIn("mgr3", "mgr3")
	h.signIn("both", "both")
	return h
}

func (h *peopleHarness) signIn(as, username string) {
	h.t.Helper()
	tok, _, err := h.ID.Login(context.Background(), identity.Attempt{Username: username, Password: peoplePassword, IP: "192.0.2.1", UserAgent: "test"})
	if err != nil {
		h.t.Fatalf("sign in %s: %v", username, err)
	}
	h.cookie[as] = tok
}

func (h *peopleHarness) wait(d time.Duration) { h.mu.Lock(); h.clock = h.clock.Add(d); h.mu.Unlock() }

// want calls and fails unless the status and error code match. A code may be
// followed by "field=code" pairs.
func (h *peopleHarness) want(status int, code, user, method, path string, body, out any) {
	h.t.Helper()
	var raw json.RawMessage
	var got int
	if status == 204 || status == 202 {
		got = h.call(user, method, path, body, nil)
	} else {
		got = h.call(user, method, path, body, &raw)
	}
	var f failure
	_ = json.Unmarshal(raw, &f)
	parts := strings.Fields(code)
	ok := got == status
	for i, p := range parts {
		if name, c, pair := strings.Cut(p, "="); pair {
			ok = ok && f.Error.Fields[name] == c
		} else if i == 0 {
			ok = ok && f.Error.Code == p
		}
	}
	if !ok {
		h.t.Fatalf("%s %s as %q: got %d %s, want %d %q", method, path, user, got, raw, status, code)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatal(err)
		}
	}
}

// letter waits for a message whose subject and address match and returns it.
func (h *peopleHarness) letter(to, subject string) mail.Message {
	h.t.Helper()
	for range 200 {
		sent := h.mail.Sent()
		for i := len(sent) - 1; i >= 0; i-- {
			if sent[i].To[0] == to && strings.Contains(sent[i].Subject, subject) {
				return sent[i]
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("no message %q to %s; got %+v", subject, to, h.mail.Sent())
	return mail.Message{}
}

// drain waits until everything that is due has left the outbox.
func (h *harness) drain() {
	h.t.Helper()
	for range 1000 {
		_, _ = h.post().Run(context.Background())
		var n int
		if err := h.DB.QueryRow(`SELECT count(*) FROM outbox_recipients WHERE status = 'sending' OR status = 'waiting' AND next_attempt_at <= ?`, peopleStamp(h.peopleNow())).Scan(&n); err != nil {
			h.t.Fatal(err)
		}
		if n == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatal("the outbox does not run empty")
}

// refusal is what a mail server says about an address it will never accept.
var refusal = &mail.Refusal{Permanent: true, Err: errors.New("550 no such user")}

func token(t *testing.T, text string) string {
	t.Helper()
	m := regexp.MustCompile(`https://ix\.example\.net/[a-z/]+#([A-Za-z0-9_-]{43})`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no link in %q", text)
	}
	return m[1]
}

func (h *peopleHarness) scalar(query string, args ...any) string {
	h.t.Helper()
	var v string
	if err := h.DB.QueryRow(`SELECT coalesce((`+query+`),'')`, args...).Scan(&v); err != nil {
		h.t.Fatal(err)
	}
	return v
}

type object = map[string]any

func TestPeoplePermissions(t *testing.T) {
	h := newPeople(t)
	for role, routes := range map[string][]string{
		"op":  {"GET /users/member-options", "POST /users", "PUT /users/3", "DELETE /users/3/second-factor", "GET /users/3/logins", "POST /users/3/memberships", "POST /users/3/act-as", "GET /mail-settings", "PUT /mail-settings", "POST /mail-settings/test"},
		"mgr": {"GET /users", "GET /users/3", "DELETE /users/3", "POST /users/3/unlock", "POST /users/3/access-mail", "PUT /memberships/3", "DELETE /memberships/3", "GET /invitations", "POST /invitations", "POST /invitations/1/resend", "DELETE /invitations/1"},
		"view": {"DELETE /session/acting", "GET /account", "PUT /account", "PUT /account/username", "PUT /account/password", "POST /account/email", "DELETE /account/email", "GET /account/sessions", "DELETE /account/sessions", "DELETE /account/sessions/x",
			"GET /account/logins", "GET /account/keys", "POST /account/keys", "PUT /account/keys/1", "DELETE /account/keys/1", "POST /account/second-factor", "PUT /account/second-factor", "POST /account/second-factor/remove", "POST /account/second-factor/recovery-codes"},
	} {
		for _, route := range routes {
			method, path, _ := strings.Cut(route, " ")
			h.want(401, "signed_out", "", method, path, nil, nil)
			for _, lower := range map[string][]string{"op": {"mgr", "view"}, "mgr": {"view"}}[role] {
				h.want(403, "forbidden", lower, method, path, nil, nil)
			}
		}
	}
	for _, path := range []string{"/password/forgot", "/password/reset", "/password/reset/check", "/invitations/lookup", "/invitations/accept", "/account/email/confirm"} {
		h.want(400, "bad_json", "", "POST", path, nil, nil)
	}
	// Half-way through sign-in only the second step is open.
	h.enrol(3)
	h.signIn("half", "view")
	h.want(401, "second_factor_required", "half", "GET", "/account", nil, nil)
	h.want(401, "second_factor_required", "half", "POST", "/invitations/accept", object{"token": "x"}, nil)
}

// enrol turns two-step sign-in on behind the user's back.
func (h *peopleHarness) enrol(user int64) {
	h.t.Helper()
	secret, err := identity.NewSecret()
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.DB.Exec(`INSERT INTO totp (user_id, secret_enc, enabled) VALUES (?,?,1)`, user, h.Box.Seal(peopleSealTOTP(user), secret)); err != nil {
		h.t.Fatal(err)
	}
}

func TestPeopleVisibility(t *testing.T) {
	h := newPeople(t)
	names := func(user, query string) string {
		var p Page[User]
		h.want(200, "", user, "GET", "/users?sort=username&"+query, nil, &p)
		var out []string
		for _, u := range p.Items {
			out = append(out, u.Username)
		}
		if len(out) != p.Total {
			t.Errorf("total %d for %v", p.Total, out)
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ user, query, want string }{
		{"op", "", "both mgr mgr3 op staff view"}, {"mgr", "", "both mgr staff view"}, {"mgr3", "", "both mgr3"},
		{"op", "q=Other", "both mgr3"}, {"mgr", "q=Other", ""}, // the name of another member finds nothing
		{"op", "member=3", "both mgr3"}, {"mgr", "member=3", ""}, {"op", "role=operator", "op staff"}, {"mgr", "role=operator", ""}, {"mgr", "role=manager", "mgr"},
		{"op", "state=never", "staff"}, {"op", "q=%25", ""}, {"op", "sort=;drop", "both mgr mgr3 op staff view"},
	} {
		if got := names(c.user, c.query); got != c.want {
			t.Errorf("%s ?%s: %q want %q", c.user, c.query, got, c.want)
		}
	}
	var u User
	h.want(200, "", "mgr", "GET", "/users/5", nil, &u)
	if !u.Shared || len(u.Memberships) != 1 || u.Memberships[0].MemberID != 2 {
		t.Errorf("a manager must not learn the other member: %+v", u)
	}
	h.want(200, "", "op", "GET", "/users/5", nil, &u)
	if u.Shared || len(u.Memberships) != 2 {
		t.Errorf("operator view: %+v", u)
	}
	h.want(200, "", "mgr", "GET", "/users/6", nil, &u)
	if !u.Staff || len(u.Memberships) != 1 || u.Memberships[0].Role != identity.Viewer {
		t.Errorf("staff as seen by a manager: %+v", u)
	}
	for _, route := range []string{"GET /users/4", "DELETE /users/4", "POST /users/4/unlock", "POST /users/4/access-mail", "DELETE /memberships/10", "DELETE /memberships/12", "DELETE /memberships/13", "GET /users/1", "GET /users/99", "GET /users/x"} {
		method, path, _ := strings.Cut(route, " ")
		h.want(404, "not_found", "mgr", method, path, nil, nil)
	}
	h.want(404, "not_found", "mgr", "PUT", "/memberships/10", object{"role": "viewer"}, nil)
	for _, route := range []string{"DELETE /users/6", "POST /users/6/unlock", "POST /users/6/access-mail", "DELETE /memberships/14"} {
		method, path, _ := strings.Cut(route, " ")
		h.want(403, "operator_account", "mgr", method, path, nil, nil)
	}
	h.want(403, "operator_account", "mgr", "PUT", "/memberships/14", object{"role": "manager"}, nil)
	var raw json.RawMessage
	h.want(200, "", "op", "GET", "/users", nil, &raw)
	if strings.Contains(string(raw), "argon2") {
		t.Error("the list shows password hashes")
	}
}

func TestPeopleCreateAndUpdate(t *testing.T) {
	h := newPeople(t)
	good := func(more object) object {
		in := object{"username": "New.User", "name": "New User", "email": "New@Example.net", "phone": "+353 1 555 0100", "memberId": 2, "role": "viewer", "language": "zh"}
		for k, v := range more {
			in[k] = v
		}
		return in
	}
	for _, c := range []struct {
		change object
		code   string
	}{
		{object{"username": "a b"}, "invalid username=username"}, {object{"username": "ab"}, "invalid username=username"}, {object{"username": ""}, "invalid username=required"},
		{object{"email": ""}, "invalid email=required"}, {object{"email": "x"}, "invalid email=email"}, {object{"name": "a\nb"}, "invalid name=one_line"}, {object{"name": " "}, "invalid name=required"},
		{object{"role": ""}, "invalid role=required"}, {object{"role": "root"}, "invalid role=invalid"}, {object{"role": "operator"}, "invalid role=operator_internal"},
		{object{"memberId": 0}, "invalid memberId=required"}, {object{"memberId": 99}, "invalid memberId=required"}, {object{"language": "xx"}, "invalid language=invalid"},
		{object{"username": "MGR"}, "invalid username=taken"},
	} {
		h.want(422, c.code, "op", "POST", "/users", good(c.change), nil)
	}
	h.want(409, "email_known", "op", "POST", "/users", good(object{"email": "V@example.net"}), nil)

	var made struct {
		User User
		peopleDelivery
	}
	h.want(200, "", "op", "POST", "/users", good(nil), &made)
	if u := made.User; u.Username != "new.user" || u.Email != "new@example.net" || u.HasPassword || made.Mail != "sent" || made.Link != "" {
		t.Errorf("created: %+v", made)
	}
	m := h.letter("new@example.net", "账号")
	if !strings.Contains(m.Text, "new.user") || !strings.Contains(m.Text, "Example") {
		t.Errorf("access mail: %s", m.Text)
	}
	h.want(200, "", "", "POST", "/password/reset", object{"token": token(t, m.Text), "password": "a fresh long secret"}, nil)
	if _, _, err := h.ID.Login(context.Background(), identity.Attempt{Username: "new.user", Password: "a fresh long secret"}); err != nil {
		t.Errorf("first sign-in: %v", err)
	}

	// Without working mail the operator gets the link to pass on.
	for i, c := range []struct {
		err  error
		mail string
	}{{errors.New("no route to host"), "queued"}, {refusal, "refused"}, {mail.ErrNotConfigured, "off"}} {
		h.mail.Fail(c.err)
		h.want(200, "", "op", "POST", "/users", good(object{"username": fmt.Sprintf("second%d", i), "email": fmt.Sprintf("second%d@example.net", i)}), &made)
		if made.Mail != c.mail || token(t, made.Link) == "" {
			t.Errorf("%v: %+v", c.err, made)
		}
	}
	h.mail.Fail(nil)

	edit := object{"username": "viewer", "name": "V. Iewer", "email": "v2@example.net", "phone": "", "language": "en"}
	var u User
	h.want(200, "", "op", "PUT", "/users/3", edit, &u)
	if u.Username != "viewer" || u.Email != "v2@example.net" {
		t.Errorf("update: %+v", u)
	}
	h.letter("v@example.net", "Your address was changed")
	edit["username"] = "mgr"
	h.want(422, "invalid username=taken", "op", "PUT", "/users/3", edit, nil)
	h.want(404, "not_found", "op", "PUT", "/users/99", edit, nil)

	// An imported name that breaks today's rules survives an unrelated change.
	h.DB.Exec(`UPDATE users SET username = 'Old Name', name = '' WHERE id = 3`)
	h.want(200, "", "op", "PUT", "/users/3", object{"username": "Old Name", "name": "", "email": "v2@example.net", "phone": "123"}, &u)
	if u.Username != "Old Name" || u.Phone != "123" {
		t.Errorf("old name: %+v", u)
	}

	h.want(200, "", "op", "POST", "/users/3/block", nil, &u)
	if !u.Disabled {
		t.Errorf("block: %+v", u)
	}
	h.want(401, "signed_out", "view", "GET", "/account", nil, nil)
	if n := h.scalar(`SELECT count(*) FROM sessions WHERE user_id = 3`); n != "0" {
		t.Errorf("sessions of a disabled user: %s", n)
	}
	h.want(409, "disabled", "op", "POST", "/users/3/access-mail", nil, nil)

	own := object{"username": "op", "name": "op", "email": "op@example.net"}
	own["email"] = "elsewhere@example.net"
	h.want(422, "invalid email=own_account", "op", "PUT", "/users/1", own, nil)
	h.want(409, "own_account", "op", "POST", "/users/1/block", nil, nil)
	h.want(409, "own_account", "op", "DELETE", "/users/1", nil, nil)
	h.want(409, "own_account", "op", "DELETE", "/users/1/second-factor", nil, nil)
}

func TestPeopleMemberships(t *testing.T) {
	h := newPeople(t)
	id := func(user, member int) string {
		return "/memberships/" + h.scalar(`SELECT id FROM memberships WHERE user_id = ? AND member_id = ?`, user, member)
	}
	var u User
	h.want(200, "", "op", "POST", "/users/3/memberships", object{"memberId": 3, "role": "manager"}, &u)
	if len(u.Memberships) != 2 {
		t.Errorf("after linking: %+v", u)
	}
	h.letter("v@example.net", "Other")
	h.want(422, "invalid memberId=taken", "op", "POST", "/users/3/memberships", object{"memberId": 3, "role": "viewer"}, nil)
	h.want(422, "invalid role=operator_internal", "op", "POST", "/users/3/memberships", object{"memberId": 3, "role": "operator"}, nil)
	h.want(422, "invalid memberId=required", "op", "POST", "/users/3/memberships", object{"role": "viewer"}, nil)
	h.want(204, "", "op", "DELETE", id(3, 3), nil, nil)

	// Managers work within their member and below operator.
	h.want(403, "forbidden", "mgr", "PUT", id(3, 2), object{"role": "operator"}, nil)
	h.want(422, "invalid role=required", "mgr", "PUT", id(3, 2), object{"role": ""}, nil)
	h.want(409, "last_manager", "mgr", "PUT", id(2, 2), object{"role": "viewer"}, nil)
	h.want(200, "", "mgr", "PUT", id(3, 2), object{"role": "manager"}, &u)
	if u.Memberships[0].Role != identity.Manager {
		t.Errorf("after promotion: %+v", u)
	}
	h.want(200, "", "mgr", "PUT", id(2, 2), object{"role": "viewer"}, nil)
	h.want(403, "forbidden", "mgr", "GET", "/users", nil, nil) // takes effect at once

	// "view" is the manager now.
	h.want(409, "shared_account", "view", "DELETE", "/users/5", nil, nil)
	h.want(409, "last_membership", "view", "DELETE", id(2, 2), nil, nil)
	h.want(204, "", "view", "DELETE", id(5, 2), nil, nil)
	h.want(204, "", "view", "DELETE", "/users/2", nil, nil)
	h.want(409, "own_account", "view", "DELETE", "/users/3", nil, nil)
	if got := h.scalar(`SELECT group_concat(username, ' ') FROM (SELECT username FROM users ORDER BY username)`); got != "both mgr3 op staff view" {
		t.Errorf("accounts left: %s", got)
	}

	// The exchange always keeps an operator.
	h.want(200, "", "op", "PUT", "/memberships/13", object{"role": "viewer"}, nil)
	h.want(409, "last_operator", "op", "PUT", id(1, 1), object{"role": "viewer"}, nil)
	h.want(409, "last_membership", "op", "DELETE", id(1, 1), nil, nil)
	h.want(200, "", "op", "POST", "/users/1/memberships", object{"memberId": 2, "role": "viewer"}, nil)
	h.want(409, "last_operator", "op", "DELETE", id(1, 1), nil, nil)
	if n := h.scalar(`SELECT count(*) FROM memberships WHERE role = 'operator'`); n != "1" {
		t.Errorf("operators left: %s", n)
	}
	if got := h.scalar(`SELECT count(*) FROM audit_log WHERE entity = 'membership' AND member_id IS NOT NULL`); got != "7" {
		t.Errorf("audit entries for memberships: %s", got)
	}
}

func TestPeopleInvitations(t *testing.T) {
	h := newPeople(t)
	type reply struct {
		Invitation Invitation
		peopleDelivery
	}
	for change, code := range map[string]string{`{"email":""}`: "invalid email=required", `{"role":"operator"}`: "invalid role=invalid", `{"role":""}`: "invalid role=invalid", `{"email":"v@example.net"}`: "invalid email=already_member", `{"name":"a\u0000"}`: "invalid name=one_line"} {
		in := object{"email": "x@example.net", "role": "viewer"}
		json.Unmarshal([]byte(change), &in)
		h.want(422, code, "mgr", "POST", "/invitations", in, nil)
	}
	h.want(422, "invalid memberId=required", "op", "POST", "/invitations", object{"email": "x@example.net", "role": "viewer"}, nil)

	// One address has an account, the other has none. The manager cannot tell.
	var known, fresh reply
	h.want(200, "", "mgr", "POST", "/invitations", object{"memberId": 3, "email": "M3@example.net", "role": "viewer"}, &known)
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "fresh@example.net", "role": "manager", "language": "zh"}, &fresh)
	if known.Invitation.MemberID != 2 || known.Invitation.Email != "m3@example.net" || known.Mail != "sent" || known.Link != "" {
		t.Errorf("a manager always invites to their own member: %+v", known)
	}
	known.Invitation.ID, known.Invitation.Email, known.Invitation.Role, known.Invitation.Language = fresh.Invitation.ID, fresh.Invitation.Email, fresh.Invitation.Role, fresh.Invitation.Language
	if known != fresh {
		t.Errorf("answers differ:\n%+v\n%+v", known, fresh)
	}
	h.want(429, "too_soon", "mgr", "POST", "/invitations", object{"email": "fresh@example.net", "role": "viewer"}, nil)
	h.mail.Fail(errors.New("down"))
	var failed reply
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "third@example.net", "role": "viewer"}, &failed)
	if failed.Mail != "queued" || failed.Link != "" {
		t.Errorf("managers must not get the link: %+v", failed)
	}
	h.want(200, "", "op", "POST", "/invitations", object{"memberId": 2, "email": "fourth@example.net", "role": "viewer"}, &failed)
	if failed.Link == "" {
		t.Error("operators should get the link when mail fails")
	}
	h.mail.Fail(nil)

	for user, want := range map[string]int{"op": 4, "mgr": 4, "mgr3": 0} {
		var p Page[Invitation]
		h.want(200, "", user, "GET", "/invitations", nil, &p)
		if p.Total != want || len(p.Items) != want {
			t.Errorf("%s sees %d invitations, want %d", user, p.Total, want)
		}
	}
	one := fmt.Sprintf("/invitations/%d", fresh.Invitation.ID)
	h.want(404, "not_found", "mgr3", "DELETE", one, nil, nil)
	h.want(404, "not_found", "mgr3", "POST", one+"/resend", nil, nil)
	h.want(429, "too_soon", "mgr", "POST", one+"/resend", nil, nil)
	first := token(t, h.letter("fresh@example.net", "邀请").Text)
	h.wait(2 * time.Minute)
	h.want(200, "", "mgr", "POST", one+"/resend", nil, nil)
	second := token(t, h.letter("fresh@example.net", "邀请").Text)
	h.want(410, "invitation_gone", "", "POST", "/invitations/lookup", object{"token": first}, nil)
	var seen struct {
		MemberName, Email string
		HasAccount        bool
	}
	h.want(200, "", "", "POST", "/invitations/lookup", object{"token": second}, &seen)
	if seen.MemberName != "Example" || seen.Email != "fresh@example.net" || seen.HasAccount {
		t.Errorf("lookup: %+v", seen)
	}

	// Accept as someone new.
	in := object{"token": second, "username": "fresh", "name": "Fresh Face", "password": "short"}
	h.want(422, "invalid password=too_short", "", "POST", "/invitations/accept", in, nil)
	in["password"] = "fresh and very long"
	h.want(422, "invalid password=has_name", "", "POST", "/invitations/accept", in, nil)
	in["password"], in["username"] = "correct horse battery", "view"
	h.want(422, "invalid username=taken", "", "POST", "/invitations/accept", in, nil)
	in["username"] = "fresh"
	h.want(200, "", "", "POST", "/invitations/accept", in, nil)
	h.want(410, "invitation_gone", "", "POST", "/invitations/accept", in, nil)
	if _, p, err := h.ID.Login(context.Background(), identity.Attempt{Username: "fresh", Password: "correct horse battery"}); err != nil || p.Role != identity.Manager || p.MemberID != 2 {
		t.Errorf("new account: %+v %v", p, err)
	}

	// Accept with an account that is signed in.
	link := token(t, h.letter("m3@example.net", "Example").Text)
	h.want(200, "", "", "POST", "/invitations/lookup", object{"token": link}, &seen)
	if !seen.HasAccount {
		t.Error("the owner of the mailbox should be told to use the existing account")
	}
	h.want(200, "", "mgr3", "POST", "/invitations/accept", object{"token": link}, nil)
	if got := h.scalar(`SELECT group_concat(member_id || role, ' ') FROM (SELECT * FROM memberships WHERE user_id = 4 ORDER BY member_id)`); got != "2viewer 3manager" {
		t.Errorf("memberships after accepting: %s", got)
	}

	// Withdrawn, expired and suspended.
	h.want(204, "", "mgr", "DELETE", fmt.Sprintf("/invitations/%d", failed.Invitation.ID), nil, nil)
	h.want(410, "invitation_gone", "", "POST", "/invitations/lookup", object{"token": token(t, failed.Link)}, nil)
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "late@example.net", "role": "viewer"}, nil)
	late := token(t, h.letter("late@example.net", "Example").Text)
	h.DB.Exec(`UPDATE members SET status = 'suspended' WHERE id = 2`)
	h.want(410, "invitation_gone", "", "POST", "/invitations/lookup", object{"token": late}, nil)
	h.DB.Exec(`UPDATE members SET status = 'normal' WHERE id = 2`)
	h.wait(15 * 24 * time.Hour)
	h.want(410, "invitation_gone", "", "POST", "/invitations/lookup", object{"token": late}, nil)
}

func TestPeopleParallelAcceptance(t *testing.T) {
	h := newPeople(t)
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "x@example.net", "role": "viewer"}, nil)
	link := token(t, h.letter("x@example.net", "Example").Text)
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Go(func() {
			codes[i] = h.call("", "POST", "/invitations/accept", object{"token": link, "username": fmt.Sprintf("racer%d", i), "name": "R", "password": "correct horse battery"}, nil)
		})
	}
	wg.Wait()
	won := 0
	for _, c := range codes {
		if c == 200 {
			won++
		} else if c != 410 {
			t.Errorf("unexpected status %d", c)
		}
	}
	if n := h.scalar(`SELECT count(*) FROM users WHERE username LIKE 'racer%'`); won != 1 || n != "1" {
		t.Errorf("%d requests won and made %s accounts", won, n)
	}
}

func TestPeoplePasswordReset(t *testing.T) {
	h := newPeople(t)
	h.signIn("second", "view")
	h.DB.Exec(`INSERT INTO users (id,username,email) VALUES (7,'twin','V@example.net'); INSERT INTO users (id,username,email,disabled) VALUES (8,'gone','v@example.net',1)`)
	for _, login := range []string{"nobody", "nobody@example.net", "gone", "view"} {
		h.want(202, "", "", "POST", "/password/forgot", object{"login": login}, nil)
	}
	h.want(422, "invalid login=required", "", "POST", "/password/forgot", object{"login": " "}, nil)
	byName := token(t, h.letter("v@example.net", "Reset your password").Text)
	if n := len(h.mail.Sent()); n != 1 {
		t.Errorf("%d messages; only the account that exists and is active gets one", n)
	}
	// By address: every account that uses it, in one message. "view" just got a link.
	h.want(202, "", "", "POST", "/password/forgot", object{"login": "V@EXAMPLE.net"}, nil)
	deadline := time.Now().Add(3 * time.Second)
	for len(h.mail.Sent()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if last := h.mail.Sent()[1]; !strings.Contains(last.Text, "twin") || strings.Contains(last.Text, "Username: view") || strings.Contains(last.Text, "gone") {
		t.Errorf("message by address: %+v", last)
	}

	var who struct{ Username string }
	h.want(200, "", "", "POST", "/password/reset/check", object{"token": byName}, &who)
	if who.Username != "view" {
		t.Errorf("link belongs to %q", who.Username)
	}
	h.want(410, "link_expired", "", "POST", "/password/reset", object{"token": "x", "password": "correct horse battery"}, nil)
	for password, code := range map[string]string{"": "required", "short": "too_short", "aaaaaaaaaaaaaaaa": "too_simple", "abcdefghijklmnop": "too_simple", "I am the view here": "has_name", strings.Repeat("long ", 41): "too_long"} {
		h.want(422, "invalid password="+code, "", "POST", "/password/reset", object{"token": byName, "password": password}, nil)
	}
	// The reset lifts a block, ends every session and works once.
	h.DB.Exec(`INSERT INTO login_throttle VALUES ('view', 9, ?, ?, NULL)`, peopleStamp(h.clock), peopleStamp(h.clock.Add(time.Hour)))
	h.enrol(3)
	h.want(200, "", "", "POST", "/password/reset", object{"token": byName, "password": "correct horse battery"}, nil)
	h.want(410, "link_expired", "", "POST", "/password/reset", object{"token": byName, "password": "correct horse battery"}, nil)
	h.want(401, "signed_out", "view", "GET", "/account", nil, nil)
	h.want(401, "signed_out", "second", "GET", "/account", nil, nil)
	h.want(200, "", "mgr", "GET", "/account", nil, nil)
	_, p, err := h.ID.Login(context.Background(), identity.Attempt{Username: "view", Password: "correct horse battery"})
	if err != nil || !p.Pending {
		t.Errorf("a reset must not switch two-step sign-in off: %+v %v", p, err)
	}
	h.letter("v@example.net", "new password was set")
	if got := h.scalar(`SELECT actor_id || ':' || changes FROM audit_log WHERE action = 'password_reset'`); got != "3:{}" {
		t.Errorf("audit: %s", got)
	}

	// Links end after twelve hours, and a mailbox gets at most five.
	h.mail.Reset()
	for range 8 {
		h.wait(2 * time.Minute)
		if err := h.peopleSendReset(context.Background(), "mgr"); err != nil {
			t.Fatal(err)
		}
		h.drain()
	}
	if n := len(h.mail.Sent()); n != 5 {
		t.Errorf("%d messages to one mailbox", n)
	}
	last := token(t, h.letter("m@example.net", "Reset").Text)
	h.wait(12 * time.Hour)
	h.want(410, "link_expired", "", "POST", "/password/reset/check", object{"token": last}, nil)
}

func TestPeopleAnonymousLimit(t *testing.T) {
	h := newPeople(t)
	for range 30 {
		h.want(410, "link_expired", "", "POST", "/password/reset/check", object{"token": "x"}, nil)
	}
	h.want(429, "too_many_requests", "", "POST", "/password/reset/check", object{"token": "x"}, nil)
	h.wait(11 * time.Minute)
	h.want(410, "link_expired", "", "POST", "/password/reset/check", object{"token": "x"}, nil)
	l := peopleLimiter{max: 1, window: time.Minute}
	if !l.allow("2001:db8::1", h.clock) || l.allow("2001:db8::2", h.clock) || !l.allow("2001:db8:0:1::1", h.clock) {
		t.Error("addresses of one /64 should share a limit")
	}
}

func TestPeopleAccount(t *testing.T) {
	h := newPeople(t)
	var acc Account
	h.want(200, "", "both", "GET", "/account", nil, &acc)
	if acc.Username != "both" || len(acc.Members) != 2 || !acc.Members[0].Usable {
		t.Errorf("account: %+v", acc)
	}
	h.want(422, "invalid name=required language=invalid", "both", "PUT", "/account", object{"name": "", "language": "de"}, nil)
	h.want(422, "invalid defaultMemberId=invalid", "both", "PUT", "/account", object{"name": "B", "defaultMemberId": 1, "version": acc.Version}, nil)
	h.want(400, "bad_json", "both", "PUT", "/account", object{"name": "B", "role": "operator"}, nil)
	h.want(200, "", "both", "PUT", "/account", object{"name": "Both", "phone": "1", "language": "zh", "defaultMemberId": 3, "version": acc.Version}, &acc)
	if acc.Name != "Both" || *acc.DefaultMemberID != 3 || acc.Language != "zh" {
		t.Errorf("saved: %+v", acc)
	}

	h.want(422, "invalid username=username", "both", "PUT", "/account/username", object{"username": "a b", "password": peoplePassword}, nil)
	h.want(422, "invalid password=required", "both", "PUT", "/account/username", object{"username": "both2"}, nil)
	h.want(422, "invalid password=wrong_password", "both", "PUT", "/account/username", object{"username": "both2", "password": "x"}, nil)
	h.want(422, "invalid username=taken", "both", "PUT", "/account/username", object{"username": "MGR", "password": peoplePassword}, nil)
	h.want(200, "", "both", "PUT", "/account/username", object{"username": "both2", "password": peoplePassword}, nil)

	// The address changes only after a click in the new mailbox.
	h.want(422, "invalid email=same_email", "both", "POST", "/account/email", object{"email": "BOTH@example.net", "password": peoplePassword}, nil)
	h.want(422, "invalid password=wrong_password", "both", "POST", "/account/email", object{"email": "b2@example.net", "password": "x"}, nil)
	h.mail.Fail(mail.ErrNotConfigured)
	h.want(409, "mail_off", "both", "POST", "/account/email", object{"email": "b2@example.net", "password": peoplePassword}, nil)
	h.mail.Fail(refusal)
	h.want(422, "invalid email=refused", "both", "POST", "/account/email", object{"email": "b2@example.net", "password": peoplePassword}, nil)
	h.mail.Fail(nil)
	if n := h.scalar(`SELECT (SELECT count(*) FROM email_changes) + (SELECT count(*) FROM outbox_mails WHERE kind = 'confirm')`); n != "0" {
		t.Error("a refused address leaves something behind")
	}
	h.want(200, "", "both", "POST", "/account/email", object{"email": "b2@example.net", "password": peoplePassword}, &acc)
	if acc.PendingEmail != "b2@example.net" || acc.Email != "both@example.net" {
		t.Errorf("waiting: %+v", acc)
	}
	h.want(429, "too_soon", "both", "POST", "/account/email", object{"email": "b3@example.net", "password": peoplePassword}, nil)
	link := token(t, h.letter("b2@example.net", "确认").Text)
	var open User
	h.want(200, "", "op", "GET", "/users/5", nil, &open)
	h.want(200, "", "", "POST", "/account/email/confirm", object{"token": link}, nil)
	var bad stale // an operator with the form open learns who changed the address
	if c := h.call("op", "PUT", "/users/5", object{"username": "both2", "name": "Both", "email": "both@example.net", "version": open.Version}, &bad); c != 409 || bad.Error.Details.ChangedBy != "Both" {
		t.Errorf("after the click: %d %+v", c, bad.Error)
	}
	h.want(410, "link_expired", "", "POST", "/account/email/confirm", object{"token": link}, nil)
	h.letter("both@example.net", "邮箱已更换")
	h.want(200, "", "both", "GET", "/account", nil, &acc)
	if acc.Email != "b2@example.net" || acc.PendingEmail != "" {
		t.Errorf("confirmed: %+v", acc)
	}
	h.wait(2 * time.Minute)
	h.want(200, "", "both", "POST", "/account/email", object{"email": "b4@example.net", "password": peoplePassword}, nil)
	h.want(200, "", "both", "DELETE", "/account/email", nil, nil)
	h.want(410, "link_expired", "", "POST", "/account/email/confirm", object{"token": token(t, h.letter("b4@example.net", "确认").Text)}, nil)
}

func TestPeoplePasswordChange(t *testing.T) {
	h := newPeople(t)
	h.signIn("other", "view")
	change := func(now, next string) object { return object{"password": now, "newPassword": next} }
	h.want(422, "invalid newPassword=too_short", "view", "PUT", "/account/password", change(peoplePassword, "short"), nil)
	h.want(422, "invalid newPassword=same_password", "view", "PUT", "/account/password", change(peoplePassword, peoplePassword), nil)
	h.want(200, "", "other", "GET", "/account", nil, nil)
	h.want(204, "", "view", "PUT", "/account/password", change(peoplePassword, "correct horse battery"), nil)
	h.want(200, "", "view", "GET", "/account", nil, nil)
	h.want(401, "signed_out", "other", "GET", "/account", nil, nil)
	h.letter("v@example.net", "new password was set")
	// Guessing inside a session is limited like guessing at the door.
	for range 5 {
		h.want(422, "invalid password=wrong_password", "view", "PUT", "/account/password", change("wrong", "another long secret"), nil)
	}
	h.want(429, "throttled", "view", "PUT", "/account/password", change("correct horse battery", "another long secret"), nil)
	if _, _, err := h.ID.Login(context.Background(), identity.Attempt{Username: "view", Password: "correct horse battery"}); err == nil {
		t.Error("the limit must hold for sign-in as well")
	}
}

func TestPeopleSessions(t *testing.T) {
	h := newPeople(t)
	h.signIn("phone", "view")
	h.signIn("tablet", "view")
	var p Page[Session]
	h.want(200, "", "view", "GET", "/account/sessions", nil, &p)
	if p.Total != 3 || !p.Items[0].Current || p.Items[1].Current {
		t.Fatalf("own sessions: %+v", p)
	}
	var theirs Page[Session]
	h.want(200, "", "mgr", "GET", "/account/sessions", nil, &theirs)
	h.want(404, "not_found", "view", "DELETE", "/account/sessions/"+theirs.Items[0].ID, nil, nil)
	h.want(200, "", "mgr", "GET", "/account", nil, nil)
	h.want(200, "", "view", "DELETE", "/account/sessions/"+p.Items[1].ID, nil, nil)
	var out struct{ Ended int }
	h.want(200, "", "view", "DELETE", "/account/sessions", nil, &out)
	if out.Ended != 1 {
		t.Errorf("ended %d, want the one still open elsewhere", out.Ended)
	}
	h.want(200, "", "view", "GET", "/account", nil, nil)
	h.want(401, "signed_out", "phone", "GET", "/account", nil, nil)
	h.want(401, "signed_out", "tablet", "GET", "/account", nil, nil)

	var logins Page[SignIn]
	h.want(200, "", "view", "GET", "/account/logins", nil, &logins)
	if logins.Total != 3 || logins.Items[0].MemberName != "Example" || logins.Items[0].IP != "192.0.2.1" {
		t.Errorf("history: %+v", logins)
	}
	h.want(200, "", "op", "GET", "/users/3/logins?size=2", nil, &logins)
	if logins.Total != 3 || len(logins.Items) != 2 {
		t.Errorf("history for operators: %+v", logins)
	}
	h.want(404, "not_found", "op", "GET", "/users/99/logins", nil, nil)
}

func TestPeopleKeys(t *testing.T) {
	h := newPeople(t)
	day := func(d int) string { return h.clock.AddDate(0, 0, d).Format(time.DateOnly) }
	in := func(more object) object {
		out := object{"description": "router", "memberId": 2, "lastDay": day(30), "networks": []string{"192.0.2.77/24", " 2001:DB8::1 ", ""}}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	for _, c := range []struct {
		change object
		code   string
	}{
		{object{"description": ""}, "description=required"}, {object{"lastDay": ""}, "lastDay=required"}, {object{"lastDay": "soon"}, "lastDay=invalid"}, {object{"lastDay": day(0)}, "lastDay=within_year"}, {object{"lastDay": day(400)}, "lastDay=within_year"},
		{object{"networks": []string{"300.1.1.1"}}, "networks=network"}, {object{"networks": []string{"fe80::1%eth0"}}, "networks=network"}, {object{"networks": make([]string, 21)}, "networks=too_many"}, {object{"memberId": 1}, "memberId=invalid"},
	} {
		h.want(422, "invalid "+c.code, "both", "POST", "/account/keys", in(c.change), nil)
	}
	var made struct {
		Key  string
		Item Key
	}
	h.want(200, "", "both", "POST", "/account/keys", in(nil), &made)
	if fmt.Sprint(made.Item.Networks) != "[192.0.2.0/24 2001:db8::1/128]" || made.Item.LastDay != day(30) || !strings.Contains(made.Key, made.Item.Identifier) {
		t.Errorf("created: %+v", made)
	}
	ctx := context.Background()
	if p, err := h.ID.ResolveKey(ctx, made.Key, "192.0.2.9"); err != nil || p.MemberID != 2 || p.Role != identity.Viewer {
		t.Errorf("the key does not work: %+v %v", p, err)
	}
	if _, err := h.ID.ResolveKey(ctx, made.Key, "198.51.100.1"); err == nil {
		t.Error("the network limit is not applied")
	}
	one := fmt.Sprintf("/account/keys/%d", made.Item.ID)
	h.want(404, "not_found", "op", "PUT", one, object{"description": "mine"}, nil)
	h.want(404, "not_found", "op", "DELETE", one, nil, nil)
	h.want(200, "", "both", "PUT", one, object{"description": "renamed", "networks": []string{}}, nil)
	if _, err := h.ID.ResolveKey(ctx, made.Key, "198.51.100.1"); err != nil {
		t.Errorf("after lifting the limit: %v", err)
	}
	var list json.RawMessage
	h.want(200, "", "both", "GET", "/account/keys", nil, &list)
	secret := strings.Split(made.Key, "_")[2]
	if strings.Contains(string(list), secret[:32]) || !strings.Contains(string(list), "renamed") {
		t.Errorf("list: %s", list)
	}
	if log := h.scalar(`SELECT group_concat(changes) FROM audit_log WHERE entity = 'api_key'`); strings.Contains(log, secret[:32]) || log == "" {
		t.Errorf("audit: %s", log)
	}
	for range 9 {
		h.want(200, "", "both", "POST", "/account/keys", in(nil), nil)
	}
	h.want(409, "too_many_keys", "both", "POST", "/account/keys", in(nil), nil)

	// The key works through its last day, whatever the hour it was made.
	h.mu.Lock()
	h.clock = h.clock.Truncate(24*time.Hour).AddDate(0, 0, 31).Add(-time.Minute)
	h.mu.Unlock()
	if _, err := h.ID.ResolveKey(ctx, made.Key, "192.0.2.9"); err != nil {
		t.Errorf("last minute: %v", err)
	}
	h.wait(2 * time.Minute)
	if _, err := h.ID.ResolveKey(ctx, made.Key, "192.0.2.9"); err == nil {
		t.Error("the key outlived its last day")
	}
	h.signIn("both", "both")
	h.want(204, "", "both", "DELETE", one, nil, nil)
}

func TestPeopleSecondFactor(t *testing.T) {
	h := newPeople(t)
	h.signIn("other", "view")
	now := func(secret string) string {
		c, err := totp.At(secret, h.clock)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	var setup struct{ Secret, URI, Image string }
	h.want(409, "setup_restart", "view", "PUT", "/account/second-factor", object{"code": "123456"}, nil)
	h.want(422, "invalid password=wrong_password", "view", "POST", "/account/second-factor", object{"password": "x"}, nil)
	h.want(200, "", "view", "POST", "/account/second-factor", object{"password": peoplePassword}, &setup)
	if !strings.HasPrefix(setup.Image, "data:image/png;base64,") || setup.URI != "otpauth://totp/Test%20IX:view?algorithm=SHA1&digits=6&issuer=Test%20IX&period=30&secret="+setup.Secret {
		t.Errorf("set-up: %s %.40s", setup.URI, setup.Image)
	}
	if got := h.scalar(`SELECT secret_enc FROM totp WHERE user_id = 3`); strings.Contains(got, setup.Secret) {
		t.Error("the secret is stored in clear")
	}
	h.want(200, "", "other", "GET", "/account", nil, nil) // nothing is asked before a code was seen
	first := setup.Secret
	for range 4 {
		h.want(422, "invalid code=bad_code", "view", "PUT", "/account/second-factor", object{"code": "12345x"}, nil)
	}
	h.want(409, "setup_restart", "view", "PUT", "/account/second-factor", object{"code": "12345x"}, nil)
	h.want(409, "setup_restart", "view", "PUT", "/account/second-factor", object{"code": now(first)}, nil)
	h.want(200, "", "view", "POST", "/account/second-factor", object{"password": peoplePassword}, &setup)
	var on struct{ Codes []string }
	h.want(200, "", "view", "PUT", "/account/second-factor", object{"code": now(setup.Secret)}, &on)
	if len(on.Codes) != 10 || !regexp.MustCompile(`^([a-z2-7]{4}-){3}[a-z2-7]{4}$`).MatchString(on.Codes[0]) {
		t.Errorf("recovery codes: %v", on.Codes)
	}
	h.want(409, "second_factor_on", "view", "POST", "/account/second-factor", object{"password": peoplePassword}, nil)
	h.want(200, "", "view", "GET", "/account", nil, nil)
	h.want(401, "second_factor_required", "other", "GET", "/account", nil, nil)
	h.letter("v@example.net", "is on")

	// Recovery codes at sign-in: each once, forgiving about typing.
	h.want(401, "signed_out", "", "POST", "/session/recovery-code", object{"code": on.Codes[0]}, nil)
	h.want(401, "bad_code", "other", "POST", "/session/recovery-code", object{"code": "aaaa-bbbb-cccc-dddd"}, nil)
	var in struct {
		Principal    identity.Principal
		RecoveryLeft int
	}
	sloppy := " " + strings.ToUpper(strings.ReplaceAll(on.Codes[0], "-", " ")) + " "
	h.want(200, "", "other", "POST", "/session/recovery-code", object{"code": sloppy}, &in)
	if in.Principal.Pending || in.RecoveryLeft != 9 {
		t.Errorf("after recovery: %+v", in)
	}
	h.want(200, "", "other", "GET", "/account", nil, nil)
	h.letter("v@example.net", "recovery code was used")
	h.signIn("third", "view")
	h.want(401, "bad_code", "third", "POST", "/session/recovery-code", object{"code": on.Codes[0]}, nil)
	h.want(200, "", "other", "POST", "/session/recovery-code", object{"code": on.Codes[1]}, nil) // nothing to prove, nothing spent
	if n := h.scalar(`SELECT count(*) FROM recovery_codes WHERE user_id = 3 AND used_at IS NULL`); n != "9" {
		t.Errorf("%s codes left", n)
	}
	// A code of someone else is just a wrong code.
	h.enrol(2)
	h.signIn("mgr", "mgr")
	h.want(401, "bad_code", "mgr", "POST", "/session/recovery-code", object{"code": on.Codes[1]}, nil)

	// Locked by wrong authenticator codes: a recovery code still opens the door.
	h.DB.Exec(`UPDATE totp SET failures = 5 WHERE user_id = 3`)
	h.want(200, "", "third", "POST", "/session/recovery-code", object{"code": on.Codes[1]}, nil)
	if n := h.scalar(`SELECT failures FROM totp WHERE user_id = 3`); n != "0" {
		t.Errorf("failures after recovery: %s", n)
	}

	var again struct{ Codes []string }
	h.want(422, "invalid password=wrong_password", "view", "POST", "/account/second-factor/recovery-codes", object{"password": "x"}, nil)
	h.want(200, "", "view", "POST", "/account/second-factor/recovery-codes", object{"password": peoplePassword}, &again)
	h.want(409, "second_factor_off", "both", "POST", "/account/second-factor/recovery-codes", object{"password": peoplePassword}, nil)
	h.signIn("fourth", "view")
	h.want(401, "bad_code", "fourth", "POST", "/session/recovery-code", object{"code": on.Codes[2]}, nil)

	// Turning it off takes the password and a code.
	h.want(422, "invalid code=required", "view", "POST", "/account/second-factor/remove", object{"password": peoplePassword}, nil)
	h.want(422, "invalid password=wrong_password", "view", "POST", "/account/second-factor/remove", object{"password": "x", "code": again.Codes[0]}, nil)
	h.want(422, "invalid code=bad_code", "view", "POST", "/account/second-factor/remove", object{"password": peoplePassword, "code": now(setup.Secret)}, nil) // used at set-up
	h.wait(time.Minute)
	h.want(200, "", "view", "POST", "/account/second-factor/remove", object{"password": peoplePassword, "code": now(setup.Secret)}, nil)
	if n := h.scalar(`SELECT (SELECT count(*) FROM totp WHERE user_id = 3) + (SELECT count(*) FROM recovery_codes) + (SELECT count(*) FROM sessions WHERE user_id = 3 AND second_factor = 1)`); n != "0" {
		t.Errorf("%s rows left after turning it off", n)
	}
	h.letter("v@example.net", "is off")
	if log := h.scalar(`SELECT group_concat(summary || changes) FROM audit_log`); strings.Contains(log, setup.Secret) || strings.Contains(log, on.Codes[0]) {
		t.Error("the audit log holds a credential")
	}
}

func TestPeopleUnlock(t *testing.T) {
	h := newPeople(t)
	lock := func() {
		h.DB.Exec(`DELETE FROM login_throttle`)
		h.DB.Exec(`DELETE FROM totp`)
		for _, id := range []int64{3, 5} {
			h.enrol(id)
		}
		h.DB.Exec(`UPDATE totp SET failures = 5`)
		h.DB.Exec(`INSERT INTO login_throttle (username, failures, last_failure_at, blocked_until) VALUES ('view', 7, ?, ?)`, peopleStamp(h.clock), peopleStamp(h.clock.Add(3*time.Minute)))
	}
	lock()
	var u User
	h.want(200, "", "mgr", "GET", "/users/3", nil, &u)
	if !u.SecondFactorLocked || u.BlockedUntil == "" {
		t.Errorf("locks are not shown: %+v", u)
	}
	var p Page[User]
	h.want(200, "", "op", "GET", "/users?state=locked", nil, &p)
	if p.Total != 2 {
		t.Errorf("locked accounts: %+v", p)
	}
	h.want(200, "", "mgr", "POST", "/users/3/unlock", nil, &u)
	if u.SecondFactorLocked || u.BlockedUntil == "" {
		t.Errorf("a manager lifts the code lock only: %+v", u)
	}
	h.want(409, "shared_account", "mgr", "POST", "/users/5/unlock", nil, nil)
	lock()
	h.want(200, "", "op", "POST", "/users/3/unlock", nil, &u)
	if u.SecondFactorLocked || u.BlockedUntil != "" {
		t.Errorf("an operator lifts both: %+v", u)
	}
	h.want(200, "", "op", "DELETE", "/users/5/second-factor", nil, &u)
	if u.SecondFactor {
		t.Errorf("still on: %+v", u)
	}
	h.letter("both@example.net", "is off")
	if got := h.scalar(`SELECT group_concat(action || actor_id || '/' || coalesce(member_id,'-'), ' ') FROM audit_log`); got != "unlock2/2 unlock1/- second_factor_removed1/-" {
		t.Errorf("audit: %s", got)
	}
}

func TestPeopleAccessMail(t *testing.T) {
	h := newPeople(t)
	var out peopleDelivery
	h.want(200, "", "mgr", "POST", "/users/3/access-mail", nil, &out)
	if out.Mail != "sent" {
		t.Errorf("delivery: %+v", out)
	}
	h.want(429, "too_soon", "mgr", "POST", "/users/3/access-mail", nil, nil)
	h.mail.Fail(mail.ErrNotConfigured)
	h.want(200, "", "mgr", "POST", "/users/5/access-mail", nil, &out)
	if out.Mail != "off" || out.Link != "" {
		t.Errorf("a manager must never hold a link to someone else's account: %+v", out)
	}
	h.want(200, "", "op", "POST", "/users/4/access-mail", nil, &out)
	if out.Mail != "off" || out.Link == "" {
		t.Errorf("operators pass the link on themselves: %+v", out)
	}
}

func TestPeopleActAs(t *testing.T) {
	h := newPeople(t)
	act := func(member int, reason string) object { return object{"memberId": member, "reason": reason} }
	h.want(422, "invalid reason=required memberId=required", "op", "POST", "/users/3/act-as", object{}, nil)
	h.want(409, "own_account", "op", "POST", "/users/1/act-as", act(1, "x"), nil)
	h.want(409, "cannot_act", "op", "POST", "/users/3/act-as", act(3, "x"), nil)
	h.want(404, "not_found", "op", "POST", "/users/99/act-as", act(3, "x"), nil)
	h.want(409, "not_acting", "op", "DELETE", "/session/acting", nil, nil)
	h.enrol(3) // the operator has proven themselves; the member's codes are not asked for

	h.signIn("op2", "op")
	h.want(204, "", "op", "POST", "/users/3/act-as", act(2, "Ticket 42"), nil)
	p, err := h.ID.Resolve(context.Background(), h.cookie["op"])
	if err != nil || p.UserID != 3 || p.ActorID != 1 || p.Role != identity.Viewer || p.Pending {
		t.Fatalf("acting: %+v %v", p, err)
	}
	if d := h.scalar(`SELECT default_member_id FROM users WHERE id = 3`); d != "" {
		t.Errorf("acting changed the person's own data: %s", d)
	}
	h.want(403, "forbidden", "op", "GET", "/users", nil, nil) // the member's rights, not the operator's
	h.want(200, "", "op2", "GET", "/users", nil, nil)         // other browsers are unaffected
	h.want(200, "", "op", "GET", "/account", nil, nil)
	for _, route := range []string{"PUT /account", "PUT /account/username", "PUT /account/password", "POST /account/email", "DELETE /account/email", "DELETE /account/sessions", "DELETE /account/sessions/x", "POST /account/keys", "PUT /account/keys/1", "DELETE /account/keys/1",
		"POST /account/second-factor", "PUT /account/second-factor", "POST /account/second-factor/remove", "POST /account/second-factor/recovery-codes"} {
		method, path, _ := strings.Cut(route, " ")
		h.want(403, "owner_only", "op", method, path, nil, nil)
	}
	h.want(403, "owner_only", "op", "POST", "/invitations/accept", object{"token": "x"}, nil)
	var mine Page[Session]
	h.want(200, "", "op2", "GET", "/account/sessions", nil, &mine)
	if mine.Total != 2 || mine.Items[1].ActingAs != "view" {
		t.Errorf("the operator's list: %+v", mine)
	}
	h.want(204, "", "op", "DELETE", "/session/acting", nil, nil)
	if p, err = h.ID.Resolve(context.Background(), h.cookie["op"]); err != nil || p.UserID != 1 || p.ActorID != 0 || p.Role != identity.Operator {
		t.Fatalf("back: %+v %v", p, err)
	}
	if got := h.scalar(`SELECT group_concat(action || ' ' || actor_id || ' for ' || on_behalf_of || ' ' || summary, '; ') FROM audit_log`); got != "act_as 1 for 3 view: Ticket 42; act_as_end 1 for 3 view" {
		t.Errorf("audit: %s", got)
	}

	// Acting on top of acting, through another operator's account.
	h.want(204, "", "op", "POST", "/users/6/act-as", act(1, "x"), nil)
	h.want(409, "already_acting", "op", "POST", "/users/3/act-as", act(2, "x"), nil)
	h.want(409, "own_account", "op", "DELETE", "/users/1", nil, nil)
	h.want(422, "invalid email=own_account", "op", "PUT", "/users/1", object{"username": "op", "name": "op", "email": "evil@example.net"}, nil)
	// What they do meanwhile names both people.
	h.want(200, "", "op", "PUT", "/memberships/12", object{"role": "manager"}, nil)
	if got := h.scalar(`SELECT actor_id || ' for ' || on_behalf_of FROM audit_log ORDER BY id DESC LIMIT 1`); got != "1 for 6" {
		t.Errorf("audit while acting: %s", got)
	}
	// Losing the operator role ends it at once.
	h.signIn("staff", "staff")
	h.want(200, "", "staff", "PUT", "/memberships/"+h.scalar(`SELECT id FROM memberships WHERE user_id = 1`), object{"role": "viewer"}, nil)
	h.want(401, "signed_out", "op", "GET", "/account", nil, nil)
}

func TestPeopleActingSessionKeepsItsLifetime(t *testing.T) {
	h := newPeople(t)
	tok, _, err := h.ID.Login(context.Background(), identity.Attempt{Username: "op", Password: peoplePassword, Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	h.cookie["op"] = tok
	h.want(204, "", "op", "POST", "/users/3/act-as", object{"memberId": 2, "reason": "x"}, nil)
	h.want(204, "", "op", "DELETE", "/session/acting", nil, nil)
	h.wait(5 * 24 * time.Hour)
	h.want(200, "", "op", "GET", "/account", nil, nil)
	h.want(204, "", "op", "POST", "/users/3/act-as", object{"memberId": 2, "reason": "x"}, nil)
	h.wait(2 * time.Hour)
	h.want(401, "signed_out", "op", "GET", "/account", nil, nil) // acting ends after an idle hour
}

func TestPeopleMailSettings(t *testing.T) {
	h := newPeople(t)
	var got struct {
		Configured bool
		Settings   MailSettings
	}
	h.want(200, "", "op", "GET", "/mail-settings", nil, &got)
	if got.Configured || got.Settings.Port != 587 || got.Settings.FromName != "Test IX" {
		t.Errorf("defaults: %+v", got)
	}
	in := object{"host": "SMTP.example.net", "port": 587, "security": "starttls", "username": "relay", "password": "s3cret", "fromName": "Test IX", "fromAddress": "ix@example.net"}
	with := func(k string, v any) object {
		out := object{}
		for a, b := range in {
			out[a] = b
		}
		if out[k] = v; v == nil {
			delete(out, k)
		}
		return out
	}
	h.want(422, "invalid security=loopback_only", "op", "PUT", "/mail-settings", with("security", "none"), nil)
	h.want(422, "invalid fromName=invalid", "op", "PUT", "/mail-settings", with("fromName", "a\r\nBcc: b@example.org"), nil)
	h.want(200, "", "op", "PUT", "/mail-settings", in, &got)
	if !got.Settings.HasPassword || got.Settings.Host != "smtp.example.net" {
		t.Errorf("saved: %+v", got)
	}
	h.want(200, "", "op", "PUT", "/mail-settings", with("password", nil), nil)
	stored, err := mail.Load(context.Background(), h.DB, h.Box)
	if err != nil || stored.Password != "s3cret" {
		t.Errorf("the password was lost: %v", err)
	}
	moved := with("password", nil)
	moved["host"] = "evil.example.org"
	h.want(422, "invalid password=enter_again", "op", "PUT", "/mail-settings", moved, nil)
	if all := h.scalar(`SELECT value FROM settings`) + h.scalar(`SELECT group_concat(changes) FROM audit_log`); strings.Contains(all, "s3cret") {
		t.Errorf("the password shows: %s", all)
	}
	h.want(422, "invalid to=email", "op", "POST", "/mail-settings/test", object{"to": "x"}, nil)
	h.want(204, "", "op", "POST", "/mail-settings/test", object{"to": "someone@example.net"}, nil)
	h.letter("someone@example.net", "Test message from Test IX")
	h.mail.Fail(errors.New("mail server smtp.example.net: 535 refused"))
	var why struct{ Error struct{ Details string } }
	h.want(502, "mail_failed", "op", "POST", "/mail-settings/test", object{"to": "someone@example.net"}, &why)
	if !strings.Contains(why.Error.Details, "535") {
		t.Errorf("operators need the reason: %+v", why)
	}
}

func TestPeopleMaintenance(t *testing.T) {
	h := newPeople(t)
	ctx := context.Background()
	run := func() {
		t.Helper()
		if err := h.PeopleMaintenance(ctx); err != nil {
			t.Fatal(err)
		}
		h.drain()
	}
	count := func(to, subject string) (n int) {
		for _, m := range h.mail.Sent() {
			if m.To[0] == to && strings.Contains(m.Subject, subject) {
				n++
			}
		}
		return n
	}
	wrong := func(user string, times int) {
		for range times {
			_, _, _ = h.ID.Login(ctx, identity.Attempt{Username: user, Password: "x"})
			h.wait(time.Second)
		}
	}
	wrong("VIEW", 5)
	wrong("nobody", 5)
	run()
	run()
	if n := count("v@example.net", "Sign-in paused"); n != 1 || len(h.mail.Sent()) != 1 {
		t.Errorf("one message per block, got %d of %d", n, len(h.mail.Sent()))
	}
	h.wait(2 * time.Minute)
	h.signIn("view", "view")
	run()
	wrong("view", 5)
	run()
	if n := count("v@example.net", "Sign-in paused"); n != 2 {
		t.Errorf("a new block deserves a new message, got %d", n)
	}

	h.enrol(3)
	h.enrol(5)
	h.DB.Exec(`UPDATE totp SET failures = 5`)
	h.DB.Exec(`UPDATE users SET name = 'Mia Nager' WHERE id = 2`)
	run()
	run()
	if m := h.letter("v@example.net", "needs unlocking"); !strings.Contains(m.Text, "Mia Nager") || count("v@example.net", "needs unlocking") != 1 {
		t.Errorf("who can help: %s", m.Text)
	}
	if m := h.letter("both@example.net", "needs unlocking"); strings.Contains(m.Text, "Mia") {
		t.Errorf("managers cannot unlock shared accounts: %s", m.Text)
	}

	day := func(d int) string { return h.clock.AddDate(0, 0, d).Format(time.DateOnly) }
	h.DB.Exec(`DELETE FROM totp`)
	for i, d := range []int{10, 12, 40} {
		h.want(200, "", "mgr", "POST", "/account/keys", object{"description": fmt.Sprintf("key %d", i), "lastDay": day(d)}, nil)
	}
	// Without a mail server the reminder is late, not lost.
	h.mail.Fail(mail.ErrNotConfigured)
	run()
	if n := h.scalar(`SELECT count(*) FROM api_keys WHERE reminded_at IS NOT NULL`); n != "0" {
		t.Error("counted as announced without a message")
	}
	h.mail.Fail(nil)
	run()
	run()
	if m := h.letter("m@example.net", "API keys"); !strings.Contains(m.Text, "key 0") || !strings.Contains(m.Text, "key 1 (Example), last day "+day(12)) || strings.Contains(m.Text, "key 2") || count("m@example.net", "API keys") != 1 {
		t.Errorf("reminder: %s", m.Text)
	}

	h.DB.Exec(`INSERT INTO password_resets (digest, user_id, expires_at) VALUES ('d', 2, '2020-01-01T00:00:00Z')`)
	h.wait(200 * 24 * time.Hour)
	run()
	if n := h.scalar(`SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM password_resets) + (SELECT count(*) FROM api_keys) + (SELECT count(*) FROM login_throttle)`); n != "0" {
		t.Errorf("%s rows outlived their time", n)
	}
}

func TestPeopleTextsAreComplete(t *testing.T) {
	h := newPeople(t)
	data := object{"Member": "Example", "Username": "u", "HasPassword": true, "Link": "https://ix.example.net/x#y", "Days": 3, "Hours": 12, "Inviter": "I", "By": "B", "When": "now", "IP": "192.0.2.1", "Left": 1, "Helpers": "H",
		"Accounts": []object{{"Username": "u", "Link": "l"}}, "Keys": []object{{"Description": "d", "Member": "m", "LastDay": "2026-01-01"}},
		"Who": "W", "Action": "create", "Title": "T", "Body": "B", "Internal": true, "Choice": true, "Changes": []postChange{{"City", "a", "b"}}, "Added": true, "VLAN": "V", "MAC": "3c:49:37:00:00:01", "One": "", "Several": true, "Started": []object{{"Name": "n", "Since": "s", "Detail": "d"}}, "Over": []object{{"Name": "n", "Since": "s"}}}
	all := maps.Clone(peopleTexts)
	maps.Copy(all, postTexts)
	for kind, texts := range all {
		if len(texts) != 2 {
			t.Errorf("%s needs both languages", kind)
		}
		for lang := range texts {
			m, err := h.peopleCompose(context.Background(), h.DB, peopleLetter{To: "a@example.net", Language: lang, Kind: kind, Data: data})
			if err != nil || m.Validate() != nil || !strings.HasSuffix(m.Text, "https://ix.example.net\n") || strings.Contains(m.Text, "<no value>") {
				t.Errorf("%s in %s: %v %+v", kind, lang, err, m)
			}
		}
	}
	h.DB.Exec(`UPDATE members SET display_name = ? WHERE id = 1`, "IX\r\nBcc: evil@example.org")
	if err := h.peopleSend(context.Background(), peopleLetter{To: "a@example.net", Kind: "test"}); err != nil {
		t.Error(err)
	} else if m := h.mail.Sent()[0]; m.Subject != "Test message from IX Bcc: evil@example.org" || len(m.To) != 1 {
		t.Errorf("the name broke out of its line: %+v", m)
	}
	h.mail.Reset()
	data["Member"] = "X\r\nBcc: evil@example.org"
	if err := h.peopleSend(context.Background(), peopleLetter{To: "a@example.net", Kind: "added", Data: data}); err == nil {
		t.Errorf("sent with a broken subject: %+v", h.mail.Sent())
	}
}

func TestPeopleKeyAddresses(t *testing.T) {
	c := check{}
	if got := c.peopleNetworks([]string{"::ffff:192.0.2.1", "10.1.2.3/8"}); len(c) != 0 || got[0] != "192.0.2.1/32" || got[1] != "10.0.0.0/8" {
		t.Errorf("%v %v", got, c)
	}
	if c.peopleNetworks([]string{"::ffff:192.0.2.0/120"}); c["networks"] == "" {
		t.Error("a mapped prefix would never match and must be refused")
	}
}

// Mail sent while the clock of the server ran ahead does not hold back the next
// message until that day comes.
func TestPeopleClockThatRanAhead(t *testing.T) {
	h := newPeople(t)
	invite := object{"email": "x@example.net", "role": "viewer"}
	change := func(to string) object { return object{"email": to + "@example.net", "password": peoplePassword} }
	var sent struct{ Invitation Invitation }
	h.want(200, "", "mgr", "POST", "/invitations", invite, &sent)
	h.want(200, "", "mgr", "POST", "/users/3/access-mail", nil, nil)
	h.want(200, "", "both", "POST", "/account/email", change("b2"), nil)
	again := fmt.Sprintf("/invitations/%d/resend", sent.Invitation.ID)
	ahead := func() {
		if _, err := h.DB.Exec(`UPDATE invitations SET sent_at = '2098-01-01T00:00:00Z', expires_at = '2099-01-01T00:00:00Z';
			UPDATE password_resets SET created_at = '2098-01-01T00:00:00Z', expires_at = '2099-01-01T00:00:00Z'; UPDATE email_changes SET created_at = '2098-01-01T00:00:00Z', expires_at = '2099-01-01T00:00:00Z'`); err != nil {
			t.Fatal(err)
		}
	}
	ahead()
	h.want(200, "", "mgr", "POST", again, nil, nil)
	h.want(429, "too_soon", "mgr", "POST", again, nil, nil)
	h.want(200, "", "mgr", "POST", "/users/3/access-mail", nil, nil)
	h.want(429, "too_soon", "mgr", "POST", "/users/3/access-mail", nil, nil)
	h.want(200, "", "both", "POST", "/account/email", change("b3"), nil)
	h.want(429, "too_soon", "both", "POST", "/account/email", change("b4"), nil)
	ahead()
	h.want(200, "", "mgr", "POST", "/invitations", invite, nil)
	h.want(429, "too_soon", "mgr", "POST", "/invitations", invite, nil)
}

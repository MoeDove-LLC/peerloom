package api

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"peerloom/internal/identity"
	"peerloom/internal/mail"
)

// What the letters and answers about accounts say to whom.

// A link for a new password is no account that has just been set up, and the
// letter tells who sent it: a colleague by name, the exchange without one.
func TestPeoplePasswordLinkLetter(t *testing.T) {
	h := newPeople(t)
	h.DB.Exec(`UPDATE users SET name = 'Mary Manager' WHERE id = 2; UPDATE users SET name = 'Olga Operator' WHERE id = 1; UPDATE users SET prefs = '{"language":"zh"}' WHERE id = 5; UPDATE users SET password_hash = '' WHERE id = 4; UPDATE memberships SET last_login_at = NULL WHERE user_id = 4`)
	h.want(200, "", "mgr", "POST", "/users/3/access-mail", nil, nil)
	if m := h.letter("v@example.net", "new password"); !strings.Contains(m.Text, "Mary Manager sent you a link") || !strings.Contains(m.Text, "view") || strings.Contains(m.Text, "set up") || token(t, m.Text) == "" {
		t.Errorf("from a manager: %+v", m)
	}
	h.want(200, "", "op", "POST", "/users/5/access-mail", nil, nil)
	if m := h.letter("both@example.net", "新密码"); !strings.Contains(m.Text, "交换中心给你发送了") || strings.Contains(m.Text, "Olga") {
		t.Errorf("from an operator: %+v", m)
	}
	h.want(200, "", "op", "POST", "/users/4/access-mail", nil, nil)
	if m := h.letter("m3@example.net", "Your account"); !strings.Contains(m.Text, "has been set up") {
		t.Errorf("to somebody who was never here: %+v", m)
	}
}

// Whoever came through PeeringDB knows the account and has no password.
func TestPeopleLettersWithoutPassword(t *testing.T) {
	h := newPDB(t)
	v := h.visitor()
	v.signIn(ada(7, "64500"))
	id := v.me().UserID
	read := func(want ...string) {
		t.Helper()
		m := h.letter("ada7@pdb.example", want[0])
		for _, s := range want[1:] {
			if !strings.Contains(m.Text, s) {
				t.Errorf("%q is missing: %+v", s, m)
			}
		}
		for _, s := range []string{"set up for you", "new password", "current one", "its password", "开通", "新密码", "现有密码", "更换密码", "验证密码", "重新设置"} {
			if strings.Contains(m.Subject+m.Text, s) {
				t.Errorf("says %q to somebody without a password: %+v", s, m)
			}
		}
	}
	link := fmt.Sprintf("/users/%d/access-mail", id)
	h.want(200, "", "op", "POST", link, nil, nil)
	read("设置 Test IX 的密码", "设置密码。\n", "如果不需要设置密码")
	var seen struct{ First bool }
	if h.want(200, "", "", "POST", "/password/reset/check", object{"token": token(t, h.letter("ada7@pdb.example", "密码").Text)}, &seen); seen.First {
		t.Error("the page takes the account for one that nobody has used")
	}
	h.want(200, "", v.as("ada"), "POST", "/account/email", object{"email": "a@example.org"}, nil)
	read("有人要更换账号邮箱", "ada.example，申请改用另一个邮箱", "请立即设置密码")
	h.exec(`UPDATE users SET prefs = '{"language":"en"}' WHERE id = ?`, id)
	h.wait(2 * time.Minute)
	h.want(200, "", "ada", "POST", "/account/email", object{"email": "b@example.org"}, nil)
	read("Another address", "is signed in to your account ada.example at Test IX asked to use", "choose a password now")
	// The same after somebody has disconnected the account.
	h.want(200, "", "op", "DELETE", fmt.Sprintf("/users/%d/peeringdb", id), nil, nil)
	h.want(200, "", "op", "POST", link, nil, nil)
	read("Choose a password at Test IX", "a link for choosing a password for your account ada.example at Test IX.\n", "If you do not need a password")
}

// Members deal with the exchange and not with one of its people.
func TestPeopleInvitationNamesNoStaff(t *testing.T) {
	h := newPeople(t)
	h.DB.Exec(`UPDATE users SET name = 'Mary Manager' WHERE id = 2; UPDATE users SET name = 'Olga Operator' WHERE id = 1`)
	inviter := func(user string) string {
		var p Page[Invitation]
		h.want(200, "", user, "GET", "/invitations", nil, &p)
		return p.Items[0].InvitedBy
	}
	offered := func() (string, string) {
		m := h.letter("x@example.net", "Invitation")
		var seen struct{ InvitedBy string }
		h.want(200, "", "", "POST", "/invitations/lookup", object{"token": token(t, m.Text)}, &seen)
		return m.Text, seen.InvitedBy
	}
	i := h.issued("mgr", 2, "x@example.net")
	if text, by := offered(); !strings.Contains(text, "Mary Manager invites you to join Example at Test IX") || by != "Mary Manager" || inviter("mgr") != "Mary Manager" {
		t.Errorf("from a manager: %q to %q in %s", by, inviter("mgr"), text)
	}
	h.wait(2 * time.Minute)
	h.want(200, "", "op", "POST", fmt.Sprintf("/invitations/%d/resend", i.ID), nil, nil)
	if text, by := offered(); !strings.Contains(text, "Test IX invites you to join Example.") || strings.Contains(text, "Olga") || by != "" || inviter("mgr") != "" || inviter("op") != "Olga Operator" {
		t.Errorf("sent again by an operator: %q, manager reads %q, operator %q, letter %s", by, inviter("mgr"), inviter("op"), text)
	}
}

// That stays so when the operator has left, or has another role by now.
func TestPeopleInvitationOfFormerStaff(t *testing.T) {
	h := newPeople(t)
	h.signIn("staff", "staff")
	h.want(200, "", "staff", "POST", "/invitations", object{"memberId": 2, "email": "a@example.net", "role": "viewer"}, nil)
	seen := func(want string) {
		t.Helper()
		var p Page[Invitation]
		if h.want(200, "", "mgr", "GET", "/invitations", nil, &p); len(p.Items) != 1 || p.Items[0].InvitedBy != want {
			t.Errorf("the manager reads %+v, want %q", p.Items, want)
		}
	}
	seen("")
	h.want(200, "", "op", "PUT", "/memberships/13", object{"role": "viewer"}, nil)
	seen("")
	h.want(204, "", "op", "DELETE", "/users/6", nil, nil)
	seen("")
	var p Page[Invitation]
	if h.want(200, "", "op", "GET", "/invitations", nil, &p); p.Items[0].InvitedBy != "staff" {
		t.Errorf("the operator reads %+v", p.Items)
	}
}

// Without a mail server nothing was sent: the manager learns whom to ask, and
// the operator who is asked does not have to wait a minute.
func TestPeopleInviteWithoutMail(t *testing.T) {
	h := newPeople(t)
	h.DB.Exec(`INSERT INTO settings (key,value) VALUES ('exchange','{"supportEmail":"noc@ix.example"}')`)
	h.mail.Fail(mail.ErrNotConfigured)
	var out peopleInvitationReply
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "x@example.net", "role": "viewer"}, &out)
	if out.Mail != "off" || out.Link != "" || out.Contact == nil || out.Contact.SupportEmail != "noc@ix.example" {
		t.Errorf("manager: %+v", out)
	}
	var again peopleInvitationReply
	h.want(200, "", "op", "POST", fmt.Sprintf("/invitations/%d/resend", out.Invitation.ID), nil, &again)
	if again.Link == "" || again.Days != 14 || again.Contact != nil {
		t.Errorf("operator: %+v", again)
	}
	var access peopleDelivery
	h.want(200, "", "mgr", "POST", "/users/3/access-mail", nil, &access)
	if access.Mail != "off" || access.Link != "" || access.Contact == nil {
		t.Errorf("manager, password link: %+v", access)
	}
	h.want(200, "", "op", "POST", "/users/3/access-mail", nil, &access)
	if access.Link == "" || access.Days != 3 {
		t.Errorf("operator, password link: %+v", access)
	}
	// Once mail works, a minute lies between two letters as before.
	h.mail.Fail(nil)
	h.want(200, "", "mgr", "POST", fmt.Sprintf("/invitations/%d/resend", out.Invitation.ID), nil, nil)
	h.want(429, "too_soon", "mgr", "POST", fmt.Sprintf("/invitations/%d/resend", out.Invitation.ID), nil, nil)
	h.want(200, "", "mgr", "POST", "/users/3/access-mail", nil, nil)
	h.want(429, "too_soon", "mgr", "POST", "/users/3/access-mail", nil, nil)
}

// An address that the mail server refuses is wrong; the settings are fine.
func TestPeopleRefusedAddress(t *testing.T) {
	h := newPeople(t)
	h.mail.Fail(refusal)
	var out peopleInvitationReply
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "typo@example.net", "role": "viewer"}, &out)
	if out.Mail != "refused" {
		t.Errorf("refused: %+v", out)
	}
	var p Page[Invitation]
	h.want(200, "", "mgr", "GET", "/invitations", nil, &p)
	if len(p.Items) != 1 || !p.Items[0].Undelivered {
		t.Errorf("the open invitation does not say that nobody got it: %+v", p.Items)
	}
	h.want(422, "invalid email=refused", "both", "POST", "/account/email", object{"email": "typo@example.net", "password": peoplePassword}, nil)
	if n := h.scalar(`SELECT count(*) FROM email_changes`); n != "0" {
		t.Error("a change waits for a link that nobody will get")
	}
	h.mail.Fail(errors.New("down"))
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "fine@example.net", "role": "viewer"}, &out)
	h.want(200, "", "mgr", "GET", "/invitations", nil, &p)
	if out.Mail != "queued" || p.Items[0].Email != "fine@example.net" || p.Items[0].Undelivered {
		t.Errorf("still under way: %+v %+v", out, p.Items[0])
	}
}

// Letters come in the language of the page somebody accepted the invitation on.
func TestPeopleInvitationLanguage(t *testing.T) {
	h := newPeople(t)
	language := func(username string) string {
		return h.scalar(`SELECT json_extract(prefs, '$.language') FROM users WHERE username = ?`, username)
	}
	for name, c := range map[string]struct{ page, want string }{"chinese": {"zh", "zh"}, "unsaid": {"", "en"}} {
		h.want(200, "", "mgr", "POST", "/invitations", object{"email": name + "@example.net", "role": "viewer", "language": "en"}, nil)
		link := token(t, h.letter(name+"@example.net", "Invitation").Text)
		in := object{"token": link, "username": name, "name": "N", "password": "correct horse battery"}
		if c.page != "" {
			in["language"] = c.page
			h.want(422, "invalid language=invalid", "", "POST", "/invitations/accept", object{"token": link, "username": name, "name": "N", "password": "correct horse battery", "language": "fr"}, nil)
		}
		h.want(200, "", "", "POST", "/invitations/accept", in, nil)
		if got := language(name); got != c.want {
			t.Errorf("%s: language %q", name, got)
		}
	}
}

// The form for a new account must not link whoever signed in in another tab.
func TestPeopleNewAccountWhileSignedIn(t *testing.T) {
	h := newPeople(t)
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "x@example.net", "role": "viewer"}, nil)
	link := token(t, h.letter("x@example.net", "Invitation").Text)
	h.want(409, "member_changed", "mgr3", "POST", "/invitations/accept", object{"token": link, "username": "fresh", "name": "F", "password": "correct horse battery"}, nil)
	if n := h.scalar(`SELECT count(*) FROM memberships WHERE user_id = 4 AND member_id = 2`); n != "0" {
		t.Error("linked the wrong person")
	}
}

// Nor may the button of somebody who was signed in ask for the fields of that form.
func TestPeopleJoinAfterSigningOut(t *testing.T) {
	h := newPeople(t)
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "x@example.net", "role": "viewer"}, nil)
	body := `{"token":"` + token(t, h.letter("x@example.net", "Invitation").Text) + `"}`
	for as, want := range map[string]string{"4/3": `"signed_out"`, "": `"username":"required"`} {
		r := httptest.NewRequest("POST", "/invitations/accept", strings.NewReader(body))
		if as != "" {
			r.Header.Set(identity.TabHeader, as)
		}
		w := httptest.NewRecorder()
		if h.h.ServeHTTP(w, r); !strings.Contains(w.Body.String(), want) {
			t.Errorf("from the page of %q: %d %s", as, w.Code, w.Body)
		}
	}
}

// Without a mail server an address can still be invited again when no other
// invitation fits: it takes the place of its own.
func TestPeopleInviteAgainAtTheLimit(t *testing.T) {
	h := newPeople(t)
	h.mail.Fail(mail.ErrNotConfigured)
	for n := range peopleInviteMax {
		h.want(200, "", "mgr", "POST", "/invitations", object{"email": fmt.Sprintf("p%d@example.net", n), "role": "viewer"}, nil)
	}
	h.want(200, "", "mgr", "POST", "/invitations", object{"email": "p3@example.net", "role": "manager"}, nil)
	h.want(409, "too_many_invitations", "mgr", "POST", "/invitations", object{"email": "more@example.net", "role": "viewer"}, nil)
}

// Somebody whose old password no longer meets the rules gets a letter instead of
// a session, and that one already comes in the language of the page.
func TestPeopleWeakPasswordLanguage(t *testing.T) {
	h := newPeople(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("abc"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	h.DB.Exec(`UPDATE users SET password_hash = ? WHERE id = 3`, string(hash))
	if _, _, err := h.ID.Login(t.Context(), identity.Attempt{Username: "view", Password: "wrong", Language: "zh"}); err == nil || h.scalar(`SELECT coalesce(json_extract(prefs, '$.language'), '') FROM users WHERE id = 3`) != "" {
		t.Error("a wrong password chose the language")
	}
	if _, _, err := h.ID.Login(t.Context(), identity.Attempt{Username: "view", Password: "abc", Language: "zh"}); err == nil {
		t.Fatal("signed in")
	}
	h.letter("v@example.net", "新密码")
}

// The page after a first password speaks of a first one.
func TestPeopleFirstPassword(t *testing.T) {
	h := newPeople(t)
	h.mail.Fail(mail.ErrNotConfigured)
	h.DB.Exec(`UPDATE users SET password_hash = '' WHERE id = 3; UPDATE memberships SET last_login_at = NULL WHERE user_id = 3`)
	for user, want := range map[int]bool{3: true, 5: false} {
		var out peopleDelivery
		h.want(200, "", "op", "POST", fmt.Sprintf("/users/%d/access-mail", user), nil, &out)
		var seen struct{ First bool }
		h.want(200, "", "", "POST", "/password/reset/check", object{"token": token(t, out.Link)}, &seen)
		if seen.First != want {
			t.Errorf("user %d: first %v", user, seen.First)
		}
	}
}

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
)

// Whoever knew the old password may have asked for another address. That must
// not outlive the password, whichever way it is replaced.
func TestPeopleNewPasswordEndsAnAddressChange(t *testing.T) {
	for name, act := range map[string]func(*peopleHarness){
		"reset by mail": func(h *peopleHarness) {
			if err := h.peopleSendReset(context.Background(), "view"); err != nil {
				h.t.Fatal(err)
			}
			h.want(200, "", "", "POST", "/password/reset", object{"token": token(h.t, h.letter("v@example.net", "Reset").Text), "password": "correct horse battery"}, nil)
		},
		"changed by its owner": func(h *peopleHarness) {
			h.want(204, "", "view", "PUT", "/account/password", object{"password": peoplePassword, "newPassword": "correct horse battery"}, nil)
		},
		"access mail": func(h *peopleHarness) { h.want(200, "", "op", "POST", "/users/3/access-mail", nil, nil) },
		"blocked":     func(h *peopleHarness) { h.want(200, "", "op", "POST", "/users/3/block", nil, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newPeople(t)
			h.want(200, "", "view", "POST", "/account/email", object{"email": "intruder@example.org", "password": peoplePassword}, nil)
			link := token(t, h.letter("intruder@example.org", "Confirm").Text)
			// The owner hears of it before anything has moved, and how to stop it.
			if m := h.letter("v@example.net", "Another address"); !strings.Contains(m.Text, "https://ix.example.net/password/forgot") || strings.Contains(m.Text, "intruder@") {
				t.Errorf("notice to the old address: %s", m.Text)
			}
			act(h)
			h.want(410, "link_expired", "", "POST", "/account/email/confirm", object{"token": link}, nil)
			if got := h.scalar(`SELECT email FROM users WHERE id = 3`); got != "v@example.net" {
				t.Errorf("the address is %s now", got)
			}
		})
	}
}

// Checking a password takes a moment, and an intruder can ask without a pause. A
// request that was under way when the owner chose a new password must not leave
// anything behind.
func TestPeopleNewPasswordStopsRequestsUnderWay(t *testing.T) {
	h := newPeople(t)
	intruder, err := h.ID.Resolve(t.Context(), h.cookie["view"])
	if err != nil {
		t.Fatal(err)
	}
	if err := h.peopleSendReset(context.Background(), "view"); err != nil {
		t.Fatal(err)
	}
	h.want(200, "", "", "POST", "/password/reset", object{"token": token(t, h.letter("v@example.net", "Reset").Text), "password": "correct horse battery"}, nil)
	for name, x := range map[string]struct {
		do   httpx.Handler
		body string
	}{
		"address":  {h.peopleRequestEmail, `{"email":"intruder@example.org","password":"correct horse battery"}`},
		"password": {h.peopleSavePassword, `{"password":"correct horse battery","newPassword":"known to the intruder"}`},
		"username": {h.peopleSaveUsername, `{"password":"correct horse battery","username":"intruder"}`},
	} {
		// The password is right here, as it was for them when it was checked.
		r := httptest.NewRequest("POST", "/", strings.NewReader(x.body)).WithContext(identity.With(t.Context(), intruder))
		if err := x.do(httptest.NewRecorder(), r); err != identity.ErrSignedOut {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := h.scalar(`SELECT username || (SELECT count(*) FROM email_changes) FROM users WHERE id = 3`); got != "view0" {
		t.Errorf("left behind: %s", got)
	}
	if _, _, err := h.ID.Login(t.Context(), identity.Attempt{Username: "view", Password: "correct horse battery"}); err != nil {
		t.Errorf("the owner's new password: %v", err)
	}
}

// issued makes an open invitation in the name of somebody.
func (h *peopleHarness) issued(by string, member int64, email string) Invitation {
	h.t.Helper()
	var out struct{ Invitation Invitation }
	h.want(200, "", by, "POST", "/invitations", object{"memberId": member, "email": email, "role": "manager"}, &out)
	return out.Invitation
}

func TestPeopleWithdrawInvitationsOfSomebodyWhoLeaves(t *testing.T) {
	for name, x := range map[string]struct {
		status       int
		method, path string
		body         any
	}{
		"block": {200, "POST", "/users/4/block", nil}, "delete": {204, "DELETE", "/users/4", nil},
		"demote": {200, "PUT", "/memberships/10", object{"role": "viewer"}}, "remove access": {204, "DELETE", "/memberships/10", nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := newPeople(t)
			h.want(200, "", "op", "POST", "/users/4/memberships", object{"memberId": 2, "role": "viewer"}, nil) // so that access can be removed
			back, stays, others := h.issued("mgr3", 3, "back@home.example"), h.issued("mgr3", 3, "colleague@example.net"), h.issued("op", 3, "other@example.net")
			var list Page[Invitation]
			h.want(200, "", "op", "GET", "/invitations?by=4", nil, &list)
			if list.Total != 2 || len(list.Items) != 2 {
				t.Fatalf("issued by mgr3: %+v", list)
			}
			h.want(200, "", "mgr", "GET", "/invitations?by=4", nil, &list) // nobody learns about other members
			if list.Total != 0 {
				t.Errorf("a manager elsewhere sees %+v", list)
			}
			link := token(t, h.letter("back@home.example", "Other").Text)
			// What somebody else issued is not theirs to lose, even when it is named.
			h.want(x.status, "", "op", x.method, fmt.Sprintf("%s?withdraw=%d,%d", x.path, back.ID, others.ID), x.body, nil)
			h.want(410, "invitation_gone", "", "POST", "/invitations/lookup", object{"token": link}, nil)
			if got := h.scalar(`SELECT group_concat(id) FROM (SELECT id FROM invitations ORDER BY id)`); got != fmt.Sprintf("%d,%d", stays.ID, others.ID) {
				t.Errorf("left: %s", got)
			}
			if got := h.scalar(`SELECT count(*) FROM audit_log WHERE entity = 'invitation' AND action = 'delete' AND member_id = 3 AND actor_id = 1`); got != "1" {
				t.Errorf("%s entries in the log", got)
			}
		})
	}
	h := newPeople(t)
	h.issued("mgr3", 3, "x@example.net")
	h.want(422, "invalid withdraw=invalid", "op", "POST", "/users/4/block?withdraw=1,x", nil, nil)
	h.want(404, "not_found", "mgr", "DELETE", "/users/4?withdraw=1", nil, nil)
	if n := h.scalar(`SELECT count(*) FROM invitations`); n != "1" {
		t.Error("a refused request withdrew an invitation")
	}
	// Without the choice everything stays, and the list still says who invited.
	h.want(204, "", "op", "DELETE", "/users/4", nil, nil)
	var list Page[Invitation]
	h.want(200, "", "op", "GET", "/invitations", nil, &list)
	if len(list.Items) != 1 || list.Items[0].InvitedBy != "Third Manager" {
		t.Errorf("after the deletion: %+v", list)
	}
}

// An invitation that somebody sent again is theirs from then on.
func TestPeopleResentInvitationChangesHands(t *testing.T) {
	h := newPeople(t)
	i := h.issued("mgr3", 3, "x@example.net")
	h.wait(2 * time.Minute)
	h.want(200, "", "op", "POST", fmt.Sprintf("/invitations/%d/resend", i.ID), nil, nil)
	if by := h.scalar(`SELECT invited_by FROM invitations`); by != "1" {
		t.Errorf("issued by %s", by)
	}
}

// Without a mail server the same is said for every name.
func TestPeopleForgotWithoutMail(t *testing.T) {
	h := newPeople(t)
	h.mail.Fail(mail.ErrNotConfigured)
	h.DB.Exec(`INSERT INTO settings (key,value) VALUES ('exchange','{"supportEmail":"noc@ix.example","supportPhone":"+47 1"}')`)
	for _, login := range []string{"view", "nobody", "nobody@example.net"} {
		var raw json.RawMessage
		h.want(409, "mail_off", "", "POST", "/password/forgot", object{"login": login}, &raw)
		if s := string(raw); !strings.Contains(s, `"supportEmail":"noc@ix.example"`) || !strings.Contains(s, `"supportPhone":"+47 1"`) {
			t.Errorf("%s: %s", login, s)
		}
	}
	h.want(422, "invalid login=required", "", "POST", "/password/forgot", object{"login": " "}, nil)
	h.mail.Fail(nil)
	h.want(202, "", "", "POST", "/password/forgot", object{"login": "nobody"}, nil)
}

// Passwords from the older system meet the rules once, when they come in.
func TestPeopleWeakOldPassword(t *testing.T) {
	h := newPeople(t)
	old := func(user int, password string) {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.DB.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, string(hash), user); err != nil {
			t.Fatal(err)
		}
	}
	sign := func(username, password string) error {
		_, _, err := h.ID.Login(context.Background(), identity.Attempt{Username: username, Password: password})
		return err
	}
	refused := func(err error, mailed, staff bool) {
		t.Helper()
		if raw, _ := json.Marshal(err); !strings.Contains(string(raw), `"code":"weak_password"`) || !strings.Contains(string(raw), fmt.Sprintf(`"details":{"mail":%v,"staff":%v,`, mailed, staff)) {
			t.Errorf("sign-in, want mail %v, staff %v: %v %s", mailed, staff, err, raw)
		}
	}
	old(3, "abc")
	refused(sign("view", "abc"), true, false)
	h.letter("v@example.net", "new password")
	refused(sign("view", "abc"), true, false) // a second try right away sends no second message
	h.drain()
	if n := len(h.mail.Sent()); n != 1 {
		t.Errorf("%d messages", n)
	}
	if n := h.scalar(`SELECT count(*) FROM sessions WHERE user_id = 3 AND created_at >= ?`, peopleStamp(h.clock.Add(time.Second))); n != "0" {
		t.Error("a session was opened")
	}
	link := token(t, h.letter("v@example.net", "new password").Text)
	h.want(200, "", "", "POST", "/password/reset", object{"token": link, "password": "correct horse battery"}, nil)
	if err := sign("view", "correct horse battery"); err != nil {
		t.Error(err)
	}
	// A wrong password says nothing about the stored one.
	old(3, "abc")
	if err := sign("view", "wrong"); err == nil || strings.Contains(err.Error(), "weak") {
		t.Errorf("wrong password: %v", err)
	}
	// A good one signs in as before.
	old(3, "correct horse battery")
	if err := sign("view", "correct horse battery"); err != nil {
		t.Error(err)
	}

	// Without mail nobody is stuck: an operator hands out a link, and the only
	// operator is told of the shell command.
	h.mail.Fail(mail.ErrNotConfigured)
	old(3, "abc")
	old(1, "12345678")
	refused(sign("view", "abc"), false, false)
	refused(sign("op", "12345678"), false, true)
	var d peopleDelivery
	h.want(200, "", "op", "POST", "/users/3/access-mail", nil, &d)
	h.want(200, "", "", "POST", "/password/reset", object{"token": token(t, d.Link), "password": "another good secret"}, nil)
	if err := sign("view", "another good secret"); err != nil {
		t.Error(err)
	}
	// An account without an address gets no mail either.
	h.mail.Fail(nil)
	old(3, "abc")
	h.DB.Exec(`UPDATE users SET email = '' WHERE id = 3`)
	refused(sign("view", "abc"), false, false)
}

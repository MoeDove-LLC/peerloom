package api

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/mail"
)

// A member that changes the MAC addresses of its port opens the exchange to
// other hardware. Staff hear about it; their own changes are no news.
func TestPostMACs(t *testing.T) {
	h := newPost(t)
	h.sql(`INSERT INTO infrastructures (id,name,short_name) VALUES (1,'LAN','lan');
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering LAN',10,'v10');
		INSERT INTO ports (id,member_id) VALUES (1,2);
		INSERT INTO port_vlans (id,port_id,vlan_id) VALUES (1,1,1);
		INSERT INTO settings (key,value) VALUES ('ports','{"memberMacs":"managers","minMacs":0,"maxMacs":2,"lagFirst":1,"lagLast":99,"learnedMacDays":30}');
		UPDATE users SET disabled = 1 WHERE id = 6`)
	h.want(200, "", "mgr", "POST", "/ports/1/vlans/1/macs", object{"mac": "3c49.3700.0001"}, nil)
	h.drain()
	m := h.letter("op@example.net", "MAC address added for Example")
	for _, part := range []string{"mgr added", "Example", "3c:49:37:00:00:01", "Peering LAN", "/ports/1"} {
		if !strings.Contains(m.Text, part) {
			t.Errorf("%q is missing: %s", part, m.Text)
		}
	}
	h.mail.Reset()
	h.want(200, "", "mgr", "DELETE", "/ports/1/vlans/1/macs/"+h.scalar(`SELECT max(id) FROM port_macs`), nil, nil)
	h.expect("removed", "op@example.net MAC address removed for Example")
	h.want(422, "invalid mac=mac", "mgr", "POST", "/ports/1/vlans/1/macs", object{"mac": "zz"}, nil)
	h.expect("nothing changed")
	h.want(200, "", "op", "POST", "/ports/1/vlans/1/macs", object{"mac": "3c4937000002"}, nil)
	h.expect("the exchange's own change")
	h.setting(object{"notify.macsTo": []string{"noc@example.net"}})
	h.want(200, "", "mgr", "POST", "/ports/1/vlans/1/macs", object{"mac": "3c4937000003"}, nil)
	h.expect("addresses of its own", "noc@example.net MAC address added for Example")
	h.setting(object{"notify.macs": false})
	h.want(200, "", "mgr", "DELETE", "/ports/1/vlans/1/macs/"+h.scalar(`SELECT max(id) FROM port_macs`), nil, nil)
	h.expect("switched off")
}

// A database that was restored next to another secret key holds a mail
// password nobody can read. The settings page must let an operator type it
// again, and until then nothing else may break.
func TestPostPasswordOfAnotherKey(t *testing.T) {
	h := newPost(t)
	server := object{"host": "127.0.0.1", "port": 1, "security": "tls", "username": "ix", "password": "s3cret", "fromName": "IX", "fromAddress": "ix@example.net"}
	h.want(200, "", "op", "PUT", "/mail-settings", server, nil)
	box, err := crypt.NewBox(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	h.API.Box = box
	h.API.Mail = mail.FromSettings(h.DB, box)

	h.want(200, "", "op", "POST", "/members/2/notes", object{"title": "Works", "body": "b", "internal": true}, nil)
	var got struct {
		Configured, PasswordLost bool
		Settings                 MailSettings
	}
	h.want(200, "", "op", "GET", "/mail-settings", nil, &got)
	if !got.Configured || !got.PasswordLost || got.Settings.Host != "127.0.0.1" || got.Settings.HasPassword {
		t.Errorf("%+v", got)
	}
	delete(server, "password")
	h.want(422, "invalid password=enter_again", "op", "PUT", "/mail-settings", server, nil)
	server["password"] = "s3cret"
	h.want(200, "", "op", "PUT", "/mail-settings", server, &got)
	if got.PasswordLost || !got.Settings.HasPassword {
		t.Errorf("%+v", got)
	}
	if c, err := mail.Load(t.Context(), h.DB, box); err != nil || c.Password != "s3cret" {
		t.Errorf("%+v %v", c, err)
	}

	// A password without a user name is stored but never used, so nobody is asked
	// for it again. Saving the same settings is then the way out.
	delete(server, "username")
	h.want(200, "", "op", "PUT", "/mail-settings", server, nil)
	if h.API.Box, err = crypt.NewBox(bytes.Repeat([]byte{9}, 32)); err != nil {
		t.Fatal(err)
	}
	if h.want(200, "", "op", "GET", "/mail-settings", nil, &got); !got.PasswordLost {
		t.Error("the third key reads what the second one sealed")
	}
	delete(server, "password")
	h.want(200, "", "op", "PUT", "/mail-settings", server, nil)
	if h.want(200, "", "op", "GET", "/mail-settings", nil, &got); got.PasswordLost {
		t.Error("the warning stays after the settings were saved again")
	}
}

// Mail that never left must not count against the next request for it.
func TestPostResetAfterAnOutage(t *testing.T) {
	h := newPost(t)
	h.mail.Fail(errors.New("connection refused"))
	for range 5 {
		h.want(202, "", "", "POST", "/password/forgot", object{"login": "view"}, nil)
		h.pass(2 * time.Minute)
	}
	for range 200 {
		if h.scalar(`SELECT count(*) FROM password_resets WHERE user_id = 3`) == "5" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.pass(4 * time.Hour)
	h.mail.Fail(nil)
	h.expect("the links are too old to be sent")
	h.want(202, "", "", "POST", "/password/forgot", object{"login": "view"}, nil)
	h.letter("v@example.net", "Reset your password")

	// Links that did arrive still count.
	h.mail.Reset()
	for range 8 {
		h.pass(2 * time.Minute)
		h.want(202, "", "", "POST", "/password/forgot", object{"login": "view"}, nil)
		time.Sleep(50 * time.Millisecond)
	}
	if n := len(h.received()); n != 4 {
		t.Errorf("%d more messages, want 4", n)
	}
}

// All mail uses the name from the settings, not only the welcome mail.
func TestPostSiteName(t *testing.T) {
	h := newPost(t)
	h.setting(object{"exchange.siteName": "Dublin Exchange"})
	h.want(202, "", "", "POST", "/password/forgot", object{"login": "view"}, nil)
	if m := h.letter("v@example.net", "Reset your password at Dublin Exchange"); strings.Contains(m.Text, "Test IX") {
		t.Error(m.Text)
	}
}

// Who wrote a mail stays known after their account is gone.
func TestPostAuthorDeleted(t *testing.T) {
	h := newPost(t)
	h.sql(`UPDATE users SET name = 'Ada' WHERE id = 6`)
	h.want(200, "", "staff", "POST", "/members/2/notes", object{"title": "x", "body": "b", "internal": true}, nil)
	h.want(200, "", "staff", "POST", "/members/2/welcome-mail", object{"to": []string{"noc@example.net"}, "cc": []string{}, "copy": []string{}, "subject": "Hello", "text": "b"}, nil)
	h.drain()
	h.sql(`DELETE FROM users WHERE id = 6`)
	var p queuePage
	h.want(200, "", "op", "GET", "/mail-queue", nil, &p)
	for _, m := range p.Items {
		if m.CreatedBy != "Ada" {
			t.Errorf("%s was written by %q", m.Kind, m.CreatedBy)
		}
	}
	var w struct{ SentBy string }
	if h.want(200, "", "op", "GET", "/members/2/welcome-mail", nil, &w); w.SentBy != "Ada" || len(p.Items) != 2 {
		t.Errorf("sent by %q, %d mails", w.SentBy, len(p.Items))
	}
}

// Somebody may be waiting for the mail that a restart cut off. It leaves when
// the program is back, not when the next scheduled run comes round.
func TestPostAfterRestart(t *testing.T) {
	h := newPost(t)
	h.mail.Fail(errors.New("connection refused"))
	h.want(200, "", "op", "POST", "/users/3/access-mail", nil, nil)
	h.sql(`UPDATE outbox_recipients SET status = 'sending', lease_until = ?`, peopleStamp(h.peopleNow().Add(9*time.Minute)))
	h.mail.Fail(nil)
	if err := h.PostResume(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.letter("v@example.net", "Choose a new password")
}

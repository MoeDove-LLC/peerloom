package api

import (
	"errors"
	"fmt"
	"testing"

	"peerloom/internal/mail"
)

// A page that is older than the last attempt sends nothing, an older mail gives
// way to a newer one, and nothing is left of an object that is deleted.
func TestRegistrySendsInOrder(t *testing.T) {
	h := peeringWorldLab(t)
	h.must("op", "PUT", "/settings", registrySet(map[string]any{"registry.mailTo": "auto@registry.example"}), nil)
	var o, older RegistryDetail
	h.must("op", "POST", "/registry-objects", registryForm(map[string]any{"channel": "mail", "source": "radb"}), &o)
	path := fmt.Sprintf("/registry-objects/%d", o.ID)
	older = o
	h.must("op", "POST", path+"/send", map[string]any{"seen": o.Hash}, &o)
	h.refused(409, "registry_moved", "op", "POST", path+"/send", map[string]any{"seen": older.Hash})
	if n := len(h.mail.Sent()); n != 1 || o.Last != "accepted" {
		t.Fatalf("%d mails, %+v", n, o)
	}

	// The mail server turns one away. Its text is history once a newer one went out.
	h.mail.Fail(&mail.Refusal{Permanent: true, Err: errors.New("mailbox full")})
	h.exec(`UPDATE members SET as_set_v4 = 'AS-OLDER' WHERE id = 2`)
	h.must("op", "GET", path, nil, &o)
	if h.must("op", "POST", path+"/send", map[string]any{"seen": o.Hash}, &o); o.Last != "failed" || !o.Changed || o.Sends[0].Answer != "mailbox full" {
		t.Errorf("%+v", o.Sends)
	}
	id := h.text(`SELECT max(id) FROM outbox_recipients`)
	h.mail.Fail(nil)
	h.exec(`UPDATE members SET as_set_v4 = 'AS-NEWER' WHERE id = 2`)
	h.must("op", "GET", path, nil, &o)
	h.must("op", "POST", path+"/send", map[string]any{"seen": o.Hash}, &o)
	h.refused(409, "mail_over", "op", "POST", "/mail-queue/"+id+"/retry", nil)
	h.must("op", "POST", "/mail-queue/retry", nil, nil)
	if n := len(h.mail.Sent()); n != 2 || o.Changed || o.Last != "accepted" {
		t.Errorf("%d mails, %+v", n, o)
	}

	h.mail.Fail(errors.New("connection refused"))
	h.exec(`UPDATE members SET as_set_v4 = 'AS-LAST' WHERE id = 2`)
	h.must("op", "GET", path, nil, &o)
	if h.must("op", "POST", path+"/send", map[string]any{"seen": o.Hash}, &o); o.Last != "waiting" {
		t.Errorf("%+v", o.Sends)
	}
	// While it is on its way it can be neither sent again nor deleted.
	h.exec(`UPDATE registry_objects SET busy_until = strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '+1 minute')`)
	h.refused(409, "registry_busy", "op", "POST", path+"/send", map[string]any{"seen": o.Hash})
	h.refused(409, "registry_busy", "op", "DELETE", path, nil)
	h.exec(`UPDATE registry_objects SET busy_until = '2020-01-01T00:00:00Z'`) // left behind by a crash
	h.gone(path)
	if state := h.text(`SELECT status || ' ' || reason FROM outbox_recipients ORDER BY id DESC LIMIT 1`); state != "cancelled void" {
		t.Errorf("the mail about a deleted object: %s", state)
	}
}

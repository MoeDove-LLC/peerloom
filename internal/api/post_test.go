package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/jobs"
	"peerloom/internal/mail"
	"peerloom/internal/totp"
)

// newPost serves everything, as the program does.
func newPost(t *testing.T) *peopleHarness {
	t.Helper()
	h := newPeople(t)
	r := chi.NewRouter()
	r.Use(h.ID.Load)
	h.ID.Mount(r)
	h.Mount(r)
	h.h = r
	h.signIn("staff", "staff")
	return h
}

func (h *peopleHarness) sql(q string, args ...any) {
	h.t.Helper()
	if _, err := h.DB.Exec(q, args...); err != nil {
		h.t.Fatal(err)
	}
}

// pass lets time go by, longer than a session lasts without use.
func (h *peopleHarness) pass(d time.Duration) {
	h.t.Helper()
	h.wait(d)
	h.signIn("op", "op")
	if h.scalar(`SELECT disabled FROM users WHERE id = 6`) == "0" {
		h.signIn("staff", "staff")
	}
}

func (h *peopleHarness) setting(pairs object) {
	h.t.Helper()
	h.want(200, "", "op", "PUT", "/settings", object{"changes": pairs}, nil)
}

// received lists "address subject" of everything sent since the last call.
func (h *peopleHarness) received() []string {
	h.t.Helper()
	h.drain()
	out := []string{}
	for _, m := range h.mail.Sent() {
		out = append(out, m.To[0]+" "+m.Subject)
	}
	slices.Sort(out)
	h.mail.Reset()
	return out
}

func (h *peopleHarness) expect(what string, want ...string) {
	h.t.Helper()
	if got := h.received(); !slices.Equal(got, append([]string{}, want...)) {
		h.t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func TestPostPermissions(t *testing.T) {
	h := newPost(t)
	h.sql(`INSERT INTO member_notes (id,member_id,title,body,internal,created_at,updated_at) VALUES (1,3,'t','b',0,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	for _, route := range []string{"GET /mail-queue", "GET /mail-queue/1", "POST /mail-queue/1/retry", "POST /mail-queue/1/cancel", "POST /mail-queue/retry", "GET /members/2/welcome-mail", "POST /members/2/welcome-mail/preview", "POST /members/2/welcome-mail",
		"GET /members/2/watch", "PUT /members/2/watch", "GET /members/3/watch", "PUT /members/3/watch", "PUT /member-notes/1/watch", "GET /account/notices", "PUT /account/notices"} {
		method, path, _ := strings.Cut(route, " ")
		h.want(401, "signed_out", "", method, path, nil, nil)
		h.want(403, "forbidden", "view", method, path, nil, nil)
		h.want(403, "forbidden", "mgr", method, path, nil, nil)
	}
	// What is personal stays with the owner, also when an operator acts as them.
	h.signIn("guest", "op")
	h.want(204, "", "guest", "POST", "/users/6/act-as", object{"memberId": 1, "reason": "test"}, nil)
	for path, body := range map[string]object{"/account/notices": {"noteMail": "none"}, "/members/3/watch": {"watching": true}, "/member-notes/1/watch": {"watching": true}} {
		h.want(403, "owner_only", "guest", "PUT", path, body, nil)
	}
}

type queuePage struct {
	Items      []QueuedMail
	Total      int
	States     map[string]int
	Configured bool
}

func TestPostQueue(t *testing.T) {
	h := newPost(t)
	page := func(query string) (p queuePage) {
		h.t.Helper()
		h.want(200, "", "op", "GET", "/mail-queue"+query, nil, &p)
		return p
	}
	// One mail with a link that cannot leave, one ordinary mail that is refused.
	h.mail.Fail(errors.New("connection refused"))
	h.want(202, "", "", "POST", "/password/forgot", object{"login": "view"}, nil)
	for range 200 {
		if h.scalar(`SELECT count(*) FROM outbox_recipients WHERE attempts > 0 AND status = 'waiting'`) == "1" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.mail.Fail(refusal)
	h.want(200, "", "op", "POST", "/members/2/notes", object{"title": "Contract", "body": "Signed.", "internal": true}, nil)
	h.drain()
	p := page("")
	if p.Total != 2 || p.States["waiting"] != 1 || p.States["failed"] != 1 || !p.Configured {
		t.Fatalf("%+v", p)
	}
	note, link := p.Items[0], p.Items[1]
	if note.Kind != "note" {
		note, link = link, note
	}
	if link.Recipient != "v@example.net" || !link.Secret || link.State != "waiting" || link.Error != "connection refused" || link.Attempts != 1 || !link.CanRetry || !link.CanCancel || link.ExpiresAt == "" {
		t.Errorf("waiting: %+v", link)
	}
	if note.Recipient != "staff@example.net" || note.Secret || note.State != "failed" || note.Reason != "refused" || note.Member != "Example" || note.CreatedBy == "" || note.CanRetry != true {
		t.Errorf("failed: %+v", note)
	}
	for query, want := range map[string]int{"?state=failed": 1, "?state=waiting": 1, "?state=sent": 0, "?state=zzz": 0, "?q=staff@": 1, "?q=Contract": 1, "?q=Example": 2, "?q=zzz": 0, "?q=%25": 0, "?sort=recipient": 2, "?sort=-created": 2, "?sort=-newest": 2} {
		if got := page(query); got.Total != want || len(got.Items) != want {
			t.Errorf("%s: %d", query, got.Total)
		}
	}

	// The text of a mail with a link never leaves the server through this page.
	var d QueuedMailDetail
	path := func(m QueuedMail, action string) string { return fmt.Sprintf("/mail-queue/%d%s", m.ID, action) }
	var raw json.RawMessage
	h.want(200, "", "op", "GET", path(link, ""), nil, &raw)
	if json.Unmarshal(raw, &d); d.Text != nil || !d.Secret || strings.Contains(string(raw), "#") || strings.Contains(string(raw), "password/reset") {
		t.Errorf("a link is readable: %s", raw)
	}
	h.want(200, "", "op", "GET", path(note, ""), nil, &d)
	if d.Text == nil || !strings.Contains(*d.Text, "Signed.") || !slices.Equal(d.To, []string{"staff@example.net"}) {
		t.Errorf("text: %+v", d)
	}
	h.want(404, "not_found", "op", "GET", "/mail-queue/999", nil, nil)
	h.want(404, "not_found", "op", "POST", "/mail-queue/999/retry", nil, nil)

	// Failed mail is on the operators' list until somebody deals with it.
	work := func() int {
		var q struct{ Groups []queueGroup }
		h.want(200, "", "op", "GET", "/home/queue?kind=mail_failed", nil, &q)
		if len(q.Groups) == 0 {
			return 0
		}
		if x := q.Groups[0].Items[0]; x.Reason != "refused" || !slices.Contains(x.Detail, "staff@example.net") {
			t.Errorf("work queue: %+v", x)
		}
		return q.Groups[0].Total
	}
	if work() != 1 {
		t.Error("failed mail is missing from the work queue")
	}
	h.want(200, "", "op", "POST", path(note, "/retry"), nil, &d)
	if d.State != "failed" || d.Attempts != 1 {
		t.Errorf("a further attempt: %+v", d)
	}
	h.mail.Fail(mail.ErrNotConfigured)
	h.want(409, "mail_off", "op", "POST", path(note, "/retry"), nil, nil)
	h.want(409, "mail_off", "op", "POST", "/mail-queue/retry", nil, nil)
	if page("").Configured {
		t.Error("the page must say that mail is off")
	}
	h.mail.Fail(nil)
	var n struct{ Retried int }
	if h.want(200, "", "op", "POST", "/mail-queue/retry", nil, &n); n.Retried != 1 {
		t.Errorf("retried %d", n.Retried)
	}
	h.expect("after retrying", "staff@example.net Note on Example: Contract")
	if h.want(200, "", "op", "GET", path(note, ""), nil, &d); d.State != "sent" || d.Text != nil || d.CanRetry || d.CanCancel {
		t.Errorf("delivered: %+v", d)
	}
	if work() != 0 {
		t.Error("delivered mail is still in the work queue")
	}
	h.want(409, "mail_over", "op", "POST", path(note, "/cancel"), nil, nil)
	h.want(409, "mail_over", "op", "POST", path(note, "/retry"), nil, nil)

	h.sql(`UPDATE outbox_recipients SET status = 'sending', lease_until = '2999-01-01T00:00:00Z' WHERE id = ?`, link.ID)
	h.want(409, "mail_sending", "op", "POST", path(link, "/cancel"), nil, nil)
	h.sql(`UPDATE outbox_recipients SET status = 'waiting' WHERE id = ?`, link.ID)
	if h.want(200, "", "op", "POST", path(link, "/cancel"), nil, &d); d.State != "cancelled" || d.Reason != "by_hand" {
		t.Errorf("cancelled: %+v", d)
	}
	h.pass(time.Hour)
	h.expect("cancelled mail must not leave")
	if got := h.scalar(`SELECT group_concat(action || ' ' || summary, '; ') FROM (SELECT * FROM audit_log WHERE entity = 'mail' ORDER BY id)`); got != "retry Note on Example: Contract → staff@example.net; retry 1 failed; cancel Reset your password at Test IX → v@example.net" {
		t.Errorf("audit: %s", got)
	}

	// Once its link has ended, a mail cannot be sent again.
	h.mail.Fail(refusal)
	h.want(200, "", "op", "POST", "/users/3/access-mail", nil, nil)
	h.drain()
	bad := page("?state=failed").Items[0]
	h.mail.Fail(nil)
	h.pass(8 * 24 * time.Hour)
	if h.want(200, "", "op", "GET", path(bad, ""), nil, &d); d.CanRetry {
		t.Errorf("an ended link can be sent: %+v", d)
	}
	h.want(409, "mail_gone", "op", "POST", path(bad, "/retry"), nil, nil)
	if h.want(200, "", "op", "POST", "/mail-queue/retry", nil, &n); n.Retried != 0 {
		t.Errorf("retried %d", n.Retried)
	}
}

func TestPostJob(t *testing.T) {
	h := newPost(t)
	job := h.PostJobs()[0]
	h.mail.Fail(errors.New("connection refused"))
	h.want(200, "", "op", "POST", "/members/2/notes", object{"title": "One", "body": "b", "internal": true}, nil)
	h.pass(time.Hour)
	for range 200 { // the attempt right after the change
		if h.scalar(`SELECT status FROM outbox_recipients`) == "waiting" && h.scalar(`SELECT attempts FROM outbox_recipients`) != "0" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.sql(`UPDATE outbox_recipients SET next_attempt_at = '2020-01-01T00:00:00Z'`)
	if s, err := job.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("the job must report a silent server: %q %v", s, err)
	} else if known := (*jobs.Problem)(nil); !errors.As(err, &known) || known.Code != "mail_server_down" || !strings.Contains(known.Detail, "connection refused") {
		t.Errorf("the cause has a name of its own: %+v", known)
	}
	h.mail.Fail(mail.ErrNotConfigured)
	if s, err := job.Run(t.Context()); err != nil || s != jobs.Say("mail_off") {
		t.Errorf("without a server: %q %v", s, err)
	}
	h.mail.Fail(nil)
	h.pass(time.Hour)
	if s, err := job.Run(t.Context()); err != nil || s != jobs.Say("mail_sent", "sent", 1, "failed", 0, "waiting", 0) {
		t.Errorf("%q %v", s, err)
	}
	h.setting(object{"retention.mailDays": 7})
	h.pass(8 * 24 * time.Hour)
	if _, err := job.Run(t.Context()); err != nil || h.scalar(`SELECT count(*) FROM outbox_mails`) != "0" {
		t.Errorf("old records stay: %v", err)
	}
}

func TestPostNotes(t *testing.T) {
	h := newPost(t)
	h.sql(`UPDATE users SET name = 'Ada' WHERE id = 1;
		INSERT INTO users (id,username,email,prefs) VALUES (20,'zoe','zoe@example.net','{"language":"zh"}'),(21,'off','off@example.net','{}'),(22,'same','STAFF@example.net','{}'),(23,'mute','mute@example.net','{"noteMail":"none"}'),(24,'none','','{}');
		UPDATE users SET disabled = 1 WHERE id = 21;
		INSERT INTO memberships (user_id,member_id,role) VALUES (20,1,'operator'),(21,1,'operator'),(22,1,'operator'),(23,1,'operator'),(24,1,'operator')`)
	in := object{"title": "Contract", "body": "Signed\nin May.", "internal": true}
	var n MemberNote
	h.want(200, "", "op", "POST", "/members/2/notes", in, &n)
	h.drain()
	if m := h.letter("staff@example.net", "Contract"); m.Subject != "Note on Example: Contract" || !strings.Contains(m.Text, "Ada wrote a note on Example. Only exchange staff can see it.") || !strings.Contains(m.Text, "Signed\nin May.") || !strings.Contains(m.Text, "https://ix.example.net/members/2/notes") {
		t.Errorf("letter: %s\n%s", m.Subject, m.Text)
	}
	// Everybody once, in their language; not the author, nobody without access.
	h.expect("new note", "staff@example.net Note on Example: Contract", "zoe@example.net Example 的备注：Contract")

	h.sql(`UPDATE users SET disabled = 1 WHERE id = 22`)

	note := fmt.Sprintf("/member-notes/%d", n.ID)
	in["pinned"] = true
	h.want(200, "", "op", "PUT", note, in, nil)
	h.expect("pinning is not news")
	in["internal"] = false
	h.want(200, "", "staff", "PUT", note, in, nil)
	if m := h.letter("op@example.net", "Contract"); !strings.Contains(m.Text, "staff changed a note on Example. The member can see it too.") {
		t.Errorf("visibility: %s", m.Text)
	}
	// Its managers hear of it, and not who wrote it.
	h.drain()
	if m := h.letter("m@example.net", "Contract"); m.Subject != "Message from Test IX: Contract" || !strings.Contains(m.Text, "Test IX has left a message for Example.") || !strings.Contains(m.Text, "Signed\nin May.") || !strings.Contains(m.Text, "https://ix.example.net/portal/notes") || strings.Contains(m.Text, "staff") {
		t.Errorf("to the member: %s\n%s", m.Subject, m.Text)
	}
	h.expect("a member can see it now", "m@example.net Message from Test IX: Contract", "op@example.net Note on Example: Contract", "zoe@example.net Example 的备注：Contract")

	// Only what is watched.
	var notices PostNotices
	h.want(422, "invalid noteMail=choice", "staff", "PUT", "/account/notices", object{"noteMail": "some"}, nil)
	h.want(200, "", "staff", "PUT", "/account/notices", object{"noteMail": "watched"}, &notices)
	if notices.NoteMail != "watched" || notices.Off != "" || notices.Members == nil {
		t.Errorf("%+v", notices)
	}
	in["body"] = "Two"
	h.want(200, "", "op", "PUT", note, in, nil)
	h.expect("not watched", "zoe@example.net Example 的备注：Contract")
	h.want(422, "invalid watching=required", "staff", "PUT", note+"/watch", object{}, nil)
	h.want(404, "not_found", "staff", "PUT", "/member-notes/99/watch", object{"watching": true}, nil)
	h.want(404, "not_found", "staff", "PUT", "/members/99/watch", object{"watching": true}, nil)
	h.want(404, "not_found", "staff", "GET", "/members/99/watch", nil, nil)
	h.want(204, "", "staff", "PUT", note+"/watch", object{"watching": true}, nil)
	h.want(204, "", "staff", "PUT", note+"/watch", object{"watching": true}, nil)
	in["body"] = "Three"
	h.want(200, "", "op", "PUT", note, in, nil)
	h.expect("watched note", "staff@example.net Note on Example: Contract", "zoe@example.net Example 的备注：Contract")
	var watching struct {
		Member bool
		Notes  []int64
	}
	if h.want(200, "", "staff", "GET", "/members/2/watch", nil, &watching); watching.Member || !slices.Equal(watching.Notes, []int64{n.ID}) {
		t.Errorf("%+v", watching)
	}
	h.want(204, "", "op", "DELETE", note, nil, nil)
	h.expect("a watched note goes", "staff@example.net Note on Example: Contract", "zoe@example.net Example 的备注：Contract")
	h.want(204, "", "staff", "PUT", "/members/2/watch", object{"watching": true}, nil)
	h.want(200, "", "op", "POST", "/members/2/notes", in, nil)
	h.want(200, "", "op", "POST", "/members/3/notes", in, nil)
	h.expect("watched member", "m3@example.net Message from Test IX: Contract", "m@example.net Message from Test IX: Contract", "staff@example.net Note on Example: Contract", "zoe@example.net Example 的备注：Contract", "zoe@example.net Other 的备注：Contract")
	if h.want(200, "", "staff", "GET", "/account/notices", nil, &notices); len(notices.Members) != 1 || notices.Members[0].Name != "Example" {
		t.Errorf("%+v", notices)
	}
	h.want(204, "", "staff", "PUT", "/members/2/watch", object{"watching": false}, nil)

	// Fixed addresses replace the people; then the kind is switched off.
	h.setting(object{"notify.notesTo": []string{"desk@example.net"}})
	h.want(422, "invalid title=one_line", "op", "POST", "/members/2/notes", object{"title": "A\nB", "body": "b", "internal": true}, nil)
	h.want(200, "", "op", "POST", "/members/2/notes", object{"title": "A B", "body": "b", "internal": true}, nil)
	h.expect("fixed address", "desk@example.net Note on Example: A B")
	if h.want(200, "", "staff", "GET", "/account/notices", nil, &notices); notices.Off != "addresses" {
		t.Errorf("%+v", notices)
	}
	h.setting(object{"notify.notes": false})
	h.want(200, "", "op", "POST", "/members/2/notes", in, nil)
	h.expect("switched off")
	if h.scalar(`SELECT count(*) FROM outbox_mails WHERE kind = 'note' AND body_enc IS NOT NULL`) != "0" {
		t.Error("text is kept after delivery")
	}
}

func TestPostBilling(t *testing.T) {
	h := newPost(t)
	h.setting(object{"exchange.billingEmail": "invoices@example.net"})
	change := func(user, path string, billing object) {
		h.t.Helper()
		var v struct{ Version int64 }
		h.sql(`UPDATE members SET noc_email = 'noc@example.net' WHERE id = 2 AND noc_email IS NULL`)
		h.DB.QueryRow(`SELECT version FROM members WHERE id = 2`).Scan(&v.Version)
		h.want(200, "", user, "PATCH", path, object{"version": v.Version, "billing": billing}, nil)
	}
	change("mgr", "/portal/member", object{"city": "Dublin", "email": "pay@example.net"})
	h.drain()
	if m := h.letter("invoices@example.net", "Billing details of Example changed"); !strings.Contains(m.Text, "City\n  before: (empty)\n  now: Dublin") || !strings.Contains(m.Text, "Email\n") || strings.Contains(m.Text, "Postcode") || !strings.Contains(m.Text, "mgr changed") {
		t.Errorf("letter: %s", m.Text)
	}
	h.mail.Reset()
	change("mgr", "/portal/member", object{"city": " Dublin "})
	h.expect("nothing changed")
	change("op", "/members/2", object{"city": "Cork"})
	h.expect("the exchange's own edit")
	h.setting(object{"notify.billingTo": []string{"a@example.net", "b@example.net"}})
	change("mgr", "/portal/member", object{"city": "Galway"})
	h.expect("addresses of its own", "a@example.net Billing details of Example changed", "b@example.net Billing details of Example changed")
	h.setting(object{"notify.billing": false})
	change("mgr", "/portal/member", object{"city": "Limerick"})
	h.expect("switched off")
	h.setting(object{"notify.billing": true, "notify.billingTo": []string{}, "exchange.billingEmail": ""})
	change("mgr", "/portal/member", object{"city": "Sligo"})
	h.expect("nobody to tell")
	h.setting(object{"exchange.billingEmail": "invoices@example.net"})
	h.mail.Fail(mail.ErrNotConfigured)
	change("mgr", "/portal/member", object{"city": "Tralee"}) // works without mail
	h.mail.Fail(nil)
	h.expect("news from before mail was set up")
}

func TestPostSwitchIncidents(t *testing.T) {
	h := newPost(t)
	h.sql(`UPDATE users SET disabled = 1 WHERE id = 6;
		INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'N','n','n'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R1'); INSERT INTO infrastructures (id,name,short_name) VALUES (1,'One','one'); INSERT INTO vendors (id,name) VALUES (1,'V');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,active,poll,snmp_community_enc) VALUES (1,1,1,1,'swi1','swi1',1,1,'x'),(2,1,1,1,'swi2','swi2',1,1,'x')`)
	poll := func(id int, failure string) {
		h.t.Helper()
		h.pass(5 * time.Minute)
		now := peopleStamp(h.clock)
		if failure == "" {
			h.sql(`UPDATE switches SET last_attempt_at = ?1, last_polled_at = ?1, last_poll_error = NULL WHERE id = ?2`, now, id)
		} else {
			h.sql(`UPDATE switches SET last_attempt_at = ?, last_poll_error = ? WHERE id = ?`, now, failure, id)
		}
	}
	look := func() {
		h.t.Helper()
		if err := h.postIncidents(t.Context(), "switch", postRun{}); err != nil {
			t.Fatal(err)
		}
	}
	poll(1, "")
	poll(2, "")
	look()
	poll(1, "timeout: no answer")
	look()
	look() // without a new attempt there is no second failure
	h.expect("one lost answer")
	poll(1, "")
	look()
	h.expect("it was nothing")
	for range 4 {
		poll(1, "timeout: no answer")
		look()
	}
	h.drain()
	if m := h.letter("op@example.net", "swi1 does not answer"); !strings.Contains(m.Text, "swi1, since ") || !strings.Contains(m.Text, "timeout: no answer") {
		t.Errorf("letter: %s", m.Text)
	}
	h.expect("told once", "op@example.net swi1 does not answer")
	// A new address clears the error; that alone is no good news.
	h.sql(`UPDATE switches SET last_poll_error = NULL WHERE id = 1`)
	look()
	h.expect("no answer yet")
	poll(1, "")
	look()
	look()
	h.expect("over", "op@example.net swi1 answers again")

	// Without mail nothing is sent, but trouble that lasts is still news later.
	h.mail.Fail(mail.ErrNotConfigured)
	for range 3 {
		poll(1, "timeout")
		poll(2, "timeout")
		look()
	}
	h.mail.Fail(nil)
	look()
	h.expect("both at once", "op@example.net 2 switches do not answer")
	h.sql(`UPDATE switches SET active = 0 WHERE id = 2`)
	look()
	h.expect("taken out of service")
	h.setting(object{"notify.switches": false})
	poll(1, "")
	look()
	h.expect("switched off")
	if n := h.scalar(`SELECT count(*) FROM incidents`); n != "0" {
		t.Errorf("%s incidents left", n)
	}
	h.setting(object{"notify.switches": true, "notify.alertsTo": []string{"noc@example.net"}})
	poll(1, "timeout")
	look()
	poll(1, "timeout")
	look()
	h.expect("own address", "noc@example.net swi1 does not answer")
}

func TestPostIrrIncidents(t *testing.T) {
	h := newPost(t)
	h.sql(`UPDATE users SET disabled = 1 WHERE id = 6`)
	refresh := func(member int, code string) {
		h.t.Helper()
		h.pass(time.Hour)
		h.sql(`INSERT INTO irr_runs (member_id,family,kind,attempted_at,error) VALUES (?1,4,'prefix',?2,nullif(?3,'')) ON CONFLICT DO UPDATE SET attempted_at = ?2, error = nullif(?3,'')`, member, peopleStamp(h.clock), code)
	}
	look := func(err error, worked bool) {
		h.t.Helper()
		if err := h.postIncidents(t.Context(), "irr", postRun{err, worked}); err != nil {
			t.Fatal(err)
		}
	}
	refresh(2, "changed")
	look(nil, false)
	h.expect("again later")
	refresh(2, "bad_object")
	look(nil, false)
	look(nil, false)
	h.drain()
	if m := h.letter("op@example.net", "IRR refresh failed: Example"); !strings.Contains(m.Text, "The AS-SET is not valid") {
		t.Errorf("letter: %s", m.Text)
	}
	h.expect("a certain cause at once", "op@example.net IRR refresh failed: Example")
	refresh(2, "")
	look(nil, true)
	h.expect("over", "op@example.net IRR refresh works again: Example")

	// The registry is away: one message, not one more for every member.
	away := errors.New("timeout gave up after 3 members in a row")
	for range 3 {
		refresh(2, "timeout")
		refresh(3, "timeout")
		look(away, false)
	}
	h.expect("whole run", "op@example.net IRR refresh failed: All members")
	look(nil, false) // nothing was due, which proves nothing
	h.expect("unclear")
	refresh(2, "")
	look(nil, true)
	h.expect("over, but one member still fails", "op@example.net IRR refresh failed: Other")
	h.sql(`UPDATE members SET left_on = '2020-01-01' WHERE id = 3`)
	look(nil, true)
	h.expect("gone")
	h.setting(object{"notify.irr": false})
	refresh(2, "empty")
	look(nil, false)
	h.expect("switched off")
}

func TestPostWelcome(t *testing.T) {
	h := newPost(t)
	const path = "/members/2/welcome-mail"
	h.setting(object{"notify.welcomeCopy": []string{"desk@example.net"}, "exchange.supportEmail": "help@example.net"})
	h.sql(`UPDATE members SET noc_email = 'noc@example.net' WHERE id = 2`)
	var out struct {
		Draft          WelcomeDraft
		Language       string
		Configured     bool
		SentAt, SentBy string
		Outcome, Error string
		Refused        []string
	}
	h.want(200, "", "op", "GET", path, nil, &out)
	if d := out.Draft; !slices.Equal(d.To, []string{"noc@example.net"}) || !slices.Equal(d.Cc, []string{"both@example.net", "m@example.net", "staff@example.net", "v@example.net"}) || !slices.Equal(d.Copy, []string{"desk@example.net"}) || d.Subject != "Welcome to Test IX" ||
		!strings.Contains(d.Text, "not set up yet") || !strings.Contains(d.Text, "can manage it: mgr.") || !strings.Contains(d.Text, "help@example.net") || !out.Configured || out.SentAt != "" {
		t.Errorf("draft: %+v", out)
	}
	h.sql(`INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North','n','n'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R1'); INSERT INTO infrastructures (id,name,short_name) VALUES (1,'One','one'); INSERT INTO vendors (id,name) VALUES (1,'V');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'swi1','swi1'); INSERT INTO switch_ports (id,switch_id,name) VALUES (1,1,'Ethernet7');
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering',10,'peering'); INSERT INTO subnets VALUES (1,4,'192.0.2.0/24'),(1,6,'2001:db8::/64');
		INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,1,4,'192.0.2.10',zeroblob(16)),(2,1,6,'2001:db8::10',x'20010db8000000000000000000000010');
		INSERT INTO ports (id,member_id,tagged,lag,mtu) VALUES (1,2,1,1,9000); INSERT INTO port_links (port_id,switch_port_id,state,speed_mbps) VALUES (1,1,'connected',2500);
		INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv4_hostname,ipv4_md5_enc,ipv6_id,rs_client) VALUES (1,1,1,1,1,'as64500.example.net',?,2,1)`, h.Box.Seal(portsMD5Place(1, 4), "s3cret-key"))
	h.want(200, "", "op", "GET", path+"?lang=en", nil, &out)
	for _, want := range []string{"Connection 1 (link aggregation with LACP)", "Location: North, rack R1", "Switch port: swi1 Ethernet7", "Speed: 2.5 Gbit/s", "tagged (802.1Q)", "MTU: 9000", "Peering, VLAN 10", "IPv4: 192.0.2.10/24 (as64500.example.net), with an MD5 key"} {
		if !strings.Contains(out.Draft.Text, want) {
			t.Errorf("%q is missing from\n%s", want, out.Draft.Text)
		}
	}
	if strings.Contains(out.Draft.Text, "s3cret") || strings.Contains(out.Draft.Text, "2001:db8") {
		t.Errorf("too much in\n%s", out.Draft.Text)
	}
	h.want(200, "", "op", "GET", path+"?lang=zh", nil, &out)
	if out.Language != "zh" || !strings.HasPrefix(out.Draft.Subject, "欢迎") || !strings.Contains(out.Draft.Text, "机房：North") {
		t.Errorf("Chinese: %+v", out.Draft)
	}

	good := func(change object) object {
		in := object{"to": []string{"noc@example.net"}, "cc": []string{"NOC@example.net", "m@example.net"}, "copy": []string{"m@example.net", "desk@example.net"}, "subject": "Hello", "text": "One\r\nTwo"}
		for k, v := range change {
			in[k] = v
		}
		return in
	}
	for _, at := range []string{"", "/preview"} {
		h.want(422, "invalid to=required", "op", "POST", path+at, good(object{"to": []string{" "}}), nil)
		h.want(422, "invalid to=email cc=email copy=email", "op", "POST", path+at, good(object{"to": []string{"x"}, "cc": []string{"a b@example.net"}, "copy": []string{"A <a@example.net>"}}), nil)
		h.want(422, "invalid subject=one_line text=required", "op", "POST", path+at, good(object{"subject": "a\nBcc: x@example.net", "text": "  "}), nil)
		h.want(404, "not_found", "op", "POST", "/members/99/welcome-mail"+at, good(nil), nil)
	}
	var d WelcomeDraft
	h.want(200, "", "op", "POST", path+"/preview", good(nil), &d)
	if !slices.Equal(d.Cc, []string{"m@example.net"}) || !slices.Equal(d.Copy, []string{"desk@example.net"}) || d.Text != "One\nTwo" {
		t.Errorf("preview: %+v", d)
	}
	if len(h.mail.Sent()) != 0 || h.scalar(`SELECT count(*) FROM outbox_mails`) != "0" {
		t.Error("a preview must not send")
	}
	h.want(200, "", "op", "POST", path, good(nil), &out)
	sent := h.mail.Sent()
	if out.Outcome != "sent" || len(sent) != 3 {
		t.Fatalf("sent: %+v %d", out, len(sent))
	}
	if m := sent[1]; m.Only != "m@example.net" || !slices.Equal(m.To, d.To) || !slices.Equal(m.Cc, d.Cc) || m.Text != d.Text {
		t.Errorf("copy: %+v", m)
	}
	if m := sent[2]; !slices.Equal(m.To, []string{"desk@example.net"}) || len(m.Cc) != 0 {
		t.Errorf("hidden copy: %+v", m)
	}
	if h.want(200, "", "op", "GET", path, nil, &out); out.SentAt == "" || out.SentBy != "op" {
		t.Errorf("last one: %+v", out)
	}

	h.mail.Fail(errors.New("connection refused"))
	if h.want(200, "", "op", "POST", path, good(nil), &out); out.Outcome != "queued" {
		t.Errorf("no answer: %+v", out)
	}
	h.sql(`DELETE FROM outbox_mails`)
	h.mail.Fail(refusal)
	if h.want(200, "", "op", "POST", path, good(nil), &out); out.Outcome != "failed" || len(out.Refused) != 3 || out.Error == "" {
		t.Errorf("refused: %+v", out)
	}
	h.mail.Fail(mail.ErrNotConfigured)
	h.want(409, "mail_off", "op", "POST", path, good(nil), nil)
	if h.want(200, "", "op", "GET", path, nil, &out); out.Configured {
		t.Error("the page must say that mail is off")
	}
	h.want(409, "member_left", "op", "GET", func() string {
		h.sql(`UPDATE members SET left_on = '2020-01-01' WHERE id = 3`)
		return "/members/3/welcome-mail"
	}(), nil, nil)
	h.setting(object{"notify.welcome": false})
	h.want(409, "welcome_off", "op", "GET", path, nil, nil)
	h.want(409, "welcome_off", "op", "POST", path, good(nil), nil)
}

func TestTwoStepRule(t *testing.T) {
	h := newPost(t)
	type session struct {
		Principal *struct{ Pending, SecondFactorSetup, SecondFactorPending bool }
	}
	state := func(user string) (s session) {
		h.t.Helper()
		h.want(200, "", user, "GET", "/session", nil, &s)
		return s
	}
	h.want(403, "forbidden", "mgr", "PUT", "/settings", object{"changes": object{"security.twoStepManager": false}}, nil)
	// Whoever demands it of operators has to show that it works here.
	h.want(422, "invalid security.twoStepOperator=own_second_factor", "op", "PUT", "/settings", object{"changes": object{"security.twoStepOperator": true}}, nil)
	var key struct{ Key string }
	h.want(200, "", "mgr", "POST", "/account/keys", object{"description": "k", "memberId": 2, "lastDay": h.clock.AddDate(0, 0, 9).Format(time.DateOnly)}, &key)
	h.setting(object{"security.twoStepManager": true})
	if s := state("mgr"); !s.Principal.SecondFactorSetup {
		t.Errorf("%+v", s.Principal)
	}
	for _, u := range []string{"op", "view"} {
		if state(u).Principal.SecondFactorSetup {
			t.Errorf("%s is not concerned", u)
		}
	}
	for _, route := range []string{"GET /account", "PUT /account", "GET /portal/member", "PATCH /portal/member", "GET /users", "PUT /session/member", "POST /account/keys", "PUT /account/password", "GET /account/logins", "POST /account/second-factor/remove", "POST /account/second-factor/recovery-codes"} {
		method, path, _ := strings.Cut(route, " ")
		h.want(403, "second_factor_setup", "mgr", method, path, nil, nil)
	}
	h.want(403, "second_factor_setup", "mgr", "POST", "/invitations/accept", object{"token": "x"}, nil)
	h.want(401, "signed_out", "", "POST", "/account/second-factor", nil, nil)
	// Public pages show them no more than a visitor.
	var open, seen json.RawMessage
	h.sql(`UPDATE members SET noc_email = 'noc@example.net', peering_email = 'peering@example.net'`)
	h.want(200, "", "", "GET", "/public/members/example", nil, &open)
	h.want(200, "", "mgr", "GET", "/public/members/example", nil, &seen)
	if string(open) != string(seen) {
		t.Errorf("visitor: %s\nmanager: %s", open, seen)
	}
	h.sql(`INSERT INTO settings (key,value) VALUES ('traffic','{"exchange":"viewer"}'),('peering','{"matrixAccess":"viewer"}') ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	for _, path := range []string{"/traffic/exchange", "/traffic/members/2", "/public/peering-matrix"} {
		if c := h.call("view", "GET", path, nil, nil); c != 200 {
			t.Errorf("%s as a viewer: %d", path, c)
		}
		h.want(401, "signed_out", "mgr", "GET", path, nil, nil)
	}

	// Keys work as before, and so do operators who act as the manager.
	p, err := h.ID.ResolveKey(t.Context(), key.Key, "192.0.2.1")
	if err != nil || !p.Settled() {
		t.Errorf("API key: %+v %v", p, err)
	}
	h.want(204, "", "op", "POST", "/users/2/act-as", object{"memberId": 2, "reason": "test"}, nil)
	h.want(200, "", "op", "GET", "/portal/member", nil, nil)
	h.want(204, "", "op", "DELETE", "/session/acting", nil, nil)

	var begin struct{ Secret string }
	h.want(200, "", "mgr", "POST", "/account/second-factor", object{"password": peoplePassword}, &begin)
	code, err := totp.At(begin.Secret, h.clock)
	if err != nil {
		t.Fatal(err)
	}
	h.want(200, "", "mgr", "PUT", "/account/second-factor", object{"code": code}, nil)
	if s := state("mgr"); s.Principal.SecondFactorSetup || s.Principal.SecondFactorPending {
		t.Errorf("done: %+v", s.Principal)
	}
	h.want(200, "", "mgr", "GET", "/account", nil, nil)

	// Now for operators: the one who switches it on has it, the others follow.
	h.enrol(1)
	h.sql(`UPDATE sessions SET second_factor = 1 WHERE user_id = 1`)
	h.setting(object{"security.twoStepOperator": true})
	h.want(403, "second_factor_setup", "staff", "GET", "/users", nil, nil)
}

func TestSignInMethods(t *testing.T) {
	h := newPost(t)
	last := func(user int) string {
		return h.scalar(`SELECT method FROM login_events WHERE user_id = ? ORDER BY id DESC LIMIT 1`, user)
	}
	if got := last(3); got != "password" {
		t.Errorf("password alone: %q", got)
	}
	secret, _ := identity.NewSecret()
	h.sql(`INSERT INTO totp (user_id, secret_enc, enabled) VALUES (3,?,1)`, h.Box.Seal(peopleSealTOTP(3), secret))
	h.signIn("half", "view")
	if got := last(3); got != "unfinished" {
		t.Errorf("half-way: %q", got)
	}
	code, _ := totp.At(secret, h.clock)
	h.want(200, "", "half", "POST", "/session/second-factor", object{"code": code}, nil)
	if got := last(3); got != "code" {
		t.Errorf("with a code: %q", got)
	}
	var codes struct{ Codes []string }
	h.want(200, "", "half", "POST", "/account/second-factor/recovery-codes", object{"password": peoplePassword}, &codes)
	h.signIn("other", "view")
	h.want(200, "", "other", "POST", "/session/recovery-code", object{"code": codes.Codes[0]}, nil)
	var list Page[struct{ Method string }]
	h.want(200, "", "other", "GET", "/account/logins", nil, &list)
	if len(list.Items) != 3 || list.Items[0].Method != "recovery" || list.Items[1].Method != "code" || list.Items[2].Method != "password" {
		t.Errorf("history: %+v", list)
	}
	h.want(200, "", "op", "GET", "/users/3/logins", nil, &list)
	if list.Items[0].Method != "recovery" {
		t.Errorf("for operators: %+v", list)
	}
	h.want(403, "forbidden", "mgr", "GET", "/users/3/logins", nil, nil)
}

func TestLeakedPasswords(t *testing.T) {
	h := newPost(t)
	asked := []string{}
	status := 200
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		w.WriteHeader(status)
		// SHA-1 of "correct horse battery" and one line of padding.
		fmt.Fprint(w, "0000000000000000000000000000000000A:0\r\n")
	}))
	defer s.Close()
	change := object{"password": peoplePassword, "newPassword": "correct horse battery"}
	h.want(204, "", "view", "PUT", "/account/password", change, nil)
	if len(asked) != 0 {
		t.Error("off means that nothing leaves the server")
	}
	h.setting(object{"security.leakCheck": true, "security.leakUrl": s.URL + "/range/"})
	h.want(422, "invalid newPassword=has_exchange", "mgr", "PUT", "/account/password", object{"password": peoplePassword, "newPassword": "Test-IX 2026!"}, nil)
	h.want(204, "", "mgr", "PUT", "/account/password", change, nil)
	if len(asked) != 1 || len(asked[0]) != len("/range/")+5 {
		t.Errorf("asked %q", asked)
	}
	status = 503
	h.want(204, "", "both", "PUT", "/account/password", change, nil) // a silent service is no reason to refuse
	if _, _, err := h.ID.Login(context.Background(), identity.Attempt{Username: "both", Password: "correct horse battery"}); err != nil {
		t.Error(err)
	}
}

package api

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// Old notes are no news, also for somebody whose last look at the member came
// with the import and lies years back.
func TestQueueLeavesOldNotesOut(t *testing.T) {
	h := newPost(t)
	unread := func() (n int) {
		t.Helper()
		var q struct{ Groups []queueGroup }
		h.want(200, "", "staff", "GET", "/home/queue", nil, &q)
		for _, g := range q.Groups {
			if g.Kind == "note_unread" {
				n = g.Total
			}
		}
		return n
	}
	h.want(200, "", "op", "POST", "/members/2/notes", object{"title": "Contract", "body": "Text", "internal": true}, nil)
	h.sql(`INSERT INTO member_note_reads (user_id, member_id, read_at) VALUES (6,2,'2022-06-01T00:00:00Z')`)
	if n := unread(); n != 1 {
		t.Errorf("%d new notes", n)
	}
	h.sql(`UPDATE member_notes SET updated_at = ?`, platformStamp(platformNow().Add(-31*24*time.Hour)))
	if n := unread(); n != 0 {
		t.Errorf("%d notes older than a month", n)
	}
}

// The home page of a member names what the exchange has shared with it until
// the reader has opened it.
func TestMemberHomeNamesNewMessages(t *testing.T) {
	h := newPost(t)
	type task struct {
		Kind, Title string
		Count       int
	}
	look := func(user string) task {
		t.Helper()
		var r struct{ Tasks []task }
		h.want(200, "", user, "GET", "/home/member", nil, &r)
		if i := slices.IndexFunc(r.Tasks, func(x task) bool { return x.Kind == "message" }); i > 0 {
			t.Errorf("not the first entry: %+v", r.Tasks)
		} else if i < 0 {
			return task{}
		}
		return r.Tasks[0]
	}
	write := func(title string, internal bool) (n MemberNote) {
		t.Helper()
		h.want(200, "", "op", "POST", "/members/2/notes", object{"title": title, "body": "Text", "internal": internal}, &n)
		return n
	}
	write("Only for staff", true)
	if got := look("view"); got != (task{}) {
		t.Errorf("a member hears of an internal note: %+v", got)
	}
	first := write("Move of a rack", false)
	h.sql(`UPDATE member_notes SET updated_at = '2020-01-01T00:00:00Z' WHERE id = ?`, first.ID)
	write("New prices", false)
	for _, user := range []string{"view", "mgr"} {
		if got := look(user); got != (task{"message", "New prices", 2}) {
			t.Errorf("%s: %+v", user, got)
		}
	}
	h.sql(`UPDATE sessions SET actor_id = 1 WHERE user_id = 3`)
	h.want(204, "", "view", "POST", "/members/2/notes/read", nil, nil)
	h.sql(`UPDATE sessions SET actor_id = NULL WHERE user_id = 3`)
	if got := look("view"); got.Count != 2 {
		t.Errorf("read by an operator who uses the account: %+v", got)
	}
	h.want(204, "", "view", "POST", "/members/2/notes/read", nil, nil)
	if got := look("view"); got != (task{}) {
		t.Errorf("after reading: %+v", got)
	}
	if got := look("mgr"); got.Count != 2 {
		t.Errorf("somebody else has read them: %+v", got)
	}
}

// Whoever cannot sign in for a member any more gets no mail about it.
func TestSharedNotesReachManagersOnly(t *testing.T) {
	h := newPost(t)
	h.setting(object{"notify.notesTo": []string{"desk@example.net"}})
	h.sql(`INSERT INTO users (id,username,email,disabled,prefs) VALUES (20,'gone','gone@example.net',1,'{}'),(21,'wang','wang@example.net',0,'{"language":"zh"}'); INSERT INTO memberships (user_id,member_id,role) VALUES (20,2,'manager'),(21,2,'manager')`)
	in := object{"title": "Prices", "body": "Text", "internal": false}
	h.want(200, "", "op", "POST", "/members/2/notes", in, nil)
	h.expect("shared", "desk@example.net Note on Example: Prices", "m@example.net Message from Test IX: Prices", "wang@example.net Test IX 发来消息：Prices")
	h.sql(`UPDATE members SET left_on = '2020-01-01' WHERE id = 2`)
	h.want(200, "", "op", "POST", "/members/2/notes", in, nil)
	h.expect("after the member has left", "desk@example.net Note on Example: Prices")
}

// Whoever writes the message needs no mail about it, and somebody with several
// members is told where to look: the link opens the one chosen last.
func TestSharedNoteLetters(t *testing.T) {
	h := newPost(t)
	h.sql(`INSERT INTO memberships (user_id,member_id,role) VALUES (1,2,'manager'); INSERT INTO users (id,username,email,prefs) VALUES (22,'twice','twice@example.net','{}'); INSERT INTO memberships (user_id,member_id,role) VALUES (22,2,'manager'),(22,3,'viewer')`)
	h.want(200, "", "op", "POST", "/members/2/notes", object{"title": "Prices", "body": "Text", "internal": false}, nil)
	h.drain()
	for to, several := range map[string]bool{"m@example.net": false, "twice@example.net": true} {
		if m := h.letter(to, "Message from"); strings.Contains(m.Text, "choose Example in the menu") != several {
			t.Errorf("%s: %s", to, m.Text)
		}
	}
	h.expect("all", "m@example.net Message from Test IX: Prices", "staff@example.net Note on Example: Prices", "twice@example.net Message from Test IX: Prices")
}

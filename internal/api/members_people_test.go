package api

import (
	"strings"
	"testing"
)

func TestMembersTags(t *testing.T) {
	h := membersHarness(t)
	var tag MemberTag
	var bad failure
	if c := membersAsk(h, "op", "POST", "/member-tags", membersObj{"label": "Content & CDN"}, &tag); c != 200 || tag.Slug != "content-cdn" {
		t.Fatalf("create: %d %+v", c, tag)
	}
	if c := membersAsk(h, "op", "POST", "/member-tags", membersObj{"slug": "CONTENT   cdn!", "label": "Other"}, &bad); c != 422 || bad.Error.Fields["slug"] != "taken" {
		t.Errorf("two spellings of one slug: %d %v", c, bad.Error.Fields)
	}
	if c := membersAsk(h, "op", "POST", "/member-tags", membersObj{"label": "云服务"}, &bad); c != 422 || bad.Error.Fields["slug"] != "required" {
		t.Errorf("label without Latin letters needs a slug: %d %v", c, bad.Error.Fields)
	}
	h.call("op", "POST", "/member-tags", membersObj{"slug": "cloud", "label": "云服务", "internal": true}, nil)
	var m Member
	if c := membersAsk(h, "op", "PUT", "/members/2/tags", membersObj{"tagIds": []int{1, 2, 2}}, &m); c != 200 || len(m.Tags) != 2 {
		t.Errorf("assign: %d %+v", c, m.Tags)
	}
	h.call("op", "PUT", "/members/2/tags", membersObj{"tagIds": []int{2, 1}}, nil) // same set: nothing to log
	if c := membersAsk(h, "op", "PUT", "/members/2/tags", membersObj{"tagIds": []int{1, 77}}, &bad); c != 422 || bad.Error.Fields["tagIds"] != "missing" {
		t.Errorf("unknown tag: %d", c)
	}
	if membersAsk(h, "op", "GET", "/members/2", nil, &m); len(m.Tags) != 2 {
		t.Errorf("a refused change must keep the old tags: %+v", m.Tags)
	}
	var p Page[MemberTag]
	if membersAsk(h, "op", "GET", "/member-tags?sort=-members", nil, &p); p.Total != 2 || p.Items[0].Members != 1 {
		t.Errorf("list: %+v", p)
	}
	if c := h.call("op", "DELETE", "/member-tags/1", nil, nil); c != 204 {
		t.Errorf("delete: %d", c)
	}
	if membersAsk(h, "op", "GET", "/members/2", nil, &m); len(m.Tags) != 1 {
		t.Errorf("deleting a tag must unlink it: %+v", m.Tags)
	}
	var n int
	if h.DB.QueryRow(`SELECT count(*) FROM audit_log WHERE entity = 'member' AND member_id = 2`).Scan(&n); n != 1 {
		t.Errorf("%d log entries for one change of tags", n)
	}
}

func TestMembersNotes(t *testing.T) {
	h := membersHarness(t)
	var bad failure
	if c := membersAsk(h, "op", "POST", "/members/2/notes", membersObj{"title": "", "body": " "}, &bad); c != 422 || bad.Error.Fields["title"] != "required" || bad.Error.Fields["body"] != "required" || bad.Error.Fields["internal"] != "required" {
		t.Errorf("validation: %d %v", c, bad.Error.Fields)
	}
	if c := h.call("op", "POST", "/members/99/notes", membersObj{"title": "a", "body": "b", "internal": true}, nil); c != 404 {
		t.Errorf("note on a missing member: %d", c)
	}
	var secret, open MemberNote
	membersAsk(h, "op", "POST", "/members/2/notes", membersObj{"title": "Late payer", "body": "Call first", "internal": true, "pinned": true}, &secret)
	membersAsk(h, "op", "POST", "/members/2/notes", membersObj{"title": "Works & <b>noise</b>", "body": "Friday", "internal": false}, &open)
	if !secret.Internal || !secret.Pinned || secret.Author != "op" || open.Internal || open.Unread {
		t.Errorf("created: %+v %+v", secret, open)
	}
	var p Page[MemberNote]
	if membersAsk(h, "op", "GET", "/members/2/notes", nil, &p); p.Total != 2 || p.Items[0].ID != secret.ID {
		t.Errorf("staff list: %+v", p)
	}
	if membersAsk(h, "view", "GET", "/members/2/notes", nil, &p); p.Total != 1 || p.Items[0].ID != open.ID || !p.Items[0].Unread || p.Items[0].Author != "" {
		t.Errorf("member list: %+v", p)
	}
	h.call("view", "POST", "/members/2/notes/read", nil, nil)
	if membersAsk(h, "view", "GET", "/members/2/notes", nil, &p); p.Items[0].Unread {
		t.Error("still unread after reading")
	}
	if membersAsk(h, "mgr", "GET", "/members/2/notes", nil, &p); !p.Items[0].Unread {
		t.Error("one person reading must not mark it read for another")
	}
	// Saving twice must not escape anything, and pinning is not news.
	path := "/member-notes/2"
	membersAsk(h, "op", "PUT", path, membersObj{"title": open.Title, "body": open.Body, "internal": false, "pinned": true}, &open)
	if membersAsk(h, "view", "GET", "/members/2/notes", nil, &p); open.Title != "Works & <b>noise</b>" || p.Items[0].Unread {
		t.Errorf("after pinning: %+v", p.Items[0])
	}
	h.membersExec(`UPDATE member_note_reads SET read_at = '2026-01-01T00:00:00.000Z'; UPDATE member_notes SET updated_at = '2025-01-01T00:00:00.000Z'`)
	h.call("op", "PUT", "/member-notes/1", membersObj{"title": secret.Title, "body": secret.Body, "internal": false, "pinned": true}, nil)
	if membersAsk(h, "view", "GET", "/members/2/notes", nil, &p); p.Total != 2 || !p.Items[0].Unread {
		t.Errorf("sharing a note makes it news for the member: %+v", p)
	}
	if c := h.call("op", "DELETE", "/member-notes/1", nil, nil); c != 204 {
		t.Errorf("delete: %d", c)
	}
}

func TestMembersContacts(t *testing.T) {
	h := membersHarness(t)
	var bad failure
	var added struct{ Added []string }
	if membersAsk(h, "op", "POST", "/contact-groups/defaults", membersObj{"names": []string{"Billing", "Technical", " "}}, &bad); bad.Error.Fields["names"] != "required" {
		t.Errorf("blank default: %+v", bad)
	}
	membersAsk(h, "op", "POST", "/contact-groups/defaults", membersObj{"names": []string{"Billing", "Technical"}}, &added)
	if membersAsk(h, "op", "POST", "/contact-groups/defaults", membersObj{"names": []string{"Billing", "Admin"}}, &added); len(added.Added) != 1 || added.Added[0] != "Admin" {
		t.Errorf("defaults twice: %+v", added)
	}
	if c := membersAsk(h, "op", "POST", "/contact-groups", membersObj{"name": "Billing"}, &bad); c != 422 || bad.Error.Fields["name"] != "taken" {
		t.Errorf("duplicate group: %d %v", c, bad.Error.Fields)
	}
	if c := membersAsk(h, "op", "POST", "/contact-groups", membersObj{"name": "Spring meeting", "kind": "No spaces", "maxPerMember": -1}, &bad); c != 422 || bad.Error.Fields["kind"] != "code" || bad.Error.Fields["maxPerMember"] != "range" {
		t.Errorf("group validation: %d %v", c, bad.Error.Fields)
	}
	h.call("op", "POST", "/contact-groups", membersObj{"name": "Spring meeting", "kind": "Meeting"}, nil)           // 5, staff only; "Billing" above used up a number
	h.call("op", "POST", "/contact-groups", membersObj{"name": "Old role", "active": false}, nil)                   // 6
	h.call("op", "PUT", "/contact-groups/1", membersObj{"name": "Billing", "kind": "role", "maxPerMember": 1}, nil) // one per member

	var groups Page[MemberContactGroup]
	if membersAsk(h, "mgr", "GET", "/contact-groups", nil, &groups); groups.Total != 3 {
		t.Errorf("a manager sees %+v", groups)
	}
	var ann MemberContact
	if c := membersAsk(h, "op", "POST", "/contacts", membersObj{"memberId": 2, "name": "Ann", "email": "M@example.net", "notes": "Prefers calls", "groupIds": []int{1, 5}}, &ann); c != 200 || len(ann.Groups) != 2 || !ann.HasLogin || ann.Notes == "" {
		t.Fatalf("create: %d %+v", c, ann)
	}
	h.membersExec(`INSERT INTO contact_group_members VALUES (1,6)`)
	for body, code := range map[*membersObj]string{
		{"name": "Bo", "groupIds": []int{5}}: "groupIds=staff_only", {"name": "Bo", "notes": "x"}: "notes=staff_only", {"name": "Bo", "groupIds": []int{99}}: "groupIds=missing",
		{"name": "Bo", "groupIds": []int{1}}: "groupIds=group_full", {"name": "", "email": "x"}: "name=required",
	} {
		field, want, _ := strings.Cut(code, "=")
		if c := membersAsk(h, "mgr", "POST", "/contacts", *body, &bad); c != 422 || bad.Error.Fields[field] != want {
			t.Errorf("%v: %d %v, want %s", *body, c, bad.Error.Fields, code)
		}
	}
	var n int
	if h.DB.QueryRow(`SELECT count(*) FROM contacts`).Scan(&n); n != 1 {
		t.Errorf("a refused contact was stored: %d", n)
	}
	if c := membersAsk(h, "op", "POST", "/contacts", membersObj{"name": "Nobody"}, &bad); c != 422 || bad.Error.Fields["memberId"] != "required" {
		t.Errorf("contact without a member: %d", c)
	}
	if c := membersAsk(h, "op", "PUT", "/contacts/1", membersObj{"memberId": 3, "name": "Ann"}, &bad); c != 422 || bad.Error.Fields["memberId"] != "fixed" {
		t.Errorf("moving a contact: %d", c)
	}
	// The manager's edit keeps the note and the groups they cannot see.
	var seen MemberContact
	if c := membersAsk(h, "mgr", "PUT", "/contacts/1", membersObj{"name": "Ann B", "email": "m@example.net", "groupIds": []int{2}}, &seen); c != 200 || seen.Notes != "" || len(seen.Groups) != 1 || seen.Groups[0].Name != "Technical" {
		t.Errorf("edit by the manager: %d %+v", c, seen)
	}
	var p Page[MemberContact]
	if membersAsk(h, "op", "GET", "/contacts?q=ann&group=5", nil, &p); p.Total != 1 || p.Items[0].Notes != "Prefers calls" || len(p.Items[0].Groups) != 3 || p.Items[0].Name != "Ann B" {
		t.Errorf("after the manager's edit: %+v", p)
	}
	if membersAsk(h, "mgr", "GET", "/contacts?group=5", nil, &p); p.Total != 0 {
		t.Error("a manager found out about a staff group")
	}
	// Someone already in a group stays when the limit drops below the count.
	h.call("op", "POST", "/contacts", membersObj{"memberId": 2, "name": "Cy", "groupIds": []int{2}}, nil)
	h.call("op", "PUT", "/contact-groups/2", membersObj{"name": "Technical", "kind": "role", "maxPerMember": 1}, nil)
	if c := h.call("mgr", "PUT", "/contacts/1", membersObj{"name": "Ann", "groupIds": []int{2}}, nil); c != 200 {
		t.Errorf("grandfathered group member: %d", c)
	}
	if c := membersAsk(h, "op", "DELETE", "/contact-groups/2", nil, &bad); c != 409 || len(bad.Error.Details) != 2 {
		t.Errorf("delete of a used group: %d %+v", c, bad)
	}
	if c := h.call("mgr", "DELETE", "/contacts/1", nil, nil); c != 204 {
		t.Errorf("delete: %d", c)
	}
}

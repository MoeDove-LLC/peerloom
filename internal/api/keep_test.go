package api

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Nobody inherits the number of a deleted record, and with it what the older
// one left in histories, on letters and in the activity log.
func TestNewMemberSeesNothingOfADeletedOne(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", false)
	h.sql(`INSERT INTO members (id,name,short_name,display_name,kind) VALUES (4,'Gone Net','gone','Gone','full')`)
	h.act(1, patchBody{"action": "allocate", "memberId": 4, "notes": "for Gone"})
	if w, f := h.upload("op", 1, "contract.txt", "of Gone", "private=false"); w.Code != 201 || f.ID != 1 {
		t.Fatal(w.Code, w.Body)
	}
	h.act(1, patchBody{"action": "cease"})
	h.want(204, "op", "DELETE", "/members/4", patchBody{"confirm": "gone"}, nil)
	var next struct{ ID int64 }
	h.want(201, "op", "POST", "/members", patchBody{"name": "Next Net", "shortName": "next", "displayName": "Next", "kind": "full", "asn": 64599, "status": "normal", "peeringPolicy": "open"}, &next)
	if next.ID == 4 {
		t.Error("the next member has the number of the deleted one")
	}
	h.sql(`INSERT INTO memberships (user_id,member_id,role) SELECT 2, ?, 'viewer' WHERE NOT EXISTS (SELECT 1 FROM memberships WHERE user_id = 2 AND member_id = ?1)`, next.ID)
	h.sql(`UPDATE sessions SET member_id = ? WHERE user_id = 2`, next.ID)
	var mine struct{ Past []PatchPast }
	h.want(200, "mgr", "GET", "/patch/mine", nil, &mine)
	if len(mine.Past) != 0 {
		t.Errorf("cross-connects of the deleted member: %+v", mine.Past)
	}
	if c := h.get("mgr", "/patch/files/1").Code; c == 200 {
		t.Error("the file of the deleted member can be read")
	}
	var log Page[MemberEvent]
	h.want(200, "op", "GET", fmt.Sprintf("/members/%d/activity", next.ID), nil, &log)
	for _, e := range log.Items {
		if strings.Contains(e.Summary, "Gone") || e.Entity == "patch_port" {
			t.Errorf("activity of the deleted member: %+v", e)
		}
	}
	// The name stays readable where the port was.
	if past := h.past(1); len(past) != 1 || past[0].Member != "Gone" || past[0].MemberID != nil {
		t.Errorf("history of the port: %+v", past)
	}

	// PPP numbers are printed on letters.
	h.want(200, "op", "DELETE", "/patch/ports/6", nil, nil)
	h.want(200, "op", "POST", "/patch/panels/1/ports", patchBody{"count": 1, "state": "available"}, nil)
	var highest int64
	h.DB.QueryRow(`SELECT max(id) FROM patch_ports`).Scan(&highest)
	if highest != 7 {
		t.Errorf("the port after PPP-00006 is number %d", highest)
	}
}

// What somebody did stays under their name after the account is gone.
func TestDeletedPeopleStayInTheActivityLog(t *testing.T) {
	h := newPatchHarness(t)
	h.sql(`INSERT INTO users (id,username,name,email) VALUES (9,'leaver','Lea Ver','lea@example.net');
		INSERT INTO memberships (user_id,member_id,role) VALUES (9,1,'operator');
		INSERT INTO audit_log (actor_id,on_behalf_of,action,entity,entity_id,member_id,summary) VALUES (9,NULL,'update','member',2,2,'by Lea'),(1,9,'update','member',2,2,'for Lea');
		INSERT INTO documents (id,name,min_role,updated_at) VALUES (1,'D','viewer','2026-01-01T00:00:00Z');
		INSERT INTO document_versions (document_id,number,size,sha256,storage_key,uploaded_at) VALUES (1,1,1,'x','k','2026-01-01T00:00:00Z');
		INSERT INTO document_downloads (document_id,version,user_id,at) VALUES (1,1,9,'2026-01-02T00:00:00Z'),(1,1,1,'2026-01-03T00:00:00Z');
		DELETE FROM users WHERE id = 9`)
	var log Page[AuditEntry]
	h.want(200, "op", "GET", "/audit?actor=LEAVER", nil, &log)
	if log.Total != 2 || log.Items[1].Actor != "leaver" || log.Items[1].ActorName != "Lea Ver" || log.Items[0].OnBehalfOf != "leaver" {
		t.Errorf("activity: %+v", log)
	}
	var filters struct{ Actors []string }
	h.want(200, "op", "GET", "/audit/filters", nil, &filters)
	if !slices.Contains(filters.Actors, "leaver") {
		t.Errorf("filter: %v", filters.Actors)
	}
	var events Page[MemberEvent]
	h.want(200, "op", "GET", "/members/2/activity", nil, &events)
	if len(events.Items) != 2 || events.Items[1].Actor != "Lea Ver" || events.Items[0].Behalf != "Lea Ver" {
		t.Errorf("member page: %+v", events)
	}
	var people Page[struct {
		Username, Name string
		Times          int
	}]
	h.want(200, "op", "GET", "/documents/1/downloads", nil, &people)
	if people.Total != 2 || len(people.Items) != 2 || people.Items[1].Username != "leaver" || people.Items[1].Name != "Lea Ver" {
		t.Errorf("downloads: %+v", people)
	}
}

// Whoever deletes a member is told what goes with it. A new table that refers
// to members needs a line in membersHoldings or a reason here.
func TestOffboardingNamesEverything(t *testing.T) {
	quiet := map[string]string{
		"audit_log.member_id":               "stays; nobody gets the number again",
		"irr_asns.member_id":                "copied from the routing registries",
		"irr_prefixes.member_id":            "copied from the routing registries",
		"irr_runs.member_id":                "copied from the routing registries",
		"irr_jobs.member_id":                "a refresh in progress",
		"login_events.member_id":            "goes with the account; otherwise the sign-in stays",
		"member_note_reads.actor_member_id": "marks of what somebody has read",
		"member_watches.member_id":          "who among the operators hears about its notes",
		"outbox_mails.member_id":            "the letter stays in the list, without the link to the member",
		"member_note_reads.member_id":       "marks of what somebody has read",
		"peeringdb_refused.member_id":       "who shall not get access through PeeringDB",
		"sessions.actor_member_id":          "ends with the membership",
		"sessions.member_id":                "ends with the membership",
		"users.default_member_id":           "chosen again at the next sign-in",
	}
	h := newHarness(t)
	rs, err := h.DB.Query(`SELECT t.name || '.' || c.name FROM sqlite_master t JOIN pragma_table_info(t.name) c WHERE t.type = 'table' AND (c.name = 'member_id' OR EXISTS (SELECT 1 FROM pragma_foreign_key_list(t.name) f WHERE f."table" = 'members' AND f."from" = c.name)) ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	for rs.Next() {
		var column string
		if err := rs.Scan(&column); err != nil {
			t.Fatal(err)
		}
		table, name, _ := strings.Cut(column, ".")
		named := slices.ContainsFunc(membersHoldings, func(x struct {
			kind   string
			blocks bool
			query  string
		}) bool {
			return regexp.MustCompile(`(FROM|JOIN) `+table+`\b`).MatchString(x.query) && regexp.MustCompile(`\b`+name+` = \?1`).MatchString(x.query)
		})
		if _, ok := quiet[column]; ok == named {
			t.Errorf("%s: named %v, excused %v", column, named, ok)
		}
	}
}

// The day after a leave date nobody could sign in and correct it, so the
// exchange's own member gets none while operators belong to it.
func TestOperatorsAreNotLockedOutByADate(t *testing.T) {
	h := newPatchHarness(t)
	h.refused(422, "leftOn", "has_operators", "PATCH", "/members/1", patchBody{"version": 1, "leftOn": "2099-12-31"})
	h.refused(422, "leftOn", "has_operators", "PATCH", "/members/1", patchBody{"version": 1, "leftOn": patchToday()})
	h.sql(`INSERT INTO members (id,name,short_name,display_name,kind,left_on) VALUES (9,'Old IX','oldix','Old IX','internal','2099-12-31')`)
	h.refused(422, "role", "operator_leaving", "POST", "/users/3/memberships", patchBody{"memberId": 9, "role": "operator"})
	h.want(200, "op", "POST", "/users/3/memberships", patchBody{"memberId": 9, "role": "viewer"}, nil)
	h.want(200, "op", "PATCH", "/members/9", patchBody{"version": 1, "leftOn": "2098-12-31"}, nil)
}

// Whoever reads the list must be able to tell what a deletion destroys from
// what outlives it, and the log must not say the latter was removed.
func TestOffboardingTellsWhatStays(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", false)
	h.sql(`INSERT INTO members (id,name,short_name,display_name,kind,reseller_id,left_on) VALUES (4,'Gone Net','gone','Gone','full',NULL,NULL),(5,'Was Resold','resold','Resold','full',4,'2020-01-01');
		INSERT INTO document_folders (id,member_id,name) VALUES (1,4,'Contracts');
		INSERT INTO documents (id,member_id,folder_id,name,min_role,updated_at) VALUES (1,4,1,'Contract.pdf','viewer','2026-01-01T00:00:00Z');
		INSERT INTO tags (id,slug,label) VALUES (1,'vip','VIP'); INSERT INTO member_tags (member_id,tag_id) VALUES (4,1);
		INSERT INTO invitations (member_id,email,name,role,digest,created_at,sent_at,expires_at) VALUES (4,'x@example.net','X','viewer','d','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','2099-01-01T00:00:00Z')`)
	h.act(1, patchBody{"action": "allocate", "memberId": 4})
	h.act(1, patchBody{"action": "cease"})
	var out struct {
		Items     []MemberHolding
		CanDelete bool
	}
	h.want(200, "op", "GET", "/members/4/offboarding", nil, &out)
	var got []string
	for _, x := range out.Items {
		got = append(got, fmt.Sprint(x.Kind, " ", x.Stays, " ", x.Items[0].Label, " ", x.Items[0].State))
	}
	want := []string{"document false Contract.pdf ", "document_folder false Contracts ", "invitation false x@example.net ", "tag false VIP ",
		"resold_before true Was Resold left,unlinked", "past_cross_connect true A F1 stays_with_port"}
	if !slices.Equal(got, want) || !out.CanDelete {
		t.Errorf("got %q\nwant %q", got, want)
	}
	h.want(204, "op", "DELETE", "/members/4", patchBody{"confirm": "gone"}, nil)
	var log, left string
	h.DB.QueryRow(`SELECT changes FROM audit_log WHERE entity = 'member' AND action = 'delete'`).Scan(&log)
	for _, kind := range []string{"document", "document_folder", "invitation", "tag"} {
		if !strings.Contains(log, `"removed.`+kind+`":[1,null]`) {
			t.Errorf("the log does not count %s: %s", kind, log)
		}
	}
	if strings.Contains(log, "removed.resold_before") || strings.Contains(log, "removed.past_cross_connect") {
		t.Errorf("the log calls removed what stays: %s", log)
	}
	h.DB.QueryRow(`SELECT (SELECT count(*) FROM documents) || (SELECT count(*) FROM document_folders) || (SELECT count(*) FROM invitations) || ' ' || (SELECT count(*) FROM members WHERE id = 5 AND reseller_id IS NULL) || (SELECT count(*) FROM patch_history WHERE member_name = 'Gone')`).Scan(&left)
	if left != "000 11" {
		t.Errorf("after the deletion: %s", left)
	}
}

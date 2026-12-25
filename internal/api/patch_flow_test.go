package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/mail"
)

func (h *patchHarness) past(id int64) []PatchPast {
	h.t.Helper()
	var p struct{ Items []PatchPast }
	h.want(200, "op", "GET", fmt.Sprintf("/patch/ports/%d/history", id), nil, &p)
	return p.Items
}

func TestPatchCeaseLeavesNothingBehind(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	h.act(1, patchBody{"action": "allocate", "memberId": 2, "switchPortId": 1, "notes": "public *words*  <b> & more", "privateNotes": "private words", "ownedBy": "member", "coloBillingRef": "B1", "ticketRef": "TICKET-1", "chargeable": "yes", "description": "for A"})
	h.act(1, patchBody{"action": "connect", "coloCircuitRef": "XC1"})
	_, shared := h.upload("op", 1, "test.txt", "shared", "private=false")
	_, hidden := h.upload("op", 1, "test.txt", "hidden") // the same name twice is fine
	code := h.code(1)
	h.want(200, "op", "POST", "/patch/ports/1/mail/info", patchBody{"to": []string{"noc@example.net"}, "subject": "s", "text": "t"}, nil)

	p := h.act(1, patchBody{"action": "cease", "privateNotes": "private words, removed by Ann"})
	if p.State != "available" || p.MemberID != nil || p.SwitchPortID != nil || p.PairID == nil || p.Files != 0 || p.Notes+p.PrivateNotes+p.Description+p.ColoCircuitRef+p.ColoBillingRef+p.TicketRef != "" || p.OwnedBy != nil || p.Chargeable != "half" || p.AssignedOn != nil || p.ConnectedOn != nil || h.code(1) != "" {
		t.Errorf("after the cease: %+v", p)
	}
	lead, second := h.past(1), h.past(2)
	if len(lead) != 1 || len(second) != 1 || second[0].Lead == nil || *second[0].Lead != lead[0].ID || second[0].Was.Reference != "PPP-00002" {
		t.Fatalf("history rows: %+v / %+v", lead, second)
	}
	was := lead[0].Was
	if lead[0].Member != "Example" || lead[0].SwitchPort != "swi1 :: e1" || was.State != "connected" || was.Name != "F1/F2" || was.Notes != "public *words*  <b> & more" || was.PrivateNotes != "private words, removed by Ann" || was.CeasedOn != patchToday() || was.Chargeable != "yes" || *was.OwnedBy != "member" {
		t.Errorf("snapshot: %+v", lead[0])
	}
	if f := lead[0].Files; len(f) != 2 || f[0].Private || !f[1].Private || len(second[0].Files) != 2 || len(lead[0].Mails) != 1 {
		t.Errorf("archived files: %+v", f)
	}

	// The port goes to member 3. Give "view" an account there to look around.
	h.act(1, patchBody{"action": "allocate", "memberId": 3})
	h.sql(`UPDATE sessions SET member_id = 3 WHERE user_id = 3; UPDATE memberships SET member_id = 3 WHERE user_id = 3`)
	next := h.get("view", "/patch/mine/1").Body.String()
	for _, old := range []string{"words", "test.txt", "XC1", "B1", "for A", "Example"} {
		if strings.Contains(next, old) {
			t.Errorf("the next member can read %q: %s", old, next)
		}
	}
	for path, want := range map[string]int{fmt.Sprintf("/patch/files/%d", shared.ID): 404, fmt.Sprintf("/patch/files/%d", hidden.ID): 404, fmt.Sprintf("/patch/mine/past/%d", lead[0].ID): 404, "/patch/ports/1/letter": 200} {
		if got := h.get("view", path).Code; got != want {
			t.Errorf("next member, %s: %d, want %d", path, got, want)
		}
	}
	if r := h.check(1, code).Result; r != "invalid" {
		t.Errorf("the old letter is %s", r)
	}
	if rec, _ := h.upload("op", 1, "test.txt", "new"); rec.Code != 201 {
		t.Errorf("a name used before should work: %d", rec.Code)
	}
	// Member 2 keeps a record of its own past connection, without private parts.
	var mine struct{ Current, Past []PatchOwn }
	h.want(200, "mgr", "GET", "/patch/mine", nil, &mine)
	if len(mine.Current) != 0 || len(mine.Past) != 1 || mine.Past[0].State != "ceased" {
		t.Fatalf("own past: %+v", mine)
	}
	past := h.get("mgr", fmt.Sprintf("/patch/mine/past/%d", lead[0].ID))
	if past.Code != 200 || strings.Contains(past.Body.String(), "private words") || strings.Contains(past.Body.String(), "TICKET") || strings.Count(past.Body.String(), "test.txt") != 1 {
		t.Errorf("own past: %d %s", past.Code, past.Body)
	}
	if got := h.get("mgr", fmt.Sprintf("/patch/files/%d", shared.ID)); got.Code != 200 || got.Body.String() != "shared" {
		t.Errorf("own archived file: %d", got.Code)
	}
	if got := h.get("mgr", fmt.Sprintf("/patch/files/%d", hidden.ID)).Code; got != 404 {
		t.Errorf("own archived private file: %d", got)
	}
}

func TestPatchCorrect(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	h.act(1, patchBody{"action": "allocate", "memberId": 2, "notes": "keep", "on": "2026-01-10"})
	const path = "/patch/ports/2" // either strand leads to the pair
	h.refused(400, "", "bad_json", "PATCH", path, patchBody{"state": "connected"})
	h.refused(400, "", "bad_json", "PATCH", path, patchBody{"memberId": 3})
	h.refused(422, "switchPortId", "other_member", "PATCH", path, patchBody{"switchPortId": 2, "description": "lost"})
	h.refused(422, "connectedOn", "date_order", "PATCH", path, patchBody{"connectedOn": "2026-01-09"})
	h.refused(422, "assignedOn", "required", "PATCH", path, patchBody{"assignedOn": nil})
	var p PatchPort
	h.want(200, "op", "PATCH", path, patchBody{"coloBillingRef": " B-7 ", "switchPortId": 1}, &p)
	if p.ID != 1 || p.ColoBillingRef != "B-7" || p.Notes != "keep" || p.Description != "" || p.SwitchPort != "e1" || *p.AssignedOn != "2026-01-10" {
		t.Errorf("only the sent fields should change: %+v", p)
	}
	// What members can read may not wait on a free port for the next member.
	h.refused(422, "notes", "not_allocated", "PATCH", "/patch/ports/3", patchBody{"notes": "for somebody"})
	h.refused(409, "", "inconsistent", "PATCH", "/patch/ports/3", patchBody{"switchPortId": 3})
	h.act(3, patchBody{"action": "allocate", "internalUse": true})
	h.refused(409, "", "inconsistent", "PATCH", "/patch/ports/3", patchBody{"internalUse": false})
	// A record imported in a bad state can still be corrected step by step.
	h.sql(`UPDATE patch_ports SET state = 'connected', internal_use = 0 WHERE id = 5`)
	h.want(200, "op", "PATCH", "/patch/ports/5", patchBody{"description": "imported"}, &p)
	if !slices.Equal(p.Problems, []string{"in_use_without_member"}) || !slices.Contains(p.Attention, "inconsistent") {
		t.Errorf("imported problem: %v %v", p.Problems, p.Attention)
	}
	var list Page[PatchPort]
	h.want(200, "op", "GET", "/patch/ports?attention=1&sort=stateChangedOn", nil, &list)
	if list.Total != 3 {
		t.Errorf("%d ports need attention", list.Total)
	}
}

func TestPatchList(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	h.panel("B", false)
	h.act(1, patchBody{"action": "allocate", "memberId": 2, "switchPortId": 1, "connected": true, "coloCircuitRef": "XC_100%", "privateNotes": "long text"})
	h.act(7, patchBody{"action": "allocate", "memberId": 3})
	h.act(7, patchBody{"action": "request_cease"})
	for query, want := range map[string]int{
		"": 9, "q=PPP-00002": 1, "q=ppp-1": 1, "q=PPP-9999": 0, "q=xc_100%25": 1, "q=x%25": 0, "q=swi1+e1": 1, "q=Example": 1, "member=3": 1, "state=connected": 1, "panel=2": 6, "facility=2": 0, "rack=1": 9, "cable=utp": 0,
		"free=now": 7, "free=soon": 1, "attention=1": 2, "sort=-member&size=1": 9,
	} {
		var p Page[PatchPort]
		h.want(200, "op", "GET", "/patch/ports?"+query, nil, &p)
		if p.Total != want || p.Items == nil {
			t.Errorf("%q: %d, want %d", query, p.Total, want)
		}
		for _, i := range p.Items {
			if i.PrivateNotes != "" || i.ID == 2 {
				t.Errorf("%q: row %+v", query, i)
			}
		}
	}
	h.sql(`UPDATE racks SET facility_id = 2 WHERE id = 1; UPDATE patch_panels SET rack_id = 2 WHERE name = 'B'; UPDATE racks SET facility_id = 1 WHERE id = 2; UPDATE switches SET rack_id = 3 - rack_id`)
	for sort, want := range map[string]string{"panel": "1 3 5 7 8", "-panel": "7 8 9 10 11", "facility": "7 8 9 10 11", "-facility": "1 3 5 7 8", "-member": "7 1 3 5 8", "-coloCircuitRef": "1 3 5 7 8", "-reference": "12 11 10 9 8", "nonsense": "1 3 5 7 8"} {
		var p Page[PatchPort]
		h.want(200, "op", "GET", "/patch/ports?size=5&sort="+sort, nil, &p)
		ids := []string{}
		for _, i := range p.Items {
			ids = append(ids, fmt.Sprint(i.ID))
		}
		if got := strings.Join(ids, " "); got != want {
			t.Errorf("sort %s: %s, want %s", sort, got, want)
		}
	}
	var c struct {
		Members     []struct{ ID int64 }
		SwitchPorts []struct {
			ID     int64
			UsedBy string
			Member string
		}
		Partners   []patchSlot
		Chargeable string
	}
	h.want(200, "op", "GET", "/patch/ports/8/choices", nil, &c)
	if len(c.SwitchPorts) != 4 || c.SwitchPorts[0].UsedBy != "PPP-00001" || c.SwitchPorts[1].Member != "Other" || c.SwitchPorts[1].UsedBy != "" || len(c.Partners) != 4 || c.Chargeable != "half" || len(c.Members) != 3 {
		t.Errorf("choices: %+v", c)
	}
}

func TestPatchPairs(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", false)
	h.panel("B", false)
	h.act(5, patchBody{"action": "reserve", "reason": "for later"})
	const path = "/patch/ports/1/pair"
	for partner, code := range map[int]string{1: "same_port", 7: "other_panel", 5: "not_free", 99: "gone"} {
		h.refused(422, "partnerId", code, "POST", path, patchBody{"partnerId": partner})
	}
	var p PatchPort
	h.act(1, patchBody{"action": "allocate", "memberId": 2})
	h.want(200, "op", "POST", path, patchBody{"partnerId": 2}, &p)
	if p.Name != "F1/F2" || p.State != "awaiting_xconnect" {
		t.Errorf("paired in use: %+v", p)
	}
	h.refused(422, "partnerId", "already_paired", "POST", path, patchBody{"partnerId": 3})
	h.refused(422, "partnerId", "already_paired", "POST", "/patch/ports/3/pair", patchBody{"partnerId": 2})
	h.want(200, "op", "POST", "/patch/ports/2/split", nil, &p)
	if p.ID != 1 || p.PairID != nil || p.MemberID == nil {
		t.Errorf("the lead keeps everything: %+v", p)
	}
	if s := h.port(2); s.State != "available" || s.ID != 2 || s.MemberID != nil {
		t.Errorf("the split strand: %+v", s)
	}
	h.refused(409, "", "not_paired", "POST", "/patch/ports/1/split", nil)
	h.act(3, patchBody{"action": "break", "reason": "water"})
	h.refused(409, "", "step_not_allowed", "POST", "/patch/ports/3/pair", patchBody{"partnerId": 4})
	var line struct {
		Events []struct{ Action, Who string }
	}
	h.want(200, "op", "GET", "/patch/ports/2/timeline", nil, &line)
	if len(line.Events) != 2 || line.Events[0].Action != "split" || line.Events[1].Action != "pair" || line.Events[0].Who != "op" {
		t.Errorf("both strands keep a trace: %+v", line)
	}
	// The database refuses the same mistakes from any other code.
	h.sql(`UPDATE patch_ports SET pair_of_id = 6 WHERE id = 4`)
	for name, q := range map[string]string{
		"member on a second strand": `UPDATE patch_ports SET member_id = 2 WHERE id = 4`, "switch port on a second strand": `UPDATE patch_ports SET switch_port_id = 3 WHERE id = 4`, "chain": `UPDATE patch_ports SET pair_of_id = 4 WHERE id = 2`,
		"lead becomes second": `UPDATE patch_ports SET pair_of_id = 2 WHERE id = 6`, "another panel": `UPDATE patch_ports SET pair_of_id = 7 WHERE id = 2`, "third strand": `UPDATE patch_ports SET pair_of_id = 6 WHERE id = 2`,
		"file on a second strand": `INSERT INTO patch_files (patch_port_id,name,media_type,size,sha256,uploaded_at) VALUES (4,'x','x',1,'x','x')`, "same number": `UPDATE patch_ports SET number = 1 WHERE id = 2`,
	} {
		if _, err := h.DB.Exec(q); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	h.sql(`UPDATE patch_ports SET state = 'reserved' WHERE id = 6`)
	if h.port(4).ID != 6 || h.port(4).State != "reserved" {
		t.Error("the second strand should lead to its pair")
	}
}

func TestPatchMove(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)                                                                                       // 1..6
	h.panel("B", false)                                                                                      // 7..12
	h.sql(`UPDATE patch_panels SET cable = 'mmf' WHERE id = (SELECT id FROM patch_panels WHERE name = 'B')`) // cannot take single-mode
	h.refused(409, "", "step_not_allowed", "POST", "/patch/ports/1/move", patchBody{"targetId": 3})
	h.act(1, patchBody{"action": "allocate", "memberId": 2, "switchPortId": 1, "notes": "n", "privateNotes": "mine", "coloBillingRef": "B1", "on": "2026-05-01"})
	h.act(3, patchBody{"action": "allocate", "memberId": 3})
	h.act(3, patchBody{"action": "request_cease"})
	h.upload("op", 1, "p.txt", "private")
	h.upload("op", 1, "s.txt", "shared", "private=false")
	const path = "/patch/ports/1/move"
	for _, c := range []struct {
		field, code string
		body        patchBody
	}{
		{"targetId", "not_free", patchBody{"targetId": 3}}, {"targetId", "same_port", patchBody{"targetId": 2}}, {"targetId", "gone", patchBody{"targetId": 99}}, {"targetId", "other_cable", patchBody{"targetId": 7, "secondId": 8}},
		{"secondId", "not_applicable", patchBody{"targetId": 5, "secondId": 8}},
	} {
		h.refused(422, c.field, c.code, "POST", path, c.body)
	}
	if h.port(3).Member != "Other" {
		t.Error("a refused move touched the target")
	}
	h.want(200, "op", "PATCH", "/patch/ports/5", patchBody{"privateNotes": "loose latch"}, nil)
	before := h.code(1)
	var p PatchPort
	h.want(200, "op", "POST", path, patchBody{"targetId": 5}, &p)
	if p.ID != 5 || p.Name != "F5/F6" || p.Member != "Example" || p.SwitchPort != "e1" || p.State != "awaiting_xconnect" || *p.AssignedOn != "2026-05-01" || p.Files != 2 || p.Notes != "n" || p.ColoBillingRef != "B1" || p.PrivateNotes != "mine\n\nloose latch" {
		t.Errorf("moved: %+v", p)
	}
	if old := h.port(1); old.State != "available" || old.MemberID != nil || old.Files != 0 || old.PairID == nil || h.code(1) != "" {
		t.Errorf("left behind: %+v", old)
	}
	past := h.past(1)
	if len(past) != 1 || past[0].Cause != "moved" || past[0].Was.MovedTo == nil || past[0].Was.MovedTo.Reference != "PPP-00005" || len(past[0].Files) != 0 || len(h.past(2)) != 1 {
		t.Errorf("trace: %+v", past)
	}
	// The reference on the old letter is wrong now, so it must stop working.
	if h.check(1, before).Result != "invalid" || h.check(5, before).Result != "invalid" || h.check(5, h.code(5)).Result != "valid" {
		t.Error("letters after a move")
	}

	h.sql(`UPDATE patch_panels SET cable = 'smf'`)
	h.refused(422, "secondId", "required", "POST", "/patch/ports/5/move", patchBody{"targetId": 7})
	h.refused(422, "secondId", "same_port", "POST", "/patch/ports/5/move", patchBody{"targetId": 7, "secondId": 7})
	h.refused(422, "secondId", "other_panel", "POST", "/patch/ports/5/move", patchBody{"targetId": 7, "secondId": 1})
	h.act(9, patchBody{"action": "prewire", "switchPortId": 3})
	h.want(200, "op", "POST", "/patch/ports/5/move", patchBody{"targetId": 9, "secondId": 10}, &p)
	if p.Name != "F3/F4" || p.Panel != "B" || p.SwitchPort != "e1" {
		t.Errorf("pair to two single ports: %+v", p)
	}
	h.act(11, patchBody{"action": "allocate", "memberId": 2})
	h.refused(422, "targetId", "already_paired", "POST", "/patch/ports/11/move", patchBody{"targetId": 1})
	h.want(200, "op", "POST", "/patch/ports/11/move", patchBody{"targetId": 7}, &p)
	var targets struct{ Targets []patchSlot }
	h.want(200, "op", "GET", "/patch/ports/7/targets", nil, &targets)
	if len(targets.Targets) != 3 || slices.ContainsFunc(targets.Targets, func(s patchSlot) bool { return s.Paired }) {
		t.Errorf("targets for a single port: %+v", targets)
	}
	h.sql(`UPDATE racks SET facility_id = 2 WHERE id = 2; UPDATE patch_panels SET rack_id = 2, active = 0 WHERE name = 'A'`)
	h.refused(422, "targetId", "panel_inactive", "POST", "/patch/ports/9/move", patchBody{"targetId": 1})
	h.sql(`UPDATE patch_panels SET active = 1`)
	h.refused(422, "targetId", "other_facility", "POST", "/patch/ports/9/move", patchBody{"targetId": 1})
}

func TestPatchDeletePort(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	h.act(1, patchBody{"action": "allocate", "memberId": 2})
	h.upload("op", 1, "a.txt", "a")
	h.refused(409, "", "port_in_use", "DELETE", "/patch/ports/2", nil)
	h.act(1, patchBody{"action": "cease"})
	h.refused(409, "", "confirm_name", "DELETE", "/patch/ports/1", nil)
	h.want(200, "op", "DELETE", "/patch/ports/1?confirm=F1/F2", nil, nil)
	h.want(404, "op", "GET", "/patch/ports/2", nil, nil)
	if files, _ := filepath.Glob(filepath.Join(h.FilesDir, "patch", "*", "*")); len(files) != 0 {
		t.Errorf("files left: %v", files)
	}
	h.act(3, patchBody{"action": "prewire", "switchPortId": 3})
	h.refused(409, "", "port_in_use", "DELETE", "/patch/ports/3", nil)
	h.want(404, "op", "DELETE", "/patch/ports/99", nil, nil)
}

func TestPatchFiles(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	if rec, _ := h.upload("op", 1, "a.txt", "a"); rec.Code != 409 {
		t.Errorf("file on a free port: %d", rec.Code)
	}
	h.act(1, patchBody{"action": "allocate", "memberId": 2})
	page := "<html><script>alert(1)</script>"
	rec, f := h.upload("op", 2, `..\..\测试 "报告".html`, page)
	if rec.Code != 201 || f.Name != `测试 "报告".html` || !f.Private || f.Type != "text/html; charset=utf-8" || f.Size != int64(len(page)) {
		t.Fatalf("upload: %d %+v", rec.Code, f)
	}
	d := h.get("op", fmt.Sprintf("/patch/files/%d", f.ID))
	for k, want := range map[string]string{"Content-Type": "application/octet-stream", "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "default-src 'none'; sandbox", "Cache-Control": "private, no-store", "Content-Disposition": `attachment; filename*=utf-8''%E6%B5%8B%E8%AF%95%20%22%E6%8A%A5%E5%91%8A%22.html`} {
		if got := d.Header().Get(k); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	if d.Body.String() != page {
		t.Error("content changed")
	}
	path := fmt.Sprintf("/patch/files/%d", f.ID)
	h.want(200, "op", "PATCH", path, patchBody{"private": false}, nil)
	if c := h.get("view", path).Code; c != 200 {
		t.Errorf("shared with the member: %d", c)
	}
	h.want(200, "op", "PATCH", path, patchBody{"private": true}, nil)
	if c := h.get("view", path).Code; c != 404 {
		t.Errorf("private again: %d", c)
	}
	h.refused(422, "private", "required", "PATCH", path, patchBody{})

	for name, want := range map[string]int{"": 422, "...": 422, "/": 422, "empty.txt": 422} {
		content := "x"
		if name == "empty.txt" {
			content = ""
		}
		if rec, _ := h.upload("op", 1, name, content); rec.Code != want {
			t.Errorf("name %q: %d", name, rec.Code)
		}
	}
	if rec, _ := h.upload("op", 1, "big.bin", strings.Repeat("x", PatchFileLimit+1)); rec.Code != 413 {
		t.Errorf("too large: %d", rec.Code)
	}
	cut := httptest.NewRequest("POST", "/patch/ports/1/files", strings.NewReader("--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.txt\"\r\n\r\nhalf of"))
	cut.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	cut.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie["op"]})
	w := httptest.NewRecorder()
	if h.h.ServeHTTP(w, cut); w.Code != 400 {
		t.Errorf("cut short: %d %s", w.Code, w.Body)
	}
	if n := h.port(1).Files; n != 1 {
		t.Errorf("%d files recorded", n)
	}
	stored := func() []string {
		files, _ := filepath.Glob(filepath.Join(h.FilesDir, "patch", "*", "*"))
		return files
	}
	if len(stored()) != 1 {
		t.Errorf("refused uploads left files: %v", stored())
	}

	// Files that lost their record are found, fresh ones and strangers are not.
	old := time.Now().Add(-2 * time.Hour)
	orphan, fresh, stranger := h.patchPath(strings.Repeat("ab", 16)), h.patchPath("ab"+strings.Repeat("c", 30)), filepath.Join(h.FilesDir, "patch", "ab", "readme")
	os.MkdirAll(filepath.Dir(orphan), 0o700)
	for _, p := range []string{orphan, fresh, stranger} {
		os.WriteFile(p, []byte("x"), 0o600)
	}
	os.Chtimes(orphan, old, old)
	os.Chtimes(stranger, old, old)
	os.Chtimes(stored()[0], old, old)
	for _, dry := range []bool{true, false, false} {
		found, err := h.PatchOrphans(context.Background(), dry)
		if _, gone := os.Stat(orphan); err != nil || (gone == nil) != dry || (len(found) > 0 && found[0] != orphan) {
			t.Errorf("dry %v: %v %v", dry, found, err)
		}
	}
	if d := h.get("op", path); d.Code != 200 {
		t.Errorf("a file in use was deleted: %d", d.Code)
	}

	os.Remove(stored()[0])
	var key string
	h.DB.QueryRow(`SELECT storage_key FROM patch_files WHERE id = ?`, f.ID).Scan(&key)
	os.Remove(h.patchPath(key))
	if d := h.get("op", path); d.Code != 410 {
		t.Errorf("stored file missing: %d", d.Code)
	}
	h.want(200, "op", "DELETE", path, nil, nil) // the record can still go
	h.want(404, "op", "DELETE", path, nil, nil)
}

func TestPatchLetter(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	h.act(1, patchBody{"action": "allocate", "memberId": 2})
	code := h.code(1)
	if len(code) != 25 || strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789") != "" {
		t.Fatalf("code %q", code)
	}
	pdf := h.get("view", "/patch/ports/2/letter")
	if pdf.Code != 200 || pdf.Header().Get("Content-Type") != "application/pdf" || pdf.Header().Get("Content-Disposition") != "attachment; filename=LoA-PPP-00001-"+patchToday()+".pdf" ||
		!bytes.Contains(pdf.Body.Bytes(), []byte("https://ix.example.net/patch-panel-port/1/loa/verify/"+code)) {
		t.Errorf("letter: %d %v", pdf.Code, pdf.Header())
	}
	if d := h.get("view", "/patch/ports/1/letter?inline").Header().Get("Content-Disposition"); !strings.HasPrefix(d, "inline") {
		t.Errorf("inline: %s", d)
	}
	ok := h.check(1, code)
	if ok.Result != "valid" || ok.Reference != "PPP-00001" || ok.Rack != "CAGE-7/1 (R1)" || ok.Panel != "colo-A (A)" || ok.Port != "F1/F2" || ok.DuplexNumber != 1 || ok.Facility != "North" {
		t.Errorf("valid letter: %+v", ok)
	}
	// The letter names the member as it is registered, not by its short name.
	set, err := loadPatchSettings(t.Context(), h.DB)
	if err != nil {
		t.Fatal(err)
	}
	p, err := getPatchPort(t.Context(), h.DB, 1)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := h.patchLetter(p, set, nil); err != nil || l.Member != "Example Net" {
		t.Errorf("letter for %q: %v", l.Member, err)
	}
	raw := h.get("", "/patch/letters/1/"+code)
	if strings.Contains(raw.Body.String(), "Example") || raw.Header().Get("X-Robots-Tag") == "" {
		t.Errorf("the page must not name the member: %s", raw.Body)
	}
	// Every wrong address gets the same answer, so ports cannot be counted.
	wrong := h.get("", "/patch/letters/1/"+strings.Repeat("A", 25)).Body.String()
	for _, path := range []string{"/patch/letters/99/" + code, "/patch/letters/2/" + code, "/patch/letters/3/x", "/patch/letters/zero/" + code} {
		if got := h.get("", path); got.Code != 200 || got.Body.String() != wrong {
			t.Errorf("%s: %d %s", path, got.Code, got.Body)
		}
	}
	if strings.Contains(wrong, "PPP") || !strings.Contains(wrong, `"invalid"`) {
		t.Errorf("wrong code: %s", wrong)
	}

	// Sixty days are enough on the last day, and too many on the next.
	day := func(n int) string { return time.Now().UTC().AddDate(0, 0, -n).Format(time.DateOnly) }
	for age, want := range map[int]string{60: "valid", 61: "expired"} {
		h.sql(`UPDATE patch_ports SET loa_issued_on = ? WHERE id = 1`, day(age))
		if got := h.check(1, code).Result; got != want {
			t.Errorf("after %d days: %s", age, got)
		}
	}
	h.sql(`UPDATE patch_ports SET loa_issued_on = ? WHERE id = 1`, day(61))
	if c := h.get("view", "/patch/ports/1/letter").Code; c != 409 {
		t.Errorf("expired letter for the member: %d", c)
	}
	if p := h.port(1); !slices.Contains(p.Attention, "letter_expired") {
		t.Errorf("attention: %v", p.Attention)
	}
	h.refused(409, "", "letter_expired", "POST", "/patch/ports/1/mail/letter", patchBody{"to": []string{"a@example.net"}, "subject": "s", "text": "t", "attachLetter": true})
	h.sql(`UPDATE patch_ports SET loa_issued_on = NULL, assigned_on = ? WHERE id = 1`, day(61)) // imported without an issue date
	if got := h.check(1, code).Result; got != "expired" {
		t.Errorf("counted from the assignment: %s", got)
	}
	h.want(200, "op", "POST", "/patch/ports/1/letter", nil, nil)
	if h.check(1, code).Result != "invalid" || h.check(1, h.code(1)).Result != "valid" {
		t.Error("a new letter should replace the old one")
	}

	patchChecks = &patchLimiter{limit: 30}
	h.act(1, patchBody{"action": "connect", "coloCircuitRef": "x"})
	if got := h.check(1, h.code(1)).Result; got != "connected" {
		t.Errorf("connected: %s", got)
	}
	if c := h.get("view", "/patch/ports/1/letter").Code; c != 409 {
		t.Errorf("letter of a connected port for the member: %d", c)
	}
	if c := h.get("op", "/patch/ports/1/letter").Code; c != 200 {
		t.Errorf("letter of a connected port for an operator: %d", c)
	}
	h.refused(409, "", "no_letter", "POST", "/patch/ports/1/letter", nil)
	h.act(1, patchBody{"action": "request_cease"})
	if got := h.check(1, h.code(1)).Result; got != "withdrawn" {
		t.Errorf("waiting for a cease: %s", got)
	}
	h.want(409, "op", "GET", "/patch/ports/3/letter", nil, nil)

	patchChecks = &patchLimiter{limit: 3}
	for i := range 5 {
		if got := h.get("", "/patch/letters/1/x").Code; (got == 429) != (i > 2) {
			t.Errorf("check %d: %d", i+1, got)
		}
	}
	h.sql(`UPDATE members SET name = '한국' WHERE id = 2`)
	if got := h.port(1).Letter.Missing; got != "한국" {
		t.Errorf("characters without a glyph: %q", got)
	}
}

func TestPatchSettings(t *testing.T) {
	h := newPatchHarness(t)
	type reply struct {
		Settings PatchSettings
		Logo     string
		Standard map[string]PatchTemplate
	}
	var got reply
	h.want(200, "op", "GET", "/patch/settings", nil, &got)
	if got.Settings.Exchange != "Test IX" || got.Settings.ValidDays != 60 || got.Settings.Language != "en" || len(got.Standard) != 8 {
		t.Errorf("before anybody saved: %+v", got)
	}
	var pic bytes.Buffer
	png.Encode(&pic, image.NewGray(image.Rect(0, 0, 40, 10)))
	logo := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pic.Bytes())
	in := func() patchBody {
		return patchBody{"exchange": "Example IX", "address": "Street 1\nTown", "supportEmail": "noc@ix.example", "supportPhone": "+1 555 0100", "language": "both", "validDays": 30, "terms": "One\nTwo {member}", "footer": "Reg 1", "logo": logo,
			"templates": patchBody{"info.en": patchBody{"subject": "About {reference}", "text": "Port {port}\nNotes: {notes}"}, "letter.zh": got.Standard["letter.zh"]}}
	}
	for field, c := range map[string]struct {
		v    any
		code string
	}{
		"exchange": {" ", "required"}, "supportEmail": {"nope", "email"}, "language": {"fr", "choice"}, "validDays": {0, "range"}, "logo": {"data:image/svg+xml;base64,PHN2Zz4=", "picture"},
	} {
		b := in()
		b[field] = c.v
		h.refused(422, field, c.code, "PUT", "/patch/settings", b)
	}
	for key, c := range map[string]struct {
		t    patchBody
		code string
	}{
		"info.zh": {patchBody{"subject": "s", "text": "{secret}"}, "placeholder"}, "info.en": {patchBody{"subject": "a\nb", "text": "t"}, "one_line"}, "other.en": {patchBody{"subject": "s", "text": "t"}, "choice"}, "cease.en": {patchBody{"subject": "", "text": "t"}, "required"},
	} {
		b := in()
		b["templates"] = patchBody{key: c.t}
		h.refused(422, "templates."+key, c.code, "PUT", "/patch/settings", b)
	}
	inside := in()
	inside["supportEmail"] = "noc@bayix"
	h.refused(422, "supportEmail", "email_domain", "PUT", "/patch/settings", inside)
	h.want(200, "op", "PUT", "/patch/settings", in(), &got)
	if got.Settings.ValidDays != 30 || !strings.HasPrefix(got.Logo, "data:image/png;base64,") || len(got.Settings.Templates) != 1 {
		t.Errorf("saved: %+v", got.Settings)
	}
	b := in()
	delete(b, "logo")
	if h.want(200, "op", "PUT", "/patch/settings", b, &got); got.Logo == "" {
		t.Error("leaving the logo out should keep it")
	}
	sample := httptest.NewRequest("POST", "/patch/settings/preview", func() *bytes.Buffer { var o bytes.Buffer; json.NewEncoder(&o).Encode(in()); return &o }())
	sample.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie["op"]})
	w := httptest.NewRecorder()
	if h.h.ServeHTTP(w, sample); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "%PDF-") {
		t.Errorf("preview: %d", w.Code)
	}
	b["logo"] = ""
	if h.want(200, "op", "PUT", "/patch/settings", b, &got); got.Logo != "" {
		t.Error("the logo should be gone")
	}
	var log string
	h.DB.QueryRow(`SELECT group_concat(changes) FROM audit_log WHERE entity = 'patch_settings'`).Scan(&log)
	if strings.Contains(log, "base64") || !strings.Contains(log, `"validDays":[60,30]`) || !strings.Contains(log, "logoBytes") {
		t.Errorf("audit: %s", log)
	}
}

func TestPatchMail(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	h.want(200, "op", "PUT", "/patch/settings", patchBody{"exchange": "Example IX", "supportEmail": "noc@ix.example", "language": "zh", "validDays": 60, "templates": patchBody{}}, nil)
	h.act(1, patchBody{"action": "allocate", "memberId": 2, "switchPortId": 1, "privateNotes": "never mail this", "notes": "call {member} first"})
	_, shared := h.upload("op", 1, "result.pdf", "%PDF-1.4 x", "private=false")
	_, hidden := h.upload("op", 1, "hidden.txt", "x")
	type draft struct {
		Draft  PatchDraft
		Shared []PatchFile
	}
	var d draft
	h.want(200, "op", "GET", "/patch/ports/1/mail/connect?lang=en", nil, &d)
	for _, want := range []string{"PPP-00001", "CAGE-7/1 (R1)", "colo-A (A)", "F1/F2 (duplex position 1)", "single-mode fibre, LC", "swi1 e1", "rack unit 12 (counted from the top), front of the rack", "Ring the bell", "noc@ix.example"} {
		if !strings.Contains(d.Draft.Text, want) {
			t.Errorf("connect mail lacks %q:\n%s", want, d.Draft.Text)
		}
	}
	if strings.Contains(d.Draft.Text, "{") || strings.Contains(d.Draft.Text, "cross-connect number: \n") || strings.Contains(d.Draft.Text, "never mail") || !d.Draft.AttachLetter || len(d.Draft.Files) != 0 || !slices.Equal(d.Draft.To, []string{"noc@example.net"}) || !slices.Equal(d.Draft.Copy, []string{"noc@ix.example"}) {
		t.Errorf("connect draft: %+v", d.Draft)
	}
	if strings.Contains(d.Draft.Text, "\n\n\n") {
		t.Errorf("gaps:\n%s", d.Draft.Text)
	}
	for _, kind := range patchMailKinds {
		for _, lang := range []string{"en", "zh"} {
			h.want(200, "op", "GET", "/patch/ports/1/mail/"+kind+"?lang="+lang, nil, &d)
			if patchPlace.MatchString(strings.ReplaceAll(d.Draft.Subject+d.Draft.Text, "{member} first", "")) || d.Draft.Subject == "" {
				t.Errorf("%s in %s: %+v", kind, lang, d.Draft)
			}
		}
	}
	h.want(200, "op", "GET", "/patch/ports/1/mail/cease?lang=zh", nil, &d)
	if !slices.Equal(d.Draft.Files, []int64{shared.ID}) || d.Draft.AttachLetter || len(d.Shared) != 1 || !strings.Contains(d.Draft.Text, "单模光纤") || !strings.Contains(d.Draft.Text, "附件：result.pdf") {
		t.Errorf("cease draft: %+v", d)
	}
	h.want(404, "op", "GET", "/patch/ports/1/mail/party", nil, nil)
	h.want(409, "op", "GET", "/patch/ports/3/mail/info", nil, nil)

	const path = "/patch/ports/1/mail/connect"
	good := func(changes patchBody) patchBody {
		out := patchBody{"to": []string{" a@example.net", "A@example.net", "b@example.net"}, "copy": []string{"c@example.net", "b@example.net"}, "subject": "Hi", "text": "Line\r\nTwo", "attachLetter": true, "files": []int64{shared.ID, shared.ID}}
		for k, v := range changes {
			out[k] = v
		}
		return out
	}
	for _, c := range []struct {
		field, code string
		v           any
	}{
		{"to", "required", []string{" "}}, {"to", "email", []string{"a@example.net", "not an address"}}, {"copy", "email", []string{"x <y@example.net>"}}, {"subject", "required", ""}, {"subject", "one_line", "a\r\nBcc: x@example.net"}, {"text", "required", " "},
		{"files", "private", []int64{hidden.ID}}, {"files", "gone", []int64{99}},
	} {
		h.refused(422, c.field, c.code, "POST", path, good(patchBody{c.field: c.v}))
		h.refused(422, c.field, c.code, "POST", path+"/preview", good(patchBody{c.field: c.v}))
	}
	if len(h.out.sent) != 0 {
		t.Fatal("a refused mail was sent")
	}
	var pre struct {
		To, Copy      []string
		Subject, Text string
		Attachments   []PatchAttachment
	}
	h.want(200, "op", "POST", path+"/preview", good(nil), &pre)
	if len(h.out.sent) != 0 || len(pre.Attachments) != 2 || pre.Text != "Line\nTwo" || !slices.Equal(pre.To, []string{"a@example.net", "b@example.net"}) || !slices.Equal(pre.Copy, []string{"c@example.net"}) {
		t.Errorf("preview: %+v", pre)
	}
	h.want(200, "op", "POST", path, good(nil), nil)
	if len(h.out.sent) != 3 || !slices.Equal(h.out.sent[0].To, pre.To) || !slices.Equal(h.out.sent[1].To, pre.To) || !slices.Equal(h.out.sent[2].To, pre.Copy) || h.out.sent[0].Text != pre.Text {
		t.Fatalf("sent %d", len(h.out.sent))
	}
	if h.out.sent[0].Only != "a@example.net" || h.out.sent[1].Only != "b@example.net" || h.out.sent[2].Only != "c@example.net" {
		t.Errorf("every mailbox gets it once: %s %s %s", h.out.sent[0].Only, h.out.sent[1].Only, h.out.sent[2].Only)
	}
	for i, a := range h.out.sent[0].Attachments {
		if a.Name != pre.Attachments[i].Name || a.Type != pre.Attachments[i].Type || len(a.Data) != pre.Attachments[i].Size {
			t.Errorf("attachment %d: %s", i, a.Name)
		}
	}
	if a := h.out.sent[0].Attachments[1]; string(a.Data) != "%PDF-1.4 x" || a.Type != "application/pdf" {
		t.Errorf("file: %s %q", a.Type, a.Data)
	}

	h.out.fail = func(m mail.Message) error {
		if m.To[0] == "c@example.net" {
			return refusal
		}
		return nil
	}
	var done struct {
		Outcome string
		Refused []string
	}
	if h.want(200, "op", "POST", path, good(nil), &done); done.Outcome != "copy_failed" || !slices.Equal(done.Refused, []string{"c@example.net"}) {
		t.Errorf("copy refused: %+v", done)
	}
	h.out.fail = func(mail.Message) error { return refusal }
	h.refused(502, "", "mail_failed", "POST", path, good(nil))
	var line struct{ Mails []PatchMail }
	h.want(200, "op", "GET", "/patch/ports/1/timeline", nil, &line)
	outcomes := []string{}
	for _, m := range line.Mails {
		outcomes = append(outcomes, m.Outcome)
	}
	if !slices.Equal(outcomes, []string{"failed", "copy_failed", "sent"}) || line.Mails[2].SentBy != "op" || len(line.Mails[2].Attachments) != 2 {
		t.Errorf("record: %+v", line.Mails)
	}
	// While the server is away the mail waits, and the record follows it.
	h.out.fail = func(mail.Message) error { return errors.New("no route") }
	if h.want(200, "op", "POST", path, good(nil), &done); done.Outcome != "sending" {
		t.Errorf("no route: %+v", done)
	}
	h.out.fail = nil
	h.sql(`UPDATE outbox_recipients SET next_attempt_at = created_at FROM outbox_mails m WHERE m.id = mail_id AND status = 'waiting'`)
	h.drain()
	if h.want(200, "op", "GET", "/patch/ports/1/timeline", nil, &line); len(line.Mails) != 4 || line.Mails[0].Outcome != "sent" {
		t.Errorf("record of a late mail: %+v", line.Mails[0])
	}
	h.out.off = true
	h.refused(503, "", "mail_off", "POST", path, good(nil))
	if h.want(200, "op", "GET", "/patch/ports/1/timeline", nil, &line); len(line.Mails) != 4 {
		t.Errorf("mail that was never tried is on record: %+v", line.Mails)
	}
	h.Mail = nil
	h.refused(503, "", "mail_off", "POST", path, good(nil))
	if h.port(1).State != "awaiting_xconnect" {
		t.Error("mail must not change the state")
	}
}

func TestPatchLegacy(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	h.act(1, patchBody{"action": "allocate", "memberId": 2, "switchPortId": 1, "ownedBy": "provider", "on": "2026-01-02"})
	h.upload("op", 1, "a.txt", "a")
	r := chi.NewRouter()
	h.PatchLegacyRoutes(r)
	get := func(path string) (m map[string]any) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := get("/patch-panel-port/1")
	for k, want := range map[string]any{"id": 1.0, "state": 2.0, "chargeable": 3.0, "owned_by": 3.0, "customer_id": 2.0, "assigned_at": "2026-01-02", "connected_at": nil, "internal_use": 0.0, "duplex_master_id": nil, "switch_port_id": 1.0} {
		if m[k] != want {
			t.Errorf("%s: %v, want %v", k, m[k], want)
		}
	}
	text, _ := json.Marshal(m)
	if strings.Contains(string(text), h.code(1)) || strings.Contains(string(text), "loa_code") || strings.Contains(string(text), "storage") || len(m["patch_panel_port_files"].([]any)) != 1 {
		t.Errorf("%s", text)
	}
	if s := get("/patch-panel-port/2"); s["duplex_master_id"] != 1.0 || s["customer_id"] != nil || s["state"] != 2.0 {
		t.Errorf("second strand: %v", s)
	}
	deep := get("/patch-panel-port/deep/1")
	if deep["patch_panel"].(map[string]any)["cable_type"] != 2.0 || deep["switch_port"].(map[string]any)["physical_interface"].(map[string]any)["status"] != 4.0 {
		t.Errorf("deep: %v", deep)
	}
	if e := get("/patch-panel-port/99"); e["error"] == nil {
		t.Errorf("unknown: %v", e)
	}
}

func TestPatchPanelList(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("Beta", true)
	h.panel("alpha", true)
	h.panel("Gamma", false)
	h.sql(`UPDATE patch_panels SET rack_id = 2 WHERE name = 'alpha'; UPDATE patch_panels SET active = 0 WHERE name = 'Gamma'`)
	h.act(1, patchBody{"action": "allocate", "memberId": 2})
	h.act(3, patchBody{"action": "allocate", "memberId": 2})
	h.act(3, patchBody{"action": "request_cease"})
	h.act(5, patchBody{"action": "prewire", "switchPortId": 3})
	for query, want := range map[string]string{
		"": "alpha Beta", "sort=-name": "Beta alpha", "sort=free": "Beta alpha", "sort=-free": "alpha Beta", "sort=facility": "Beta alpha", "sort=-facility": "alpha Beta", "sort=nonsense": "alpha Beta", "active=no": "Gamma", "active=all": "alpha Beta Gamma",
		"facility=2": "alpha", "q=COLO-b": "Beta", "q=R2": "alpha", "q=%25": "", "size=1&page=2": "Beta",
	} {
		var p Page[PatchPanel]
		h.want(200, "op", "GET", "/patch/panels?"+query, nil, &p)
		names := []string{}
		for _, i := range p.Items {
			names = append(names, i.Name)
		}
		if got := strings.Join(names, " "); got != want {
			t.Errorf("%q: %q, want %q", query, got, want)
		}
	}
	var p PatchPanel
	h.want(200, "op", "GET", "/patch/panels/1", nil, &p)
	if p.Total != 6 || p.Free != 2 || p.Freeing != 2 {
		t.Errorf("a port that waits for its cable to be removed is not free yet: %+v", p)
	}
	var places struct{ Facilities, Racks []patchChoice }
	h.want(200, "op", "GET", "/patch/places", nil, &places)
	if len(places.Facilities) != 2 || len(places.Racks) != 2 || places.Racks[1].FacilityID != 2 {
		t.Errorf("places: %+v", places)
	}
}

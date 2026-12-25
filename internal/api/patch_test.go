package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/mail"
)

// patchOutbox stands in for the mail server.
type patchOutbox struct {
	sent []mail.Message
	fail func(mail.Message) error
	off  bool
}

func (o *patchOutbox) Ready(context.Context, mail.Querier) error {
	if o.off {
		return mail.ErrNotConfigured
	}
	return nil
}

func (o *patchOutbox) Send(_ context.Context, m mail.Message) error {
	if o.fail != nil {
		if err := o.fail(m); err != nil {
			return err
		}
	}
	o.sent = append(o.sent, m)
	return nil
}

type patchHarness struct {
	*harness
	out *patchOutbox
}

// newPatchHarness adds two buildings with a switch each. Switch port 1 carries
// a port of member 2 (the one "mgr" and "view" belong to), port 2 one of member 3.
func newPatchHarness(t *testing.T) *patchHarness {
	t.Helper()
	h := &patchHarness{newHarness(t), &patchOutbox{}}
	h.FilesDir, h.BaseURL, h.Mail = t.TempDir(), "https://ix.example.net", h.out
	patchChecks = &patchLimiter{limit: 30}
	h.sql(`UPDATE members SET noc_email = 'noc@example.net' WHERE id = 2;
		INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North','n','n'),(2,'South','s','s');
		INSERT INTO racks (id,facility_id,name,colo_reference,u_from) VALUES (1,1,'R1','CAGE-7/1','top'),(2,2,'R2',NULL,NULL);
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'One','one'); INSERT INTO vendors (id,name) VALUES (1,'V');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'swi1','swi1'),(2,1,2,1,'swi2','swi2');
		INSERT INTO switch_ports (id,switch_id,name) VALUES (1,1,'e1'),(2,1,'e2'),(3,1,'e3'),(4,1,'e4'),(5,2,'e1');
		INSERT INTO ports (id,member_id) VALUES (1,2),(2,3); INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (1,1,1,'awaitingxconnect'),(2,2,2,'connected')`)
	return h
}

func (h *patchHarness) sql(q string, args ...any) {
	h.t.Helper()
	if _, err := h.DB.Exec(q, args...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *patchHarness) want(code int, user, method, path string, body, out any) {
	h.t.Helper()
	var raw json.RawMessage
	target := any(&raw)
	if code == 204 {
		target = nil
	}
	if got := h.call(user, method, path, body, target); got != code {
		h.t.Fatalf("%s %s as %q: %d, want %d: %s", method, path, user, got, code, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatal(err)
		}
	}
}

// refused checks the reason of a failure: a field code, or an error code when
// field is empty.
func (h *patchHarness) refused(status int, field, code, method, path string, body any) failure {
	h.t.Helper()
	var f struct {
		Error struct {
			Code    string
			Fields  map[string]string
			Details json.RawMessage
		}
	}
	h.want(status, "op", method, path, body, &f)
	got := f.Error.Code
	if field != "" {
		got = f.Error.Fields[field]
	}
	if got != code {
		h.t.Fatalf("%s %s %v: got %+v, want %s %q", method, path, body, f, field, code)
	}
	var out failure
	json.Unmarshal(f.Error.Details, &out.Error.Details)
	return out
}

type patchBody = map[string]any

// panel creates a fibre panel with six ports, joined in pairs or not.
func (h *patchHarness) panel(name string, paired bool) int64 {
	h.t.Helper()
	var p struct{ ID int64 }
	h.want(200, "op", "POST", "/patch/panels", patchBody{"name": name, "coloReference": "colo-" + name, "rackId": 1, "cable": "smf", "connector": "lc", "coloNumbering": "duplex", "portPrefix": "F", "defaultChargeable": "half",
		"uPosition": 12, "mounted": "front", "notes": "Ring the bell", "ports": patchBody{"count": 6, "paired": paired}}, &p)
	return p.ID
}

func (h *patchHarness) port(id int64) (p PatchPort) {
	h.t.Helper()
	h.want(200, "op", "GET", fmt.Sprintf("/patch/ports/%d", id), nil, &p)
	return p
}

func (h *patchHarness) act(id int64, body patchBody) (p PatchPort) {
	h.t.Helper()
	h.want(200, "op", "POST", fmt.Sprintf("/patch/ports/%d/actions", id), body, &p)
	return p
}

func (h *patchHarness) upload(user string, port int64, name, content string, fields ...string) (*httptest.ResponseRecorder, PatchFile) {
	h.t.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	for _, f := range fields {
		k, v, _ := strings.Cut(f, "=")
		m.WriteField(k, v)
	}
	w, _ := m.CreateFormFile("file", name)
	io.WriteString(w, content)
	m.Close()
	r := httptest.NewRequest("POST", fmt.Sprintf("/patch/ports/%d/files", port), &b)
	r.Header.Set("Content-Type", m.FormDataContentType())
	if user != "" {
		r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie[user]})
	}
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, r)
	var f PatchFile
	json.Unmarshal(rec.Body.Bytes(), &f)
	return rec, f
}

func (h *patchHarness) get(user, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	if user != "" {
		r.AddCookie(&http.Cookie{Name: "peerloom", Value: h.cookie[user]})
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

func (h *patchHarness) code(id int64) (code string) {
	h.t.Helper()
	if err := h.DB.QueryRow(`SELECT coalesce(loa_code,'') FROM patch_ports WHERE id = ?`, id).Scan(&code); err != nil {
		h.t.Fatal(err)
	}
	return code
}

func (h *patchHarness) check(id int64, code string) (c PatchCheck) {
	h.t.Helper()
	h.want(200, "", "GET", fmt.Sprintf("/patch/letters/%d/%s", id, code), nil, &c)
	return c
}

// Every route is tried by every role, so a new one cannot be added without a
// decision about who may use it.
func TestPatchPermissions(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", false)
	h.act(1, patchBody{"action": "allocate", "memberId": 2, "notes": "public words", "privateNotes": "secret words", "ticketRef": "T-secret"})
	h.act(2, patchBody{"action": "allocate", "memberId": 3})
	_, own := h.upload("op", 1, "shared.txt", "x", "private=false")
	_, hidden := h.upload("op", 1, "hidden.txt", "x")
	_, other := h.upload("op", 2, "other.txt", "x", "private=false")

	members := map[string]bool{"GET /patch/mine": true, "GET /patch/mine/{id}": true, "GET /patch/mine/past/{id}": true, "GET /patch/files/{id}": true, "GET /patch/ports/{id}/letter": true}
	routes := 0
	chi.Walk(h.h.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/patch/") || route == "/patch/letters/{id}/{code}" {
			return nil
		}
		routes++
		path := strings.NewReplacer("{id}", "2", "{kind}", "connect").Replace(route)
		if c := h.get("", path); method == "GET" && c.Code != 401 {
			t.Errorf("anonymous %s %s: %d", method, route, c.Code)
		}
		if c := h.call("", method, path, patchBody{}, nil); c != 401 {
			t.Errorf("anonymous %s %s: %d", method, route, c)
		}
		for _, user := range []string{"view", "mgr"} {
			c := h.call(user, method, path, patchBody{}, nil)
			if members[method+" "+route] == (c == 403) {
				t.Errorf("%s %s as %s: %d", method, route, user, c)
			}
		}
		return nil
	})
	if routes < 30 {
		t.Errorf("only %d routes were found", routes)
	}

	for _, user := range []string{"view", "mgr"} {
		for path, want := range map[string]int{
			"/patch/mine/1": 200, "/patch/mine/2": 404, "/patch/mine/3": 404, "/patch/mine/99": 404, "/patch/ports/1/letter": 200, "/patch/ports/2/letter": 404, "/patch/ports/3/letter": 404, "/patch/ports/99/letter": 404,
			fmt.Sprintf("/patch/files/%d", own.ID): 200, fmt.Sprintf("/patch/files/%d", hidden.ID): 404, fmt.Sprintf("/patch/files/%d", other.ID): 404, "/patch/files/99": 404,
		} {
			if got := h.get(user, path); got.Code != want {
				t.Errorf("%s as %s: %d, want %d", path, user, got.Code, want)
			}
		}
		mine := h.get(user, "/patch/mine").Body.String() + h.get(user, "/patch/mine/1").Body.String()
		for _, secret := range []string{"secret", "hidden", "uploadedBy", "Other", h.code(1)} {
			if strings.Contains(mine, secret) {
				t.Errorf("%s can read %q in %s", user, secret, mine)
			}
		}
		if !strings.Contains(mine, "public words") || !strings.Contains(mine, "shared.txt") || strings.Contains(mine, "PPP-00002") {
			t.Errorf("own cross-connects as %s: %s", user, mine)
		}
	}
	// Letter codes open the public page, so the interface never repeats them.
	for _, path := range []string{"/patch/ports", "/patch/ports/1", "/patch/ports/1/timeline", "/patch/ports/1/history", "/patch/panels/1"} {
		if strings.Contains(h.get("op", path).Body.String(), h.code(1)) {
			t.Errorf("%s shows the letter code", path)
		}
	}
	h.sql(`UPDATE sessions SET second_factor = 0; INSERT INTO totp (user_id, secret_enc, enabled) VALUES (3, 'x', 1)`)
	if c := h.get("view", "/patch/mine"); c.Code != 401 {
		t.Errorf("before the second factor: %d", c.Code)
	}
}

func TestPatchPanels(t *testing.T) {
	h := newPatchHarness(t)
	h.refused(422, "name", "required", "POST", "/patch/panels", patchBody{})
	base := patchBody{"name": "PP", "coloReference": "C-PP", "rackId": 1, "cable": "smf", "connector": "lc", "coloNumbering": "duplex", "defaultChargeable": "no", "ports": patchBody{"count": 24, "paired": true}}
	with := func(changes patchBody) patchBody {
		out := patchBody{}
		for _, m := range []patchBody{base, changes} {
			for k, v := range m {
				out[k] = v
			}
		}
		return out
	}
	for field, c := range map[string]struct {
		v    any
		code string
	}{
		"cable": {"rope", "choice"}, "connector": {"", "required"}, "rackId": {77, "gone"}, "portPrefix": {strings.Repeat("x", 21), "too_long"}, "uPosition": {0, "range"}, "mounted": {"ceiling", "choice"}, "defaultChargeable": {"maybe", "choice"},
		"installedOn": {"2026-02-30", "date"}, "ports": {patchBody{"count": 1001}, "range"},
	} {
		h.refused(422, field, c.code, "POST", "/patch/panels", with(patchBody{field: c.v}))
	}
	// A member would be missing from a port that starts out waiting.
	h.refused(422, "state", "choice", "POST", "/patch/panels", with(patchBody{"ports": patchBody{"count": 2, "state": "awaiting_xconnect"}}))
	var p struct {
		PatchPanel
		Ports []PatchPort
	}
	h.want(200, "op", "POST", "/patch/panels", base, &p)
	if p.Total != 24 || p.Free != 24 || len(p.Ports) != 12 || p.Ports[11].Name != "23/24" || p.Ports[11].DuplexNumber != 12 || p.Ports[1].Number != 3 {
		t.Fatalf("24 ports in pairs: total %d free %d rows %d last %+v", p.Total, p.Free, len(p.Ports), p.Ports[11])
	}
	h.act(1, patchBody{"action": "allocate", "memberId": 2})
	h.want(200, "op", "GET", "/patch/panels/1", nil, &p)
	if p.Free != 22 {
		t.Errorf("a pair in use should take two ports: %d free", p.Free)
	}
	var list Page[PatchPort]
	h.want(200, "op", "GET", "/patch/ports?free=now&panel=1", nil, &list)
	if list.Total != 11 || slices.ContainsFunc(list.Items, func(p PatchPort) bool { return p.ID <= 2 }) {
		t.Errorf("free ports: %d", list.Total)
	}
	// Numbers follow the highest one, and gaps stay open.
	h.want(200, "op", "DELETE", "/patch/ports/5", nil, nil)
	h.want(200, "op", "POST", "/patch/panels/1/ports", patchBody{"count": 1, "state": "reserved"}, &p)
	if last := p.Ports[len(p.Ports)-1]; p.Total != 23 || last.Number != 25 || last.State != "reserved" || last.PairID != nil {
		t.Errorf("added port: total %d, %+v", p.Total, last)
	}
	h.refused(422, "count", "range", "POST", "/patch/panels/1/ports", patchBody{"count": 0})

	if f := h.refused(409, "", "panel_busy", "POST", "/patch/panels/1/active", patchBody{"active": false}); len(f.Error.Details) != 2 || f.Error.Details[1].Label != "25" {
		t.Errorf("ports in the way: %+v", f.Error.Details)
	}
	h.refused(409, "", "panel_active", "DELETE", "/patch/panels/1", nil)
	h.sql(`UPDATE patch_panels SET active = 0`) // as an import can leave it
	h.refused(409, "", "in_use", "DELETE", "/patch/panels/1?confirm=PP", nil)
	h.want(200, "op", "POST", "/patch/panels/1/active", patchBody{"active": true}, nil)
	_, file := h.upload("op", 1, "a.txt", "text")
	h.act(1, patchBody{"action": "cease"})
	h.want(200, "op", "POST", "/patch/panels/1/bulk", patchBody{"action": "state", "state": "available"}, nil)
	h.want(200, "op", "POST", "/patch/panels/1/active", patchBody{"active": false}, &p)
	if p.Active {
		t.Error("still active")
	}
	h.refused(409, "", "panel_inactive", "POST", "/patch/ports/3/actions", patchBody{"action": "allocate", "memberId": 2})
	h.want(200, "op", "GET", "/patch/ports?free=now", nil, &list)
	if list.Total != 0 {
		t.Errorf("retired panel offers %d ports", list.Total)
	}
	h.refused(409, "", "confirm_name", "DELETE", "/patch/panels/1", nil)
	h.refused(409, "", "confirm_name", "DELETE", "/patch/panels/1?confirm=pp", nil)
	var key string
	h.DB.QueryRow(`SELECT storage_key FROM patch_files WHERE id = ?`, file.ID).Scan(&key)
	if _, err := os.Stat(h.patchPath(key)); err != nil {
		t.Fatal(err)
	}
	h.want(200, "op", "DELETE", "/patch/panels/1?confirm=PP", nil, nil)
	if _, err := os.Stat(h.patchPath(key)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("archived file is still on disk: %v", err)
	}
	var left int
	h.DB.QueryRow(`SELECT (SELECT count(*) FROM patch_ports) + (SELECT count(*) FROM patch_history) + (SELECT count(*) FROM patch_files)`).Scan(&left)
	if left != 0 {
		t.Errorf("%d records left", left)
	}
}

func TestPatchPanelMovesBuilding(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", false)
	in := patchBody{"name": "A2", "coloReference": "c", "rackId": 2, "cable": "smf", "connector": "lc", "coloNumbering": "simplex", "defaultChargeable": "yes"}
	h.act(1, patchBody{"action": "prewire", "switchPortId": 3})
	h.refused(422, "rackId", "other_facility", "PUT", "/patch/panels/1", in)
	h.act(1, patchBody{"action": "unprewire"})
	var p PatchPanel
	h.want(200, "op", "PUT", "/patch/panels/1", in, &p)
	if p.Name != "A2" || p.Facility != "South" || p.UPosition != nil {
		t.Errorf("%+v", p)
	}
	h.want(404, "op", "PUT", "/patch/panels/9", in, nil)
}

func TestPatchBulk(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", false)
	h.act(2, patchBody{"action": "allocate", "memberId": 2})
	h.act(6, patchBody{"action": "break", "reason": "bent"})
	var n struct{ Changed int }
	bulk := func(body patchBody, want int) {
		t.Helper()
		h.want(200, "op", "POST", "/patch/panels/1/bulk", body, &n)
		if n.Changed != want {
			t.Errorf("%v changed %d, want %d", body, n.Changed, want)
		}
	}
	bulk(patchBody{"action": "pair", "preview": true}, 1) // 3+4; 1+2 and 5+6 each have one that is not free
	if h.port(3).PairID != nil {
		t.Error("a preview changed something")
	}
	bulk(patchBody{"action": "pair"}, 1)
	bulk(patchBody{"action": "state", "state": "reserved"}, 3)
	for id, want := range map[int64]string{1: "reserved", 2: "awaiting_xconnect", 3: "reserved", 5: "reserved", 6: "broken"} {
		if got := h.port(id).State; got != want {
			t.Errorf("port %d is %s, want %s", id, got, want)
		}
	}
	var second string
	h.DB.QueryRow(`SELECT state FROM patch_ports WHERE id = 4`).Scan(&second)
	if second != "reserved" {
		t.Errorf("second strand is %s", second)
	}
	bulk(patchBody{"action": "split"}, 1)
	bulk(patchBody{"action": "state", "state": "available"}, 4)
	h.refused(422, "state", "choice", "POST", "/patch/panels/1/bulk", patchBody{"action": "state", "state": "connected"})
	h.refused(422, "action", "choice", "POST", "/patch/panels/1/bulk", patchBody{"action": "explode"})
	var entries int
	if h.DB.QueryRow(`SELECT count(*) FROM audit_log WHERE action LIKE 'bulk_%'`).Scan(&entries); entries != 4 {
		t.Errorf("%d audit entries for four changes", entries)
	}
}

// The whole table: every action is tried in every state.
func TestPatchSteps(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	setup := map[string]string{
		"available": "", "reserved": "", "broken": "", "other": "", "prewired": "switch_port_id = 3", "awaiting_xconnect": "member_id = 2, assigned_on = '2026-01-02'",
		"connected": "member_id = 2, assigned_on = '2026-01-02', connected_on = '2026-01-05'", "awaiting_cease": "member_id = 2, assigned_on = '2026-01-02', connected_on = '2026-01-05', cease_requested_on = '2026-02-01'",
	}
	body := map[string]patchBody{"allocate": {"memberId": 2}, "connect": {"coloCircuitRef": "X1"}, "prewire": {"switchPortId": 3}, "break": {"reason": "bent"}}
	want := map[string]map[string]string{ // action, from, to
		"allocate":      {"available": "awaiting_xconnect", "reserved": "awaiting_xconnect", "prewired": "awaiting_xconnect", "other": "awaiting_xconnect"},
		"prewire":       {"available": "prewired"},
		"unprewire":     {"prewired": "available"},
		"reserve":       {"available": "reserved"},
		"unreserve":     {"reserved": "available"},
		"connect":       {"awaiting_xconnect": "connected"},
		"request_cease": {"awaiting_xconnect": "awaiting_cease", "connected": "awaiting_cease"},
		"cancel_cease":  {"awaiting_cease": "connected"},
		"cease":         {"awaiting_xconnect": "available", "connected": "available", "awaiting_cease": "available"},
		"break":         {"available": "broken", "reserved": "broken", "prewired": "broken", "other": "broken"},
		"repair":        {"broken": "available"},
	}
	for state, fields := range setup {
		offered := []string{}
		set := "state = '" + state + "', switch_port_id = NULL, member_id = NULL, assigned_on = NULL, connected_on = NULL, cease_requested_on = NULL, colo_circuit_ref = NULL, loa_code = NULL"
		for action, table := range want {
			h.sql(`UPDATE patch_ports SET ` + set + ` WHERE id = 1`)
			if fields != "" {
				h.sql(`UPDATE patch_ports SET ` + fields + ` WHERE id = 1`)
			}
			in := patchBody{"action": action}
			for k, v := range body[action] {
				in[k] = v
			}
			to, allowed := table[state]
			if !allowed {
				h.refused(409, "", "step_not_allowed", "POST", "/patch/ports/1/actions", in)
				if got := h.port(1).State; got != state {
					t.Errorf("refused %s changed %s to %s", action, state, got)
				}
				continue
			}
			offered = append(offered, action)
			if got := h.act(1, in); got.State != to || len(got.Problems) > 0 {
				t.Errorf("%s from %s: %s %v, want %s", action, state, got.State, got.Problems, to)
			}
			var second string
			if h.DB.QueryRow(`SELECT state FROM patch_ports WHERE id = 2`).Scan(&second); second != to {
				t.Errorf("%s from %s: the second strand is %s", action, state, second)
			}
		}
		h.sql(`UPDATE patch_ports SET ` + set + ` WHERE id = 1`)
		got := h.port(1).Actions
		slices.Sort(got)
		slices.Sort(offered)
		if !slices.Equal(got, offered) {
			t.Errorf("%s offers %v, the table says %v", state, got, offered)
		}
	}
	h.refused(422, "action", "choice", "POST", "/patch/ports/1/actions", patchBody{"action": "ceased"})
	h.want(404, "op", "POST", "/patch/ports/99/actions", patchBody{"action": "reserve"}, nil)
}

func TestPatchStepInput(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", false)
	h.sql(`INSERT INTO members (id,name,short_name,display_name,kind,left_on) VALUES (7,'Gone','gone','Gone','full','2020-01-01'),(8,'Assoc','assoc','Assoc','associate',NULL)`)
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	const path = "/patch/ports/1/actions"
	for _, c := range []struct {
		field, code string
		body        patchBody
	}{
		{"memberId", "required", patchBody{}}, {"memberId", "gone", patchBody{"memberId": 99}}, {"memberId", "member_left", patchBody{"memberId": 7}}, {"memberId", "member_associate", patchBody{"memberId": 8}},
		{"switchPortId", "other_member", patchBody{"memberId": 2, "switchPortId": 2}}, {"switchPortId", "other_facility", patchBody{"memberId": 2, "switchPortId": 5}}, {"switchPortId", "gone", patchBody{"memberId": 2, "switchPortId": 50}},
		{"partnerId", "same_port", patchBody{"memberId": 2, "partnerId": 1}}, {"partnerId", "gone", patchBody{"memberId": 2, "partnerId": 50}},
		{"on", "date", patchBody{"memberId": 2, "on": "yesterday"}}, {"on", "date_future", patchBody{"memberId": 2, "on": tomorrow}},
		{"chargeable", "choice", patchBody{"memberId": 2, "chargeable": "maybe"}}, {"ownedBy", "choice", patchBody{"memberId": 2, "ownedBy": "me"}}, {"linkState", "choice", patchBody{"memberId": 2, "linkState": "up"}},
		{"linkState", "no_link", patchBody{"memberId": 2, "switchPortId": 3, "linkState": "connected"}}, {"linkState", "no_link", patchBody{"memberId": 2, "linkState": "connected"}},
		{"keepCable", "not_applicable", patchBody{"memberId": 2, "keepCable": true}}, {"coloCircuitRef", "confirm_blank", patchBody{"memberId": 2, "connected": true}}, {"description", "too_long", patchBody{"memberId": 2, "description": strings.Repeat("字", 256)}},
	} {
		c.body["action"] = "allocate"
		h.refused(422, c.field, c.code, "POST", path, c.body)
	}
	h.refused(400, "", "bad_json", "POST", path, patchBody{"action": "allocate", "memberID2": 2})
	// Nothing of a refused step is kept, whichever part failed.
	var rows string
	h.DB.QueryRow(`SELECT group_concat(state || coalesce(member_id,'') || coalesce(switch_port_id,'') || coalesce(pair_of_id,'') || coalesce(loa_code,''), ' ') FROM patch_ports`).Scan(&rows)
	if rows != strings.TrimSpace(strings.Repeat("available ", 6)) {
		t.Errorf("after refusals: %s", rows)
	}
	h.refused(422, "switchPortId", "required", "POST", path, patchBody{"action": "prewire"})
	h.refused(422, "reason", "required", "POST", path, patchBody{"action": "break"})
	h.refused(422, "reason", "not_applicable", "POST", path, patchBody{"action": "prewire", "switchPortId": 3, "reason": "x"})

	p := h.act(1, patchBody{"action": "allocate", "memberId": 2, "switchPortId": 1, "partnerId": 2, "on": "2026-03-01", "linkState": "disabled"})
	if p.Name != "F1/F2" || p.Chargeable != "half" || *p.AssignedOn != "2026-03-01" || *p.LinkState != "disabled" || p.Letter == nil || p.Letter.IssuedOn != patchToday() {
		t.Errorf("allocated: %+v letter %+v", p, p.Letter)
	}
	h.refused(422, "switchPortId", "taken", "POST", "/patch/ports/3/actions", patchBody{"action": "allocate", "memberId": 2, "switchPortId": 1})
	h.refused(422, "partnerId", "already_paired", "POST", "/patch/ports/3/actions", patchBody{"action": "allocate", "memberId": 2, "partnerId": 2})
	h.refused(422, "coloCircuitRef", "confirm_blank", "POST", path, patchBody{"action": "connect"})
	h.refused(422, "on", "date_order", "POST", path, patchBody{"action": "connect", "on": "2026-02-01", "withoutReference": true})
	p = h.act(1, patchBody{"action": "connect", "on": "2026-03-05", "withoutReference": true, "linkState": "connected"})
	if *p.ConnectedOn != "2026-03-05" || *p.LinkState != "connected" || *p.AssignedOn != "2026-03-01" {
		t.Errorf("connected: %+v", p)
	}
	var which string
	if h.DB.QueryRow(`SELECT summary FROM audit_log WHERE entity = 'port_link' ORDER BY id DESC`).Scan(&which); which != "swi1 e1" {
		t.Errorf("the log names the port %q", which)
	}
	h.refused(422, "on", "date_order", "POST", path, patchBody{"action": "cease", "on": "2026-03-04"})
	p = h.act(1, patchBody{"action": "request_cease", "on": "2026-04-01"})
	if p = h.act(1, patchBody{"action": "cancel_cease"}); p.State != "connected" || p.CeaseRequestedOn != nil || *p.ConnectedOn != "2026-03-05" {
		t.Errorf("cancelled: %+v", p)
	}
	// Without a connection date, cancelling goes back to waiting.
	h.act(3, patchBody{"action": "allocate", "memberId": 3})
	h.act(3, patchBody{"action": "request_cease"})
	if p = h.act(3, patchBody{"action": "cancel_cease"}); p.State != "awaiting_xconnect" {
		t.Errorf("cancelled before connecting: %s", p.State)
	}
	h.refused(422, "keepCable", "no_switch_port", "POST", "/patch/ports/3/actions", patchBody{"action": "cease", "keepCable": true})
	// The exchange's own cross-connects have no member, so no letter either.
	if p = h.act(4, patchBody{"action": "allocate", "internalUse": true, "connected": true, "coloCircuitRef": "XC-9"}); p.Letter != nil || p.State != "connected" || h.code(4) != "" {
		t.Errorf("internal: %+v", p)
	}
	h.want(409, "op", "GET", "/patch/ports/4/letter", nil, nil)
	h.want(409, "op", "GET", "/patch/ports/4/mail/info", nil, nil)
}

func TestPatchPrewireKeepsFields(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	h.want(200, "op", "PATCH", "/patch/ports/1", patchBody{"privateNotes": "long run", "description": "spare", "ownedBy": "ixp"}, nil)
	p := h.act(1, patchBody{"action": "prewire", "switchPortId": 1})
	if p.PrivateNotes != "long run" || p.Description != "spare" || p.OwnedBy == nil || p.Chargeable != "half" || p.PairID == nil {
		t.Errorf("prewiring lost something: %+v", p)
	}
	if p = h.act(1, patchBody{"action": "allocate", "memberId": 2}); p.SwitchPort != "e1" || p.PrivateNotes != "long run" {
		t.Errorf("allocating a prewired port should keep its cable: %+v", p)
	}
	h.act(1, patchBody{"action": "cease", "keepCable": true, "linkState": "notconnected"})
	if p = h.port(1); p.State != "prewired" || p.SwitchPort != "e1" || p.MemberID != nil || *p.LinkState != "notconnected" || p.PairID == nil {
		t.Errorf("cease with the cable left in: %+v", p)
	}
	if p = h.act(1, patchBody{"action": "unprewire"}); p.PairID == nil || p.SwitchPortID != nil {
		t.Errorf("unprewire: %+v", p)
	}
}

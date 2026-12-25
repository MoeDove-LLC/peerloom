package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"peerloom/internal/identity"
)

// homeOnly talks TLS to servers of a test and to nobody else, whatever the code
// under test asks for.
type homeOnly struct{ http.RoundTripper }

func (h homeOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Hostname() != "127.0.0.1" {
		return nil, fmt.Errorf("a test wanted to reach %s", r.URL.Host)
	}
	return h.RoundTripper.RoundTrip(r)
}

func init() {
	s := httptest.NewTLSServer(nil)
	defer s.Close()
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = s.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	membersPeeringDBClient.Transport = homeOnly{t}
}

// A folder without a document for the reader looks like one that does not
// exist, also while searching.
func TestHiddenFolderStaysHiddenInSearch(t *testing.T) {
	h := newHarness(t)
	if _, err := h.DB.Exec(`INSERT INTO document_folders (id,parent_id,name,description) VALUES (1,NULL,'Board','x'),(7,1,'Merger talks','board only'),(8,NULL,'Open','x'),(9,8,'Below','x');
		INSERT INTO documents (id,folder_id,name,min_role,updated_at) VALUES (1,7,'secret.txt','operator','2026-01-01'),(2,9,'rules.txt','public','2026-01-01'),(3,9,'staff.txt','manager','2026-01-01');
		INSERT INTO document_versions (document_id,number,size,sha256,storage_key,uploaded_at) VALUES (1,1,5,'x','a','2026-01-01'),(2,1,5,'x','b','2026-01-01'),(3,1,5,'x','c','2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"", "&q=zzz", "&q=secret"} {
		for _, user := range []string{"", "view", "mgr"} {
			for _, folder := range []int{1, 7, 99} {
				var raw json.RawMessage
				if c := h.call(user, "GET", fmt.Sprintf("/documents?folder=%d%s", folder, q), nil, &raw); c != 404 || strings.Contains(string(raw), "erger") {
					t.Errorf("%q folder %d %s: %d %s", user, folder, q, c, raw)
				}
			}
			for _, folder := range []int{8, 9} { // the way down to something they may read
				if c := h.call(user, "GET", fmt.Sprintf("/documents?folder=%d%s", folder, q), nil, nil); c != 200 {
					t.Errorf("%q folder %d %s: %d", user, folder, q, c)
				}
			}
		}
		if c := h.call("op", "GET", "/documents?folder=7"+q, nil, nil); c != 200 {
			t.Errorf("operator %s: %d", q, c)
		}
	}
	h.DB.Exec(`DELETE FROM documents`)
	if c := h.call("op", "GET", "/documents?folder=7", nil, nil); c != 200 {
		t.Errorf("an empty folder for operators: %d", c)
	}
}

// Old links must not list the members of an exchange that keeps them to itself.
func TestOldMemberLinksWithAPrivateDirectory(t *testing.T) {
	h := membersHarness(t)
	h.membersExec(`INSERT INTO settings (key,value) VALUES ('members','{"publicDirectory":false}')`)
	for _, id := range []string{"1", "2", "3", "99", "0", "x"} {
		if c, _, head := h.membersText("", "/customer/detail/"+id); c != http.StatusFound || head.Get("Location") != "/directory" {
			t.Errorf("visitor, member %s: %d %s", id, c, head.Get("Location"))
		}
	}
	if c, _, head := h.membersText("view", "/customer/detail/3"); c != http.StatusFound || head.Get("Location") != "/directory/other" {
		t.Errorf("signed in: %d %s", c, head.Get("Location"))
	}
	h.membersExec(`DELETE FROM settings WHERE key = 'members'`)
	if c, _, head := h.membersText("", "/customer/detail/3"); c != http.StatusFound || head.Get("Location") != "/directory/other" {
		t.Errorf("public directory: %d %s", c, head.Get("Location"))
	}
}

// The key belongs to one service. It is not sent anywhere else, nor in the clear.
func TestPeeringDBKeyStaysWithItsAddress(t *testing.T) {
	h := newHarness(t)
	var asked atomic.Int32
	keys := make(chan string, 10)
	answer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		keys <- r.Header.Get("Authorization")
		w.Write([]byte(`{"data":[{"id":7,"asn":64510,"name":"Net"}]}`))
	})
	safe, open := httptest.NewTLSServer(answer), httptest.NewServer(answer)
	defer safe.Close()
	defer open.Close()
	down := httptest.NewTLSServer(http.RedirectHandler(open.URL+"/net", http.StatusFound))
	defer down.Close()
	save := func(status int, changes obj, fields map[string]string) {
		t.Helper()
		var bad failure
		if c := h.call("op", "PUT", "/settings", obj{"changes": changes}, &bad); c != status || fmt.Sprint(bad.Error.Fields) != fmt.Sprint(fields) {
			t.Fatalf("%v: %d %+v, want %d %v", changes, c, bad.Error, status, fields)
		}
	}
	look := func(want string) {
		t.Helper()
		if c := h.call("op", "GET", "/members/peeringdb?asn=64510", nil, nil); c != 200 {
			t.Fatalf("lookup: %d", c)
		}
		if got := <-keys; got != want {
			t.Errorf("sent %q, want %q", got, want)
		}
	}
	save(200, obj{"peeringdb.enabled": true, "peeringdb.url": safe.URL, "peeringdb.apiKey": "k-1"}, nil)
	look("Api-Key k-1")
	save(422, obj{"peeringdb.url": "https://elsewhere.example/api"}, map[string]string{"peeringdb.apiKey": "enter_again"})
	save(422, obj{"peeringdb.url": nil}, map[string]string{"peeringdb.apiKey": "enter_again"}) // back to the default is a change too
	save(422, obj{"peeringdb.url": open.URL, "peeringdb.apiKey": "k-2"}, map[string]string{"peeringdb.url": "key_needs_https"})
	save(200, obj{"peeringdb.url": safe.URL}, nil) // the same again
	look("Api-Key k-1")
	save(200, obj{"peeringdb.url": safe.URL + "/api", "peeringdb.apiKey": "k-2"}, nil)
	look("Api-Key k-2")
	save(200, obj{"peeringdb.url": open.URL, "peeringdb.apiKey": nil}, nil) // a copy inside the house needs no key
	look("")
	save(422, obj{"peeringdb.apiKey": "k-3"}, map[string]string{"peeringdb.url": "key_needs_https"})

	// Whatever is stored already, the key goes over TLS only.
	h.DB.Exec(`UPDATE settings SET value = json_set(value, '$.apiKeyEnc', ?) WHERE key = 'peeringdb'`, h.Box.Seal("settings:peeringdb:apiKey", "k-4"))
	look("")
	h.DB.Exec(`UPDATE settings SET value = json_set(value, '$.url', ?) WHERE key = 'peeringdb'`, down.URL)
	asked.Store(0)
	if c := h.call("op", "GET", "/members/peeringdb?asn=64510", nil, nil); c != 502 || asked.Load() != 0 {
		t.Errorf("followed to an open address: %d, %d requests", c, asked.Load())
	}
}

// Nothing asks another service until somebody has switched that on.
func TestOutsideServicesAreOffAtFirst(t *testing.T) {
	h := newHarness(t)
	var asked atomic.Int32
	fake := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Write([]byte(`{"data":[{"id":7,"asn":64510,"name":"Net"}]}`))
	}))
	defer fake.Close()
	look := func(status int, code string) {
		t.Helper()
		var bad failure
		if c := h.call("op", "GET", "/members/peeringdb?asn=64510", nil, &bad); c != status || bad.Error.Code != code {
			t.Errorf("lookup: %d %s, want %d %s", c, bad.Error.Code, status, code)
		}
		var o struct{ PeeringDB bool }
		if h.call("op", "GET", "/members/options", nil, &o); o.PeeringDB != (status == 200) {
			t.Errorf("the form offers the lookup: %v", o.PeeringDB)
		}
	}
	look(409, "peeringdb_off")
	h.call("op", "PUT", "/settings", obj{"changes": obj{"peeringdb.url": fake.URL}}, nil)
	look(409, "peeringdb_off")
	h.call("op", "PUT", "/settings", obj{"changes": obj{"peeringdb.enabled": true}}, nil)
	look(200, "")
	h.call("op", "PUT", "/settings", obj{"changes": obj{"peeringdb.url": ""}}, nil)
	look(409, "peeringdb_off")
	if n := asked.Load(); n != 1 {
		t.Errorf("%d requests", n)
	}

	// The list of network card makers. The address is changed first, so that a
	// mistake here reaches nobody.
	source := portsOUISource
	defer func() { portsOUISource = source }()
	portsOUISource = fake.URL
	asked.Store(0)
	var info struct{ Download bool }
	var bad failure
	if c := h.call("op", "POST", "/oui/refresh", nil, &bad); c != 409 || bad.Error.Code != "oui_off" {
		t.Errorf("vendor list: %d %s", c, bad.Error.Code)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("%d requests for the vendor list", n)
	}
	if h.call("op", "GET", "/oui", nil, &info); info.Download {
		t.Error("the page offers the download")
	}
	h.DB.Exec(`INSERT INTO settings (key,value) VALUES ('ports','{"vendorDownload":true}')`)
	if h.call("op", "GET", "/oui", nil, &info); !info.Download {
		t.Error("the page hides the download")
	}
}

// Members deal with the exchange, not with one person on its staff.
func TestConflictsNameNoStaffToMembers(t *testing.T) {
	h := newHarness(t)
	if _, err := h.DB.Exec(`INSERT INTO users (id,username,name,email,password_hash) SELECT 8,'cole','Cole League','c@example.net',password_hash FROM users WHERE id = 1; INSERT INTO memberships (user_id,member_id,role) VALUES (8,2,'manager')`); err != nil {
		t.Fatal(err)
	}
	h.signInAs("cole")
	type answer struct {
		status    int
		by        string
		exchange  bool
		timeKnown bool
	}
	save := func(user, path string, body obj) answer {
		t.Helper()
		var bad stale
		method := "PATCH"
		if path == "/account" {
			method = "PUT"
		}
		c := h.call(user, method, path, body, &bad)
		return answer{c, bad.Error.Details.ChangedBy, bad.Error.Details.ByExchange, bad.Error.Details.ChangedAt != ""}
	}
	version := func(table string, id int) (v int64) {
		h.DB.QueryRow(`SELECT version FROM `+table+` WHERE id = ?`, id).Scan(&v)
		return v
	}
	noc := func(user, hours string) { // changes the record behind the open form
		t.Helper()
		if got := save(user, "/portal/member", obj{"version": version("members", 2), "nocHours": hours}); got.status != 200 {
			t.Fatalf("%s: %+v", user, got)
		}
	}
	opened := version("members", 2)
	if c := h.call("op", "PATCH", "/members/2", obj{"version": opened, "nocHours": "12x7"}, nil); c != 200 {
		t.Fatal(c)
	}
	if got := save("mgr", "/portal/member", obj{"version": opened, "nocHours": "8x5"}); got != (answer{409, "", true, true}) {
		t.Errorf("after an operator: %+v", got)
	}
	opened = version("members", 2)
	noc("cole", "8x7")
	if got := save("mgr", "/portal/member", obj{"version": opened, "nocHours": "8x5"}); got != (answer{409, "Cole League", false, true}) {
		t.Errorf("after a colleague: %+v", got)
	}
	// An operator who also has access to the member is staff all the same.
	h.DB.Exec(`INSERT INTO memberships (user_id,member_id,role) VALUES (1,2,'viewer')`)
	opened = version("members", 2)
	h.call("op", "PATCH", "/members/2", obj{"version": opened, "nocHours": "12x5"}, nil)
	if got := save("mgr", "/portal/member", obj{"version": opened, "nocHours": "8x5"}); got != (answer{409, "", true, true}) {
		t.Errorf("after an operator with access: %+v", got)
	}
	// Among staff the name stays.
	if got := save("op", "/members/2", obj{"version": opened, "nocHours": "8x5"}); got != (answer{409, "op", false, true}) {
		t.Errorf("among staff: %+v", got)
	}
	// Somebody's own account, which operators edit too.
	opened = version("users", 3)
	if c := h.call("op", "PUT", "/users/3", obj{"username": "view", "name": "V", "email": "v@example.net", "phone": "1", "version": opened}, nil); c != 200 {
		t.Fatal(c)
	}
	if got := save("view", "/account", obj{"name": "Vi", "version": opened}); got != (answer{409, "", true, true}) {
		t.Errorf("own account: %+v", got)
	}
	// Colleagues and staff who are gone: nobody can tell any more who they were.
	opened = version("members", 2)
	noc("cole", "24x7")
	h.DB.Exec(`DELETE FROM users WHERE id = 8`)
	if got := save("mgr", "/portal/member", obj{"version": opened, "nocHours": "8x5"}); got != (answer{409, "", false, true}) {
		t.Errorf("after somebody whose account is gone: %+v", got)
	}
}

// signInAs opens a session for another test user with the usual password.
func (h *harness) signInAs(username string) {
	h.t.Helper()
	tok, _, err := h.ID.Login(h.t.Context(), identity.Attempt{Username: username, Password: "test password one", IP: "192.0.2.1"})
	if err != nil {
		h.t.Fatal(err)
	}
	h.cookie[username] = tok
}

// A step on the patch panel can change the state of the link behind it. The
// reseller's side of a resold member's link follows, and never goes alone.
func TestPatchStepMirrorsAResoldLink(t *testing.T) {
	h := portsLab(t)
	in := portsForm(5, 101)
	in["links"].([]obj)[0]["fanoutSwitchPortId"] = 102
	in["links"].([]obj)[0]["state"] = "awaitingxconnect"
	h.must(201, "op", "POST", "/ports", in, nil)
	h.must(200, "op", "POST", "/patch/panels", obj{"name": "P", "coloReference": "P", "rackId": 1, "cable": "smf", "connector": "lc", "coloNumbering": "simplex", "defaultChargeable": "no", "ports": obj{"count": 4, "paired": false}}, nil)
	states := func() string {
		return h.text(`SELECT group_concat(state) FROM (SELECT l.state FROM port_links l JOIN ports p ON p.id = l.port_id WHERE p.member_id IN (4,5) ORDER BY p.member_id DESC)`)
	}
	if got := states(); got != "awaitingxconnect,awaitingxconnect" {
		t.Fatalf("at first: %s", got)
	}
	before := h.text(`SELECT group_concat(version) FROM (SELECT version FROM ports ORDER BY id)`)
	h.must(200, "op", "POST", "/patch/ports/1/actions", obj{"action": "allocate", "memberId": 5, "switchPortId": 101, "linkState": "connected"}, nil)
	if got := states(); got != "connected,connected" {
		t.Errorf("after the step: %s", got)
	}
	if after := h.text(`SELECT group_concat(version) FROM (SELECT version FROM ports ORDER BY id)`); after == before {
		t.Error("open forms of the ports do not notice")
	}
	reseller := h.text(`SELECT id FROM ports WHERE member_id = 4`)
	if n := h.text(`SELECT count(*) FROM audit_log WHERE entity = 'port' AND entity_id = ? AND action = 'update' AND changes LIKE '%connected%'`, reseller); n != "1" {
		t.Errorf("%s entries about the port of the reseller", n)
	}
	h.refused("POST", "/patch/ports/2/actions", obj{"action": "allocate", "memberId": 4, "switchPortId": 102, "linkState": "disabled"}, map[string]string{"linkState": "fanout_side"})
	if got := states(); got != "connected,connected" {
		t.Errorf("after the refusal: %s", got)
	}
}

// A form on a deleted record finds nothing, although a new record exists.
func TestOldFormFindsNoNewRecord(t *testing.T) {
	h := newHarness(t)
	var first, second struct{ ID, Version int64 }
	make := func(name string, into any) {
		t.Helper()
		if c := h.call("op", "POST", "/facilities", obj{"name": name, "shortName": name, "tag": name, "city": "Oslo", "country": "NO"}, into); c != 200 {
			t.Fatal(c)
		}
	}
	make("old", &first)
	if c := h.call("op", "DELETE", fmt.Sprintf("/facilities/%d", first.ID), nil, nil); c != 204 {
		t.Fatal(c)
	}
	make("new", &second)
	if c := h.call("op", "PUT", fmt.Sprintf("/facilities/%d", first.ID), obj{"name": "old", "shortName": "old", "tag": "old", "city": "Bergen", "country": "NO", "version": first.Version}, nil); c != 404 {
		t.Errorf("saving the old form: %d; the new record has number %d, the old one had %d", c, second.ID, first.ID)
	}
}

// A name with a line break ends in the subject of a mail, which no server takes.
func TestNamesHoldOneLine(t *testing.T) {
	h := portsLab(t)
	if _, err := h.DB.Exec(`INSERT INTO contacts (id,member_id,name) VALUES (1,2,'Ann'); INSERT INTO contact_groups (id,name,kind,description) VALUES (90,'Night shift','role','x'); INSERT INTO tags (id,slug,label) VALUES (1,'gold','Gold');
		INSERT INTO member_notes (id,member_id,title,body,created_at,updated_at) VALUES (1,2,'Call','at noon','2026-01-01','2026-01-01'); INSERT INTO ports (id,member_id,description) VALUES (50,2,'uplink');
		INSERT INTO port_links (id,port_id,state) VALUES (50,50,'connected'); INSERT INTO patch_panels (id,rack_id,name,colo_reference,cable,connector) VALUES (1,1,'P1','PP-1','smf','lc');
		INSERT INTO patch_ports (id,panel_id,number,state,member_id,assigned_on) VALUES (1,1,1,'awaiting_xconnect',2,'2026-01-01'); UPDATE members SET joined_on = '2020-01-01' WHERE id = 2;
		INSERT INTO console_servers (id,name,vendor_id,rack_id) VALUES (1,'cs1',1,1); INSERT INTO equipment (id,member_id,rack_id,name) VALUES (1,2,1,'box')`); err != nil {
		t.Fatal(err)
	}
	version := func(table, id string) string { return h.text(`SELECT version FROM ` + table + ` WHERE id = ` + id) }
	const broken = "PCH\r\nBcc: evil@example.org"
	for _, x := range []struct {
		method, path, field, table, column, id string
		body, other                            obj // other changes something else
	}{
		{"PATCH", "/members/2", "name", "members", "name", "2", obj{}, obj{"website": "https://a.example"}},
		{"PATCH", "/members/2", "nocPhone", "members", "noc_phone", "2", obj{}, obj{"website": "https://b.example"}},
		{"PUT", "/contacts/1", "name", "contacts", "name", "1", obj{}, obj{"phone": "+47 1"}},
		{"PUT", "/contact-groups/90", "description", "contact_groups", "description", "90", obj{"name": "Night shift", "kind": "role"}, obj{"maxPerMember": 3}},
		{"PUT", "/member-tags/1", "label", "tags", "label", "1", obj{"slug": "gold"}, obj{"description": "x"}},
		{"PUT", "/member-notes/1", "title", "member_notes", "title", "1", obj{"body": "at noon", "internal": true}, obj{"body": "at\nthree"}},
		{"PUT", "/facilities/1", "nocPhone", "facilities", "noc_phone", "1", obj{"name": "North", "shortName": "n", "tag": "n", "city": "Oslo", "country": "NO"}, obj{"notes": "two\nlines"}},
		{"PUT", "/racks/1", "name", "racks", "name", "1", obj{"facilityId": 1, "countsFrom": "top"}, obj{"notes": "x"}},
		{"PUT", "/equipment/1", "name", "equipment", "name", "1", obj{"memberId": 2, "rackId": 1}, obj{"description": "x"}},
		{"PUT", "/ports/50", "description", "ports", "description", "50", obj{}, obj{"mtu": 9000}},
		{"PUT", "/patch/panels/1", "name", "patch_panels", "name", "1", obj{"coloReference": "PP-1", "rackId": 1, "cable": "smf", "connector": "lc", "coloNumbering": "simplex", "defaultChargeable": "no"}, obj{"notes": "x"}},
		{"PATCH", "/patch/ports/1", "coloCircuitRef", "patch_ports", "colo_circuit_ref", "1", obj{}, obj{"notes": "x\ny"}},
	} {
		send := func(status int, more obj) {
			t.Helper()
			body := portsWith(x.body, more)
			if x.table != "patch_ports" {
				body["version"] = json.Number(version(x.table, x.id))
			}
			var bad failure
			if c := h.call("op", x.method, x.path, body, &bad); c != status || status == 422 && bad.Error.Fields[x.field] != "one_line" {
				t.Errorf("%s %s %v: %d %+v, want %d", x.method, x.path, more, c, bad.Error, status)
			}
		}
		for _, v := range []string{"a\r\nb", "a\tb", "a\x1b[31mred"} {
			send(422, obj{x.field: v})
		}
		// Data from before does not stand in the way of another change.
		if _, err := h.DB.Exec(`UPDATE `+x.table+` SET `+x.column+` = ? WHERE id = ?`, broken, x.id); err != nil {
			t.Fatal(err)
		}
		send(200, portsWith(x.other, obj{x.field: broken}))
		if got := h.text(`SELECT `+x.column+` FROM `+x.table+` WHERE id = ?`, x.id); got != broken {
			t.Errorf("%s: %s became %q", x.path, x.column, got)
		}
		send(200, obj{x.field: "PCH"})
	}
	h.must(200, "op", "POST", "/patch/ports/1/actions", obj{"action": "connect", "withoutReference": true}, nil)
}

// Pages go on naming the person whose account is gone.
func TestDeletedPeopleStayOnRecords(t *testing.T) {
	h := newHarness(t)
	if _, err := h.DB.Exec(`INSERT INTO users (id,username,name,email) VALUES (9,'leaver','Lea Ver','lea@example.net'); INSERT INTO memberships (user_id,member_id,role) VALUES (9,1,'operator');
		INSERT INTO documents (id,name,min_role,updated_at) VALUES (1,'D','viewer','2026-01-01'); INSERT INTO document_versions (document_id,number,size,sha256,storage_key,uploaded_by,uploaded_at) VALUES (1,1,1,'x','k',9,'2026-01-01');
		INSERT INTO member_notes (id,member_id,author_id,title,body,created_at,updated_at) VALUES (1,2,9,'Call','x','2026-01-01','2026-01-01');
		INSERT INTO job_runs (job,requested_by,manual,started_at,status) VALUES ('irr-refresh',9,1,'2026-01-01','ok'); INSERT INTO settings (key,value,updated_by) VALUES ('documents','{}',9)`); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		var versions struct{ Items []DocumentVersion }
		var notes Page[MemberNote]
		var runs struct{ Items []struct{ By string } }
		var all struct {
			Sections []struct{ ID, UpdatedBy string }
		}
		h.call("op", "GET", "/documents/1/versions", nil, &versions)
		h.call("op", "GET", "/members/2/notes", nil, &notes)
		h.call("op", "GET", "/jobs/irr-refresh/runs", nil, &runs)
		h.call("op", "GET", "/settings", nil, &all)
		if len(versions.Items) != 1 || len(notes.Items) != 1 || len(runs.Items) != 1 {
			t.Fatalf("%+v %+v %+v", versions, notes, runs)
		}
		out := versions.Items[0].UploadedBy + "|" + notes.Items[0].Author + "|" + runs.Items[0].By
		for _, s := range all.Sections {
			if s.ID == "documents" {
				out += "|" + s.UpdatedBy
			}
		}
		return out
	}
	const want = "leaver|Lea Ver|leaver|leaver"
	if got := read(); got != want {
		t.Fatalf("before: %s", got)
	}
	if c := h.call("op", "DELETE", "/users/9", nil, nil); c != 204 {
		t.Fatal(c)
	}
	if got := read(); got != want {
		t.Errorf("afterwards: %s", got)
	}
}

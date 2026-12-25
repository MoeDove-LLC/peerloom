package api

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/jobs"
	"peerloom/internal/registry"
)

type registryFake func(*http.Request) (int, string)

func (f registryFake) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	status, body := f(r)
	w.WriteHeader(status)
	io.WriteString(w, body)
	return w.Result(), nil
}

func (h *peeringLab) gone(path string) {
	h.t.Helper()
	if c := h.call("op", "DELETE", path, nil, nil); c != 204 {
		h.t.Errorf("DELETE %s: %d", path, c)
	}
}

func registrySet(changes map[string]any) map[string]any { return map[string]any{"changes": changes} }

func registryForm(more map[string]any) map[string]any {
	in := map[string]any{"type": "as-set", "name": "as-set-ix-rs", "channel": "ripe", "source": "", "before": "descr: Members\nmnt-by: IX-MNT", "after": "", "members": "rs", "style": "simple", "announce": "", "leaveOut": []int{}, "automatic": false}
	for k, v := range more {
		in[k] = v
	}
	return in
}

func TestRegistryObjects(t *testing.T) {
	h := peeringWorldLab(t)
	var asked []string
	have := ""
	h.Registry = registryFake(func(r *http.Request) (int, string) {
		asked = append(asked, r.Method+" "+r.URL.String())
		if r.Method == "POST" {
			have = "AS-SET-IX-RS"
		}
		if have == "" {
			return 404, `{"errormessages":{"errormessage":[{"severity":"Error","text":"No entries found"}]}}`
		}
		return 200, `{"objects":{"object":[{"attributes":{"attribute":[{"name":"as-set","value":"AS-SET-IX-RS"},{"name":"descr","value":"Older"},{"name":"members","value":"AS-OTHER"},{"name":"mnt-by","value":"IX-MNT"},{"name":"source","value":"RIPE"}]}}]}}`
	})
	for _, user := range []string{"mgr", "view"} {
		h.refused(403, "forbidden", user, "GET", "/registry-objects", nil)
	}
	bad := h.refused(422, "invalid", "op", "POST", "/registry-objects", registryForm(map[string]any{"name": "AS64500", "before": "delete: x", "members": "some"}))
	if f := bad.Error.Fields; f["name"] != "set" || f["before"] != "rpsl_own" || f["members"] != "choice" || len(f) != 3 {
		t.Errorf("fields: %v", f)
	}
	var o RegistryDetail
	h.must("op", "POST", "/registry-objects", registryForm(nil), &o)
	// 2 and 3 use the route servers; 6 is suspended and 7 has left.
	const text = "as-set:         AS-SET-IX-RS\ndescr:          Members\nmnt-by:         IX-MNT\nmembers:        AS-EXAMPLE\nmembers:        AS-OTHER\nsource:         RIPE\n"
	if o.Text != text || o.Entries != 2 || o.Off != "registry_off" || !o.Changed || o.Hold != "first" || o.Notes == nil || o.Sends == nil || o.Changes == nil {
		t.Errorf("%+v", o)
	}
	if bad := h.refused(422, "invalid", "op", "POST", "/registry-objects", registryForm(nil)); bad.Error.Fields["name"] != "taken" {
		t.Errorf("twice: %+v", bad)
	}
	path := fmt.Sprintf("/registry-objects/%d", o.ID)

	// Nothing is asked before the switch is on, whatever button is pressed.
	h.refused(409, "registry_off", "op", "GET", path+"/registry", nil)
	h.refused(409, "registry_off", "op", "GET", "/registry-objects/existing?type=as-set&name=AS-X&channel=ripe", nil)
	h.refused(409, "registry_off", "op", "POST", path+"/send", map[string]any{"seen": o.Hash})
	h.must("op", "PUT", "/settings", registrySet(map[string]any{"registry.ripe": true}), nil)
	h.refused(409, "registry_no_key", "op", "POST", path+"/send", map[string]any{"seen": o.Hash})
	if len(asked) > 0 {
		t.Fatalf("asked %v", asked)
	}
	h.must("op", "PUT", "/settings", registrySet(map[string]any{"registry.ripeKey": "c2VjcmV0"}), nil)
	if bad := h.refused(422, "invalid", "op", "POST", path+"/send", map[string]any{}); bad.Error.Fields["seen"] != "required" {
		t.Errorf("sent without a look: %+v", bad)
	}
	h.refused(409, "registry_moved", "op", "POST", path+"/send", map[string]any{"seen": "older"})
	if h.must("op", "POST", path+"/send", map[string]any{"seen": o.Hash}, &o); o.Last != "missing" || o.Hold != "missing" || o.Sends[0].Answer != "Error: No entries found" || o.Sends[0].Way != "person" {
		t.Errorf("not there yet: %+v", o.Sends)
	}
	if h.must("op", "POST", path+"/send", map[string]any{"seen": o.Hash, "create": true}, &o); o.Last != "accepted" || o.Changed || o.AcceptedAt == "" {
		t.Errorf("created: %+v", o)
	}
	if got := h.text(`SELECT group_concat(changes, ' ') FROM audit_log WHERE action = 'send' AND entity = 'registry_object'`); got != `{"members":[null,2],"outcome":[null,"missing"]} {"members":[null,2],"outcome":[null,"accepted"]}` {
		t.Errorf("audit: %s", got)
	}
	var found struct {
		Found, Same bool
		Lines       []registry.Line
	}
	if h.must("op", "GET", path+"/registry", nil, &found); !found.Found || found.Same || !slices.Contains(found.Lines, registry.Line{Op: "+", Text: "members:        AS-EXAMPLE"}) || !slices.Contains(found.Lines, registry.Line{Op: "-", Text: "descr:          Older"}) {
		t.Errorf("compared: %+v", found)
	}
	var parts struct {
		Found         bool
		Before, After string
	}
	if h.must("op", "GET", "/registry-objects/existing?type=as-set&name=as-set-ix-rs&channel=ripe", nil, &parts); parts.Before != "descr:          Older" || parts.After != "mnt-by:         IX-MNT" {
		t.Errorf("existing: %+v", parts)
	}
	for _, a := range asked {
		if !strings.Contains(a, " https://rest.db.ripe.net/RIPE/as-set") {
			t.Errorf("asked %s", a)
		}
	}

	// The job sends what has changed once a person has sent it before.
	h.must("op", "PUT", path, registryForm(map[string]any{"automatic": true, "leaveOut": []int{64500}, "version": o.Version}), nil)
	run := func(name string) (string, error) {
		i := slices.IndexFunc(h.Jobs(), func(j jobs.Job) bool { return j.Name == name })
		return h.Jobs()[i].Run(t.Context())
	}
	if said, err := run("registry-objects"); err != nil || said != jobs.Say("registry_sent", "sent", 1, "unchanged", 0, "off", 0) {
		t.Errorf("%s %v", said, err)
	}
	h.must("op", "GET", path, nil, &o)
	if o.Entries != 1 || o.Sends[0].Way != "job" || o.Changed || !strings.HasPrefix(asked[len(asked)-1], "PUT ") {
		t.Errorf("after the job: %+v %v", o, asked)
	}
	h.exec(`UPDATE port_vlans SET rs_client = 0`)
	_, err := run("registry-objects")
	if p := (*jobs.Problem)(nil); !errors.As(err, &p) || p.Code != "registry_open" || p.Detail != "AS-SET-IX-RS" || p.Counts[0].N != 1 {
		t.Errorf("an empty list: %v", err)
	}
	if h.must("op", "GET", path, nil, &o); o.Hold != "empty" || o.EntriesBefore != 1 {
		t.Errorf("held: %+v", o)
	}
	var page Page[RegistryRow]
	if h.must("op", "GET", "/registry-objects", nil, &page); page.Total != 1 || page.Items[0].Hold != "empty" || page.Items[0].Last != "accepted" {
		t.Errorf("list: %+v", page)
	}
	h.gone(path)
	h.refused(404, "not_found", "op", "GET", path, nil)
}

// By mail, the password goes to the registry and is shown to nobody.
func TestRegistryByMail(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`UPDATE members SET name = 'Smith & <Co>' WHERE id = 2`)
	var o RegistryDetail
	h.must("op", "POST", "/registry-objects", registryForm(map[string]any{"type": "aut-num", "name": "64999", "channel": "mail", "source": "radb", "members": "rs4", "announce": "AS-SET-IX"}), &o)
	path := fmt.Sprintf("/registry-objects/%d", o.ID)
	h.refused(409, "registry_no_address", "op", "POST", path+"/send", map[string]any{"seen": o.Hash})
	h.must("op", "PUT", "/settings", registrySet(map[string]any{"registry.mailTo": "auto@registry.example", "registry.password": "hush hush", "registry.replyTo": "noc@ix.example"}), nil)
	// Whoever changes the address has to know the password.
	if bad := h.refused(422, "invalid", "op", "PUT", "/settings", registrySet(map[string]any{"registry.mailTo": "me@evil.example"})); bad.Error.Fields["registry.password"] != "enter_again" {
		t.Errorf("%+v", bad)
	}
	if h.must("op", "POST", path+"/send", map[string]any{"seen": o.Hash}, &o); o.Last != "accepted" || o.Changed || !o.Password {
		t.Errorf("sent: %+v", o)
	}
	sent := h.mail.Sent()
	if len(sent) != 1 || sent[0].Subject != "Changes to AS64999 via Peerloom" || sent[0].To[0] != "auto@registry.example" || sent[0].ReplyTo != "noc@ix.example" ||
		!strings.HasPrefix(sent[0].Text, "password:       hush hush\naut-num:        AS64999\n") || !strings.Contains(sent[0].Text, "import:         from AS64500 accept AS-EXAMPLE # Smith & <Co>\n") || strings.Contains(sent[0].Text, "\n\n") {
		t.Errorf("%+v", sent)
	}
	if h.text(`SELECT count(*) FROM registry_sends WHERE body LIKE '%hush%'`)+h.text(`SELECT count(*) FROM audit_log WHERE changes LIKE '%hush%'`) != "00" {
		t.Error("the password is stored in the clear")
	}

	// A mail that the server puts off has not arrived. It counts once it has.
	h.exec(`UPDATE members SET as_set_v4 = 'AS-NEW' WHERE id = 2`)
	h.mail.Fail(errors.New("connection refused"))
	h.must("op", "GET", path, nil, &o)
	if h.must("op", "POST", path+"/send", map[string]any{"seen": o.Hash}, &o); o.Last != "waiting" || !o.Changed || o.Sends[0].MailID == 0 {
		t.Errorf("waiting: %+v", o.Sends)
	}
	id := h.text(`SELECT max(id) FROM outbox_recipients`)
	var m QueuedMailDetail
	if h.must("op", "GET", "/mail-queue/"+id, nil, &m); m.Text == nil || strings.Contains(*m.Text, "hush") || !strings.HasPrefix(*m.Text, "password:       •••\naut-num:") {
		t.Errorf("in the queue: %+v", m.Text)
	}
	h.mail.Fail(nil)
	h.must("op", "POST", "/mail-queue/"+id+"/retry", nil, nil)
	if h.must("op", "GET", path, nil, &o); o.Last != "accepted" || o.Changed {
		t.Errorf("after the mail left: %+v", o.Sends)
	}
	h.refused(409, "registry_by_mail", "op", "GET", path+"/registry", nil)

	// Who sent it stays readable when the account is gone.
	h.exec(`UPDATE registry_sends SET user_id = 2`)
	h.exec(`DELETE FROM users WHERE id = 2`)
	if h.must("op", "GET", path, nil, &o); o.Sends[0].By != "Maria Manager" {
		t.Errorf("sent by %q", o.Sends[0].By)
	}
}

func TestExchangeComparison(t *testing.T) {
	h := peeringWorldLab(t)
	h.exec(`INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','f'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R'); INSERT INTO vendors (id,name) VALUES (1,'V');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'a','a'),(2,2,1,1,'b','b');
		INSERT INTO switch_ports (id,switch_id,name,role,speed_mbps) SELECT id, iif(port_id > 10, 2, 1), 'p' || id, 'peering', 10000 FROM port_links; UPDATE port_links SET switch_port_id = id; UPDATE port_links SET speed_mbps = 1000 WHERE port_id = 1; UPDATE port_links SET rate_limit_mbps = 500 WHERE port_id = 3`)
	files := map[string]string{
		"/one.json": `{"ixp_list":[{"ixp_id":0,"shortname":"North"},{"ixp_id":3,"shortname":"South"}],"member_list":[
			{"asnum":64500,"name":"Example there","connection_list":[{"ixp_id":0,"if_list":[{"if_speed":100000}]},{"ixp_id":3,"if_list":[{"if_speed":25500}]}]},
			{"asnum":64700,"name":"=Prospect","url":"https://prospect.example","contact_email":["peer@prospect.example"],"contact_phone":["+1 555"],"connection_list":[{"ixp_id":0,"if_list":[{"if_speed":10000}]}]}]}`,
	}
	asked := 0
	there := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if body, ok := files[r.URL.Path]; ok {
			io.WriteString(w, body)
			return
		}
		http.Error(w, "gone fishing", 503)
	}))
	defer there.Close()
	h.refused(403, "forbidden", "mgr", "POST", "/comparison", map[string]any{"a": "here", "b": "1"})

	// The form reads the file first and offers what is in it.
	var probe struct {
		Code, Detail string
		Exchanges    []struct {
			ID, Networks int
			Name         string
		}
	}
	if h.must("op", "POST", "/comparison-sources/test", map[string]any{"url": there.URL + "/one.json"}, &probe); probe.Code != "" || len(probe.Exchanges) != 2 || probe.Exchanges[0].Name != "North" || probe.Exchanges[0].Networks != 2 {
		t.Errorf("%+v", probe)
	}
	if h.must("op", "POST", "/comparison-sources/test", map[string]any{"url": there.URL + "/none"}, &probe); probe.Code != "unreachable" || !strings.Contains(probe.Detail, "503") {
		t.Errorf("%+v", probe)
	}
	if bad := h.refused(422, "invalid", "op", "POST", "/comparison-sources", map[string]any{"name": "", "url": "ftp://x"}); len(bad.Error.Fields) != 3 || bad.Error.Fields["ixpId"] != "required" || bad.Error.Fields["url"] != "url" {
		t.Errorf("%+v", bad.Error)
	}
	var north, south ComparisonSource
	h.must("op", "POST", "/comparison-sources", map[string]any{"name": "North", "url": there.URL + "/one.json", "ixpId": 0}, &north)
	h.must("op", "POST", "/comparison-sources", map[string]any{"name": "South", "url": there.URL + "/one.json", "ixpId": 3}, &south)
	if bad := h.refused(422, "invalid", "op", "POST", "/comparison-sources", map[string]any{"name": "north", "url": there.URL, "ixpId": 1}); bad.Error.Fields["name"] != "taken" {
		t.Errorf("%+v", bad.Error)
	}

	type answer struct {
		A, B ComparisonSide
		Rows []ComparisonRow
	}
	compare := func(a, b string, fresh bool) (out answer, shown string) {
		h.t.Helper()
		h.must("op", "POST", "/comparison", map[string]any{"a": a, "b": b, "fresh": fresh}, &out)
		speed := func(n *int64) string {
			if n == nil {
				return "-"
			}
			return fmt.Sprint(*n)
		}
		for _, r := range out.Rows {
			shown += fmt.Sprintf("%d %s %s; ", r.ASN, speed(r.SpeedA), speed(r.SpeedB))
		}
		return out, strings.TrimSpace(shown)
	}
	asked = 0
	out, shown := compare("here", fmt.Sprint(north.ID), false)
	// 64500 has a port of 1000 and two of 10000 here; 64501 one of 500 and one of 10000.
	if shown != "64500 21000 100000; 64501 10500 -; 64700 - 10000;" || asked != 1 || out.A.Name != "Test IX" || out.B.Name != "North" || out.B.ReadAt == "" || out.B.Error != "" || out.Rows[0].MemberID != 2 || out.Rows[0].Name != "Example Net" || out.Rows[2].MemberID != 0 {
		t.Errorf("%s, asked %d times, %+v", shown, asked, out)
	}
	if _, shown := compare("here-2", fmt.Sprint(south.ID), false); shown != "64500 10000 25500; 64501 10000 -;" || asked != 1 {
		t.Errorf("one infrastructure: %s, asked %d times", shown, asked)
	}
	// Two exchanges in one file are read once, now and after an hour.
	if _, shown := compare(fmt.Sprint(north.ID), fmt.Sprint(south.ID), true); shown != "64500 100000 25500; 64700 10000 -;" || asked != 2 {
		t.Errorf("%s, asked %d times", shown, asked)
	}
	// Without a file nobody knows who is there: nobody is "only here".
	var never ComparisonSource
	h.must("op", "POST", "/comparison-sources", map[string]any{"name": "Never", "url": there.URL + "/none", "ixpId": 1}, &never)
	if out, shown := compare("here", fmt.Sprint(never.ID), false); shown != "" || out.Rows == nil || out.B.Error != "unreachable" || out.B.ReadAt != "" {
		t.Errorf("%s %+v", shown, out.B)
	}
	h.gone(fmt.Sprintf("/comparison-sources/%d", never.ID))
	asked = 2
	h.exec(`UPDATE comparison_files SET tried_at = '2026-01-01T00:00:00Z'`)
	files["/one.json"] = `<html>maintenance</html>`
	out, shown = compare("here", fmt.Sprint(north.ID), false)
	if shown != "64500 21000 100000; 64501 10500 -; 64700 - 10000;" || out.B.Error != "bad_answer" || out.B.Detail != "<html>maintenance</html>" || out.B.ReadAt == "" {
		t.Errorf("a bad file: %s %+v", shown, out.B)
	}
	var list Page[ComparisonSource]
	if h.must("op", "GET", "/comparison-sources", nil, &list); list.Total != 2 || list.Items[0].Error != "bad_answer" {
		t.Errorf("%+v", list)
	}
	for want, pair := range map[string][2]string{"same": {"here", "here"}, "missing": {"here", "99"}, "missing ": {"here", "here-9"}, "missing  ": {"here", "x"}, "required": {"here", ""}} {
		if bad := h.refused(422, "invalid", "op", "POST", "/comparison", map[string]any{"a": pair[0], "b": pair[1]}); bad.Error.Fields["b"] != strings.TrimSpace(want) {
			t.Errorf("%v: %+v", pair, bad.Error)
		}
	}

	// The number is wrong: say which ones the file has.
	h.must("op", "PUT", fmt.Sprintf("/comparison-sources/%d", south.ID), map[string]any{"name": "South", "url": there.URL + "/one.json", "ixpId": 8, "version": south.Version}, nil)
	h.exec(`UPDATE comparison_files SET error = ''`)
	if out, shown := compare("here", fmt.Sprint(south.ID), false); shown != "" || out.B.Error != "no_exchange" || len(out.B.Exchanges) != 2 {
		t.Errorf("%+v", out.B)
	}

	w := h.get("op", fmt.Sprintf("/comparison.csv?a=here&b=%d&group=b", north.ID))
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(w.Body.String(), "\ufeff"))).ReadAll()
	if err != nil || len(rows) != 2 || strings.Join(rows[1], "|") != "64700|'=Prospect||10000|https://prospect.example|peer@prospect.example|'+1 555|" || rows[0][3] != "Mbit/s North" {
		t.Errorf("%q %v", rows, err)
	}
	h.gone(fmt.Sprintf("/comparison-sources/%d", south.ID))
	if h.text(`SELECT count(*) FROM comparison_files`) != "1" {
		t.Error("the file of an exchange that is still there has gone")
	}
	h.gone(fmt.Sprintf("/comparison-sources/%d", north.ID))
	if h.text(`SELECT count(*) FROM comparison_files`) != "0" {
		t.Error("a file is left behind")
	}
}

func TestNamesOfNumbers(t *testing.T) {
	h := peeringWorldLab(t)
	asked := 0
	h.Registry = registryFake(func(r *http.Request) (int, string) {
		asked++
		return 200, "asn,name,class,cc\nAS64500,\"Example, Ltd\",Eyeball,IE\nAS15169,Google,Content,US\nbroken\n"
	})
	run := func() (string, error) {
		i := slices.IndexFunc(h.Jobs(), func(j jobs.Job) bool { return j.Name == "as-names" })
		return h.Jobs()[i].Run(t.Context())
	}
	h.refused(404, "as_names_off", "view", "GET", "/v4/aut-num/64500", nil)
	h.refused(401, "signed_out", "", "GET", "/v4/aut-num/64500", nil)
	if said, err := run(); err != nil || said != jobs.Say("as_names_off") || asked != 0 {
		t.Errorf("switched off: %s %v, asked %d times", said, err, asked)
	}
	// Switching it on asks for the job at once.
	h.exec(`INSERT INTO jobs (name, daily_at, next_run_at) VALUES ('as-names', '05:00', '2099-01-01T00:00:00.000Z')`)
	h.must("op", "PUT", "/settings", registrySet(map[string]any{"lookup.names": true, "lookup.namesUrl": "https://names.example/list.csv", "lookup.contact": "noc@ix.example"}), nil)
	if h.text(`SELECT requested_at IS NOT NULL FROM jobs WHERE name = 'as-names'`) != "1" {
		t.Error("the list would come some time within a week")
	}
	if said, err := run(); err != nil || said != jobs.Say("as_names", "names", 2, "skipped", 1) {
		t.Errorf("%s %v", said, err)
	}
	for path, want := range map[string]string{"/v4/aut-num/15169": "Number  : 15169\nName    : Google\nClass   : Content\nCountry : US\n", "/v4/aut-num/as64500": "Number  : 64500\nName    : Example, Ltd\nClass   : Eyeball\nCountry : IE\n"} {
		if w := h.get("view", path); w.Code != 200 || w.Body.String() != want || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := h.get("view", "/v4/aut-num/15169?format=json"); strings.TrimSpace(w.Body.String()) != `{"asn":15169,"name":"Google","class":"Content","country":"US","member":null}` {
		t.Errorf("%s", w.Body)
	}
	if w := h.get("view", "/v4/aut-num/64500?format=json"); !strings.Contains(w.Body.String(), `"member":{"id":2,"name":"Example Net"}`) {
		t.Errorf("%s", w.Body)
	}
	h.refused(404, "asn_unknown", "view", "GET", "/v4/aut-num/7", nil)
	h.refused(404, "asn_unknown", "view", "GET", "/v4/aut-num/seven", nil)
	var found PeeringLookup
	if h.must("view", "GET", "/lookup?q=AS15169", nil, &found); found.Named == nil || found.Named.Name != "Google" || found.Whois {
		t.Errorf("%+v", found)
	}
	// Members are named by their record, others by the list.
	var some struct{ Items []registry.Name }
	if h.must("view", "GET", "/as-names?asns=15169,64501,64506,7,x,64500", nil, &some); len(some.Items) != 3 || !slices.Contains(some.Items, registry.Name{ASN: 64501, Name: "Other"}) || !slices.Contains(some.Items, registry.Name{ASN: 64500, Name: "Example", Class: "Eyeball", Country: "IE"}) {
		t.Errorf("%+v", some.Items)
	}
	h.refused(401, "signed_out", "", "GET", "/as-names?asns=1", nil)
	var info registry.NamesInfo
	if h.must("op", "GET", "/as-names/list", nil, &info); info.Names != 2 || info.Source != "https://names.example/list.csv" || info.Skipped != 1 || info.At == "" {
		t.Errorf("%+v", info)
	}
	// A list that cannot be read leaves the stored one alone.
	h.Registry = registryFake(func(*http.Request) (int, string) { return 200, "<html>" })
	if _, err := run(); err == nil || h.text(`SELECT count(*) FROM as_names`) != "2" {
		t.Errorf("%v", err)
	}
}

func TestWhoisQuestions(t *testing.T) {
	h := peeringWorldLab(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	asked, quiet := []string{}, true
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			b := make([]byte, 200)
			n, _ := c.Read(b)
			if asked = append(asked, strings.TrimSpace(string(b[:n]))); !quiet {
				io.WriteString(c, "route: <"+strings.TrimSpace(string(b[:n]))+"> & more\r\n")
			}
			c.Close()
		}
	}()
	h.refused(503, "whois_off", "view", "GET", "/v4/prefix-whois/192.0.2.0/24", nil)
	h.refused(503, "whois_off", "view", "GET", "/lookup/whois?q=192.0.2.0/24", nil)
	for _, host := range []string{"whois://x", "whois.example:43", "[2001:db8::1]", "fe80::1%eth0"} {
		if bad := h.refused(422, "invalid", "op", "PUT", "/settings", registrySet(map[string]any{"lookup.whoisHost": host})); bad.Error.Fields["lookup.whoisHost"] != "host" {
			t.Errorf("%s: %+v", host, bad.Error)
		}
	}
	h.must("op", "PUT", "/settings", registrySet(map[string]any{"lookup.whoisHost": "2001:DB8:0::1"}), nil)
	if got := h.text(`SELECT value->>'whoisHost' FROM settings WHERE key = 'lookup'`); got != "2001:db8::1" {
		t.Errorf("stored %q", got)
	}
	h.must("op", "PUT", "/settings", registrySet(map[string]any{"lookup.whois": true, "lookup.whoisHost": "127.0.0.1", "lookup.whoisPort": l.Addr().(*net.TCPAddr).Port}), nil)
	registryPace = &peopleLimiter{max: 30, window: time.Minute}
	h.refused(401, "signed_out", "", "GET", "/v4/prefix-whois/192.0.2.0/24", nil)
	h.refused(400, "bad_prefix", "view", "GET", "/v4/prefix-whois/example/24", nil)
	h.refused(400, "bad_mask", "view", "GET", "/v4/prefix-whois/192.0.2.0/33", nil)
	h.refused(400, "bad_mask", "view", "GET", "/v4/prefix-whois/192.0.2.0/x", nil)

	// A failure is forgotten, an answer is kept. Only operators learn the cause.
	if e := h.refused(502, "whois_unreachable", "view", "GET", "/v4/prefix-whois/192.0.2.0/24", nil); e.Error.Details != nil {
		t.Errorf("%+v", e.Error)
	}
	if e := h.refused(502, "whois_unreachable", "op", "GET", "/v4/prefix-whois/192.0.2.0/24", nil); e.Error.Details["detail"] == "" {
		t.Errorf("%+v", e.Error)
	}
	quiet = false
	for range 2 {
		if w := h.get("view", "/v4/prefix-whois/192.0.2.0/24"); w.Code != 200 || w.Body.String() != "route: <192.0.2.0/24> & more\n" {
			t.Errorf("%d %q", w.Code, w.Body)
		}
	}
	h.get("view", "/v4/prefix-whois/2001:DB8::1")
	var a registryAnswer
	if h.must("view", "GET", "/lookup/whois?q=2001:db8::1/128", nil, &a); a.Text != "route: <2001:db8::1> & more\n" || a.At == "" || !strings.HasPrefix(a.Server, "127.0.0.1 ") {
		t.Errorf("%+v", a)
	}
	if want := []string{"192.0.2.0/24", "192.0.2.0/24", "192.0.2.0/24", "2001:db8::1"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q", asked)
	}
	var found PeeringLookup
	if h.must("view", "GET", "/lookup?q=192.0.2.0/24", nil, &found); !found.Whois || found.Named != nil {
		t.Errorf("%+v", found)
	}
	// 27 more for this person, and none after that. Others can still ask.
	for i := range 40 {
		want := 200
		if i >= 27 {
			want = 429
		}
		if w := h.get("view", fmt.Sprintf("/v4/prefix-whois/198.51.100.%d", i)); w.Code != want {
			t.Fatalf("question %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := h.get("view", "/v4/prefix-whois/198.51.100.0"); w.Code != 200 {
		t.Errorf("an answer that is there already: %d", w.Code)
	}
	if w := h.get("mgr", "/v4/prefix-whois/198.51.100.200"); w.Code != 200 {
		t.Errorf("another person: %d", w.Code)
	}
}

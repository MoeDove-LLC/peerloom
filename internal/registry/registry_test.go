package registry

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
)

// lab is an exchange with route servers of AS64999 and these members:
//
//	1 the exchange itself, with the number of its route servers
//	2 AS64500, both families at the route servers, with one set for each
//	3 AS64501, IPv4 at the route servers, a set with a registry in front
//	4 AS64502, connected only, a set that no registry would take
//	5 AS64503, suspended, at the route servers
//	6 AS64504, port not in service
//	7 AS64505, shares the set of 2, IPv6 at the route servers
//	8 no AS number, connected
//	9 AS64506, left the exchange
func lab(t *testing.T) (*sql.DB, *Service) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn,status,as_set_v4,as_set_v6,joined_on,left_on) VALUES
		(1,'Test IX','ix','IX','internal',64999,'normal',NULL,NULL,NULL,NULL), (2,'Example' || char(10) || 'source: EVIL 网络','ex','Ex','full',64500,'normal','AS-EXAMPLE','AS-EXAMPLE6','2020-01-01',NULL),
		(3,'Münch & Söhne','mu','Mu','full',64501,'normal','RIPE::AS-MUENCH',NULL,'2020-01-01',NULL), (4,'示例网络','cn','Cn','full',64502,'normal','AS-BAD NAME',NULL,'2020-01-01',NULL),
		(5,'Late Payer','lp','Lp','full',64503,'suspended',NULL,NULL,'2020-01-01',NULL), (6,'Soon','so','So','full',64504,'normal',NULL,NULL,'2020-01-01',NULL),
		(7,'Example Two','e2','E2','probono',64505,'normal','as-example',NULL,'2020-01-01',NULL), (8,'Nameless','nl','Nl','full',NULL,'normal',NULL,NULL,'2020-01-01',NULL), (9,'Gone','go','Go','full',64506,'normal',NULL,NULL,'2020-01-01','2021-01-01');
		INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','f'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R'); INSERT INTO vendors (id,name) VALUES (1,'V');
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'s','s');
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'LAN',10,'lan');
		INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,quarantine) VALUES (1,'rs1-v4',1,4,'server','RS1','rs1','192.0.2.8','192.0.2.8',64999,'bird2',0),(2,'rs1-v6',1,6,'server','RS1','rs1','192.0.2.8','2001:db8::8',64999,'bird2',0),
			(3,'rsq',1,4,'server','Q','q','192.0.2.7','192.0.2.7',64999,'bird2',1);`); err != nil {
		t.Fatal(err)
	}
	for id, state := range map[int]string{1: "connected", 2: "connected", 3: "connected", 4: "connected", 5: "connected", 6: "awaitingxconnect", 7: "connected", 8: "connected", 9: "connected"} {
		rs, v4, v6 := 0, 0, 0
		switch id {
		case 2, 5, 9:
			rs, v4, v6 = 1, 1, 1
		case 3, 1:
			rs, v4 = 1, 1
		case 7:
			rs, v6 = 1, 1
		case 4:
			v4 = 1
		}
		if _, err := d.Exec(`INSERT INTO switch_ports (id,switch_id,name) VALUES (?1,1,'e' || ?1); INSERT INTO ports (id,member_id) VALUES (?1,?1); INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (?1,?1,?1,?2);
			INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (?1,1,4,'192.0.2.' || (10 + ?1),randomblob(16)),(?1 + 50,1,6,'2001:db8::' || ?1,randomblob(16));
			INSERT INTO port_vlans (id,port_id,vlan_id,rs_client,ipv4_enabled,ipv6_enabled,ipv4_id,ipv6_id) VALUES (?1,?1,1,?3,?4,?5,?1,?1 + 50)`, id, state, rs, v4, v6); err != nil {
			t.Fatal(id, err)
		}
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{7}, 32))
	return d, &Service{DB: d, Box: box}
}

func build(t *testing.T, d *sql.DB, o Object) Text {
	t.Helper()
	if c := o.Check(); len(c) > 0 {
		t.Fatalf("%+v: %v", o, c)
	}
	text, err := Build(t.Context(), d, o)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestSets(t *testing.T) {
	d, _ := lab(t)
	set := Object{Type: "as-set", Name: "as-set-ix", Channel: "ripe", Before: "descr: Members\nmnt-by:IX-MNT\n", After: "remarks:\n+       more\n\n"}
	for members, want := range map[string]string{
		"connected": "AS-EXAMPLE AS-MUENCH AS64502 AS64503",
		"rs":        "AS-EXAMPLE AS-MUENCH", "rs4": "AS-EXAMPLE AS-MUENCH", "rs6": "AS-EXAMPLE6 AS-EXAMPLE", "none": "",
	} {
		set.Members = members
		text := build(t, d, set)
		want := "as-set:         AS-SET-IX\ndescr:          Members\nmnt-by:         IX-MNT\n" + strings.ReplaceAll(" "+want, " ", "\nmembers:        ")[1:] + "\nremarks:\n+       more\nsource:         RIPE\n"
		if want = strings.Replace(want, "members:        \n", "", 1); text.String() != want {
			t.Errorf("%s:\n%s\nwant\n%s", members, text, want)
		}
		if n := strings.Count(want, "members:"); text.Entries != n {
			t.Errorf("%s: %d members counted, not %d", members, text.Entries, n)
		}
	}
	set.Members, set.LeaveOut = "connected", []int64{64502}
	text := build(t, d, set)
	if strings.Contains(text.String(), "64502") || strings.Contains(text.String(), "64999") || !slices.Equal(text.Own, []int64{64999}) {
		t.Errorf("left out: %v\n%s", text.Own, text)
	}
	if len(text.Notes) != 1 || text.Notes[0].Code != "no_number" || text.Notes[0].Member != "Nameless" {
		t.Errorf("notes: %+v", text.Notes)
	}
	set.LeaveOut = nil
	if text = build(t, d, set); len(text.Notes) != 2 || text.Notes[1].Code != "bad_set" && text.Notes[0].Code != "bad_set" {
		t.Errorf("notes: %+v", text.Notes)
	}
	// The exchange itself may well have no number.
	if _, err := d.Exec(`UPDATE members SET asn = NULL WHERE kind = 'internal'`); err != nil {
		t.Fatal(err)
	}
	if text = build(t, d, set); len(text.Notes) != 2 {
		t.Errorf("notes with an exchange without a number: %+v", text.Notes)
	}
}

func TestNumbers(t *testing.T) {
	d, _ := lab(t)
	o := Object{Type: "aut-num", Name: "64510", Channel: "mail", Source: "radb", Before: "as-name: IX", After: "admin-c: X-RIPE", Members: "connected", Style: "simple", Announce: "as-set-ix"}
	// A name of a member must not add a line of its own, whatever is in it.
	want := `aut-num:        AS64510
as-name:        IX
import:         from AS64500 accept AS-EXAMPLE # Example source: EVIL
export:         to AS64500 announce AS-SET-IX
import:         from AS64501 accept AS-MUENCH # Münch & Söhne
export:         to AS64501 announce AS-SET-IX
import:         from AS64502 accept AS64502
export:         to AS64502 announce AS-SET-IX
import:         from AS64503 accept AS64503 # Late Payer
export:         to AS64503 announce AS-SET-IX
import:         from AS64505 accept AS-EXAMPLE # Example Two
export:         to AS64505 announce AS-SET-IX
admin-c:        X-RIPE
source:         RADB
`
	if got := build(t, d, o); got.String() != want || got.Entries != 5 {
		t.Errorf("%d members\n%s", got.Entries, got)
	}
	o.Name, o.Members, o.Style = "AS64999", "rs", "sessions"
	want = `import:         from AS64500 192.0.2.12 at 192.0.2.8 accept AS-EXAMPLE # Example source: EVIL
export:         to AS64500 192.0.2.12 at 192.0.2.8 announce AS-SET-IX
mp-import:      afi ipv6.unicast from AS64500 2001:db8::2 at 2001:db8::8 accept AS-EXAMPLE6 # Example source: EVIL
mp-export:      afi ipv6.unicast to AS64500 2001:db8::2 at 2001:db8::8 announce AS-SET-IX
import:         from AS64501 192.0.2.13 at 192.0.2.8 accept AS-MUENCH # Münch & Söhne
export:         to AS64501 192.0.2.13 at 192.0.2.8 announce AS-SET-IX
mp-import:      afi ipv6.unicast from AS64505 2001:db8::7 at 2001:db8::8 accept AS-EXAMPLE # Example Two
mp-export:      afi ipv6.unicast to AS64505 2001:db8::7 at 2001:db8::8 announce AS-SET-IX`
	got := build(t, d, o)
	if lines := strings.Join(got.Lines[2:len(got.Lines)-2], "\n"); lines != want || got.Entries != 3 {
		t.Errorf("%d members\n%s", got.Entries, lines)
	}
	o.Members = "rs6"
	if got := build(t, d, o); strings.Contains(got.String(), "\nimport:") || got.Entries != 2 {
		t.Errorf("only IPv6:\n%s", got)
	}
	if o.Name = "AS64511"; build(t, d, o).Entries != 0 { // no route server has this number
		t.Error("sessions of another AS number")
	}
}

func TestObjectFields(t *testing.T) {
	good := Object{Type: "as-set", Name: "AS64500:AS-SET", Channel: "ripe-test", Members: "rs", Source: "whatever"}
	if c := good.Check(); len(c) > 0 || good.Source != "TEST" || good.Style != "simple" || good.LeaveOut == nil {
		t.Errorf("%+v %v", good, c)
	}
	for field, change := range map[string]func(*Object){
		"type choice":   func(o *Object) { o.Type = "person" },
		"name required": func(o *Object) { o.Name = " " },
		"name set":      func(o *Object) { o.Name = "RIPE::AS-SET" },
		"name set ":     func(o *Object) { o.Name = "AS64500" },
		"name asn":      func(o *Object) { o.Type, o.Announce, o.Style, o.Name = "aut-num", "ANY", "simple", "AS-SET" },
		// Orders to the registry and what is written by itself.
		"before rpsl_own":   func(o *Object) { o.Before = "descr: x\nDelete: gone" },
		"after rpsl_own":    func(o *Object) { o.After = "source: RIPE" },
		"before rpsl":       func(o *Object) { o.Before = "+ goes on with nothing" },
		"before rpsl ":      func(o *Object) { o.Before = "no name" },
		"after rpsl_empty":  func(o *Object) { o.After = "mnt-by:" },
		"before latin":      func(o *Object) { o.Before = "descr: 网络" },
		"source registry":   func(o *Object) { o.Channel, o.Source = "mail", "RADB\nx" },
		"source required":   func(o *Object) { o.Channel, o.Source = "mail", "" },
		"announce required": func(o *Object) { o.Type, o.Name, o.Style = "aut-num", "1", "simple" },
		"announce set":      func(o *Object) { o.Type, o.Name, o.Style, o.Announce = "aut-num", "1", "simple", "AS-X\nAS-Y" },
		"members rs_only": func(o *Object) {
			o.Type, o.Name, o.Style, o.Announce, o.Members = "aut-num", "1", "sessions", "ANY", "connected"
		},
		"leaveOut asn": func(o *Object) { o.LeaveOut = []int64{0} },
	} {
		o := good
		change(&o)
		name, code, _ := strings.Cut(strings.TrimSpace(field), " ")
		if c := o.Check(); c[name] != code || len(c) != 1 {
			t.Errorf("%s: %v", field, c)
		}
	}
}

func TestDiff(t *testing.T) {
	show := func(older, newer string) string {
		var b strings.Builder
		for _, l := range Diff(strings.Fields(older), strings.Fields(newer)) {
			b.WriteString(l.Op + l.Text + " ")
		}
		return strings.TrimSpace(b.String())
	}
	for _, x := range [][3]string{{"a b c", "a b c", "=a =b =c"}, {"a b c", "a x c", "=a -b +x =c"}, {"", "a", "+a"}, {"a", "", "-a"}, {"a b c d", "b c d a", "-a =b =c =d +a"}, {"r r s", "r s s", "=r -r =s +s"}, {"", "", ""}} {
		if got := show(x[0], x[1]); got != x[2] {
			t.Errorf("%q to %q: %s", x[0], x[1], got)
		}
	}
	if Changed(Diff([]string{"mnt-by:   X"}, []string{"mnt-by: X"})) {
		t.Error("spaces count as a change")
	}
	var long, other []string
	for i := range 20_000 {
		long = append(long, fmt.Sprint("members: AS", i))
	}
	other = append(append(other, long[5000:]...), long[:5000]...)
	if d := Diff(long, other); len(d) != 25_000 {
		t.Errorf("%d lines", len(d))
	}
}

// ripeFake stands in for the REST interface of the RIPE database. Requests for
// its real addresses end up here.
type ripeFake struct {
	t        *testing.T
	have     map[string][]ripeAttribute // by path
	requests []*http.Request
	bodies   []string
	answer   func(w http.ResponseWriter) bool // instead of the usual one
}

func (f *ripeFake) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		f.t.Errorf("%s goes over %s", r.URL, r.URL.Scheme)
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		f.bodies = append(f.bodies, string(raw))
	}
	f.requests = append(f.requests, r)
	w := httptest.NewRecorder()
	if f.answer == nil || !f.answer(w) {
		at := r.URL.Host + r.URL.Path
		if r.Method == "POST" {
			var body ripeBody
			json.Unmarshal([]byte(f.bodies[len(f.bodies)-1]), &body)
			at += "/" + body.Objects.Object[0].Attributes.Attribute[0].Value
		}
		if _, there := f.have[at]; !there && r.Method != "POST" {
			w.WriteHeader(404)
			io.WriteString(w, `{"errormessages":{"errormessage":[{"severity":"Error","text":"ERROR:101: no entries found\n\nNo entries found in source %s.\n","args":[{"value":"RIPE"}]}]}}`)
		} else {
			if r.Method != "GET" {
				var body ripeBody
				json.Unmarshal([]byte(f.bodies[len(f.bodies)-1]), &body)
				f.have[at] = body.Objects.Object[0].Attributes.Attribute
			}
			var out ripeBody
			var o ripeObject
			for _, a := range f.have[at] {
				if value, comment, ok := strings.Cut(a.Value, " # "); ok {
					a.Value, a.Comment = value, comment
				}
				o.Attributes.Attribute = append(o.Attributes.Attribute, a)
			}
			o.Attributes.Attribute = append(o.Attributes.Attribute, ripeAttribute{Name: "created", Value: "2020-01-01T00:00:00Z"})
			out.Objects.Object = []ripeObject{o}
			json.NewEncoder(w).Encode(out)
		}
	}
	return w.Result(), nil
}

func (s *Service) with(t *testing.T, key, value string) {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO settings (key,value) VALUES (?1,?2) ON CONFLICT (key) DO UPDATE SET value = json_patch(value, ?2)`, key, value); err != nil {
		t.Fatal(err)
	}
}

func add(t *testing.T, d *sql.DB, o Object) (id int64) {
	t.Helper()
	if c := o.Check(); len(c) > 0 {
		t.Fatal(c)
	}
	if err := d.QueryRow(`INSERT INTO registry_objects (kind,name,channel,source,before,after,members,style,announce,automatic) VALUES (?,?,?,?,?,?,?,?,?,?) RETURNING id`, o.Type, o.Name, o.Channel, o.Source, o.Before, o.After, o.Members, o.Style, o.Announce, o.Automatic).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func trouble(err error) string {
	if e := (*Trouble)(nil); errors.As(err, &e) {
		return e.Code
	}
	return fmt.Sprint(err)
}

func TestSendToRipe(t *testing.T) {
	d, s := lab(t)
	f := &ripeFake{t: t, have: map[string][]ripeAttribute{}}
	s.HTTP = f
	id := add(t, d, Object{Type: "as-set", Name: "AS-SET-IX", Channel: "ripe", Before: "descr: one\n+ and two\nnotify: noc@example.net", Members: "connected", Automatic: true})
	person := Order{Way: "person"}

	// Nothing goes anywhere until somebody has switched it on and entered a key.
	for _, step := range [][2]string{{"registry_off", `{"ripe":true}`}, {"registry_no_key", ""}} {
		if _, err := s.Send(t.Context(), id, person); trouble(err) != step[0] {
			t.Errorf("%s: %v", step[0], err)
		}
		if run, err := s.RunDaily(t.Context()); err != nil || run.Off != 1 {
			t.Errorf("%s: the job did %+v %v", step[0], run, err)
		}
		if step[1] != "" {
			v, _ := s.Look(t.Context(), id)
			if _, _, err := s.Compare(t.Context(), v); trouble(err) != "registry_off" {
				t.Errorf("compared: %v", err)
			}
			s.with(t, "registry", step[1])
		}
	}
	if len(f.requests) > 0 {
		t.Fatal("asked without permission")
	}
	s.with(t, "registry", `{"ripeKeyEnc":"`+s.Box.Seal("settings:registry:ripeKey", "a2V5")+`"}`)

	// The job sends nothing that no person has sent once.
	if run, err := s.RunDaily(t.Context()); err != nil || len(run.Held) != 1 || len(f.requests) > 0 {
		t.Errorf("the job did %+v %v", run, err)
	}
	if x, err := s.Send(t.Context(), id, person); err != nil || x.Result != "missing" || !strings.Contains(x.Answer, "No entries found in source RIPE.") {
		t.Fatalf("an object that is not there: %+v %v", x, err)
	}
	if v, _ := s.Look(t.Context(), id); v.Hold != "missing" || !v.Changed {
		t.Errorf("%+v", v)
	}
	if x, err := s.Send(t.Context(), id, Order{Way: "person", Create: true}); err != nil || x.Result != "accepted" {
		t.Fatalf("created: %+v %v", x, err)
	}
	last := f.requests[len(f.requests)-1]
	if last.Method != "POST" || last.URL.String() != "https://rest.db.ripe.net/RIPE/as-set" || last.Header.Get("Authorization") != "Basic a2V5" || last.Header.Get("User-Agent") != "Peerloom" {
		t.Errorf("%s %s %v", last.Method, last.URL, last.Header)
	}
	if want := `{"objects":{"object":[{"source":{"id":"RIPE"},"attributes":{"attribute":[{"name":"as-set","value":"AS-SET-IX"},{"name":"descr","value":"one and two"},{"name":"notify","value":"noc@example.net"},{"name":"members","value":"AS-EXAMPLE"},`; !strings.HasPrefix(f.bodies[len(f.bodies)-1], want) {
		t.Error(f.bodies[len(f.bodies)-1])
	}

	v, err := s.Look(t.Context(), id)
	if err != nil || v.Changed || v.Hold != "" {
		t.Errorf("after it was accepted: %+v %v", v, err)
	}
	theirs, lines, err := s.Compare(t.Context(), v)
	if err != nil || !theirs.Found || Changed(lines) || f.requests[len(f.requests)-1].Header.Get("Authorization") != "" {
		t.Errorf("compared: %+v %v %v", theirs, lines, err)
	}
	if run, err := s.RunDaily(t.Context()); err != nil || run.Unchanged != 1 {
		t.Errorf("%+v %v", run, err)
	}
	// Looking at the text is not sending it: the next run still does.
	if _, err := d.Exec(`UPDATE port_links SET state = 'connected' WHERE id = 6`); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if v, err = s.Look(t.Context(), id); err != nil || !v.Changed || len(v.Changes) == 0 {
			t.Fatal(v, err)
		}
	}
	if _, err := s.Send(t.Context(), id, Order{Way: "person", Seen: "another text"}); trouble(err) != "registry_moved" {
		t.Errorf("a text that nobody has seen: %v", err)
	}
	if run, err := s.RunDaily(t.Context()); err != nil || run.Sent != 1 || f.requests[len(f.requests)-1].Method != "PUT" || f.requests[len(f.requests)-1].URL.Path != "/RIPE/as-set/AS-SET-IX" {
		t.Errorf("%+v %v", run, err)
	}
	// What the registry refuses is tried again and does not count as sent.
	d.Exec(`UPDATE port_links SET state = 'awaitingxconnect' WHERE id = 6`)
	f.answer = func(w http.ResponseWriter) bool {
		w.WriteHeader(401)
		io.WriteString(w, `{"errormessages":{"errormessage":[{"severity":"Warning","text":"Careful"},{"severity":"Error","text":"Authorisation for [%s] %s failed 100%% using \"%s:\"","args":[{"value":"as-set"},{"value":"AS-SET-IX"},{"value":"mnt-by"}],"attribute":{"name":"mnt-by","value":"IX-MNT"}}]}}`)
		return true
	}
	for range 2 {
		if run, err := s.RunDaily(t.Context()); err != nil || !slices.Equal(run.Failed, []string{"AS-SET-IX"}) {
			t.Errorf("refused: %+v %v", run, err)
		}
	}
	if v, _ = s.Look(t.Context(), id); v.Sends[0].Result != "refused" || v.Sends[0].Answer != "Warning: Careful\nError: Authorisation for [as-set] AS-SET-IX failed 100% using \"mnt-by:\" (mnt-by: IX-MNT)" || !v.Changed {
		t.Errorf("%+v", v.Sends[0])
	}

	// The test database has a key of its own, and what it took says nothing about the other.
	f.answer = nil
	if _, err := d.Exec(`UPDATE registry_objects SET channel = 'ripe-test', source = 'TEST'`); err != nil {
		t.Fatal(err)
	}
	if v, _ = s.Look(t.Context(), id); v.Off != "registry_no_key" || v.Accepted != nil {
		t.Errorf("the other database: %+v", v)
	}
	s.with(t, "registry", `{"ripeTestKeyEnc":"`+s.Box.Seal("settings:registry:ripeTestKey", "name:secret")+`"}`)
	if x, err := s.Send(t.Context(), id, Order{Way: "person", Create: true}); err != nil || x.Result != "accepted" {
		t.Errorf("%+v %v", x, err)
	}
	if last := f.requests[len(f.requests)-1]; last.URL.String() != "https://rest-test.db.ripe.net/TEST/as-set" || last.Header.Get("Authorization") != "Basic bmFtZTpzZWNyZXQ=" {
		t.Errorf("%s %v", last.URL, last.Header)
	}
}

// A list that has lost many members at once, or all, waits for a person.
func TestShortListsWait(t *testing.T) {
	d, s := lab(t)
	s.HTTP = &ripeFake{t: t, have: map[string][]ripeAttribute{"rest.db.ripe.net/RIPE/as-set/AS-SET-IX": {}}}
	s.with(t, "registry", `{"ripe":true,"ripeKeyEnc":"`+s.Box.Seal("settings:registry:ripeKey", "k")+`"}`)
	for i := range 16 {
		if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (?1+100,'M','m' || ?1,'M','full',65000+?1); INSERT INTO switch_ports (id,switch_id,name) VALUES (?1+100,1,'x' || ?1); INSERT INTO ports (id,member_id) VALUES (?1+100,?1+100);
			INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (?1+100,?1+100,?1+100,'connected')`, i); err != nil {
			t.Fatal(err)
		}
	}
	id := add(t, d, Object{Type: "as-set", Name: "AS-SET-IX", Channel: "ripe", Members: "connected", Automatic: true})
	if x, err := s.Send(t.Context(), id, Order{Way: "person"}); err != nil || x.Result != "accepted" || x.Entries != 20 {
		t.Fatalf("%+v %v", x, err)
	}
	for _, step := range []struct {
		gone, hold string
	}{{"id < 105", ""}, {"id < 112", "shrunk"}, {"1", "empty"}} {
		if _, err := d.Exec(`UPDATE port_links SET state = 'awaitingxconnect' WHERE id > 99 AND ` + step.gone + ` OR '` + step.hold + `' = 'empty'`); err != nil {
			t.Fatal(err)
		}
		v, err := s.Look(t.Context(), id)
		if err != nil || v.Hold != step.hold || !v.Changed {
			t.Errorf("%s: held for %q, %d members, %v", step.gone, v.Hold, v.Text.Entries, err)
		}
		run, err := s.RunDaily(t.Context())
		if err != nil || (run.Sent == 1) != (step.hold == "") || (len(run.Held) == 1) != (step.hold != "") {
			t.Errorf("%s: %+v %v", step.gone, run, err)
		}
	}
	// A person may send it all the same.
	if x, err := s.Send(t.Context(), id, Order{Way: "person"}); err != nil || x.Result != "accepted" || x.Entries != 0 {
		t.Errorf("%+v %v", x, err)
	}
}

// Whatever is not clearly a yes of the registry is a failure.
func TestVerdicts(t *testing.T) {
	const object = `"objects":{"object":[{"attributes":{"attribute":[{"name":"as-set","value":"AS-X"}]}}]}`
	for _, x := range []struct {
		status        int
		body, want    string
		answerHolding string
	}{
		{200, `{` + object + `}`, "accepted", ""},
		{200, `{` + object + `,"errormessages":{"errormessage":[{"severity":"Warning","text":"Submitted object identical to database object"},{"severity":"Info","text":"Fine"}]}}`, "accepted", "Warning: Submitted object"},
		{200, `{"errormessages":{"errormessage":[{"severity":"Error","text":"No"}]}}`, "refused", "Error: No"},
		{200, `<html>Welcome to the hotel</html>`, "failed", "Welcome to the hotel"},
		{200, `{}`, "failed", "200"},
		{302, ``, "failed", "302 Found"},
		{500, `oops`, "failed", "500 Internal Server Error\noops"},
		{403, `{"errormessages":{"errormessage":[{"severity":"Info","text":"Blocked for today"}]}}`, "refused", "Blocked"},
		{404, `<html>`, "failed", "404"},
	} {
		if got, answer := verdict(x.status, []byte(x.body)); got != x.want || !strings.Contains(answer, x.answerHolding) {
			t.Errorf("%d %s: %s %q", x.status, x.body, got, answer)
		}
	}
	d, s := lab(t)
	s.with(t, "registry", `{"ripe":true,"ripeKeyEnc":"`+s.Box.Seal("settings:registry:ripeKey", "k")+`"}`)
	id := add(t, d, Object{Type: "as-set", Name: "AS-SET-IX", Channel: "ripe", Members: "none"})
	hosts := []string{}
	s.HTTP = tripper(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Host)
		w := httptest.NewRecorder()
		w.Header().Set("Location", "https://elsewhere.example/")
		w.WriteHeader(307)
		return w.Result(), nil
	})
	if x, err := s.Send(t.Context(), id, Order{Way: "person"}); err != nil || x.Result != "failed" || len(hosts) != 1 {
		t.Errorf("a redirect: %+v %v, asked %v", x, err, hosts)
	}
	s.HTTP = tripper(func(*http.Request) (*http.Response, error) { return nil, errors.New("no route to host") })
	if x, err := s.Send(t.Context(), id, Order{Way: "person"}); err != nil || x.Result != "failed" || x.Answer != "no route to host" {
		t.Errorf("out of reach: %+v %v", x, err)
	}
	if v, _ := s.Look(t.Context(), id); v.Accepted != nil || !v.Changed || len(v.Sends) != 2 {
		t.Errorf("%+v", v)
	}
}

type tripper func(*http.Request) (*http.Response, error)

func (f tripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// What the registry adds or keeps to itself is no difference.
func TestCompareWithRegistry(t *testing.T) {
	theirs := `{"objects":{"object":[{"attributes":{"attribute":[{"name":"aut-num","value":"AS64999"},{"name":"as-name","value":"IX"},{"name":"org","value":"ORG-IX1-RIPE"},
		{"name":"import","value":"from   AS64500 accept AS-EXAMPLE","comment":"Example source: EVIL"},{"name":"status","value":"ASSIGNED"},{"name":"mnt-by","value":"IX-MNT"},{"name":"created","value":"x"},{"name":"last-modified","value":"y"},{"name":"source","value":"RIPE","comment":"Filtered"}]}}]}}`
	s := &Service{HTTP: tripper(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		io.WriteString(w, theirs)
		return w.Result(), nil
	})}
	found, err := s.Fetch(context.Background(), Object{Type: "aut-num", Name: "AS64999", Channel: "ripe"})
	if err != nil || !found.Found || !found.Filtered {
		t.Fatal(found, err)
	}
	ours := Text{Lines: []string{"aut-num:        AS64999", "as-name: IX", "org: ORG-IX1-RIPE", "import:         from AS64500 accept AS-EXAMPLE # Example source: EVIL", "export:         to AS64500 announce AS-IX", "mnt-by:         IX-MNT", "notify:         noc@example.net", "source:         RIPE"}}
	var changed []string
	for _, l := range found.against(ours) {
		if l.Op != "=" {
			changed = append(changed, l.Op+l.Text)
		}
	}
	if !slices.Equal(changed, []string{"+export:         to AS64500 announce AS-IX"}) {
		t.Errorf("differences: %q", changed)
	}
	if before, after := found.Parts(); before != "as-name:        IX\norg:            ORG-IX1-RIPE" || after != "status:         ASSIGNED\nmnt-by:         IX-MNT" {
		t.Errorf("%q %q", before, after)
	}
}

func TestNames(t *testing.T) {
	head := "asn,name,class,cc,more\r\n"
	list, skipped, err := ParseNames(strings.NewReader("\ufeff" + head + `AS10,"CSNET, ""the"" old",Unknown,US` + "\r\nas20,Näme \\\"x\\\" ,Eyeball,ie,extra\nAS10,Twice,x,US\n30,\"Tail \\\"y\\\"\",,EUR\nASx,No,No,No\nAS40\nAS4294967296,Big,,\n\nAS50,,x,US\n"))
	want := []Name{{10, `CSNET, "the" old`, "Unknown", "US"}, {20, `Näme \"x\"`, "Eyeball", "IE"}, {30, `Tail "y"`, "", ""}}
	if err != nil || skipped != 5 || !slices.Equal(list, want) {
		t.Errorf("%d %+v %v", skipped, list, err)
	}
	for _, bad := range []string{"", "<html>", "name,asn,class,cc\nx,1,,", head, "asn,name\nAS1,x"} {
		if _, _, err := ParseNames(strings.NewReader(bad)); err == nil {
			t.Errorf("%q was taken for a list", bad)
		}
	}
	if _, _, err := ParseNames(strings.NewReader("asn,name,class,cc\n" + strings.Repeat(strings.Repeat(" ", 1023)+"\n", largestNames>>10))); !errors.Is(err, errTooLarge) {
		t.Errorf("a file that is too large to read as a whole: %v", err)
	}
	if list, _, err := ParseNames(strings.NewReader("asn,name,class,cc\nAS1,\"\u202eexe\x07 net\",,\n")); err != nil || list[0].Name != "exe net" {
		t.Errorf("%+v %v", list, err)
	}
	d, s := lab(t)
	count := func() (n int) {
		d.QueryRow(`SELECT count(*) FROM as_names`).Scan(&n)
		return n
	}
	if err := s.StoreNames(t.Context(), list, 5, "a file", nil); err != nil || count() != 3 {
		t.Fatal(count(), err)
	}
	if err := s.StoreNames(t.Context(), []Name{{10, "New", "", ""}, {60, "Sixty", "", "NO"}}, 0, "b", nil); err != nil || count() != 2 {
		t.Fatal(count(), err)
	}
	if i, err := ReadNamesInfo(t.Context(), d); err != nil || i.Names != 2 || i.Source != "b" || i.At == "" {
		t.Errorf("%+v %v", i, err)
	}

	// The usual source gets a contact only when there is one. A list that is cut
	// off there is not used, and a redirect to another host is not followed.
	var asked []string
	status, body, to := 200, "asn,name,class,cc\nAS1,One,,US\n", "https://elsewhere.example/"
	s.HTTP = tripper(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.Host+" "+r.Header.Get("User-Agent"))
		w := httptest.NewRecorder()
		w.Header().Set("Location", to)
		w.WriteHeader(status)
		io.WriteString(w, body)
		return w.Result(), nil
	})
	if _, _, err := s.FetchNames(t.Context(), NamesSource, ""); err == nil || !strings.Contains(err.Error(), "only 1 names") {
		t.Errorf("a short list: %v", err)
	}
	if list, _, err := s.FetchNames(t.Context(), "https://names.example/list", "noc@example.net"); err != nil || len(list) != 1 {
		t.Errorf("%v %v", list, err)
	}
	status = 302
	if _, _, err := s.FetchNames(t.Context(), "https://names.example/list", ""); err == nil {
		t.Error("a redirect was followed")
	}
	// A name without a certificate can lead anywhere tomorrow.
	to = "http://names.example/router/restart"
	if _, _, err := s.FetchNames(t.Context(), "http://names.example/list", ""); err == nil || !strings.Contains(err.Error(), "302 Found, to "+to) {
		t.Errorf("a redirect without https: %v", err)
	}
	// Elsewhere there is no number to expect, but most of the names are not gone by next week.
	status, body = 200, "asn,name,class,cc\nAS1,One,,US\n"
	d.Exec(`INSERT INTO as_names (asn,name) VALUES (70,'x'),(80,'y')`)
	if _, _, err := s.FetchNames(t.Context(), "https://names.example/list", ""); err == nil || !strings.Contains(err.Error(), "only 1 names, and 4 are stored") {
		t.Errorf("a list that is cut off: %v", err)
	}
	if want := []string{"bgp.tools Peerloom", "names.example Peerloom (noc@example.net)", "names.example Peerloom", "names.example Peerloom", "names.example Peerloom"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q", asked)
	}
}

// whoisServer answers every question with what it was asked, or with nothing.
func whoisServer(t *testing.T, answer func(question string) string) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			b := make([]byte, 100)
			n, _ := c.Read(b)
			io.WriteString(c, answer(string(b[:n])))
			c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func TestWhois(t *testing.T) {
	port := whoisServer(t, func(q string) string {
		if strings.HasPrefix(q, "192.0.2.1\r") {
			return ""
		}
		return fmt.Sprintf("%% %q\r\nroute: <x> & \x1b[31my\r\n\r\n", q)
	})
	if text, err := Whois(t.Context(), "127.0.0.1", port, "192.0.2.0/24"); err != nil || text != "% \"192.0.2.0/24\\r\\n\"\nroute: <x> & [31my\n" {
		t.Errorf("%q %v", text, err)
	}
	if text, err := Whois(t.Context(), "127.0.0.1", port, "192.0.2.1"); err == nil {
		t.Errorf("silence is an answer: %q", text)
	}
	port = whoisServer(t, func(string) string { return strings.Repeat("remarks: more\n", 10_000) })
	if text, err := Whois(t.Context(), "127.0.0.1", port, "192.0.2.1"); err != nil || len(text) > 66_000 || !strings.HasSuffix(text, "\n…\n") {
		t.Errorf("a long answer does not say that its end is missing: %d %v", len(text), err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := Whois(ctx, "127.0.0.1", 1, "x"); err == nil {
		t.Error("nobody listens there")
	}
}

func TestParseExport(t *testing.T) {
	raw, err := os.ReadFile("testdata/export.json")
	if err != nil {
		t.Fatal(err)
	}
	x, err := ParseExport(raw)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for _, p := range x.Networks {
		var ids []string
		for id := range p.Speeds {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			got[p.ASN] += fmt.Sprintf("%s=%d ", id, p.Speeds[id])
		}
	}
	for asn, want := range map[int64]string{64500: "0=30000 1=1000 ", 64501: "0=0 ", 64502: "", 64503: "1=100 "} {
		if got[asn] != want {
			t.Errorf("AS%d: %q", asn, got[asn])
		}
	}
	if len(x.Networks) != 4 || len(x.Exchanges) != 2 || x.Exchanges[0] != (Exchange{0, "LAN one"}) || x.Networks[0].Website != "https://example.net" || x.Networks[0].Email != "a@example.net, b@example.net" {
		t.Errorf("%+v", x)
	}
	if one, err := ParseExport([]byte(`{"ixp_list":[{"ixp_id":7}],"member_list":[{"asnum":1,"name":"x","connection_list":[{"if_list":[{"if_speed":10}]}]}]}`)); err != nil || one.Networks[0].Speeds["7"] != 10 {
		t.Errorf("a file about one exchange: %+v %v", one, err)
	}
	// What a careless or hostile file can say: marks at its start and in names, speeds no port has, numbers of no kind, a text for a list.
	odd, err := ParseExport([]byte("\ufeff" + `{"member_list":[{"asnum":1,"name":"\u202eexe\u0007 net","url":{"a":1},"contact_email":["a@example.net",["b"],` + strings.Repeat(`"somebody@example.net",`, 100) + `"z"],"connection_list":[{"ixp_id":1,"if_list":[{"if_speed":"9223372036854775807"},{"if_speed":1e300},{"if_speed":999999999999},{"if_speed":-5},{"if_speed":1.5},{"if_speed":10}]},{"ixp_id":1.5,"if_list":[{"if_speed":5}]},{"ixp_id":2,"if_list":"none"}]},{"asnum":2,"connection_list":"none"}],"ixp_list":7}`))
	if err != nil || len(odd.Networks) != 2 || fmt.Sprint(odd.Networks[0].Speeds) != fmt.Sprintf("map[1:%d 2:0]", fastest+10) || odd.Networks[0].Name != "exe net" || odd.Networks[0].Website != "" || len(odd.Networks[0].Email) > 500 || !strings.HasSuffix(odd.Networks[0].Email, "somebody@example.net") {
		t.Errorf("%+v %v", odd, err)
	}
	var many strings.Builder
	for i := range mostExchanges + 1 {
		fmt.Fprintf(&many, `{"ixp_id":%d},`, i)
	}
	for body, code := range map[string]string{"<html>": "bad_answer", "[]": "no_members", `{"member_list":[]}`: "no_members", `null`: "no_members", `{"member_list":{"1":{}}}`: "no_members", `{"member_list":[{"asnum":1}`: "bad_answer",
		`{"member_list":[{"asnum":1,"connection_list":[` + many.String() + `{}]}]}`: "bad_answer", `{"ixp_list":[` + many.String() + `{}],"member_list":[{"asnum":1}]}`: "bad_answer"} {
		if _, err := ParseExport([]byte(body)); trouble(err) != code {
			t.Errorf("%s: %v", body, err)
		}
	}
}

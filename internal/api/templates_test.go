package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/routerconf"
	tmpl "peerloom/internal/texts"
)

// templateLab is the exchange of platformHarness with the pages and the machine
// addresses of this module.
func templateLab(t *testing.T) *harness {
	h := platformHarness(t)
	r := chi.NewRouter()
	r.Route("/admin/api/v4", func(r chi.Router) {
		r.Use(h.ID.Load, h.ID.LoadKey, identity.Require(identity.Operator))
		h.MountMachine(r)
	})
	r.Group(func(r chi.Router) {
		r.Use(h.ID.Load)
		h.Mount(r)
	})
	h.h = r
	h.exec(`UPDATE port_vlans SET ipv4_hostname = 'as13335.ixp.example' WHERE id = 1; UPDATE ports SET lag = 1 WHERE id = 2`)
	return h
}

type wrong struct {
	Error struct {
		Code    string
		Message string
		Fields  map[string]string
		Details templateProblem
	}
}

func (h *harness) templateRefused(method, path string, body obj, field, code string) wrong {
	h.t.Helper()
	var bad wrong
	c := h.call("op", method, path, body, &bad)
	if c != 422 || bad.Error.Fields[field] != code && bad.Error.Details.Code != code {
		h.t.Errorf("%s %v: %d %+v, want %s %s", path, body, c, bad.Error, field, code)
	}
	return bad
}

func TestTemplatePermissions(t *testing.T) {
	h := templateLab(t)
	for _, x := range []struct{ method, path string }{{"GET", "/templates"}, {"GET", "/templates/start?kind=lines"}, {"GET", "/templates/1"}, {"POST", "/templates"}, {"PUT", "/templates/1"}, {"DELETE", "/templates/1"}, {"POST", "/templates/preview"}} {
		for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403} {
			if got := h.call(user, x.method, x.path, nil, nil); got != want {
				t.Errorf("%s %s as %q: %d want %d", x.method, x.path, user, got, want)
			}
		}
	}
}

// An own output: written from the built-in one, tried, stored, fetched by a
// machine under its name, and refused before it is stored when it fails.
func TestOwnOutputs(t *testing.T) {
	h := templateLab(t)
	var start ownTemplate
	h.must(200, "op", "GET", "/templates/start?kind=output&target=nagios-members", nil, &start)
	if !strings.Contains(start.Body, "define hostgroup {") {
		t.Fatalf("start: %+v", start)
	}
	in := obj{"kind": "output", "target": "nagios-members", "name": "icinga", "body": "{{range .Connections}}{{if not .Again}}object Host \"{{.Host}}\" { address = \"{{.Address}}\" } # {{.Switch}} {{.FacilityTag}}\n{{end}}{{end}}"}
	var x ownTemplate
	h.must(200, "op", "POST", "/templates", in, &x)
	const base = "/admin/api/v4/nagios/customers/1/4"
	for _, path := range []string{"/icinga", "/ICINGA", "/ici.nga"} { // names were always read this way
		w := h.get("op", base+path)
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" ||
			w.Body.String() != "object Host \"other-as3856-ipv4-vlanid1-vliid2\" { address = \"198.51.100.11\" } # swi1 NH\nobject Host \"example-as13335-ipv4-vlanid1-vliid1\" { address = \"198.51.100.10\" } # swi1 NH\n" {
			t.Errorf("%s: %d\n%s", path, w.Code, w.Body)
		}
	}
	r := httptest.NewRequest("POST", base+"/icinga", strings.NewReader("host_definition=x"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if w := h.send("op", r); w.Code != 200 {
		t.Errorf("post: %d", w.Code)
	}
	for path, want := range map[string]int{base: 200, base + "/default": 200, base + "/icinga2": 404, base + "/!!": 404, "/admin/api/v4/nagios/switches/1/icinga": 404, "/admin/api/v4/nagios/customers/9/4/icinga": 404} {
		if w := h.get("op", path); w.Code != want {
			t.Errorf("%s: %d want %d", path, w.Code, want)
		}
	}

	with := func(change obj) obj { return portsWith(in, change) }
	h.templateRefused("POST", "/templates", in, "name", "taken")
	h.templateRefused("POST", "/templates", with(obj{"name": "default"}), "name", "taken")
	h.templateRefused("POST", "/templates", with(obj{"name": "Icinga 2"}), "name", "slug")
	h.templateRefused("POST", "/templates", with(obj{"name": ""}), "name", "required")
	h.templateRefused("POST", "/templates", with(obj{"target": "nagios"}), "target", "choice")
	h.templateRefused("POST", "/templates", with(obj{"name": "b", "body": " \n"}), "body", "required")
	bad := h.templateRefused("POST", "/templates", with(obj{"name": "b", "body": "ok\n{{.Conections}}"}), "body", "unknown_field")
	if d := bad.Error.Details; d.Line != 2 || d.Name != "Conections" || bad.Error.Fields["body"] != "template_wrong" {
		t.Errorf("where it is: %+v", bad.Error)
	}
	// It works with the example and fails with what is there: a member without a set.
	bad = h.templateRefused("POST", "/templates", with(obj{"name": "b", "body": "{{range .Connections}}{{if not .ASSet}}{{index .ASSet 5}}{{end}}{{end}}"}), "body", "wrong")
	if bad.Error.Details.At != "Peering LAN, IPv4" {
		t.Errorf("with which: %+v", bad.Error.Details)
	}
	// Too little time for everything is said, and is no reason to refuse.
	left := 0
	if at, err := h.tryOutput(httptest.NewRequest("GET", "/", nil), templateOutputOf("nagios-members"), start.Body, time.Now(), &left); at != "" || err != nil || left != 2 {
		t.Errorf("without time: %q %v %d", at, err, left)
	}
	// Keys are not among the values.
	h.exec(`UPDATE port_vlans SET ipv4_md5_enc = ? WHERE id = 1`, h.Box.Seal("port_vlan:1:ipv4_md5", "hunter2"))
	h.must(200, "op", "PUT", fmt.Sprintf("/templates/%d", x.ID), with(obj{"body": "{{range .Connections}}{{.ASN}} {{.HasMD5}} {{end}}"}), nil)
	if got := h.get("op", base+"/icinga").Body.String(); got != "3856 false 3856 false 13335 true " {
		t.Errorf("after a change: %q", got)
	}

	// It worked until a member came that it was never tried with. The page says so.
	h.must(200, "op", "PUT", fmt.Sprintf("/templates/%d", x.ID), with(obj{"body": "{{range .Connections}}{{slice .Member 0 5}} {{end}}"}), nil)
	h.exec(`UPDATE members SET name = 'IX' WHERE id = 2`)
	var broken struct {
		Outputs []struct {
			Own []struct{ Problem *templateProblem }
		}
	}
	h.must(200, "op", "GET", "/templates", nil, &broken)
	if p := broken.Outputs[0].Own[0].Problem; p == nil || p.Code != "wrong" || p.At != "Peering LAN, IPv4" {
		t.Errorf("a template that fails with a new member: %+v", p)
	}

	// One that fails later says so and sends no part of the file.
	h.exec(`UPDATE templates SET body = 'first line' || char(10) || '{{.Gone}}'`)
	w := h.get("op", base+"/icinga")
	var failed wrong
	_ = json.Unmarshal(w.Body.Bytes(), &failed)
	if w.Code != 500 || failed.Error.Code != "template_failed" || !strings.Contains(failed.Error.Message, "line 2") || strings.Contains(w.Body.String(), "first line") {
		t.Errorf("a template that fails: %d %s", w.Code, w.Body)
	}
	var list struct {
		Outputs []struct {
			Name, Address, BuiltIn string
			Own                    []struct {
				ID      int64
				Name    string
				Problem *templateProblem
			}
		}
	}
	h.must(200, "op", "GET", "/templates", nil, &list)
	if len(list.Outputs) < 5 || len(list.Outputs[0].Own) != 1 || list.Outputs[0].Own[0].Problem == nil || list.Outputs[0].Address != "/admin/api/v4/nagios/customers/{vlan}/{protocol}/{template}" {
		t.Errorf("list: %+v", list)
	}
	h.must(204, "op", "DELETE", fmt.Sprintf("/templates/%d", x.ID), nil, nil)
	if w := h.get("op", base+"/icinga"); w.Code != 404 {
		t.Errorf("after it was deleted: %d", w.Code)
	}
}

// The second zone file of the older system had example names in it, so everybody
// had to change it. As a template of the exchange it is a few lines.
func TestOwnZone(t *testing.T) {
	h := templateLab(t)
	h.must(200, "op", "POST", "/templates", obj{"kind": "output", "target": "dns", "name": "bind-full", "body": "$TTL 86400\n@ IN SOA ns0.ixp.example. hostmaster.ixp.example. ( {{.Serial}} 43200 7200 1209600 7200 )\n\tIN NS ns0.ixp.example.\n{{range .Records}}{{if .Usable}}{{.Arpa}} IN PTR {{.Hostname}}.\n{{end}}{{end}}"}, nil)
	got := h.get("op", "/admin/api/v4/dns/arpa/1/4/bind-full").Body.String()
	if !strings.HasPrefix(got, "$TTL 86400\n@ IN SOA ns0.ixp.example. hostmaster.ixp.example. ( 1") || !strings.HasSuffix(got, "\n10.100.51.198.in-addr.arpa. IN PTR as13335.ixp.example.\n") {
		t.Errorf("zone:\n%s", got)
	}
}

// A name that somebody typed or an import brought stays on its line, whatever a
// template of the exchange does with it.
func TestNamesStayOnTheirLine(t *testing.T) {
	h := templateLab(t)
	h.exec(`UPDATE members SET name = 'Ex' || char(10) || 'address 6.6.6.6; */ accept; /* x \', display_name = 'Ex' || char(10) || ' */ accept; /*' WHERE id = 2;
		UPDATE port_vlans SET ipv4_hostname = 'a.example. ' || char(10) || '$INCLUDE /etc/passwd ; x' WHERE id = 1; UPDATE vlans SET name = 'LAN \' WHERE id = 1; UPDATE switches SET name = 'sw' || char(13) || '1 \ \' WHERE name = 'swi1'`)
	h.must(200, "op", "POST", "/templates", obj{"kind": "output", "target": "nagios-members", "name": "mine", "body": "{{range .Connections}}{{if eq .ID 1}}alias {{.Member}}\nnote {{.Switch}}\nlan {{$.VLAN.Name}}\nend\n{{end}}{{end}}"}, nil)
	h.must(200, "op", "POST", "/templates", obj{"kind": "output", "target": "dns", "name": "mine", "body": "{{range .Records}}{{.Arpa}} IN PTR {{.Hostname}}\n{{end}}"}, nil)
	h.must(200, "op", "POST", "/templates", obj{"kind": "lines", "target": "bird-import-first", "name": "Mine", "enabled": true, "body": "/* {{.Session.Name}} */ # {{.Session.Name}} {{.VLAN.Name}}"}, nil)
	for path, want := range map[string]string{
		"/admin/api/v4/nagios/customers/1/4/mine": "alias Ex address 6.6.6.6  */ accept  /* x\nnote sw 1\nlan LAN\nend\n",
		"/admin/api/v4/dns/arpa/1/4/mine":         "10.100.51.198.in-addr.arpa. IN PTR a.example.  $INCLUDE /etc/passwd   x\n",
	} {
		if got := h.get("op", path).Body.String(); got != want {
			t.Errorf("%s:\n%q\nwant\n%q", path, got, want)
		}
	}
	conf, err := routerconf.Load(t.Context(), h.DB, h.Box, "rs1-ipv4", time.Now())
	if err != nil || !strings.Contains(conf, "\n/* Exaddress 6.6.6.6;  / accept; /  x \\ */ # Exaddress 6.6.6.6;  / accept; /  x \\ LAN \\\n") {
		t.Errorf("BIRD: %v\n%s", err, conf)
	}
}

func TestTemplatePreview(t *testing.T) {
	h := templateLab(t)
	ask := func(body obj) (p templatePreviewed) {
		t.Helper()
		h.must(200, "op", "POST", "/templates/preview", body, &p)
		return p
	}
	p := ask(obj{"kind": "output", "target": "nagios-members", "body": "{{.VLAN.Name}} {{.Family}}", "with": "vlan=1&protocol=4"})
	if p.Text != "Peering LAN 4" || p.With != "vlan=1&protocol=4" || len(p.Cases) != 2 || p.Cases[1].Label != "Peering LAN, IPv6" || p.Problem != nil || p.Diff == nil || p.Diff.Added != 1 {
		t.Errorf("output: %+v", p)
	}
	if i := slices.IndexFunc(p.Fields, func(f tmpl.Field) bool { return f.Name == "Connections" }); i < 0 || !slices.ContainsFunc(p.Fields[i].Fields, func(f tmpl.Field) bool { return f.Name == "ASN" && f.Example == "3856" }) {
		t.Errorf("fields: %+v", p.Fields)
	}
	// A case that is gone falls back to the first one.
	if p = ask(obj{"kind": "output", "target": "nagios-members", "body": "{{.VLAN.Name}}", "with": "vlan=77&protocol=4"}); p.With != "vlan=1&protocol=4" {
		t.Errorf("gone: %+v", p.With)
	}
	if p = ask(obj{"kind": "output", "target": "dns", "body": "a\n{{.Nope}}"}); p.Problem == nil || p.Problem.Code != "unknown_field" || p.Text != "" || len(p.Fields) == 0 {
		t.Errorf("a problem is an answer: %+v", p.Problem)
	}
	// Nothing to try it with: the example values stand in.
	if p = ask(obj{"kind": "output", "target": "nagios-sessions", "body": "{{range .Sessions}}{{.ProtocolName}}{{end}}"}); p.Text != "pb_0001_as13335" {
		t.Errorf("sessions: %+v", p)
	}
	h.exec(`DELETE FROM routers`)
	if p = ask(obj{"kind": "output", "target": "nagios-sessions", "body": "{{range .Sessions}}{{.ProtocolName}}{{end}}"}); p.Text != "pb_0001_as64500" || len(p.Cases) != 0 || p.With != "" {
		t.Errorf("without routers: %+v", p)
	}
}

const templateBirdForeign = "protocol static own_{{.Router.Handle | printf \"%.3s\"}} { ipv{{.Router.Family}}; }"

func TestOwnLinesInConfiguration(t *testing.T) {
	h := templateLab(t)
	t.Setenv("PEERLOOM_BIRD", os.Getenv("BIRD2_BIN"))
	birdHere := os.Getenv("BIRD2_BIN") != ""
	h.exec(`UPDATE routers SET rpki = 0, large_communities = 1;
		INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software) VALUES
			(2,'rs1-ipv6',1,6,'server','Route server 1 v6','rs1','198.51.100.1','2001:db8:1::1',64999,'bird2'),(3,'rc1-ipv4',1,4,'collector','Collector','rc1','198.51.100.2','198.51.100.2',64999,'bird2'),
			(4,'as112',1,4,'as112','AS112','as112','198.51.100.3','198.51.100.3',112,'bird2'),(5,'old',1,4,'server','Old','old','198.51.100.4','198.51.100.4',64999,'bird1')`)
	conf := func(id int) (string, wrong) {
		t.Helper()
		var out struct{ Text string }
		var bad wrong
		w := h.get("op", fmt.Sprintf("/routers/%d/config", id))
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		_ = json.Unmarshal(w.Body.Bytes(), &bad)
		return out.Text, bad
	}
	add := func(body obj) (x ownTemplate) {
		t.Helper()
		h.must(200, "op", "POST", "/templates", portsWith(obj{"kind": "lines", "enabled": true}, body), &x)
		return x
	}
	tag := add(obj{"target": "bird-import-first", "name": "Not to Example", "asn": 13335, "vlanId": 1, "family": 4, "body": "bgp_community.add((0,64500)); # {{.Session.ProtocolName}}"})
	add(obj{"target": "bird-head", "name": "Everywhere", "body": templateBirdForeign})
	add(obj{"target": "bird-foot", "name": "Only AS112", "routerKind": "as112", "body": "include \"/etc/bird/{{.Router.Handle}}-local.conf\";"})
	one := add(obj{"target": "bird-foot", "name": "Only one", "routerId": 2, "routerKind": "server", "vlanId": 1, "family": 4, "body": "# {{.Router.Name}} {{.VLAN.Tag}}\ndefine OWN = 1;"})
	if one.RouterKind != "" || one.VLANID != nil || one.Family != nil {
		t.Errorf("a router says the rest: %+v", one)
	}
	off := add(obj{"target": "bird-foot", "name": "Off", "enabled": false, "body": "this is no BIRD {{.Nor.This}} {"})
	for id, want := range map[int][]string{1: {"Not to Example", "Everywhere"}, 2: {"Everywhere", "Only one"}, 3: {"Everywhere", "Not to Example"}, 4: {"Everywhere", "Only AS112"}} {
		text, bad := conf(id)
		var got []string
		for l := range strings.Lines(text) {
			if name, ok := strings.CutPrefix(l, routerconf.OwnBegin); ok {
				got = append(got, strings.TrimSpace(name))
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("router %d: %v, want %v %+v", id, got, want, bad.Error)
		}
		var page struct{ OwnLines []templateOwnLines }
		h.must(200, "op", "GET", fmt.Sprintf("/routers/%d", id), nil, &page)
		var named []string
		for _, l := range page.OwnLines {
			named = append(named, l.Name)
		}
		if slices.Sort(named); !slices.Equal(named, want) {
			t.Errorf("page of router %d: %v, want %v", id, named, want)
		}
	}
	if text, _ := conf(1); !strings.Contains(text, "filter in_0001_as13335 {") || !strings.Contains(text, "bgp_community.add((0,64500)); # pb_0001_as13335\n") {
		t.Errorf("lines of a member:\n%s", text)
	}

	// The preview shows one router with the lines marked, whether or not they are on.
	var p templatePreviewed
	h.must(200, "op", "POST", "/templates/preview", obj{"id": tag.ID, "kind": "lines", "target": "bird-import-first", "name": "Not to Example", "body": "reject;", "with": "3"}, &p)
	if p.With != "3" || len(p.Cases) != 3 || len(p.Marks) != 3 || p.Problem != nil || p.Marks[1].Mine != true || p.Marks[0].Mine {
		t.Fatalf("preview: %+v %+v %+v", p.Cases, p.Marks, p.Problem)
	}
	lines := strings.Split(p.Text, "\n")
	if m := p.Marks[1]; lines[m.From-1] != routerconf.OwnBegin+"Not to Example" || lines[m.From] != "reject;" || lines[m.To-1] != routerconf.OwnEnd {
		t.Errorf("mark %+v at %q", m, lines[m.From-1:m.To])
	}
	if strings.Contains(p.Text, "bgp_community.add((0,64500))") {
		t.Error("the stored lines are there as well")
	}
	if birdHere && (p.Checked == nil || p.Checked.BIRD == "" || p.Checked.Error != "") {
		t.Errorf("BIRD said %+v", p.Checked)
	}

	refuse := func(body obj, field, code string) wrong {
		t.Helper()
		return h.templateRefused("POST", "/templates", portsWith(obj{"kind": "lines", "enabled": true, "name": "x", "target": "bird-import-first"}, body), field, code)
	}
	refuse(obj{"body": "accept; }"}, "body", "unbalanced")
	refuse(obj{"body": "{{.Sessions}}"}, "body", "unknown_field")
	refuse(obj{"body": "accept;", "routerKind": "as112"}, "routerKind", "place")
	refuse(obj{"body": "accept;", "asn": 0}, "asn", "asn")
	refuse(obj{"body": "accept;", "routerId": 99}, "routerId", "missing")
	refuse(obj{"body": "accept;", "vlanId": 99}, "vlanId", "missing")
	refuse(obj{"body": "accept;", "target": "bird-middle"}, "target", "choice")
	refuse(obj{"target": "bird-foot", "body": "protocol bgp x {\n password \"hunter2\";\n}"}, "body", "password")
	refuse(obj{"body": "# password \"hunter2\"", "enabled": false}, "body", "password") // it would be stored
	refuse(obj{"body": "return true;"}, "body", "return")

	// What lets routes in before the checks is said in both places where somebody looks.
	open := add(obj{"target": "bird-import-first", "name": "Open", "body": "if bgp_path.len = 1 then accept;"})
	h.must(200, "op", "POST", "/templates/preview", open, &p)
	var page struct{ OwnLines []templateOwnLines }
	h.must(200, "op", "GET", "/routers/1", nil, &page)
	if l := page.OwnLines[len(page.OwnLines)-1]; !p.Unchecked || !l.Unchecked || l.Name != "Open" || page.OwnLines[0].Unchecked {
		t.Errorf("lines without a check: %v %+v", p.Unchecked, page.OwnLines)
	}
	h.must(204, "op", "DELETE", fmt.Sprintf("/templates/%d", open.ID), nil, nil)

	if birdHere {
		// Lines that others need stay: not deleted, not switched off, not moved away, not renamed inside.
		f := add(obj{"target": "bird-head", "name": "Function", "body": "function own_f() -> bool { return true; }"})
		use := add(obj{"target": "bird-import-last", "name": "Use", "body": "if own_f() then bgp_local_pref = 90;"})
		at := fmt.Sprintf("/templates/%d", f.ID)
		h.templateRefused("DELETE", at, nil, "body", "bird")
		for _, change := range []obj{{"enabled": false}, {"routerKind": "as112"}, {"target": "bird-foot"}, {"body": "function own_g() -> bool { return true; }"}} {
			bad := h.templateRefused("PUT", at, portsWith(obj{"kind": "lines", "target": "bird-head", "name": "Function", "body": f.Body, "enabled": true}, change), "body", "bird")
			if d := bad.Error.Details; d.Name != "Use" || d.Line != 1 || !strings.Contains(d.Text, "own_f") {
				t.Errorf("%v: %+v", change, d)
			}
		}
		h.must(204, "op", "DELETE", fmt.Sprintf("/templates/%d", use.ID), nil, nil)
		h.must(204, "op", "DELETE", at, nil, nil)

		bad := refuse(obj{"target": "bird-foot", "body": "define A = 1;\nprotocl static x { }"}, "body", "bird")
		if d := bad.Error.Details; d.Line != 2 || d.Text != "protocl static x { }" || d.At == "" || !strings.Contains(d.Detail, "syntax error") {
			t.Errorf("what BIRD refuses: %+v", d)
		}
		// Not to blame for what is wrong anyway.
		h.exec(`INSERT INTO templates (id,kind,target,name,body,router_id,updated_at) VALUES (90,'lines','bird-foot','Broken','protocl x {}',1,'2026-01-01T00:00:00Z')`)
		x := add(obj{"target": "bird-foot", "name": "Fine", "body": "define FINE = 1;"})
		h.exec(`DELETE FROM templates WHERE id = 90`)
		h.must(204, "op", "DELETE", fmt.Sprintf("/templates/%d", x.ID), nil, nil)
	}

	// Switched on, lines are tried like new ones.
	h.templateRefused("PUT", fmt.Sprintf("/templates/%d", off.ID), obj{"kind": "lines", "target": "bird-foot", "name": "Off", "enabled": true, "body": "this is no BIRD {"}, "body", "unbalanced")

	// An update that broke them does not keep them switched on.
	h.exec(`UPDATE templates SET body = '{{gone}}', enabled = 1 WHERE id = ` + fmt.Sprint(off.ID))
	h.templateRefused("PUT", fmt.Sprintf("/templates/%d", off.ID), obj{"kind": "lines", "target": "bird-foot", "name": "Off", "enabled": true, "body": "{{gone}}", "version": off.Version + 1}, "body", "unknown_function")
	h.must(200, "op", "PUT", fmt.Sprintf("/templates/%d", off.ID), obj{"kind": "lines", "target": "bird-foot", "name": "Off", "enabled": false, "body": "{{gone}}", "version": off.Version + 1}, nil)

	// Lines that fail stop the configuration of their router and no other.
	h.exec(`UPDATE templates SET body = '{{.Router.Nope}}' WHERE name = 'Only one'`)
	if _, bad := conf(2); bad.Error.Code != "config_invalid" || !strings.Contains(h.get("op", "/routers/2/config").Body.String(), "Only one") {
		t.Errorf("failing lines: %+v", bad.Error)
	}
	if _, err := routerconf.Load(t.Context(), h.DB, h.Box, "rs1-ipv4", time.Now()); err != nil {
		t.Errorf("another router: %v", err)
	}

	// A record that lines name stays until somebody has decided about them.
	var used failure
	if c := h.call("op", "DELETE", "/routers/2", nil, &used); c != 409 || len(used.Error.Details) != 1 || used.Error.Details[0].Kind != "template" || used.Error.Details[0].Label != "Only one" {
		t.Errorf("delete a router that lines name: %d %+v", c, used.Error)
	}
	if c := h.call("op", "DELETE", "/vlans/1", nil, &used); c != 409 || !slices.ContainsFunc(used.Error.Details, func(b Blocker) bool { return b.Kind == "template" }) {
		t.Errorf("delete a VLAN that lines name: %d %+v", c, used.Error)
	}
}

// Every built-in mail, taken as a text of the exchange, gives the same mail. So
// what an editor opens with works, and the example values fit.
func TestOwnMailsBeginWithTheBuiltIn(t *testing.T) {
	h := templateLab(t)
	for _, m := range templateMails {
		for _, lang := range []string{"en", "zh"} {
			subject, body := templateMailStandard(m.name, lang)
			data := m.example(templateSite)
			got, text, err := templateWriteMail(&m, subject, body, data)
			if err != nil {
				t.Errorf("%s.%s: %v", m.name, lang, err)
				continue
			}
			built := peopleTemplates[m.name+"."+lang]
			if m.name == "welcome" {
				built = postWelcomeTemplates[lang]
			}
			var b strings.Builder
			if err := built.Execute(&b, data); err != nil {
				t.Errorf("%s.%s: the example does not fit: %v", m.name, lang, err)
			}
			if want := b.String(); got+"\n"+text != want {
				t.Errorf("%s.%s: got\n%s\n%s\nwant\n%s", m.name, lang, got, text, want)
			}
			if problem, err := h.tryMail(t.Context(), ownTemplate{Kind: "mail", Target: m.name, Language: lang, Subject: subject, Body: body}, new(int)); err != nil || problem != nil {
				t.Errorf("%s.%s with what is there: %+v %v", m.name, lang, problem, err)
			}
		}
	}
	// A new kind of mail needs an entry in templateMails, or a place here.
	for key := range peopleTemplates {
		if kind, _, _ := strings.Cut(key, "."); templateMailOf(kind) == nil && kind != "test" {
			t.Errorf("the mail %q is missing in templateMails", kind)
		}
	}
}

func TestOwnMails(t *testing.T) {
	h := newPost(t)
	in := obj{"kind": "mail", "target": "invite", "language": "en", "subject": "Come to {{.Site}}", "body": "Dear colleague,\n{{.Member}} waits: {{.Link}}\n"}
	h.templateRefused("POST", "/templates", portsWith(in, obj{"body": "No way in"}), "body", "link_missing")
	h.templateRefused("POST", "/templates", portsWith(in, obj{"subject": ""}), "subject", "required")
	h.templateRefused("POST", "/templates", portsWith(in, obj{"subject": "{{if false}}x{{end}}"}), "body", "subject_empty")
	h.templateRefused("POST", "/templates", portsWith(in, obj{"subject": "a\nb"}), "subject", "one_line")
	h.templateRefused("POST", "/templates", portsWith(in, obj{"language": "fr"}), "language", "choice")
	h.templateRefused("POST", "/templates", portsWith(in, obj{"target": "test"}), "target", "choice")
	var x ownTemplate
	h.must(200, "op", "POST", "/templates", in, &x)
	h.templateRefused("POST", "/templates", in, "language", "taken")

	h.want(200, "", "op", "POST", "/invitations", object{"email": "new@example.org", "role": "viewer", "memberId": 2}, nil)
	m := h.letter("new@example.org", "Come to")
	if m.Subject != "Come to Test IX" || !strings.HasPrefix(m.Text, "Dear colleague,\nExample waits: https://ix.example.net/invitation#") || strings.Contains(m.Text, "\n-- \n") {
		t.Errorf("own words: %+v", m)
	}
	// The other language keeps the built-in text.
	h.want(200, "", "op", "POST", "/invitations", object{"email": "zh@example.org", "role": "viewer", "memberId": 2, "language": "zh"}, nil)
	if m := h.letter("zh@example.org", ""); !strings.Contains(m.Subject, "邀请你加入") {
		t.Errorf("in Chinese: %+v", m)
	}
	// Whoever waits for a link gets one, even when the exchange's words fail.
	for i, broken := range []string{"{{.Gone}}", "A text that came without its link"} {
		h.sql(`UPDATE templates SET body = ?`, broken)
		to := fmt.Sprintf("later%d@example.org", i)
		h.want(200, "", "op", "POST", "/invitations", object{"email": to, "role": "viewer", "memberId": 2}, nil)
		if m := h.letter(to, ""); !strings.Contains(m.Subject, "Invitation to join Example") || !strings.Contains(m.Text, "/invitation#") {
			t.Errorf("after a failure: %+v", m)
		}
	}
	h.want(204, "", "op", "DELETE", fmt.Sprintf("/templates/%d", x.ID), nil, nil)
	h.want(200, "", "op", "POST", "/invitations", object{"email": "last@example.org", "role": "viewer", "memberId": 2}, nil)
	if m := h.letter("last@example.org", ""); !strings.HasPrefix(m.Subject, "Invitation to join") {
		t.Errorf("back to the built-in text: %+v", m)
	}
}

// What the largest shipped skin of the older system did by hand: names for the
// VLANs, the sessions to set up with their addresses and AS numbers, the test
// before a port goes into service, and paragraphs for whoever left something out.
const templateSkinWelcome = `Dear {{.Member}},

{{range .Ports}}{{range .VLANs}}{{if eq .Tag 10}}LAN1{{else}}{{.Name}}{{end}}:
{{range .Routers}}{{if .Quarantine}}  first, for the test: {{else}}  {{end}}{{index $.Kinds .Kind}} {{.Name}} AS{{.ASN}} {{.Address}}{{if .MD5}} with MD5{{end}}
{{end}}{{if not .RouteServer}}  Ask us about the route servers.
{{end}}{{if not .AS112}}  Ask us about AS112.
{{end}}{{end}}{{end}}{{if .MD5}}Your MD5 keys are at {{.URL}}/ports.
{{end}}See the routes at {{.LookingGlass}} and your entry at https://www.peeringdb.com/asn/{{.ASN}}
`

func TestOwnWelcomeMail(t *testing.T) {
	h := templateLab(t)
	h.exec(`UPDATE port_vlans SET ipv4_md5_enc = ? WHERE id = 1`, h.Box.Seal("port_vlan:1:ipv4_md5", "hunter2"))
	h.exec(`UPDATE routers SET looking_glass_access = 'public'; INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software) VALUES (3,'rc1',1,4,'collector','Collector','rc1','198.51.100.2','198.51.100.2',64999,'bird2')`)
	h.must(200, "op", "POST", "/templates", obj{"kind": "mail", "target": "welcome", "language": "en", "subject": "{{.Member}} at {{.Site}}", "body": templateSkinWelcome}, nil)
	var d struct {
		Draft     WelcomeDraft
		OwnFailed bool
	}
	h.must(200, "op", "GET", "/members/2/welcome-mail?lang=en", nil, &d)
	want := `Dear Example,

LAN1:
  route server Route server 1 AS64999 198.51.100.1 with MD5
  route collector Collector AS64999 198.51.100.2 with MD5
  Ask us about AS112.
Your MD5 keys are at https://ixp.example.net/ports.
See the routes at https://ixp.example.net/looking-glass and your entry at https://www.peeringdb.com/asn/13335
`
	if d.Draft.Subject != "Example at Test IX" || d.Draft.Text != want || d.OwnFailed {
		t.Errorf("draft: %+v\nwant %s", d, want)
	}
	h.must(200, "op", "GET", "/members/2/welcome-mail?lang=zh", nil, &d)
	if !strings.HasPrefix(d.Draft.Subject, "欢迎加入") {
		t.Errorf("in Chinese: %s", d.Draft.Subject)
	}
	// Each member is another set of data: one that fails with any is not stored.
	bad := h.templateRefused("POST", "/templates", obj{"kind": "mail", "target": "welcome", "language": "zh", "subject": "x", "body": "{{range .Ports}}{{range .VLANs}}{{(index .Routers 1).Name}}{{end}}{{end}}"}, "body", "wrong")
	if bad.Error.Details.At != "Other" {
		t.Errorf("which member: %+v", bad.Error.Details)
	}
	h.exec(`UPDATE templates SET body = '{{.Gone}}'`)
	h.must(200, "op", "GET", "/members/2/welcome-mail?lang=en", nil, &d)
	if !d.OwnFailed || !strings.Contains(d.Draft.Text, "Here is what you need to bring your connection up") {
		t.Errorf("a text that fails: %+v", d)
	}
	var p templatePreviewed
	h.must(200, "op", "POST", "/templates/preview", obj{"kind": "mail", "target": "welcome", "language": "en", "subject": "Hi {{.Member}}", "body": "{{.ASN}}", "with": "3"}, &p)
	if p.Subject != "Hi Other" || p.Text != "3856" || len(p.Cases) < 2 {
		t.Errorf("preview for a member: %+v", p)
	}
}

// The other parts of that skin that changed what routers get: a mark for routes
// from the exchange's own route servers at the collector, and a file of its own
// on every AS112 server, for BIRD 2 as well.
func TestLinesOfTheLargestSkin(t *testing.T) {
	h := templateLab(t)
	h.exec(`UPDATE members SET asn = 43760 WHERE id = 3; UPDATE routers SET rpki = 0;
		INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software) VALUES (3,'rc1-ipv4',1,4,'collector','Collector','rc1','198.51.100.2','198.51.100.2',64999,'bird2'),(4,'as112-ipv4',1,4,'as112','AS112','as112','198.51.100.3','198.51.100.3',112,'bird3')`)
	h.must(200, "op", "POST", "/templates", obj{"kind": "lines", "target": "bird-import-first", "name": "Routes of route servers", "enabled": true, "routerKind": "collector", "asn": 43760, "body": "bgp_large_community.add((LOCAL_AS, 1001, 1100));\naccept;"}, nil)
	h.must(200, "op", "POST", "/templates", obj{"kind": "lines", "target": "bird-head", "name": "Local neighbours", "enabled": true, "routerKind": "as112", "body": "include \"/usr/local/etc/bird/{{.Router.Handle}}-local.conf\";"}, nil)
	for handle, want := range map[string]string{"rc1-ipv4": "# Own lines: Routes of route servers\nbgp_large_community.add((LOCAL_AS, 1001, 1100));\naccept;\n", "as112-ipv4": "\ninclude \"/usr/local/etc/bird/as112-ipv4-local.conf\";\n", "rs1-ipv4": ""} {
		conf, err := routerconf.Load(t.Context(), h.DB, h.Box, handle, time.Now())
		if err != nil || !strings.Contains(conf, want) || want == "" && strings.Contains(conf, "Own lines") {
			t.Errorf("%s: %v\n%s", handle, err, conf)
		}
	}
}

// mailFields notes what every mail gets that any test here sends. Whoever writes a
// text of the exchange is shown the example values of templateMails, so both must
// have the same names.
var mailFields = &sentFields{seen: map[string]map[string]bool{}}

type sentFields struct {
	sync.Mutex
	seen map[string]map[string]bool
}

func fieldNames(at string, v any, out map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			out[at+"."+k] = true
			fieldNames(at+"."+k, x, out)
		}
	case []any:
		for _, x := range v {
			fieldNames(at+"[]", x, out)
		}
	}
}

func (s *sentFields) look(kind string, data map[string]any) {
	if data["Accounts"] != nil && data["Keys"] != nil {
		return // TestPeopleTextsAreComplete gives every mail everything
	}
	s.Lock()
	defer s.Unlock()
	if s.seen[kind] == nil {
		s.seen[kind] = map[string]bool{}
	}
	fieldNames("", tmpl.Plain(data), s.seen[kind])
}

func (s *sentFields) wrong() (out []string) {
	for kind, sent := range s.seen {
		m := templateMailOf(kind)
		if m == nil {
			if kind != "test" {
				out = append(out, kind+": the mail is missing")
			}
			continue
		}
		shown := map[string]bool{}
		fieldNames("", tmpl.Plain(m.example(templateSite)), shown)
		for f := range sent {
			if !shown[f] {
				out = append(out, kind+": "+f+" is sent and not shown")
			}
		}
		for f := range shown {
			list, _, inside := strings.Cut(f, "[]")
			if !sent[f] && (!inside || slices.ContainsFunc(slices.Collect(maps.Keys(sent)), func(x string) bool { return strings.HasPrefix(x, list+"[]") }) && strings.Count(f, "[]") == 1) {
				out = append(out, kind+": "+f+" is shown and never sent")
			}
		}
	}
	slices.Sort(out)
	return out
}

// Everything that an editor offers has words in both languages, and every field.
func TestTemplatesHaveTexts(t *testing.T) {
	var want []string
	var walk func([]tmpl.Field)
	walk = func(all []tmpl.Field) {
		for _, f := range all {
			want = append(want, "field."+f.Name)
			walk(f.Fields)
		}
	}
	for _, o := range templateOutputs {
		want = append(want, "output."+o.name, "outputAbout."+o.name)
		walk(tmpl.Fields(o.sample))
		if got, err := tmpl.Render(o.standard(), o.sample); err != nil || got == "" {
			t.Errorf("the built-in %s with its example: %v", o.name, err)
		}
	}
	for _, p := range templatePlaceNames() {
		want = append(want, "place."+p, "placeAbout."+p)
		if q := templatePlaceOf(p); q != nil {
			walk(tmpl.Fields(q.sample))
		} else {
			walk(tmpl.Fields(routerconf.ExampleData(routerconf.Place(p))))
		}
	}
	for _, m := range templateMails {
		want = append(want, "mail."+m.name, "mailGroup."+m.group)
		walk(tmpl.Fields(m.example(templateSite)))
	}
	for _, f := range tmpl.Functions {
		want = append(want, "function."+f.Name)
	}
	for _, code := range []string{"unknown_field", "unknown_function", "too_much", "too_slow", "circle", "wrong", "return", "unbalanced", "control", "marker", "password", "link_missing", "subject_empty", "bird"} {
		want = append(want, "problem."+code)
	}
	for _, language := range []string{"en", "zh"} {
		all := texts(t, "templates", language)
		for _, key := range slices.Compact(slices.Sorted(slices.Values(want))) {
			if all["templates."+key] == "" {
				t.Errorf("%s: no text templates.%s", language, key)
			}
		}
	}
}

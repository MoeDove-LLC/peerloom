package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/snmp"
	"peerloom/internal/snmp/snmptest"
)

type networkFixture struct {
	*harness
	agent *snmptest.Agent
	dev   snmptest.Device
}

// newNetwork adds one site and a fake switch answering SNMP on loopback.
func newNetwork(t *testing.T) *networkFixture {
	t.Helper()
	h := newHarness(t)
	if err := snmp.SeedVendors(t.Context(), h.DB); err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Exec(`INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North','n1','N1'),(2,'South','s1','S1');
		INSERT INTO racks (id,facility_id,name,u_from) VALUES (1,1,'R1','bottom'); INSERT INTO infrastructures (id,name,short_name,is_primary,country) VALUES (1,'LAN A','a',1,'IE'),(2,'LAN B','b',0,'IE')`); err != nil {
		t.Fatal(err)
	}
	dev := snmptest.Arista(12)
	agent, err := snmptest.Start("127.0.0.1:0", "s3cret", dev.Values())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(agent.Close)
	return &networkFixture{h, agent, dev}
}

func (f *networkFixture) vendor(name string) (id int64) {
	f.DB.QueryRow(`SELECT id FROM vendors WHERE name=?`, name).Scan(&id)
	return id
}

func (f *networkFixture) text(q string, args ...any) string {
	f.t.Helper()
	var s *string
	if err := f.DB.QueryRow(q, args...).Scan(&s); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	if s == nil {
		return ""
	}
	return *s
}

func (f *networkFixture) form(name string, more map[string]any) map[string]any {
	in := map[string]any{"name": name, "hostname": name + ".example.net", "infrastructureId": 1, "rackId": 1, "vendorId": f.vendor("Arista"), "active": true, "poll": true}
	for k, v := range more {
		in[k] = v
	}
	return in
}

// add stores a switch that answers as f.agent and returns its id.
func (f *networkFixture) add(name string) int64 {
	f.t.Helper()
	var s NetworkSwitch
	if c := f.call("op", "POST", "/switches", f.form(name, map[string]any{"hostname": "127.0.0.1", "snmpPort": f.agent.Port(), "community": "s3cret"}), &s); c != 200 {
		f.t.Fatalf("add switch: %d", c)
	}
	return s.ID
}

// connect gives a member a connected link on a port of the switch.
func (f *networkFixture) connect(port, member, switchID int64, name string, mbps int) {
	f.t.Helper()
	if _, err := f.DB.Exec(`INSERT INTO ports (id,member_id) VALUES (?1,?2); INSERT INTO port_links (id,port_id,switch_port_id,state,speed_mbps) VALUES (?1,?1,(SELECT id FROM switch_ports WHERE switch_id=?3 AND name=?4),'connected',?5)`,
		port, member, switchID, name, mbps); err != nil {
		f.t.Fatal(err)
	}
}

func TestNetworkPermissions(t *testing.T) {
	f := newNetwork(t)
	id := f.add("sw1")
	routes := 0
	mux := chi.NewRouter()
	f.networkRoutes(mux, mux, mux, mux)
	_ = chi.Walk(mux, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(route, "/port-map") {
			return nil
		}
		routes++
		path := strings.ReplaceAll(route, "{id}", fmt.Sprint(id))
		for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403} {
			if got := f.call(user, method, path, nil, nil); got != want {
				t.Errorf("%s %s as %q: %d want %d", method, path, user, got, want)
			}
		}
		return nil
	})
	if routes < 40 {
		t.Errorf("only %d routes checked", routes)
	}
	for _, path := range []string{"/infrastructures", "/racks", "/vendors", "/switches", "/console-servers", "/console-connections", "/equipment", "/optics", "/optics/ports", "/speed-mismatches", "/network-options"} {
		if got := f.call("op", "GET", path, nil, nil); got != 200 {
			t.Errorf("GET %s as operator: %d", path, got)
		}
		if path != "/optics" && path != "/speed-mismatches" && path != "/network-options" && path != "/optics/ports" {
			if got := f.call("op", "GET", path+"/9999", nil, nil); got != 404 {
				t.Errorf("GET %s/9999: %d", path, got)
			}
			if got := f.call("op", "DELETE", path+"/9999", nil, nil); got != 404 {
				t.Errorf("DELETE %s/9999: %d", path, got)
			}
		}
	}
	if got := f.call("", "GET", "/port-map", nil, nil); got != 401 {
		t.Errorf("port map as anonymous: %d", got)
	}
}

func TestInfrastructures(t *testing.T) {
	f := newNetwork(t)
	f.DB.Exec(`DELETE FROM infrastructures`)
	in := func(name string, more map[string]any) map[string]any {
		v := map[string]any{"name": name, "shortName": strings.ToLower(name), "country": "ie"}
		for k, x := range more {
			v[k] = x
		}
		return v
	}
	var a, b Infrastructure
	var bad failure
	if c := f.call("op", "POST", "/infrastructures", in("One", nil), &a); c != 200 || !a.Primary || a.Country != "IE" {
		t.Fatalf("the first one must become primary: %d %+v", c, a)
	}
	if c := f.call("op", "POST", "/infrastructures", in("Two", map[string]any{"primary": true}), &b); c != 200 || !b.Primary {
		t.Fatalf("%d %+v", c, b)
	}
	if got := f.text(`SELECT group_concat(name||is_primary,' ') FROM infrastructures`); got != "One0 Two1" {
		t.Errorf("one primary at a time: %s", got)
	}
	path := fmt.Sprintf("/infrastructures/%d", b.ID)
	if c := f.call("op", "PUT", path, in("Two", nil), &bad); c != 422 || bad.Error.Fields["primary"] != "keep_primary" {
		t.Errorf("removing the only primary: %d %+v", c, bad)
	}
	if c := f.call("op", "DELETE", path, nil, &bad); c != 409 || bad.Error.Code != "network_primary" {
		t.Errorf("deleting the primary: %d %+v", c, bad)
	}
	for field, v := range map[string]map[string]any{
		"name:taken": in("One", map[string]any{"shortName": "x"}), "shortName:taken": in("Three", map[string]any{"shortName": "one"}), "name:required": in(" ", nil),
		"country:required": in("Four", map[string]any{"country": ""}), "country:country": in("Four", map[string]any{"country": "Eire"}), "ixfId:range": in("Four", map[string]any{"ixfId": 0}),
	} {
		name, code, _ := strings.Cut(field, ":")
		bad = failure{}
		if c := f.call("op", "POST", "/infrastructures", v, &bad); c != 422 || bad.Error.Fields[name] != code {
			t.Errorf("%s: %d %+v", field, c, bad)
		}
	}
	f.DB.Exec(`INSERT INTO vlans (infrastructure_id,name,tag,config_name) VALUES (?,'Peering',10,'p')`, a.ID)
	if c := f.call("op", "DELETE", fmt.Sprintf("/infrastructures/%d", a.ID), nil, &bad); c != 409 || bad.Error.Details[0].Kind != "vlan" {
		t.Errorf("delete with a VLAN: %d %+v", c, bad)
	}
}

func TestRacksAndVendors(t *testing.T) {
	f := newNetwork(t)
	var bad failure
	var k Rack
	rack := map[string]any{"facilityId": 1, "name": "R1", "countsFrom": "bottom", "height": 42}
	if c := f.call("op", "POST", "/racks", rack, &bad); c != 422 || bad.Error.Fields["name"] != "taken" {
		t.Errorf("same name in one facility: %d %+v", c, bad)
	}
	rack["facilityId"] = 2
	if c := f.call("op", "POST", "/racks", rack, &k); c != 200 || k.Facility != "South" {
		t.Errorf("same name in another facility: %d %+v", c, k)
	}
	bad = failure{}
	if c := f.call("op", "POST", "/racks", map[string]any{"facilityId": 77, "countsFrom": "left", "height": 0}, &bad); c != 422 || bad.Error.Fields["facilityId"] != "gone" ||
		bad.Error.Fields["name"] != "required" || bad.Error.Fields["countsFrom"] != "choice" || bad.Error.Fields["height"] != "range" {
		t.Errorf("rack validation: %d %+v", c, bad)
	}
	f.add("sw1")
	f.DB.Exec(`INSERT INTO console_servers (name,vendor_id,rack_id) VALUES ('oob1',?,1); INSERT INTO equipment (member_id,rack_id,name) VALUES (2,1,'router'); INSERT INTO patch_panels (rack_id,name,colo_reference,cable,connector) VALUES (1,'PP1','x','smf','lc')`, f.vendor("Nokia"))
	var contents Page[Blocker]
	if f.call("op", "GET", "/racks/1/contents", nil, &contents); contents.Total != 4 {
		t.Errorf("rack contents: %+v", contents)
	}
	bad = failure{}
	if c := f.call("op", "DELETE", "/racks/1", nil, &bad); c != 409 || len(bad.Error.Details) != 4 {
		t.Errorf("delete a rack in use, console servers included: %d %+v", c, bad)
	}
	var racks Page[Rack]
	if f.call("op", "GET", "/racks?facility=1", nil, &racks); racks.Total != 1 || racks.Items[0].Contents != 4 {
		t.Errorf("rack filter: %+v", racks)
	}

	var v Vendor
	if c := f.call("op", "POST", "/vendors", map[string]any{"name": "Acme", "shortName": "Acme", "lagPrefix": "Port-channel "}, &v); c != 200 || v.LAGPrefix != "Port-channel " {
		t.Errorf("the space at the end must stay: %d %+v", c, v)
	}
	if c := f.call("op", "POST", "/vendors", map[string]any{"name": "ACME", "shortName": "a"}, &bad); c != 422 || bad.Error.Fields["name"] != "taken" {
		t.Errorf("vendor names differ by more than case: %d %+v", c, bad)
	}
	for _, name := range []string{"Arista", "Nokia"} {
		if c := f.call("op", "DELETE", fmt.Sprintf("/vendors/%d", f.vendor(name)), nil, &bad); c != 409 || len(bad.Error.Details) != 1 {
			t.Errorf("delete vendor %s: %d %+v", name, c, bad)
		}
	}
	if c := f.call("op", "DELETE", fmt.Sprintf("/vendors/%d", v.ID), nil, nil); c != 204 {
		t.Errorf("delete an unused vendor: %d", c)
	}
}

func TestAddSwitchWizard(t *testing.T) {
	f := newNetwork(t)
	type tested struct {
		Token, Name, IPv4 string
		VendorID          int64
		Device            snmp.Device
		Ports             []struct {
			IfIndex int64
			Name    string
			Role    string
			Optic   string
			Up      bool
		}
	}
	var bad failure
	test := map[string]any{"hostname": "127.0.0.1", "snmpPort": f.agent.Port(), "community": "guess"}
	if c := f.call("op", "POST", "/switches/probe", test, &bad); c != 502 || bad.Error.Code != "network_snmp_timeout" {
		t.Errorf("wrong community: %d %+v", c, bad)
	}
	if c := f.call("op", "POST", "/switches/probe", map[string]any{"hostname": "sw_1..x"}, &bad); c != 422 || bad.Error.Fields["hostname"] != "hostname" || bad.Error.Fields["community"] != "required" {
		t.Errorf("probe validation: %d %+v", c, bad)
	}
	if c := f.call("op", "POST", "/switches/probe", map[string]any{"hostname": "switch.invalid", "community": "x"}, &bad); c != 502 || bad.Error.Code != "network_snmp_dns" {
		t.Errorf("unknown name: %d %+v", c, bad)
	}
	test["community"] = "s3cret"
	var p tested
	if c := f.call("op", "POST", "/switches/probe", test, &p); c != 200 || p.VendorID != f.vendor("Arista") || p.IPv4 != "127.0.0.1" || p.Device.Model != "DCS-7050SX3-48YC8" || len(p.Ports) != 13 {
		t.Fatalf("probe: %d %+v", c, p)
	}
	if last := p.Ports[12]; last.Name != "Management1" || last.Role != "management" || p.Ports[0].Role != "unset" || p.Ports[0].Optic != "10GBASE-LR" {
		t.Errorf("suggestions: %+v", p.Ports)
	}
	if n := f.text(`SELECT count(*) FROM switches`) + f.text(`SELECT count(*) FROM audit_log`); n != "00" {
		t.Errorf("a test must store nothing: %s", n)
	}
	// Host and community come from the test, not from the form.
	in := f.form("sw1", map[string]any{"probe": p.Token, "hostname": "elsewhere.example.net", "community": "other", "rackId": 0,
		"roles": []map[string]any{{"ifIndex": 1, "role": "core"}, {"ifIndex": 3, "role": "peering"}, {"ifIndex": 999001, "role": "management"}}})
	if c := f.call("op", "POST", "/switches", in, &bad); c != 422 || bad.Error.Fields["rackId"] != "required" || f.text(`SELECT count(*) FROM switches`) != "0" {
		t.Errorf("incomplete form: %d %+v", c, bad)
	}
	in["rackId"] = 1
	var s NetworkSwitch
	if c := f.call("op", "POST", "/switches", in, &s); c != 200 || s.Hostname != "127.0.0.1" || !s.HasCommunity || s.Status.Ports != 13 || s.Status.OSVersion != "4.30.1F" || len(s.Status.Issues) != 0 {
		t.Fatalf("save: %d %+v %+v", c, s, s.Status)
	}
	if got := f.text(`SELECT group_concat(name||':'||role,' ') FROM (SELECT * FROM switch_ports WHERE role<>'unset' ORDER BY if_index)`); got != "Ethernet1:core Ethernet3:peering Management1:management" {
		t.Errorf("roles: %s", got)
	}
	sealed := f.text(`SELECT snmp_community_enc FROM switches`)
	if plain, err := f.Box.Open(fmt.Sprintf("switch:%d:snmp", s.ID), sealed); err != nil || plain != "s3cret" {
		t.Errorf("community is stored sealed: %q %v", plain, err)
	}
	if log := f.text(`SELECT group_concat(action||entity||summary||changes) FROM audit_log`); strings.Contains(log, "s3cret") || strings.Contains(log, sealed) || !strings.Contains(log, `"portsAdded":[null,13]`) {
		t.Errorf("audit: %s", log)
	}
	if c := f.call("op", "POST", "/switches/probe", test, &bad); c != 422 || bad.Error.Fields["hostname"] != "taken" {
		t.Errorf("a switch we already have: %d %+v", c, bad)
	}
	for name, token := range map[string]string{"forged": "v1:AAAA", "other place": f.Box.Seal("switch:1:snmp", "x")} {
		if c := f.call("op", "POST", "/switches", f.form("sw2", map[string]any{"probe": token}), &bad); c != 422 || bad.Error.Fields["probe"] != "probe_expired" {
			t.Errorf("%s token: %d %+v", name, c, bad)
		}
	}
	old, _ := f.networkSealProbe(networkProbed{Host: "h", Port: 161, Community: "c", Reading: &snmp.Reading{At: time.Now().Add(-2 * time.Hour)}})
	if c := f.call("op", "POST", "/switches", f.form("sw2", map[string]any{"probe": old}), &bad); c != 422 {
		t.Errorf("expired token: %d", c)
	}
}

func TestSwitchValidationAndWarnings(t *testing.T) {
	f := newNetwork(t)
	id := f.add("sw1")
	path := fmt.Sprintf("/switches/%d", id)
	var bad failure
	for name, c := range map[string]struct{ field, code, value string }{
		"underscore": {"name", "switch_name", `"sw_1"`}, "duplicate name": {"name", "taken", `"sw1"`}, "bad host": {"hostname", "hostname", `"-x.example"`}, "mistyped address": {"hostname", "hostname", `"192.0.2.300"`},
		"IPv6 in IPv4": {"ipv4", "ipv4", `"2001:db8::1"`}, "IPv4 in IPv6": {"ipv6", "ipv6", `"192.0.2.1"`}, "bad MAC": {"mac", "mac", `"00:11:22"`}, "ASN zero": {"asn", "range", `0`}, "ASN too large": {"asn", "range", `4294967296`},
		"loopback not IPv4": {"loopbackIp", "ipv4", `"lo0"`}, "missing rack": {"rackId", "gone", `99`}, "missing vendor": {"vendorId", "required", `0`}, "missing infrastructure": {"infrastructureId", "gone", `99`},
		"port range": {"snmpPort", "range", `70000`}, "control character": {"community", "characters", `"a\u0001"`},
	} {
		bad = failure{}
		var v any
		json.Unmarshal([]byte(c.value), &v)
		if got := f.call("op", "POST", "/switches", f.form("sw2", map[string]any{c.field: v}), &bad); got != 422 || bad.Error.Fields[c.field] != c.code {
			t.Errorf("%s: %d %+v", name, got, bad)
		}
	}
	base := map[string]any{"hostname": "127.0.0.1", "snmpPort": f.agent.Port(), "mac": "0011.22AA.BBCC", "ipv6": "2001:DB8:0::1", "asn": 65001, "loopbackIp": "10.0.0.1"}
	var s NetworkSwitch
	if c := f.call("op", "PUT", path, f.form("sw1", base), &s); c != 200 || s.MAC != "001122aabbcc" || s.IPv6 != "2001:db8::1" || !s.HasCommunity {
		t.Fatalf("update keeps the community and stores canonical values: %d %+v", c, s)
	}
	if log := f.text(`SELECT changes FROM audit_log WHERE action='update'`); !strings.Contains(log, `"asn":[null,65001]`) || strings.Contains(log, "status") || strings.Contains(log, "community") {
		t.Errorf("audit of the update: %s", log)
	}
	base["community"] = "rotated"
	f.call("op", "PUT", path, f.form("sw1", base), &s)
	if log := f.text(`SELECT changes FROM audit_log ORDER BY id DESC LIMIT 1`); log != `{"community":[null,"changed"]}` {
		t.Errorf("audit of a new community: %s", log)
	}
	base["community"] = ""
	if f.call("op", "PUT", path, f.form("sw1", base), &s); s.HasCommunity || !slices.Contains(s.Status.Issues, "no_community") {
		t.Errorf("community removed: %+v", s)
	}
	delete(base, "community")
	// The same loopback cannot be reused; the same ASN needs a second look.
	var warn struct {
		Error struct {
			Code    string
			Fields  map[string]string
			Details []networkWarning
		}
	}
	if c := f.call("op", "POST", "/switches", f.form("sw2", map[string]any{"asn": 65001}), &warn); c != 409 || warn.Error.Code != "network_confirm" || warn.Error.Details[0].Code != "asn_shared" || warn.Error.Details[0].Labels[0] != "sw1" {
		t.Errorf("shared ASN: %d %+v", c, warn)
	}
	if c := f.call("op", "POST", "/switches", f.form("sw2", map[string]any{"asn": 65001, "confirm": true, "loopbackIp": "10.0.0.1"}), &bad); c != 422 || bad.Error.Fields["loopbackIp"] != "taken" {
		t.Errorf("shared loopback: %d %+v", c, bad)
	}
	if c := f.call("op", "POST", "/switches", f.form("sw2", map[string]any{"asn": 65001, "confirm": true}), nil); c != 200 {
		t.Errorf("confirmed: %d", c)
	}
	// Moving or retiring a switch that carries members.
	f.DB.Exec(`INSERT INTO switch_ports (id,switch_id,name) VALUES (50,?,'e1'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering',10,'p')`, id)
	f.connect(1, 2, id, "e1", 10000)
	f.DB.Exec(`INSERT INTO port_vlans (port_id,vlan_id) VALUES (1,1)`)
	base["infrastructureId"], base["active"] = 2, false
	if c := f.call("op", "PUT", path, f.form("sw1", base), &warn); c != 409 || len(warn.Error.Details) != 2 || warn.Error.Details[0].Code != "vlans_left_behind" || warn.Error.Details[0].Labels[0] != "Example (Peering)" || warn.Error.Details[1].Code != "members_connected" {
		t.Errorf("move and retire: %d %+v", c, warn)
	}
	if f.text(`SELECT infrastructure_id||active FROM switches WHERE id=?`, id) != "11" {
		t.Error("a warning must not save anything")
	}
	bad = failure{}
	f.DB.Exec(`INSERT INTO patch_panels (id,rack_id,name,colo_reference,cable,connector) VALUES (1,1,'PP1','x','smf','lc'); INSERT INTO switch_ports (id,switch_id,name) VALUES (51,?,'e2'); INSERT INTO patch_ports (panel_id,number,switch_port_id) VALUES (1,4,51)`, id)
	if c := f.call("op", "DELETE", path, nil, &bad); c != 409 || len(bad.Error.Details) != 2 || bad.Error.Details[0].Label != "e1 – Example" || bad.Error.Details[1].Kind != "patch_port" {
		t.Errorf("delete with a member: %d %+v", c, bad)
	}
	f.DB.Exec(`DELETE FROM ports; DELETE FROM patch_ports`)
	if c := f.call("op", "DELETE", path, nil, nil); c != 204 || f.text(`SELECT count(*) FROM switch_ports`) != "0" {
		t.Errorf("delete with its ports: %d", c)
	}
	if log := f.text(`SELECT changes FROM audit_log WHERE action='delete'`); !strings.Contains(log, `"portsRemoved":[2,null]`) {
		t.Errorf("audit of the deletion: %s", log)
	}
}

func TestPollNowAndRemap(t *testing.T) {
	f := newNetwork(t)
	id := f.add("sw1")
	path := fmt.Sprintf("/switches/%d", id)
	var res snmp.Result
	if c := f.call("op", "POST", path+"/poll", nil, &res); c != 200 || len(res.Created) != 13 || len(res.Missing) != 0 {
		t.Fatalf("poll: %d %+v", c, res)
	}
	f.DB.Exec(`UPDATE switch_ports SET role='peering' WHERE name='Ethernet2'`)
	for i := range f.dev.Ports[:12] {
		f.dev.Ports[i].Index += 100
	}
	f.agent.Serve(f.dev.Values())
	if f.call("op", "POST", path+"/poll", nil, &res); res.Shift == nil || len(res.Shift.Changes) != 12 {
		t.Fatalf("renumbered: %+v", res)
	}
	var detail struct {
		NetworkSwitch
		Shift *snmp.Shift
	}
	if f.call("op", "GET", path, nil, &detail); detail.Shift == nil || !slices.Contains(detail.Status.Issues, "renumbered") {
		t.Errorf("detail: %+v", detail)
	}
	var list struct {
		Page[NetworkSwitch]
		Attention int
	}
	if f.call("op", "GET", "/switches?state=attention", nil, &list); list.Total != 1 || list.Attention != 1 {
		t.Errorf("attention: %+v", list)
	}
	var bad failure
	if c := f.call("op", "POST", path+"/remap", map[string]any{"token": "stale", "follow": "names"}, &bad); c != 409 || bad.Error.Code != "network_shift_changed" {
		t.Errorf("stale token: %d %+v", c, bad)
	}
	if c := f.call("op", "POST", path+"/remap", map[string]any{"token": detail.Shift.Token, "follow": "both"}, nil); c != 422 {
		t.Errorf("unknown decision: %d", c)
	}
	if c := f.call("op", "POST", path+"/remap", map[string]any{"token": detail.Shift.Token, "follow": "names"}, nil); c != 204 {
		t.Errorf("remap: %d", c)
	}
	if got := f.text(`SELECT if_index||role FROM switch_ports WHERE name='Ethernet2'`); got != "102peering" {
		t.Errorf("after the remap: %s", got)
	}
	if got := f.text(`SELECT count(*) FROM audit_log WHERE action='remap' AND changes LIKE '%Ethernet2%'`); got != "1" {
		t.Error("the decision must be in the audit log")
	}
	f.call("op", "POST", path+"/poll", nil, &res)
	if f.call("op", "GET", path, nil, &detail); len(res.Created) != 0 || len(detail.Status.Issues) != 0 {
		t.Errorf("after the next poll: %+v %+v", res, detail.Status)
	}
	// Failures say what to look at and keep the data.
	f.DB.Exec(`UPDATE switches SET hostname='switch.invalid' WHERE id=?`, id)
	if c := f.call("op", "POST", path+"/poll", nil, &bad); c != 502 || bad.Error.Code != "network_snmp_dns" {
		t.Errorf("poll failure: %d %+v", c, bad)
	}
	if f.call("op", "GET", path, nil, &detail); detail.Status.Error != "dns" || detail.Status.Ports != 13 || detail.Status.PolledAt == nil {
		t.Errorf("stored failure: %+v", detail.Status)
	}
	f.DB.Exec(`UPDATE switches SET active=0 WHERE id=?`, id)
	if c := f.call("op", "POST", path+"/poll", nil, &bad); c != 409 || bad.Error.Code != "network_inactive" {
		t.Errorf("inactive: %d %+v", c, bad)
	}
	if c := f.call("op", "POST", "/switches/999/poll", nil, nil); c != 404 {
		t.Errorf("unknown: %d", c)
	}
}

func TestSwitchPorts(t *testing.T) {
	f := newNetwork(t)
	id := f.add("sw1")
	path := fmt.Sprintf("/switches/%d", id)
	f.call("op", "POST", path+"/poll", nil, nil)
	f.connect(1, 2, id, "Ethernet3", 1000)
	f.DB.Exec(`UPDATE members SET display_name='=Example' WHERE id=2`)
	var p Page[NetworkPort]
	if f.call("op", "GET", path+"/ports?size=200", nil, &p); p.Total != 13 || p.Items[1].Name != "Ethernet2" || p.Items[9].Name != "Ethernet10" {
		t.Fatalf("natural order: %+v", p)
	}
	if l := p.Items[2].Link; l == nil || l.Member != "=Example" || !l.SpeedMismatch || p.Items[0].Alias != "uplink" || !p.Items[0].LAG || p.Items[3].Oper != "down" || p.Items[3].Optic.Type != "" {
		t.Errorf("port data: %+v %+v", p.Items[2], p.Items[3])
	}
	for q, want := range map[string]int{"?q=net1": 4, "?q=uplink": 2, "?q=example": 1, "?link=down": 3, "?use=used": 1, "?use=free": 12, "?issue=speed": 1, "?issue=missing": 0, "?role=core": 0, "?role=x%27": 0} {
		if f.call("op", "GET", path+"/ports"+q, nil, &p); p.Total != want {
			t.Errorf("filter %s: %d want %d", q, p.Total, want)
		}
	}
	if f.call("op", "GET", "/speed-mismatches", nil, &p); p.Total != 1 || p.Items[0].Name != "Ethernet3" {
		t.Errorf("mismatches: %+v", p)
	}
	ids := func(where string) (out []int64) {
		json.Unmarshal([]byte(f.text(`SELECT json_group_array(id) FROM switch_ports WHERE `+where)), &out)
		return out
	}
	var bad failure
	if c := f.call("op", "POST", path+"/ports/change", map[string]any{"ids": ids(`name IN ('Ethernet1','Ethernet2')`), "role": "core"}, nil); c != 200 || f.text(`SELECT count(*) FROM switch_ports WHERE role='core'`) != "2" {
		t.Errorf("bulk role: %d", c)
	}
	if c := f.call("op", "POST", path+"/ports/change", map[string]any{"ids": ids(`name = 'Ethernet5'`), "active": false}, nil); c != 200 || f.text(`SELECT role||active FROM switch_ports WHERE name='Ethernet5'`) != "unset0" {
		t.Errorf("bulk inactive: %d", c)
	}
	if got := f.text(`SELECT count(*)||min(summary) FROM audit_log WHERE entity='switch_port'`); got != "2sw1: 1 ports changed" {
		t.Errorf("one audit entry per bulk change: %s", got)
	}
	// A role that does not fit what is connected, or taking the port out of
	// service, needs a second look, alone or in bulk.
	used := ids(`name = 'Ethernet3'`)[0]
	var ask struct {
		Error struct {
			Code    string
			Details json.RawMessage
		}
	}
	for what, x := range map[string]struct {
		method, path string
		body         map[string]any
	}{
		"bulk role":     {"POST", path + "/ports/change", map[string]any{"ids": []int64{used}, "role": "core"}},
		"bulk inactive": {"POST", path + "/ports/change", map[string]any{"ids": []int64{used}, "active": false}},
		"role":          {"PUT", fmt.Sprintf("/switch-ports/%d", used), map[string]any{"name": "Ethernet3", "role": "core", "active": true}},
		"inactive":      {"PUT", fmt.Sprintf("/switch-ports/%d", used), map[string]any{"name": "Ethernet3", "role": f.text(`SELECT role FROM switch_ports WHERE id = ?`, used), "active": false}},
	} {
		before := f.text(`SELECT role || active FROM switch_ports WHERE id = ?`, used)
		if c := f.call("op", x.method, x.path, x.body, &ask); c != 409 || ask.Error.Code != "network_confirm" || !strings.Contains(string(ask.Error.Details), "members_connected") || !strings.Contains(string(ask.Error.Details), "=Example (Ethernet3)") {
			t.Errorf("%s without a question: %d %+v %s", what, c, ask.Error.Code, ask.Error.Details)
		}
		if got := f.text(`SELECT role || active FROM switch_ports WHERE id = ?`, used); got != before {
			t.Errorf("%s changed the port before the answer: %s", what, got)
		}
	}
	if c := f.call("op", "POST", path+"/ports/change", map[string]any{"ids": []int64{used}, "role": "core", "confirm": true}, nil); c != 200 {
		t.Errorf("confirmed: %d", c)
	}
	if log := f.text(`SELECT changes FROM audit_log ORDER BY id DESC LIMIT 1`); !strings.Contains(log, `"Ethernet3 role":["unset","core"]`) {
		t.Errorf("the log does not keep the old role: %s", log)
	}
	f.call("op", "POST", path+"/ports/change", map[string]any{"ids": []int64{used}, "role": "peering"}, nil)
	other := f.call("op", "POST", "/switches", f.form("sw2", nil), nil)
	f.DB.Exec(`INSERT INTO switch_ports (id,switch_id,name) VALUES (900,(SELECT id FROM switches WHERE name='sw2'),'x')`)
	for name, body := range map[string]map[string]any{"nothing chosen": {"ids": []int64{}, "role": "core"}, "unknown role": {"ids": []int64{1}, "role": "boss"}, "no change": {"ids": []int64{1}}, "named twice": {"ids": []int64{1, 1}, "role": "core"}} {
		if c := f.call("op", "POST", path+"/ports/change", body, nil); c != 422 {
			t.Errorf("%s: %d", name, c)
		}
	}
	if c := f.call("op", "POST", path+"/ports/change", map[string]any{"ids": []int64{1, 900}, "role": "other"}, nil); c != 404 || other != 200 || f.text(`SELECT count(*) FROM switch_ports WHERE role='other'`) != "0" {
		t.Errorf("a port of another switch: %d", c)
	}
	var gone struct {
		Deleted int
		Kept    []Blocker
	}
	if c := f.call("op", "POST", path+"/ports/delete", map[string]any{"ids": ids(`name IN ('Ethernet3','Ethernet4')`)}, &gone); c != 200 || gone.Deleted != 1 || len(gone.Kept) != 1 || gone.Kept[0].Label != "Ethernet3 – =Example" {
		t.Errorf("bulk delete keeps used ports: %d %+v", c, gone)
	}
	// Ports without SNMP.
	if c := f.call("op", "POST", path+"/ports", map[string]any{"ports": []map[string]string{{"name": "ge-0/0/1"}, {"name": "GE-0/0/1"}, {"name": "ethernet1"}, {"name": " "}, {"name": "y", "role": "z"}}}, &bad); c != 422 ||
		bad.Error.Fields["ports.1"] != "taken" || bad.Error.Fields["ports.2"] != "taken" || bad.Error.Fields["ports.3"] != "required" || bad.Error.Fields["ports.4.role"] != "choice" {
		t.Errorf("manual ports: %d %+v", c, bad)
	}
	if c := f.call("op", "POST", path+"/ports", map[string]any{"ports": []map[string]string{{"name": "Ethernet4", "role": "peering"}, {"name": "spare"}}}, nil); c != 200 {
		t.Errorf("add by hand: %d", c)
	}
	f.call("op", "POST", path+"/poll", nil, nil)
	if got := f.text(`SELECT group_concat(name||':'||role||':'||coalesce(if_index,'-')||':'||missing,' ') FROM (SELECT * FROM switch_ports WHERE name IN ('Ethernet4','spare') ORDER BY name)`); got != "Ethernet4:peering:4:0 spare:unset:-:1" {
		t.Errorf("polling adopts a port added by hand: %s", got)
	}
	spare, first := ids(`name='spare'`)[0], ids(`name='Ethernet1'`)[0]
	edit := map[string]any{"name": "spare-2", "role": "other", "active": true}
	var one NetworkPort
	if c := f.call("op", "PUT", fmt.Sprintf("/switch-ports/%d", spare), edit, &one); c != 200 || one.Name != "spare-2" || one.Role != "other" {
		t.Errorf("edit: %d %+v", c, one)
	}
	if c := f.call("op", "PUT", fmt.Sprintf("/switch-ports/%d", first), edit, &bad); c != 422 || bad.Error.Fields["name"] != "from_device" {
		t.Errorf("rename a polled port: %d %+v", c, bad)
	}
	edit["name"] = "Ethernet1"
	if c := f.call("op", "PUT", fmt.Sprintf("/switch-ports/%d", spare), edit, &bad); c != 422 || bad.Error.Fields["name"] != "taken" {
		t.Errorf("rename onto another port: %d %+v", c, bad)
	}

	req := httptest.NewRequest("GET", path+"/ports.csv", nil)
	req.AddCookie(&http.Cookie{Name: "peerloom", Value: f.cookie["op"]})
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	rows, err := csv.NewReader(w.Body).ReadAll()
	if err != nil || len(rows) != 15 || rows[3][1] != "Ethernet3" || rows[3][10] != "'=Example" || rows[3][13] != "1000" || !strings.Contains(w.Header().Get("Content-Disposition"), "sw1-ports.csv") {
		t.Errorf("report: %v %v", err, rows)
	}

	var kinds Page[struct {
		Type          string
		Total, Unused int
	}]
	f.DB.Exec(`UPDATE switch_ports SET oper_state=2 WHERE name='Ethernet6'`)
	if f.call("op", "GET", "/optics", nil, &kinds); kinds.Total != 2 || kinds.Items[0].Type != "10GBASE-LR" || kinds.Items[0].Total != 9 || kinds.Items[0].Unused != 1 || kinds.Items[1].Unused != 0 {
		t.Errorf("optics: %+v", kinds)
	}
	if f.call("op", "GET", "/optics/ports?type=10GBASE-LR&unused=1", nil, &p); p.Total != 1 || p.Items[0].Name != "Ethernet6" {
		t.Errorf("unused optics: %+v", p)
	}
}

func TestSwitchHealth(t *testing.T) {
	f := newNetwork(t)
	id := f.add("sw1")
	f.call("op", "POST", fmt.Sprintf("/switches/%d/poll", id), nil, nil)
	f.connect(1, 2, id, "Ethernet1", 10000)
	now := time.Now().UTC()
	mux := chi.NewRouter()
	mux.Use(f.ID.Load, identity.Require(identity.Operator))
	f.NetworkMonitorRoutes(mux)
	ago := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	for name, c := range map[string]struct {
		set    string
		args   []any
		status bool
		msg    string
	}{
		"fine":                       {`active=1`, nil, true, "OK"},
		"inactive":                   {`active=0`, nil, true, "Not checked"},
		"never polled":               {`last_polled_at=NULL`, nil, false, "WARNING: never polled"},
		"stale":                      {`last_polled_at=?`, []any{ago(11 * time.Minute)}, false, "WARNING: last polled"},
		"failing":                    {`last_poll_error='timeout: x'`, nil, false, "WARNING: the last poll failed (timeout)"},
		"up for ten minutes":         {`uptime_ticks=60000, engine_time=600`, nil, false, "CRITICAL: rebooted"},
		"uptime wrapped":             {`uptime_ticks=60000, engine_time=43200000`, nil, true, "OK"},
		"no engine clock":            {`uptime_ticks=60000, engine_time=NULL`, nil, false, "CRITICAL: rebooted"},
		"does not report its uptime": {`uptime_ticks=NULL, engine_time=NULL`, nil, true, "The switch does not report"},
	} {
		// Without an old link state, uptime is the only evidence.
		f.DB.Exec(`UPDATE switches SET active=1, last_poll_error=NULL, uptime_ticks=777600000, engine_time=7776000, last_polled_at=?`, ago(0))
		f.DB.Exec(`UPDATE switch_ports SET last_change_at=?`, ago(5*time.Minute))
		if _, err := f.DB.Exec(`UPDATE switches SET `+c.set, c.args...); err != nil {
			t.Fatal(err)
		}
		got := networkMonitorStatus{}
		req := httptest.NewRequest("GET", fmt.Sprintf("/switch/%d/status", id), nil)
		req.AddCookie(&http.Cookie{Name: "peerloom", Value: f.cookie["op"]})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		json.Unmarshal(w.Body.Bytes(), &got)
		if got.Name != "sw1" || got.Status != c.status || len(got.Messages) != 1 || !strings.HasPrefix(got.Messages[0], c.msg) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A member port that has been up for longer proves there was no reboot.
	f.DB.Exec(`UPDATE switches SET active=1, last_poll_error=NULL, last_polled_at=?, uptime_ticks=60000, engine_time=NULL`, ago(0))
	f.DB.Exec(`UPDATE switch_ports SET last_change_at=? WHERE name='Ethernet1'`, ago(3*time.Hour))
	if s, _ := networkGetSwitch(t.Context(), f.DB, id); len(s.Status.Issues) != 0 {
		t.Errorf("issues: %v", s.Status.Issues)
	}
	req := httptest.NewRequest("GET", fmt.Sprintf("/switch/%d/status", id), nil)
	req.AddCookie(&http.Cookie{Name: "peerloom", Value: f.cookie["mgr"]})
	w := httptest.NewRecorder()
	if mux.ServeHTTP(w, req); w.Code != 403 {
		t.Errorf("monitoring as a manager: %d", w.Code)
	}
}

func TestPortMap(t *testing.T) {
	f := newNetwork(t)
	id := f.add("sw1")
	f.call("op", "POST", fmt.Sprintf("/switches/%d/poll", id), nil, nil)
	if _, err := f.DB.Exec(`INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (1,1,'Peering',10,'p',0,1),(2,1,'Private',20,'x',1,0),(3,1,'Quiet',30,'q',0,0);
		INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,1,4,'192.0.2.1',zeroblob(16)),(2,1,6,'2001:db8::2',x'20010db8000000000000000000000002')`); err != nil {
		t.Fatal(err)
	}
	f.connect(1, 2, id, "Ethernet2", 10000)
	f.connect(2, 3, id, "Ethernet3", 10000)
	f.DB.Exec(`INSERT INTO port_links (id,port_id,switch_port_id,state,speed_mbps,rate_limit_mbps) VALUES (20,2,(SELECT id FROM switch_ports WHERE name='Ethernet10'),'connected',10000,5000)`)
	if _, err := f.DB.Exec(`INSERT INTO port_vlans (id,port_id,vlan_id,rs_client,ipv4_enabled,ipv4_id) VALUES (1,1,1,1,1,1); INSERT INTO port_vlans (id,port_id,vlan_id,ipv6_enabled,ipv6_id) VALUES (2,2,1,1,2),(3,1,2,0,NULL),(4,2,2,0,NULL),(5,2,3,0,NULL)`); err != nil {
		t.Fatal(err)
	}
	get := func(user, q string) Page[networkConnection] {
		t.Helper()
		var p Page[networkConnection]
		if c := f.call(user, "GET", "/port-map"+q, nil, &p); c != 200 {
			t.Fatalf("%s %s: %d", user, q, c)
		}
		return p
	}
	if p := get("op", ""); p.Total != 3 || p.Items[1].SpeedMbps != 20000 || strings.Join(p.Items[1].SwitchPorts, " ") != "Ethernet3 Ethernet10" || p.Items[1].RateLimitMbps != nil {
		t.Errorf("operator: %+v", p)
	}
	if p := get("op", "?vlan=2"); p.Total != 2 {
		t.Errorf("operators may choose a private VLAN: %+v", p)
	}
	for _, user := range []string{"view", "mgr"} {
		p := get(user, "")
		if p.Total != 2 || p.Items[0].Member != "Example" || p.Items[0].State != "connected" || p.Items[0].SwitchPorts[0] != "Ethernet2" {
			t.Errorf("%s, own row: %+v", user, p)
		}
		if o := p.Items[1]; o.Member != "Other" || o.State != "" || len(o.SwitchPorts) != 0 || o.VLAN != "Peering (VLAN 10)" || o.IPv6 != "2001:db8::2" {
			t.Errorf("%s, another member: only published facts: %+v", user, o)
		}
		if p := get(user, "?vlan=2"); p.Total != 0 {
			t.Errorf("%s sees a private VLAN: %+v", user, p)
		}
		if p := get(user, "?rs=1"); p.Total != 1 {
			t.Errorf("%s route server filter: %+v", user, p)
		}
		var o map[string][]struct{ Label string }
		if f.call(user, "GET", "/port-map/options", nil, &o); len(o["vlans"]) != 1 || len(o["switches"]) != 1 {
			t.Errorf("%s filter values: %+v", user, o)
		}
	}
	f.DB.Exec(`UPDATE port_links SET state='quarantine' WHERE port_id=2`)
	if p := get("view", ""); p.Total != 1 {
		t.Errorf("a port in quarantine is not published: %+v", p)
	}
	f.DB.Exec(`UPDATE port_links SET state='connected'; INSERT INTO settings (key,value) VALUES ('network','{"membersSeePorts":false}')`)
	if p := get("view", ""); p.Total != 1 || p.Items[0].MemberID != 2 {
		t.Errorf("switched off: %+v", p)
	}
	if p := get("op", ""); p.Total != 3 {
		t.Errorf("the setting does not concern operators: %+v", p)
	}
	// The page then says that others are left out.
	for user, want := range map[string]bool{"view": true, "op": false} {
		var p struct{ OwnOnly bool }
		if f.call(user, "GET", "/port-map", nil, &p); p.OwnOnly != want {
			t.Errorf("%s: %+v", user, p)
		}
	}
}

func TestOutOfBand(t *testing.T) {
	f := newNetwork(t)
	var s ConsoleServer
	var bad failure
	server := map[string]any{"name": "oob1", "hostname": "OOB1.example.net.", "vendorId": f.vendor("Cisco Systems"), "rackId": 1, "active": true}
	if c := f.call("op", "POST", "/console-servers", server, &s); c != 200 || s.Hostname != "oob1.example.net" || s.Facility != "North" {
		t.Fatalf("%d %+v", c, s)
	}
	if c := f.call("op", "POST", "/console-servers", server, &bad); c != 422 || bad.Error.Fields["name"] != "taken" {
		t.Errorf("duplicate: %d %+v", c, bad)
	}
	var line ConsoleConnection
	for i, port := range []string{"10", "2", "1"} {
		in := map[string]any{"serverId": s.ID, "memberId": 2 + i%2, "port": port, "description": "router", "line": map[string]any{"autobaud": i == 0, "speed": 9600, "parity": "none", "stopBits": 1, "flowControl": "rtscts"}}
		if c := f.call("op", "POST", "/console-connections", in, &line); c != 200 {
			t.Fatalf("connection: %d", c)
		}
		if i == 0 && line.Line != (SerialLine{Autobaud: true}) {
			t.Errorf("autobaud empties the rest: %+v", line)
		}
	}
	var list Page[ConsoleConnection]
	if f.call("op", "GET", fmt.Sprintf("/console-connections?server=%d", s.ID), nil, &list); list.Total != 3 || list.Items[0].Port != "1" || list.Items[2].Port != "10" {
		t.Errorf("natural order: %+v", list)
	}
	if f.call("op", "GET", "/console-connections?member=3", nil, &list); list.Total != 1 {
		t.Errorf("by member: %+v", list)
	}
	bad = failure{}
	if c := f.call("op", "POST", "/console-connections", map[string]any{"serverId": s.ID, "memberId": 2, "port": "2", "description": "x"}, &bad); c != 422 || bad.Error.Fields["port"] != "taken" {
		t.Errorf("port used twice: %d %+v", c, bad)
	}
	if c := f.call("op", "POST", "/console-connections", map[string]any{"memberId": 99, "line": map[string]any{"speed": 1234, "parity": "some", "stopBits": 3, "flowControl": "x"}}, &bad); c != 422 ||
		bad.Error.Fields["serverId"] != "required" || bad.Error.Fields["memberId"] != "gone" || bad.Error.Fields["speed"] != "choice" || bad.Error.Fields["parity"] != "choice" || bad.Error.Fields["stopBits"] != "choice" {
		t.Errorf("connection validation: %d %+v", c, bad)
	}
	if c := f.call("op", "DELETE", fmt.Sprintf("/console-servers/%d", s.ID), nil, nil); c != 204 || f.text(`SELECT count(*) FROM console_connections`) != "0" {
		t.Errorf("delete with its connections: %d", c)
	}
	if log := f.text(`SELECT changes FROM audit_log WHERE action='delete'`); !strings.Contains(log, `"connections":[3,null]`) {
		t.Errorf("the audit entry must count them: %s", log)
	}
	var e Equipment
	if c := f.call("op", "POST", "/equipment", map[string]any{"memberId": 2, "rackId": 1, "name": "Router"}, &e); c != 200 || e.Member != "Example" || e.Rack != "R1" {
		t.Errorf("equipment: %d %+v", c, e)
	}
	if got := f.text(`SELECT member_id FROM audit_log WHERE entity='equipment'`); got != "2" {
		t.Errorf("audit entries of member property name the member: %s", got)
	}
	if c := f.call("op", "POST", "/equipment", map[string]any{"name": ""}, &bad); c != 422 || bad.Error.Fields["name"] != "required" || bad.Error.Fields["rackId"] != "required" {
		t.Errorf("equipment validation: %d %+v", c, bad)
	}
}

func TestNetworkNatural(t *testing.T) {
	got := []string{"Ethernet10", "xe-0/0/10", "Ethernet2", "ethernet1", "Ethernet1/10", "xe-0/0/9", "Ethernet1/2", "Ethernet1", "Ethernet010"}
	slices.SortFunc(got, networkNatural)
	if s := strings.Join(got, " "); s != "Ethernet1 ethernet1 Ethernet1/2 Ethernet1/10 Ethernet2 Ethernet010 Ethernet10 xe-0/0/9 xe-0/0/10" {
		t.Error(s)
	}
}

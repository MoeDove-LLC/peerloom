package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func portsBody(t *testing.T, body any) *bytes.Buffer {
	t.Helper()
	b := &bytes.Buffer{}
	if body != nil {
		if err := json.NewEncoder(b).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func portsDecode(t *testing.T, raw []byte, out any) {
	t.Helper()
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
}

func (h *harness) apiKey(membership int64) string {
	h.t.Helper()
	secret, err := h.ID.CreateKey(context.Background(), membership, "test", time.Now().Add(time.Hour), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return secret
}

func TestPortsVLANs(t *testing.T) {
	h := portsLab(t)
	var v VLAN
	h.must(200, "op", "GET", "/vlans/1", nil, &v)
	if v.Pool4 != (PoolCount{126, 120}) || v.Pool6 != (PoolCount{126, 123}) || v.Routers != 5 || v.IPv6 != "2001:db8:1::/64" {
		t.Errorf("the lab VLAN: %+v", v)
	}
	plan := struct {
		VLAN       VLAN
		Warnings   []PortWarning
		IPv4, IPv6 *PoolPlan
	}{}
	before := h.snapshot()
	in := obj{"infrastructureId": 1, "name": "New", "tag": 10, "configName": "new", "private": true, "exportIxf": true, "ipv4": "192.0.2.64/26", "ipv6": "2001:db8:5::/64", "pool": obj{"ipv4": true, "ipv6": "count", "ipv6Count": 10, "reserveFirst": 3, "reservedFor": "Us"}}
	h.must(200, "op", "POST", "/vlans/plan", in, &plan)
	if h.snapshot() != before {
		t.Error("a plan stored something")
	}
	if p := plan.IPv4; p == nil || *p != (PoolPlan{"192.0.2.64/26", "62", "192.0.2.65", "192.0.2.126", "192.0.2.64", "192.0.2.127", 62, 3, "192.0.2.65", "192.0.2.126"}) {
		t.Errorf("IPv4 plan: %+v", p)
	}
	if p := plan.IPv6; p == nil || p.Addresses != 10 || p.PoolLast != "2001:db8:5::a" || p.Network != "" {
		t.Errorf("IPv6 plan: %+v", p)
	}
	if plan.VLAN.ExportIXF {
		t.Error("a private VLAN is exported")
	}
	var codes []string
	for _, w := range plan.Warnings {
		codes = append(codes, w.Code)
	}
	if !slices.Equal(codes, []string{"same_tag", "overlap", "overlap"}) {
		t.Errorf("warnings: %+v", plan.Warnings)
	}
	h.must(201, "op", "POST", "/vlans", in, &plan)
	id := plan.VLAN.ID

	for change, want := range map[string]map[string]string{
		`{"tag":0}`: {"tag": "vlan_tag"}, `{"tag":4095}`: {"tag": "vlan_tag"}, `{"configName":"a b"}`: {"configName": "config_name"}, `{"configName":"peering"}`: {"configName": "taken"}, `{"infrastructureId":9}`: {"infrastructureId": "required"},
		`{"ipv4":"192.0.2.1/24"}`: {"ipv4": "host_bits"}, `{"ipv4":"2001:db8::/64"}`: {"ipv4": "prefix4"}, `{"ipv6":"10.0.0.0/8"}`: {"ipv6": "prefix6"}, `{"ipv4":"10.0.0.0/8"}`: {"ipv4": "prefix_length4"}, `{"ipv4":"192.0.2.0"}`: {"ipv4": "prefix_length4"},
		`{"ipv4":"","pool":{"ipv6":"mirror"}}`: {"pool.ipv6": "needs_both"}, `{"pool":{"ipv6":"count"}}`: {"pool.ipv6Count": "range"}, `{"pool":{"reserveFirst":2}}`: {"pool.reservedFor": "required"}, `{"name":" "}`: {"name": "required"},
	} {
		body := obj{"infrastructureId": 1, "name": "X", "tag": 99, "configName": "x", "ipv4": "198.51.100.0/24", "ipv6": "2001:db8:7::/64"}
		portsDecode(t, []byte(change), &body)
		got := h.refused("POST", "/vlans", body, want)
		if strings.Contains(change, "192.0.2.1/24") && (len(got.Error.Details) != 1 || got.Error.Details[0].Label != "192.0.2.0/24") {
			t.Errorf("the right prefix is not named: %+v", got.Error.Details)
		}
	}
	h.must(201, "op", "POST", "/vlans", obj{"infrastructureId": 2, "name": "Same name elsewhere", "tag": 10, "configName": "new"}, nil)

	// Editing: moving to another infrastructure only while nothing uses it.
	edit := obj{"infrastructureId": 2, "name": "New", "tag": 12, "configName": "moved", "ipv4": "192.0.2.0/25"}
	h.must(200, "op", "PUT", fmt.Sprintf("/vlans/%d", id), edit, &plan)
	if plan.VLAN.InfrastructureID != 2 || plan.VLAN.IPv6 != "" {
		t.Errorf("edited: %+v", plan.VLAN)
	}
	edit["configName"] = "other"
	h.refused("PUT", "/vlans/1", edit, map[string]string{"infrastructureId": "locked"})
	h.must(404, "op", "PUT", "/vlans/99", edit, nil)
	h.must(422, "op", "POST", "/ports/plan", obj{}, nil)

	// A smaller subnet is possible but says what falls outside.
	in2 := portsForm(2, 101)
	in2["vlans"] = []obj{portsService("192.0.2.100", "")}
	h.must(201, "op", "POST", "/ports", in2, nil)
	h.must(200, "op", "PUT", "/vlans/1", obj{"infrastructureId": 1, "name": "Peering LAN", "tag": 10, "configName": "peering", "exportIxf": true, "ipv4": "192.0.2.0/26", "ipv6": "2001:db8:1::/64"}, &plan)
	if !slices.ContainsFunc(plan.Warnings, func(w PortWarning) bool { return w.Code == "addresses_outside" && w.Params["count"] != "0" }) {
		t.Errorf("warnings: %+v", plan.Warnings)
	}

	// Deleting: refused by ports and routers, counted, then complete.
	got := h.refused("DELETE", "/vlans/1", nil, map[string]string{"": "in_use"})
	if len(got.Error.Details) != 6 || got.Error.Details[0] != (Blocker{"port", 1, "Example"}) || got.Error.Details[1].Kind != "router" {
		t.Errorf("blockers: %+v", got.Error.Details)
	}
	h.refused("GET", "/vlans/1/removal", nil, map[string]string{"": "in_use"})
	var gone map[string]int
	h.must(200, "op", "GET", fmt.Sprintf("/vlans/%d/removal", id), nil, &gone)
	if gone["addresses"] != 72 || gone["reserved"] != 6 {
		t.Errorf("removal: %v", gone)
	}
	h.must(204, "op", "DELETE", fmt.Sprintf("/vlans/%d", id), nil, nil)
	if n := h.text(`SELECT count(*) FROM ip_addresses WHERE vlan_id = ?`, id); n != "0" {
		t.Errorf("%s addresses left", n)
	}
	var list Page[VLAN]
	h.must(200, "op", "GET", "/vlans?infrastructure=1&sort=-tag", nil, &list)
	if list.Total != 2 || list.Items[0].Tag != 11 {
		t.Errorf("list: %+v", list)
	}
	h.must(200, "op", "GET", "/vlans?q=2001:db8:1", nil, &list)
	if list.Total != 1 {
		t.Errorf("search by subnet: %+v", list)
	}
}

func TestPortsAddresses(t *testing.T) {
	h := portsLab(t)
	in := portsForm(2, 101)
	in["vlans"] = []obj{portsService("192.0.2.10", "2001:db8:1::10")}
	h.must(201, "op", "POST", "/ports", in, nil)

	var got []Occupancy
	h.must(200, "op", "GET", "/vlans/1/occupancy", nil, &got)
	o := got[0]
	if o.Total != 126 || o.Assigned != 1 || o.Reserved != 2 || o.Routers != 4 || o.Free != 119 || portsOr(o.Missing, -1) != 0 || o.Usable != "126" {
		t.Errorf("IPv4: %+v", o)
	}
	var runs []string
	for _, r := range o.Ranges {
		runs = append(runs, fmt.Sprintf("%s-%s:%s:%d", strings.TrimPrefix(r.From, "192.0.2."), strings.TrimPrefix(r.To, "192.0.2."), r.State, r.Count))
	}
	if s := strings.Join(runs, " "); s != "1-2:reserved:2 3-5:free:3 6-6:router:1 7-7:free:1 8-8:router:1 9-9:free:1 10-10:assigned:1 11-124:free:114 125-126:router:2" {
		t.Errorf("ranges: %s", s)
	}
	if got[1].Family != 6 || got[1].Missing != nil || got[1].Assigned != 1 {
		t.Errorf("IPv6: %+v", got[1])
	}
	var list Page[AddressRow]
	for q, want := range map[string]string{"state=assigned": "192.0.2.10/Example", "q=192.0.2.8": "192.0.2.8/RS1 v4", "q=example&family=6": "2001:db8:1::10/Example", "state=reserved": "192.0.2.1/Exchange 192.0.2.2/Exchange", "family=6&q=2001:0DB8:1::0010": "2001:db8:1::10/Example"} {
		h.must(200, "op", "GET", "/vlans/1/addresses?"+q, nil, &list)
		var s []string
		for _, a := range list.Items {
			s = append(s, a.Address+"/"+a.Label)
		}
		if strings.Join(s, " ") != want {
			t.Errorf("%s: %v", q, s)
		}
	}

	// Adding a block: the first and last address of the subnet only on request.
	var plan AddressPlan
	add := func(code int, body obj) AddressPlan {
		t.Helper()
		plan = AddressPlan{}
		h.must(code, "op", "POST", "/vlans/3/addresses/add", body, &plan)
		return plan
	}
	before := h.snapshot()
	if p := add(200, obj{"network": "198.51.100.0/29", "preview": true}); p.Changed != 8 || !p.Preview || len(p.Sample) != 6 || h.snapshot() != before {
		t.Errorf("preview: %+v", p)
	}
	if p := add(200, obj{"network": "198.51.100.0/29"}); p.Changed != 8 {
		t.Errorf("added: %+v", p)
	}
	path := "/vlans/3/addresses/add"
	if got := h.refused("POST", path, obj{"network": "198.51.100.1/29"}, map[string]string{"network": "host_bits"}); got.Error.Details[0].Label != "198.51.100.0/29" {
		t.Errorf("correct prefix: %+v", got.Error.Details)
	}
	if got := h.refused("POST", path, obj{"network": "198.51.100.0/28"}, map[string]string{"network": "already_there"}); len(got.Error.Details) != 8 {
		t.Errorf("existing: %+v", got.Error.Details)
	}
	if p := add(200, obj{"network": "198.51.100.0/29", "skipExisting": true}); p.Changed != 0 || p.Skipped != 8 {
		t.Errorf("again: %+v", p)
	}
	for network, code := range map[string]string{"": "required", "x": "prefix", "10.0.0.0/8": "too_many", "2001:db8::/64": "too_many"} {
		h.refused("POST", path, obj{"network": network}, map[string]string{"network": code})
	}
	h.refused("POST", "/vlans/1/addresses/add", obj{"network": "198.51.100.0/29"}, map[string]string{"network": "outside"})
	// Groups that read as decimal numbers.
	for _, c := range []struct {
		network  string
		overflow bool
		count    int
		last     string
	}{{"2001:db8:a::/120", true, 256, "2001:db8:a::255"}, {"2001:db8:b::/120", false, 100, "2001:db8:b::99"}, {"2001:db8:c::/125", false, 8, "2001:db8:c::7"}} {
		if p := add(200, obj{"network": c.network, "mode": "decimal", "overflow": c.overflow}); p.Changed != c.count || p.Sample[5] != c.last {
			t.Errorf("%s: %+v", c.network, p)
		}
	}
	h.must(200, "op", "POST", "/vlans/2/addresses/add", obj{"network": "192.0.2.0/25"}, &plan)
	if plan.Changed != 126 {
		t.Errorf("without edges: %+v", plan)
	}
	h.must(200, "op", "POST", "/vlans/2/addresses/add", obj{"network": "192.0.2.0/25", "edges": true, "skipExisting": true}, &plan)
	if plan.Changed != 2 || plan.Skipped != 126 {
		t.Errorf("with edges: %+v", plan)
	}

	// Reserving leaves alone what is in use. Releasing uses an empty name.
	reserve := func(from, to, name string) (p AddressPlan) {
		t.Helper()
		h.must(200, "op", "POST", "/vlans/1/addresses/reserve", obj{"from": from, "to": to, "reservedFor": name}, &p)
		return p
	}
	if p := reserve("192.0.2.9", "192.0.2.12", "Lab"); p.Changed != 3 || p.Skipped != 1 || p.Held[0] != "192.0.2.10" {
		t.Errorf("reserve: %+v", p)
	}
	h.refused("POST", "/vlans/1/addresses/reserve", obj{"from": "192.0.2.10", "reservedFor": "Lab"}, map[string]string{"": "in_use"})
	h.refused("POST", "/vlans/1/addresses/reserve", obj{"from": "192.0.2.12", "to": "192.0.2.9"}, map[string]string{"to": "range_end"})
	h.refused("POST", "/vlans/1/addresses/reserve", obj{"from": "203.0.113.1"}, map[string]string{"from": "not_in_pool"})
	h.refused("POST", "/vlans/1/addresses/reserve", obj{"from": "abc"}, map[string]string{"from": "ip"})

	// The suggestion skips what is held in either family.
	suggest := func() (s PortSuggestion) {
		h.must(200, "op", "GET", "/ports/suggest?vlan=1&member=3", nil, &s)
		return s
	}
	if s := suggest(); s.IPv4 != "192.0.2.3" || s.IPv6 != "2001:db8:1::3" || !s.Matching || s.Hostname != "other" {
		t.Errorf("suggestion: %+v", s)
	}
	h.DB.Exec(`UPDATE ip_addresses SET reserved_for = 'x' WHERE address = '2001:db8:1::3'`)
	reserve("192.0.2.4", "", "x")
	if s := suggest(); s.IPv4 != "192.0.2.5" || s.IPv6 != "2001:db8:1::5" {
		t.Errorf("suggestion: %+v", s)
	}
	if p := reserve("192.0.2.1", "192.0.2.12", ""); p.Changed != 6 {
		t.Errorf("release: %+v", p)
	}
	h.must(404, "op", "GET", "/ports/suggest?vlan=99", nil, nil)

	// Removing keeps what is held and never touches other blocks.
	h.must(200, "op", "POST", "/vlans/1/addresses/remove", obj{"network": "192.0.2.0/28", "preview": true}, &plan)
	if plan.Changed != 12 || plan.Skipped != 3 {
		t.Errorf("remove preview: %+v", plan)
	}
	h.must(200, "op", "POST", "/vlans/1/addresses/remove", obj{"network": "192.0.2.0/28"}, &plan)
	if left := h.text(`SELECT group_concat(address, ' ' ORDER BY sort_key) FROM ip_addresses WHERE vlan_id = 1 AND family = 4 AND address LIKE '192.0.2._' OR vlan_id = 1 AND address LIKE '192.0.2.1_'`); left != "192.0.2.6 192.0.2.8 192.0.2.10 192.0.2.16 192.0.2.17 192.0.2.18 192.0.2.19" {
		t.Errorf("left: %s", left)
	}
	h.must(200, "op", "POST", "/vlans/1/addresses/remove", obj{"network": "2001:db8:1::/64"}, &plan) // any size, it only looks at stored rows
	if plan.Changed != 121 || plan.Skipped != 5 {
		t.Errorf("IPv6 removal: %+v", plan)
	}
	// Without an IPv6 pool the suggestion counts through the subnet.
	if s := suggest(); s.IPv6 == "" {
		t.Errorf("no IPv6 suggestion: %+v", s)
	}
}

func TestPortsCoreLinks(t *testing.T) {
	h := portsLab(t)
	link := func(a, b int, subnet string) obj {
		return obj{"portA": a, "portB": b, "enabled": true, "bfd": true, "subnet": subnet}
	}
	base := func(kind string, links ...obj) obj {
		return obj{"kind": kind, "description": "sw1 to sw2", "enabled": true, "speedMbps": 100000, "cost": 10, "links": links}
	}
	h.refused("POST", "/core-bundles", obj{"kind": "ring"}, map[string]string{"kind": "choice", "description": "required", "speedMbps": "required", "links": "required"})
	h.refused("POST", "/core-bundles", base("ecmp", link(101, 201, "10.0.0.1/30"), link(101, 102, "10.0.0.0/24"), link(301, 202, "10.0.0.0/31"), link(103, 203, "10.0.0.0/30")), map[string]string{
		"links.0.subnet": "host_bits", "links.1.subnet": "point_to_point", "links.1.portA": "twice", "links.1.portB": "other_switch", "links.2.portA": "other_switch", "links.3.subnet": "twice"})
	h.refused("POST", "/core-bundles", base("l2-lag", link(101, 102, "")), map[string]string{"links.0.portB": "same_switch"})
	h.refused("POST", "/core-bundles", base("l3-lag", link(101, 201, "")), map[string]string{"subnet": "required"})
	bad := base("ecmp", link(101, 201, "10.0.0.0/31"))
	bad["memberId"] = 2
	h.refused("POST", "/core-bundles", bad, map[string]string{"memberId": "internal_member"})
	if n := h.text(`SELECT count(*) FROM ports`); n != "0" {
		t.Fatalf("refused core links left %s ports", n)
	}

	var b CoreBundle
	h.must(201, "op", "POST", "/core-bundles", base("ecmp", link(101, 201, "10.0.0.0/31"), link(102, 202, "10.0.0.4/30")), &b)
	if b.Active != 2 || b.Up != 2 || b.Links[0].AddressA != "10.0.0.0" || b.Links[0].AddressB != "10.0.0.1" || b.Links[1].AddressA != "10.0.0.5" || b.Links[1].AddressB != "10.0.0.6" || b.A.LAGName != "" || portsOr(b.A.MTU, 0) != 9000 || b.GraphTitle != "sw1 to sw2" {
		t.Errorf("equal-cost links: %+v", b)
	}
	if s := h.text(`SELECT (SELECT count(*) FROM port_links WHERE state = 'connected') || (SELECT count(*) FROM switch_ports WHERE role = 'core') || (SELECT sum(lag) FROM ports)`); s != "440" {
		t.Errorf("links, core ports, LAGs: %s", s)
	}
	lag := base("l3-lag", link(103, 203, "ignored"))
	lag["subnet"], lag["bfd"], lag["stp"] = "10.0.0.8/31", true, true
	var l3 CoreBundle
	h.must(201, "op", "POST", "/core-bundles", lag, &l3)
	if l3.A.LAGName != "Port-channel" || portsOr(l3.A.LAGNumber, 0) != 1 || !l3.BFD || l3.STP || l3.Links[0].Subnet != "" || l3.Links[0].BFD {
		t.Errorf("layer 3 LAG: %+v", l3)
	}
	got := h.refused("POST", "/core-bundles", base("ecmp", link(104, 204, "10.0.0.4/31")), map[string]string{"links.0.subnet": "taken"})
	if len(got.Error.Details) != 1 || got.Error.Details[0].Label != "sw1 to sw2" {
		t.Errorf("who has the subnet: %+v", got.Error.Details)
	}
	// A vendor without a usual LAG name asks for one.
	h.DB.Exec(`UPDATE switches SET vendor_id = 2 WHERE id = 2`)
	h.refused("POST", "/core-bundles", base("l2-lag", link(104, 204, "")), map[string]string{"lagNameB": "required"})
	h.DB.Exec(`UPDATE switches SET vendor_id = 1 WHERE id = 2`)

	// The ports behind it are changed only here.
	for method, path := range map[string]string{"POST": "/ports/1/links", "DELETE": "/ports/1", "PUT": "/ports/1/links/1"} {
		h.refused(method, path, obj{"switchPortId": 105, "speedMbps": 1}, map[string]string{"": "core_port"})
	}
	var list Page[PortRow]
	h.must(200, "op", "GET", "/ports", nil, &list)
	if list.Total != 0 {
		t.Error("core ports appear among member ports")
	}
	h.must(200, "op", "GET", "/ports?view=core", nil, &list)
	if list.Total != 4 {
		t.Errorf("core view: %d", list.Total)
	}

	path := fmt.Sprintf("/core-bundles/%d", b.ID)
	h.refused("POST", path+"/links", obj{"portA": 201, "portB": 105, "subnet": "10.0.1.0/31"}, map[string]string{"portA": "taken", "portB": "other_switch"})
	h.must(200, "op", "POST", path+"/links", obj{"portA": 105, "portB": 205, "enabled": true, "subnet": "10.0.1.0/31"}, &b)
	if len(b.Links) != 3 || h.text(`SELECT group_concat(speed_mbps) FROM port_links WHERE switch_port_id IN (105,205)`) != "100000,100000" {
		t.Errorf("third link: %+v", b.Links)
	}
	edit := base("ecmp", obj{"id": b.Links[0].ID, "enabled": false, "subnet": "10.0.0.0/31"}, obj{"id": b.Links[1].ID, "enabled": true, "subnet": "10.0.0.4/30"}, obj{"id": b.Links[2].ID, "enabled": true, "subnet": "10.0.1.0/31"})
	edit["speedMbps"] = 40000
	h.must(200, "op", "PUT", path, edit, &b)
	if b.Active != 2 || b.SpeedMbps != 40000 || b.Links[0].Enabled {
		t.Errorf("edited: %+v", b)
	}
	edit["kind"] = "l2-lag"
	h.refused("PUT", path, edit, map[string]string{"kind": "readonly"})
	edit["kind"] = "ecmp"
	edit["links"] = edit["links"].([]obj)[:2]
	h.refused("PUT", path, edit, map[string]string{"links": "incomplete"})

	h.DB.Exec(`UPDATE switch_ports SET oper_state = 2 WHERE id = 202`)
	h.must(200, "op", "DELETE", fmt.Sprintf("%s/links/%d", path, b.Links[0].ID), nil, &b)
	if len(b.Links) != 2 || b.Active != 2 || b.Up != 1 || h.text(`SELECT group_concat(role) FROM switch_ports WHERE id IN (101,201)`) != "unset,unset" {
		t.Errorf("after removing a link: %+v", b)
	}
	var page Page[CoreBundle]
	h.must(200, "op", "GET", "/core-bundles?q=sw2", nil, &page)
	if page.Total != 2 {
		t.Errorf("list: %+v", page)
	}
	h.must(200, "op", "DELETE", fmt.Sprintf("%s/links/%d", path, b.Links[0].ID), nil, &b)
	h.refused("DELETE", fmt.Sprintf("%s/links/%d", path, b.Links[0].ID), nil, map[string]string{"": "last_link"})
	h.must(204, "op", "DELETE", path, nil, nil)
	if s := h.text(`SELECT (SELECT count(*) FROM ports) || (SELECT count(*) FROM port_links) || (SELECT count(*) FROM switch_ports WHERE role = 'core')`); s != "222" { // the other bundle
		t.Errorf("left: %s", s)
	}
	h.must(404, "op", "DELETE", path, nil, nil)
}

// v4 fetches a file as a script with a key would.
func (h *harness) v4(method, path string, body any) (int, string, string) {
	h.t.Helper()
	r := httptest.NewRequest(method, "/admin/api/v4/"+path, portsBody(h.t, body))
	r.Header.Set("X-IXP-Manager-API-Key", h.apiKey(1))
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w.Code, w.Header().Get("Content-Type"), w.Body.String()
}

func (h *harness) same(path, want string) {
	h.t.Helper()
	code, _, got := h.v4("GET", path, nil)
	compact := func(s string) string {
		b := &bytes.Buffer{}
		if err := json.Compact(b, []byte(s)); err != nil {
			h.t.Fatalf("%s: %v: %s", path, err, s)
		}
		return b.String()
	}
	if code != 200 || compact(got) != compact(want) {
		h.t.Errorf("%s: %d\n got %s\nwant %s", path, code, compact(got), compact(want))
	}
}

func TestPortsProvisioner(t *testing.T) {
	h := portsLab(t)
	turnUp := func(member int64, state string, links []int64, vlans ...obj) {
		t.Helper()
		in := portsForm(member, links...)
		in["state"], in["vlans"] = state, vlans
		h.must(201, "op", "POST", "/ports", in, nil)
	}
	turnUp(2, "connected", []int64{107}, portsService("192.0.2.10", "2001:db8:1::10", "001122aabbcc"))
	turnUp(3, "connected", []int64{101, 102}, portsService("192.0.2.11", ""))
	turnUp(3, "awaitingxconnect", []int64{103}, portsService("192.0.2.12", "")) // not on the switch yet
	turnUp(3, "connected", []int64{104})                                        // no VLAN
	h.must(200, "op", "POST", "/ports/2/state", obj{"state": "disabled", "links": []int{3}, "reason": "x"}, nil)
	h.DB.Exec(`UPDATE switch_ports SET role = 'reseller' WHERE id = 105; INSERT INTO ports (id,member_id) VALUES (50,4); INSERT INTO port_links (port_id,switch_port_id,state) VALUES (50,105,'connected'); INSERT INTO port_vlans (port_id,vlan_id) VALUES (50,1)`)

	member := `"vlans":[{"number":10,"vlaninterfaceid":2,"macaddresses":[],"ipaddresses":{"ipv4":"192.0.2.11"}}]`
	other := `"type":"edge","description":"Other","dot1q":false,"virtualinterfaceid":2,"lagframing":true,"lagindex":1,` + member
	edge := `{"layer2interfaces":[
		{` + other + `,"shutdown":false,"status":"connected","name":"Port-channel1","lagmaster":true,"fastlacp":false,"lagmembers":["Et1","Et2"]},
		{` + other + `,"shutdown":false,"status":"connected","name":"Et1","speed":10000,"rate_limit":null,"autoneg":true,"lagmaster":false,"fastlacp":false},
		{` + other + `,"shutdown":true,"status":"disabled","name":"Et2","speed":10000,"rate_limit":null,"autoneg":true,"lagmaster":false,"fastlacp":false},
		{"type":"edge","description":"Example","dot1q":false,"virtualinterfaceid":1,"lagframing":false,"vlans":[{"number":10,"vlaninterfaceid":1,"macaddresses":["00:11:22:aa:bb:cc"],"ipaddresses":{"ipv4":"192.0.2.10","ipv6":"2001:db8:1::10"}}],"shutdown":false,"status":"connected","name":"Et7","speed":10000,"rate_limit":null,"autoneg":true}]}`
	h.same("provisioner/layer2interfaces/switch/1.json", edge)
	h.same("provisioner/layer2interfaces/switch-name/sw1.json", edge)
	h.same("provisioner/layer2interfaces/switch/3.json", `{"layer2interfaces":[]}`)
	code, kind, text := h.v4("GET", "provisioner/layer2interfaces/switch-name/sw1.yaml", nil)
	if code != 200 || !strings.HasPrefix(kind, "text/plain") || !strings.HasPrefix(text, "---\n") || !strings.HasSuffix(text, "...\n") || !strings.Contains(text, "rate_limit: ~") {
		t.Errorf("YAML: %d %s\n%s", code, kind, text)
	}
	if _, kind, text := h.v4("GET", "provisioner/switch/list.json", nil); kind != "application/json" || !strings.HasPrefix(text, "{\n    \"switches\": [\n") || !strings.HasSuffix(text, "}\n") {
		t.Errorf("JSON: %s %q", kind, text)
	}
	for _, path := range []string{"provisioner/layer2interfaces/switch/1.xml", "provisioner/layer2interfaces/switch/1", "provisioner/layer2interfaces/switch-name/none.json", "provisioner/switch/other.json", "switch/99/ports", "vlan/99/ip-addresses"} {
		if code, _, _ := h.v4("GET", path, nil); code != 404 {
			t.Errorf("%s: %d", path, code)
		}
	}

	h.same("provisioner/vlans/switch-name/sw1.json", `{"vlans":[{"name":"Peering LAN","tag":10,"private":false,"config_name":"peering"},{"name":"Test LAN","tag":11,"private":false,"config_name":"test"}]}`)
	h.same("provisioner/switch/list.json", `{"switches":[{"name":"sw1","id":1,"infrastructure":"Main","active":true},{"name":"sw2","id":2,"infrastructure":"Main","active":true},{"name":"sw3","id":3,"infrastructure":"Second","active":true}]}`)
	h.DB.Exec(`UPDATE switches SET snmp_community_enc = ?, mgmt_mac = '001122AABB01', last_polled_at = '2026-01-02T03:04:05Z', active = 0 WHERE id = 3`, h.Box.Seal("switch:3:snmp", "sesame"))
	h.same("provisioner/switch/switch-id/3.json", `{"switch":{"name":"sw3","hostname":"sw3.example.net","active":false,"id":3,"macaddress":"00:11:22:aa:bb:01","lastpolled":"2026-01-02T03:04:05+00:00","snmpcommunity":"sesame"}}`)

	h.same("provisioner/corebundle/list.json", `{"corebundles":[]}`)
	h.same("provisioner/layer3interfaces/switch-id/3.json", `{"layer3interfaces":[]}`)
	h.same("provisioner/routing/switch-id/3.json", `{"bgp":{"floodlist":[],"adjacentasns":[],"routerid":null,"local_as":null,"out":{"pg-ebgp-ipv4-ixp":{"neighbors":null}}}}`)
	core := func(in obj) {
		t.Helper()
		in["description"], in["speedMbps"], in["enabled"] = "core "+in["kind"].(string), 100000, true
		h.must(201, "op", "POST", "/core-bundles", in, nil)
	}
	core(obj{"kind": "ecmp", "cost": 10, "links": []obj{{"portA": 201, "portB": 106, "enabled": true, "bfd": true, "subnet": "10.0.0.0/31"}}})
	core(obj{"kind": "l3-lag", "bfd": true, "subnet": "10.0.0.4/30", "links": []obj{{"portA": 108, "portB": 208, "enabled": true}, {"portA": 109, "portB": 209, "enabled": false}}})
	core(obj{"kind": "l2-lag", "stp": true, "links": []obj{{"portA": 210, "portB": 110, "enabled": true}, {"portA": 211, "portB": 111, "enabled": false}}})

	h.same("provisioner/layer3interfaces/switch-name/sw1.json", `{"layer3interfaces":[
		{"ipv4":"10.0.0.5/30","description":"core l3-lag","bfd":true,"speed":100000,"name":"Port-channel2","autoneg":true,"shutdown":false,"lagmembers":["Ethernet8","Ethernet9"]},
		{"ipv4":"10.0.0.1/31","description":"core ecmp","bfd":true,"speed":100000,"name":"Ethernet6","autoneg":true,"shutdown":false},
		{"description":"Loopback interface","loopback":true,"ipv4":"10.255.0.1/32","name":"Loopback0","shutdown":false}]}`)
	h.same("provisioner/routing/switch-name/sw1.json", `{"bgp":{"floodlist":["10.255.0.2"],"adjacentasns":{"65002":{"description":"sw2","asn":65002,"cost":10,"preference":null}},"routerid":"10.255.0.1","local_as":65001,"out":{"pg-ebgp-ipv4-ixp":{"neighbors":{
		"10.0.0.6":{"description":"sw2","remote_as":65002,"cost":null,"preference":null,"enabled":true},"10.0.0.0":{"description":"sw2","remote_as":65002,"cost":10,"preference":null,"enabled":true}}}}}}`)
	h.same("provisioner/corebundle/list.json", `{"corebundles":[
		{"id":1,"description":"core ecmp","graphtitle":"core ecmp","cost":10,"preference":null,"enabled":true,"type":1,"switchsidea":"sw2","switchsideb":"sw1","bandwidth":100000000000,"prettybandwidth":"100G","infrastructure":1,"corelinks":[1]},
		{"id":2,"description":"core l3-lag","graphtitle":"core l3-lag","cost":null,"preference":null,"enabled":true,"type":3,"switchsidea":"sw1","switchsideb":"sw2","bandwidth":200000000000,"prettybandwidth":"200G","infrastructure":1,"corelinks":[2,3]},
		{"id":3,"description":"core l2-lag","graphtitle":"core l2-lag","cost":null,"preference":null,"enabled":true,"type":2,"switchsidea":"sw2","switchsideb":"sw1","bandwidth":200000000000,"prettybandwidth":"200G","infrastructure":1,"corelinks":[4,5]}]}`)
	side := `"type":"core","description":"core l2-lag","dot1q":false,"stp":true,"cost":null,"preference":null,"virtualinterfaceid":%d,"corebundleid":3,"lagframing":true,"lagindex":%d,"vlans":[{"number":10,"macaddresses":[]},{"number":11,"macaddresses":[]}]`
	var port int64
	h.DB.QueryRow(`SELECT port_id FROM port_links WHERE switch_port_id = 210`).Scan(&port)
	mine := fmt.Sprintf(side, port, 2)
	h.same("provisioner/layer2interfaces/switch/2.json", `{"layer2interfaces":[
		{`+mine+`,"shutdown":false,"name":"Port-channel2","lagmaster":true,"fastlacp":false,"lagmembers":["Et10","Et11"]},
		{`+mine+`,"shutdown":false,"name":"Et10","lagmaster":false,"fastlacp":false,"autoneg":true,"speed":100000},
		{`+mine+`,"shutdown":true,"name":"Et11","lagmaster":false,"fastlacp":false,"autoneg":true,"speed":100000}]}`)
	h.same("switch/1/core-bundles-status", `{"status":true,"switchname":"sw1","msgs":["sw2 - sw1 OK - 1/1 links up","sw1 - sw2 OK - 1/1 links up","sw2 - sw1 OK - 1/1 links up"]}`)
	h.DB.Exec(`UPDATE switch_ports SET oper_state = 2 WHERE id = 208; UPDATE core_bundles SET enabled = 0 WHERE id = 3`)
	h.same("switch/2/core-bundles-status", `{"status":false,"switchname":"sw2","msgs":["sw2 - sw1 OK - 1/1 links up","ISSUE: sw1 - sw2 has 0/1 links up","Ignoring sw2 - sw1 as core bundle disabled"]}`)
	h.same("switch/3/core-bundles-status", `{"status":true,"switchname":"sw3","msgs":["No core bundles configured for this switch"]}`)
}

func TestPortsHelpersV4(t *testing.T) {
	h := portsLab(t)
	for i, member := range []int64{2, 3} {
		in := portsForm(member, int64(101+i))
		in["vlans"] = []obj{portsService(fmt.Sprintf("192.0.2.%d", 10+i), "2001:db8:1::"+fmt.Sprint(10+i), fmt.Sprintf("00:11:22:33:44:0%d", i))}
		h.must(201, "op", "POST", "/ports", in, nil)
	}
	h.DB.Exec(`DELETE FROM switch_ports WHERE id > 104 AND id < 200;
		INSERT INTO patch_panels (id,rack_id,name,colo_reference,cable,connector) VALUES (1,1,'P1','x','smf','lc'),(2,2,'P2','x','smf','lc'); INSERT INTO patch_ports (panel_id,number,switch_port_id) VALUES (1,1,103),(1,2,NULL)`)

	entry := func(id, n, role int, name string) string {
		return fmt.Sprintf(`"%d":{"name":"Ethernet%d","porttype":%d,"id":%d,"type":"%s","spname-sptype":"Ethernet%d (%s)"}`, id, n, role, id, name, n, name)
	}
	h.same("switch/1/ports?piNull=1&spIdsExcluded[]=104", `{"ports":{`+entry(103, 3, 0, "Unset / Unknown")+`}}`)
	h.same("switch/1/ports?types[]=1", `{"ports":{`+entry(101, 1, 1, "Peering")+`,`+entry(102, 2, 1, "Peering")+`}}`)
	h.same("switch/1/ports?types[]=3", `{"ports":[]}`)
	h.same("switch-port/101/customer", `{"customer":{"nb":1,"id":2,"name":"Example Net"}}`)
	h.same("switch-port/104/customer", `{"customer":{"nb":0,"id":null,"name":null}}`)
	h.same("switch-port/101/physical-interface", `{"pi":{"id":1,"status":4,"statusText":"Awaiting X-Connect"}}`)
	h.same("switch-port/104/physical-interface", `[]`)

	post := func(path string, body any, want string) {
		t.Helper()
		code, _, got := h.v4("POST", path, body)
		if code != 200 || strings.TrimSpace(got) != want {
			t.Errorf("%s: %d %s", path, code, got)
		}
	}
	post("switch/1/switch-port-for-ppp", obj{"custId": 3}, `{"listPorts":[{"name":"Ethernet2","type":1,"id":102}]}`)
	post("switch/1/switch-port-for-ppp", obj{"spId": 103}, `{"listPorts":[{"name":"Ethernet1","type":1,"id":101},{"name":"Ethernet2","type":1,"id":102},{"name":"Ethernet3","type":0,"id":103},{"name":"Ethernet4","type":0,"id":104}]}`)
	post("switch/1/switch-port-prewired", nil, `{"listPorts":[{"name":"Ethernet4","type":0,"id":104}]}`) // although one patch port has no switch port
	post("customer/2/switches", obj{"patch_panel_id": 1}, `{"hasSwitches":true,"switches":{"1":{"id":1,"name":"sw1"}}}`)
	post("customer/2/switches", obj{"patch_panel_id": 2}, `{"hasSwitches":false,"switches":[]}`)
	post("vlan/ip-address/used-across-vlans", obj{"ip": "192.0.2.10"}, `[{"cid":2,"cname":"Example Net","cautsys":64500,"cabbreviatedname":"Example","viid":1,"vliid":1,"vid":1,"vname":"Peering LAN","vnumber":10}]`)
	if code, _, _ := h.v4("POST", "vlan/ip-address/used-across-vlans", obj{"ip": "x"}); code != 422 {
		t.Errorf("bad address: %d", code)
	}
	h.same("vlan/3/ip-addresses", `{"ipv4":[],"ipv6":[]}`)
	if _, _, body := h.v4("GET", "vlan/1/ip-addresses", nil); !strings.Contains(body, `"address":"192.0.2.9","vid":1,"vliid":null}`) || !strings.Contains(body, `"address":"192.0.2.10","vid":1,"vliid":1}`) {
		t.Errorf("addresses: %.400s", body)
	}
}

// Imported bundles can have a pair of ports for every link. Nothing of them
// may stay behind, and all of them change hands together.
func TestPortsCoreOwnPorts(t *testing.T) {
	setup := func(t *testing.T) *harness {
		h := portsLab(t)
		if _, err := h.DB.Exec(`INSERT INTO members (id,name,short_name,display_name,kind) VALUES (9,'Second internal','int2','Internal 2','internal');
			UPDATE switch_ports SET role = 'core' WHERE id IN (101,201,102,202);
			INSERT INTO ports (id,member_id) VALUES (1,1),(2,1),(3,1),(4,1); INSERT INTO port_links (id,port_id,switch_port_id,state,speed_mbps) VALUES (1,1,101,'connected',10000),(2,2,201,'connected',10000),(3,3,102,'connected',10000),(4,4,202,'connected',10000);
			INSERT INTO core_bundles (id,kind,description,graph_title) VALUES (1,'ecmp','a - b','a - b'); INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id,subnet) VALUES (1,1,1,2,'10.0.0.0/31'),(2,1,3,4,'10.0.0.2/31')`); err != nil {
			t.Fatal(err)
		}
		return h
	}
	t.Run("delete", func(t *testing.T) {
		h := setup(t)
		h.must(204, "op", "DELETE", "/core-bundles/1", nil, nil)
		if left := h.text(`SELECT (SELECT count(*) FROM ports) || (SELECT count(*) FROM port_links) || (SELECT count(*) FROM switch_ports WHERE role = 'core')`); left != "000" {
			t.Errorf("ports, links and roles left behind: %s", left)
		}
	})
	t.Run("another owner", func(t *testing.T) {
		h := setup(t)
		h.must(200, "op", "PUT", "/core-bundles/1", obj{"description": "a - b", "memberId": 9, "speedMbps": 10000, "links": []obj{{"id": 1, "subnet": "10.0.0.0/31"}, {"id": 2, "subnet": "10.0.0.2/31"}}}, nil)
		if owners := h.text(`SELECT group_concat(member_id, '') FROM ports`); owners != "9999" {
			t.Errorf("owners of the four ports: %s", owners)
		}
	})
	t.Run("drop one link", func(t *testing.T) {
		h := setup(t)
		h.must(200, "op", "DELETE", "/core-bundles/1/links/2", nil, nil)
		if left := h.text(`SELECT group_concat(id, '') FROM ports`); left != "12" {
			t.Errorf("ports after dropping a link: %s", left)
		}
	})
}

package api

import (
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"testing"
)

// What a form left empty is called required, never out of range, because no
// word on the screen speaks of a range.
func TestPortsEmptySpeed(t *testing.T) {
	h := portsLab(t)
	for speed, code := range map[int]string{0: "required", -1: "range", 20_000_000: "range"} {
		in := portsForm(2, 101)
		in["links"].([]obj)[0]["speedMbps"] = speed
		h.refused("POST", "/ports/plan", in, map[string]string{"links.0.speedMbps": code})
		h.refused("POST", "/core-bundles", obj{"kind": "ecmp", "description": "x", "speedMbps": speed, "links": []obj{{"portA": 101, "portB": 201, "subnet": "10.0.0.0/31"}}}, map[string]string{"speedMbps": code})
	}
}

// A subnet that was given and refused is not missing as well.
func TestVLANPoolNeedsBothSubnets(t *testing.T) {
	h := portsLab(t)
	for _, x := range []struct {
		v4, v6 string
		want   map[string]string
	}{
		{"203.0.113.5/24", "2001:db8:9::/64", map[string]string{"ipv4": "host_bits"}},
		{"203.0.113.0/24", "2001:db8:9::1/64", map[string]string{"ipv6": "host_bits"}},
		{"", "2001:db8:9::/64", map[string]string{"pool.ipv6": "needs_both"}},
		{"203.0.113.0/24", "", map[string]string{"pool.ipv6": "needs_both"}},
		{"", "nonsense", map[string]string{"ipv6": "prefix6", "pool.ipv6": "needs_both"}},
	} {
		h.refused("POST", "/vlans/plan", obj{"infrastructureId": 1, "name": "New", "tag": 77, "configName": "new", "ipv4": x.v4, "ipv6": x.v6, "pool": obj{"ipv4": true, "ipv6": "mirror"}}, x.want)
	}
}

// crossLab adds a panel beside sw1 with six single strands and one beside sw2.
func crossLab(t *testing.T) *harness {
	h := portsLab(t)
	for rack, name := range map[int]string{1: "PP-N", 2: "PP-S"} {
		h.must(200, "op", "POST", "/patch/panels", obj{"name": name, "coloReference": name, "rackId": rack, "cable": "smf", "connector": "lc", "coloNumbering": "simplex", "portPrefix": "F", "defaultChargeable": "half", "ports": obj{"count": 6, "paired": false}}, nil)
	}
	return h
}

// strand returns the id of a strand by its number.
func (h *harness) strand(panel string, number int) (id int64) {
	h.t.Helper()
	if err := h.DB.QueryRow(`SELECT pp.id FROM patch_ports pp JOIN patch_panels pa ON pa.id = pp.panel_id WHERE pa.name = ? AND pp.number = ?`, panel, number).Scan(&id); err != nil {
		h.t.Fatal(err)
	}
	return id
}

// The turn-up covers the cross-connect too: it is allocated in the same step,
// or nothing is stored at all.
func TestPortsTurnUpWithCrossConnect(t *testing.T) {
	h := crossLab(t)
	first, second, third := h.strand("PP-N", 1), h.strand("PP-N", 2), h.strand("PP-N", 3)
	form := func(cross ...obj) obj {
		in := portsForm(2, 101, 102)
		for i, c := range cross {
			in["links"].([]obj)[i]["crossConnect"] = c
		}
		return in
	}
	all := func() string {
		return h.snapshot() + h.text(`SELECT group_concat(state || coalesce(member_id,'') || coalesce(switch_port_id,'') || coalesce(pair_of_id,'')) FROM patch_ports`)
	}

	before := all()
	var plan, done turnUp
	in := form(obj{"patchPortId": first, "partnerId": second}, obj{"patchPortId": third})
	h.must(200, "op", "POST", "/ports/plan", in, &plan)
	if after := all(); after != before {
		t.Fatalf("a plan changed data:\n%s\n%s", before, after)
	}
	h.must(201, "op", "POST", "/ports", in, &done)
	plan.Port.CreatedAt, done.Port.CreatedAt = "", ""
	if !reflect.DeepEqual(plan, done) {
		t.Errorf("plan and result differ:\n%+v\n%+v", plan, done)
	}
	links := done.Port.Links
	if x := links[0].Cross; x == nil || x.ID != first || x.Panel != "PP-N" || x.Name != "F1/F2" || x.State != "awaiting_xconnect" {
		t.Errorf("first cross-connect: %+v", x)
	}
	if x := links[1].Cross; x == nil || x.ID != third {
		t.Errorf("second cross-connect: %+v", x)
	}
	var p PatchPort
	h.must(200, "op", "GET", fmt.Sprintf("/patch/ports/%d", first), nil, &p)
	if portsOr(p.MemberID, 0) != 2 || portsOr(p.PairID, 0) != second || portsOr(p.SwitchPortID, 0) != 101 || portsOr(p.SwitchID, 0) != 1 || portsOr(p.PortID, 0) != done.Port.ID || p.Chargeable != "half" || p.Letter == nil || len(p.Problems) > 0 {
		t.Errorf("allocated: %+v", p)
	}
	if got := h.text(`SELECT group_concat(entity || entity_id || action) FROM (SELECT * FROM audit_log WHERE entity IN ('patch_port','port') AND action IN ('allocate','create') ORDER BY entity, entity_id)`); got != fmt.Sprintf("patch_port%dallocate,patch_port%dallocate,port%dcreate", first, third, done.Port.ID) {
		t.Errorf("audit: %s", got)
	}

	// Refusals say which link they are about, and leave nothing behind.
	south := h.strand("PP-S", 1)
	fourth := h.strand("PP-N", 4)
	h.must(200, "op", "POST", fmt.Sprintf("/patch/ports/%d/actions", fourth), obj{"action": "break", "reason": "dirty"}, nil)
	// Set aside or cabled to another switch port since the form was opened: the form offers neither.
	kept, wired := h.strand("PP-N", 6), h.strand("PP-S", 2)
	h.must(200, "op", "POST", fmt.Sprintf("/patch/ports/%d/actions", kept), obj{"action": "reserve", "reason": "for Example"}, nil)
	h.must(200, "op", "POST", fmt.Sprintf("/patch/ports/%d/actions", wired), obj{"action": "prewire", "switchPortId": 201}, nil)
	before = all()
	for name, x := range map[string]struct {
		cross obj
		want  map[string]string
	}{
		"taken":          {obj{"patchPortId": third}, map[string]string{"patchPortId": "not_free"}},
		"broken":         {obj{"patchPortId": fourth}, map[string]string{"patchPortId": "not_free"}},
		"other building": {obj{"patchPortId": south}, map[string]string{"patchPortId": "other_facility"}},
		"reserved":       {obj{"patchPortId": kept}, map[string]string{"patchPortId": "not_free"}},
		"wired":          {obj{"patchPortId": wired}, map[string]string{"patchPortId": "not_free"}},
		"gone":           {obj{"patchPortId": 999}, map[string]string{"patchPortId": "gone"}},
		"empty":          {obj{}, map[string]string{"patchPortId": "required"}},
		"partner":        {obj{"patchPortId": h.strand("PP-N", 5), "partnerId": fourth}, map[string]string{"partnerId": "not_free"}},
	} {
		in := portsForm(2, 103)
		in["links"].([]obj)[0]["crossConnect"] = x.cross
		want := map[string]string{}
		for k, v := range x.want {
			want["links.0.crossConnect."+k] = v
		}
		h.refused("POST", "/ports", in, want)
		if h.refused("POST", "/ports/plan", in, want); t.Failed() {
			t.Fatalf("while trying: %s", name)
		}
	}
	// Other problems appear together with those of the cross-connect.
	bad := portsForm(2, 103)
	bad["mtu"] = 9
	bad["links"].([]obj)[0]["crossConnect"] = obj{"patchPortId": south}
	h.refused("POST", "/ports", bad, map[string]string{"mtu": "range", "links.0.crossConnect.patchPortId": "other_facility"})
	if after := all(); after != before {
		t.Errorf("a refused turn-up left something behind:\n%s\n%s", before, after)
	}

	// A panel port that is already cabled to the switch port is offered by the
	// list of switch ports, and can be allocated.
	fifth := h.strand("PP-N", 5)
	h.must(200, "op", "POST", fmt.Sprintf("/patch/ports/%d/actions", fifth), obj{"action": "prewire", "switchPortId": 104}, nil)
	var ports []portsSwitchPortOption
	h.must(200, "op", "GET", "/ports/switch-ports?switch=1", nil, &ports)
	at := func(id int64) portsSwitchPortOption {
		return ports[slices.IndexFunc(ports, func(p portsSwitchPortOption) bool { return p.ID == id })]
	}
	if p := at(104); portsOr(p.CrossID, 0) != fifth || p.CrossState != "prewired" || !p.Available {
		t.Errorf("prewired: %+v", p)
	}
	if p := at(101); portsOr(p.CrossID, 0) != first || p.Cross != "PP-N F1/F2" || p.CrossState != "awaiting_xconnect" || p.CrossFor != "Example" {
		t.Errorf("in use: %+v", p)
	}
	in = portsForm(3, 104)
	in["links"].([]obj)[0]["crossConnect"] = obj{"patchPortId": fifth}
	h.must(201, "op", "POST", "/ports", in, &done)
	if x := done.Port.Links[0].Cross; x == nil || x.ID != fifth || x.State != "awaiting_xconnect" {
		t.Errorf("from a prewired port: %+v", x)
	}
	// Changing a link has no use for it.
	link := done.Port.Links[0]
	h.must(400, "op", "PUT", fmt.Sprintf("/ports/%d/links/%d", done.Port.ID, link.ID), obj{"switchPortId": 104, "speedMbps": 10000, "crossConnect": obj{"patchPortId": first}}, nil)
}

// The page that writes a mail says at once when none can be sent.
func TestPatchDraftSaysWhetherMailWorks(t *testing.T) {
	h := newPatchHarness(t)
	h.panel("A", true)
	h.act(1, patchBody{"action": "allocate", "memberId": 2, "switchPortId": 1})
	for off, want := range map[bool]bool{false: true, true: false} {
		h.out.off = off
		var out struct {
			Draft      PatchDraft
			Configured *bool
		}
		h.want(200, "op", "GET", "/patch/ports/1/mail/connect", nil, &out)
		if out.Configured == nil || *out.Configured != want || out.Draft.Subject == "" {
			t.Errorf("mail off %v: %+v", off, out)
		}
	}
}

// The form for a panel says which way the units of the chosen rack are counted.
func TestPatchPlacesSayWhereRacksCountFrom(t *testing.T) {
	h := newPatchHarness(t)
	h.sql(`INSERT INTO racks (id,facility_id,name,u_from) VALUES (3,1,'R3','bottom')`)
	var places struct {
		Racks []struct {
			ID         int64
			CountsFrom string
		}
	}
	h.want(200, "op", "GET", "/patch/places", nil, &places)
	got := map[int64]string{}
	for _, r := range places.Racks {
		got[r.ID] = r.CountsFrom
	}
	if !maps.Equal(got, map[int64]string{1: "top", 2: "", 3: "bottom"}) {
		t.Errorf("racks: %v", got)
	}
}

// Lists name the records behind their cells, so that each can be opened.
func TestPortListsNameTheirRecords(t *testing.T) {
	h := portsLab(t)
	in := portsForm(2, 201)
	in["vlans"] = []obj{portsService("192.0.2.10", "", "00:11:22:33:44:55")}
	in["state"] = "connected"
	h.must(201, "op", "POST", "/ports", in, nil)
	other := portsForm(3, 202)
	other["vlans"] = []obj{portsService("192.0.2.11", "")}
	other["state"] = "connected"
	h.must(201, "op", "POST", "/ports", other, nil)

	var ports Page[PortRow]
	h.must(200, "op", "GET", "/ports?member=2", nil, &ports)
	if p := ports.Items[0]; p.MemberID != 2 || p.SwitchID != 2 || p.VLANs[0].ID != 1 {
		t.Errorf("port: %+v", p)
	}
	var macs Page[MACRow]
	h.must(200, "op", "GET", "/macs", nil, &macs)
	if m := macs.Items[0]; m.MemberID != 2 || m.SwitchID != 2 || m.VLANID != 1 || m.PortID != 1 {
		t.Errorf("MAC address: %+v", m)
	}
	var rows Page[networkConnection]
	h.must(200, "op", "GET", "/port-map", nil, &rows)
	for _, r := range rows.Items {
		if r.PortID != r.MemberID-1 || r.SwitchID != 2 || r.VLANID != 1 || r.MemberShort == "" {
			t.Errorf("port map: %+v", r)
		}
	}
	// Members do not learn which port of the exchange somebody else has.
	h.must(200, "view", "GET", "/port-map", nil, &rows)
	if rows.Total != 2 {
		t.Fatalf("a member sees %d rows", rows.Total)
	}
	for _, r := range rows.Items {
		if own := r.MemberID == 2; own != (r.PortID != 0) || r.MemberShort == "" {
			t.Errorf("port map of a member: %+v", r)
		}
	}
}

// Members are found by name, short name and AS number in every chooser.
func TestChoosersKnowShortNames(t *testing.T) {
	h := crossLab(t)
	var options struct {
		Members []struct {
			ID                   int64
			Label, Detail, Words string
		}
	}
	h.must(200, "op", "GET", "/network-options", nil, &options)
	if i := slices.IndexFunc(options.Members, func(m struct {
		ID                   int64
		Label, Detail, Words string
	}) bool {
		return m.ID == 5
	}); i < 0 || options.Members[i].Label != "Resold" || options.Members[i].Detail != "AS64511" || options.Members[i].Words != "resold" {
		t.Errorf("network: %+v", options.Members)
	}
	var choices struct {
		Members []struct {
			ID          int64
			Name, Short string
			ASN         int64
		}
	}
	h.must(200, "op", "GET", "/patch/ports/1/choices", nil, &choices)
	if i := slices.IndexFunc(choices.Members, func(m struct {
		ID          int64
		Name, Short string
		ASN         int64
	}) bool {
		return m.ID == 5
	}); i < 0 || choices.Members[i].Short != "resold" || choices.Members[i].ASN != 64511 {
		t.Errorf("cross-connects: %+v", choices.Members)
	}
}

// A panel port is found by the name that the interface writes: the panel, then
// the strand or both strands of a pair.
func TestPatchPortsFoundByWhatIsShown(t *testing.T) {
	h := crossLab(t)
	h.must(200, "op", "POST", fmt.Sprintf("/patch/ports/%d/pair", h.strand("PP-N", 1)), obj{"partnerId": h.strand("PP-N", 2)}, nil)
	for q, want := range map[string]string{
		"PP-N F1/F2": "F1/F2", "PP-N · F1/F2": "F1/F2", "pp-n f2": "F1/F2", "F3 PP-S": "F3", "PP-N F3": "F3", "PP-N F9": "", "PP-N F_": "",
	} {
		var page struct{ Items []struct{ Name string } }
		h.must(200, "op", "GET", "/patch/ports?q="+url.QueryEscape(q), nil, &page)
		got := ""
		for _, p := range page.Items {
			got += p.Name
		}
		if got != want {
			t.Errorf("%q finds %q, want %q", q, got, want)
		}
	}
}

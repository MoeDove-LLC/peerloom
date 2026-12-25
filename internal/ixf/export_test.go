package ixf

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/db"
)

var noon = time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)

func exchange(t *testing.T) *sql.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	run(t, d, `INSERT INTO settings (key,value) VALUES ('exchange','{"legalName":"Test IX Ltd","country":"IE","city":"Dublin","website":"https://ix.example","supportEmail":"noc@ix.example","supportPhone":"+1","supportHours":"24x7","billingEmail":"pay@ix.example","billingPhone":"+2","billingHours":"8x5"}'),
			('ixf','{"lookingGlassUrl":"https://ix.example/lg"}');
		INSERT INTO infrastructures (id,name,short_name,is_primary,peeringdb_id,ixf_id,country) VALUES (1,'LAN One','one',1,48,20,NULL),(2,'LAN Two','two',0,NULL,NULL,'GB');
		INSERT INTO facilities (id,name,short_name,tag,city,country,peeringdb_id) VALUES (1,'North & South House','nh','NH','Cork',NULL,88); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R1'); INSERT INTO vendors (id,name) VALUES (1,'Arista');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,model,os,os_version) VALUES (1,1,1,1,'swi1','s1','DCS','EOS','4.1'),(2,2,1,1,'swt1','s2',NULL,NULL,NULL);
		INSERT INTO switch_ports (id,switch_id,role,name,speed_mbps) VALUES (1,1,'peering','E1',10000),(2,1,'peering','E2',10000),(3,2,'peering','E1',1000),(4,1,'peering','E4',10000),(5,1,'core','E5',10000);
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (1,1,'Peering',10,'p',0,1),(2,1,'Private',11,'v',1,0),(3,2,'Other',10,'o',0,1),(4,1,'Unused',12,'u',0,1);
		INSERT INTO subnets VALUES (1,4,'192.0.2.0/24'),(1,6,'2001:db8:1::/64'),(2,4,'10.0.0.0/24'),(3,4,'198.51.100.0/24');
		INSERT INTO members (id,name,short_name,display_name,kind,asn,website,joined_on,peering_policy,peering_email,noc_phone,noc_url,noc_hours,as_set_v4,as_set_v6,max_prefixes_v4,is_reseller) VALUES
			(1,'Test IX','ix','IX','internal',2128,NULL,'2019-01-01','open',NULL,NULL,NULL,NULL,NULL,NULL,NULL,0),
			(2,'Example & Sons','example','Example','full',42,'https://example.net','2020-02-03','selective','peer@example.net','+353','https://example.net/peering','24x7','AS-EXAMPLE',NULL,1000,1),
			(3,'Zeta','zeta','Zeta','probono',7,NULL,NULL,'open',NULL,NULL,'not a link',NULL,'AS7',NULL,NULL,0)`)
	for i, ip := range []string{"192.0.2.1", "2001:db8:1::1", "192.0.2.2", "10.0.0.2", "198.51.100.3"} {
		a := netip.MustParseAddr(ip)
		key, family, vlan := a.As16(), 4, []int{1, 1, 1, 2, 3}[i]
		if a.Is6() {
			family = 6
		}
		if _, err := d.Exec(`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (?,?,?,?,?)`, i+1, vlan, family, ip, key[:]); err != nil {
			t.Fatal(err)
		}
	}
	// Member 1 is the route server itself, member 2 has a rate-limited LAG with
	// a private VLAN as well, member 3 sits on the second infrastructure.
	run(t, d, `UPDATE members SET reseller_id = 2 WHERE id = 3;
		INSERT INTO ports (id,member_id) VALUES (1,1),(2,2),(3,3);
		INSERT INTO port_links (port_id,switch_port_id,state,rate_limit_mbps) VALUES (1,4,'connected',NULL),(2,1,'connected',500),(2,2,'connected',NULL),(3,3,'connected',NULL);
		INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,ipv6_id,rs_client) VALUES (1,1,1,1,1,1,2,0),(2,2,1,1,3,0,NULL,1),(3,2,2,1,4,0,NULL,0),(4,3,3,1,5,0,NULL,0);
		INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (2,1,'00aabbccddee');
		INSERT INTO routers (handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,software_version,os,os_version) VALUES
			('rs',1,4,'server','rs','rs','192.0.2.1','192.0.2.1',2128,'bird2','2.15','Debian','12'),('rc',1,4,'collector','rc','rc','192.0.2.9','192.0.2.1',2128,'frr',NULL,NULL,NULL)`)
	return d
}

func run(t *testing.T, d *sql.DB, query string) {
	t.Helper()
	if _, err := d.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func build(t *testing.T, d *sql.DB, r Request) (*Export, string) {
	t.Helper()
	if r.Now.IsZero() {
		r.Now = noon
	}
	r.Generator = "test"
	out, err := Build(context.Background(), d, r)
	if err != nil {
		t.Fatal(err)
	}
	small := &strings.Builder{}
	var raw json.RawMessage
	if err := json.Unmarshal(out.JSON, &raw); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.JSON)
	}
	e := json.NewEncoder(small)
	e.SetEscapeHTML(false)
	e.Encode(raw)
	return out, strings.TrimSpace(small.String())
}

// Readers compare these documents as text, so the order of keys counts too.
func TestDocument(t *testing.T) {
	d := exchange(t)
	const (
		who = `"name":"Test IX Ltd","country":"IE","url":"https://ix.example","peeringdb_id":48,"ixf_id":20,"ixp_id":1,"support_email":"noc@ix.example","support_phone":"+1","support_contact_hours":"24x7","emergency_email":"noc@ix.example","emergency_phone":"+1","emergency_contact_hours":"24x7",` +
			`"billing_contact_hours":"8x5","billing_email":"pay@ix.example","billing_phone":"+2","peering_policy_list":["open","selective","mandatory","closed"],`
		lg = `,"looking_glass_urls":["https://ix.example/lg"]`
	)
	document := func(version, lg, hardware, services string) string {
		return `{"version":"` + version + `","generator":"test","timestamp":"2026-05-06T12:00:00Z","ixp_list":[{"shortname":"LAN One",` + who +
			`"vlan":[{"id":1,"name":"Peering","ipv4":{"prefix":"192.0.2.0","mask_length":24` + lg + `},"ipv6":{"prefix":"2001:db8:1::","mask_length":64` + lg + `}}],` +
			`"switch":[{"id":1,"name":"swi1","colo":"North & South House","city":"Cork","country":"IE","pdb_facility_id":88` + hardware + `}]}],` +
			`"member_list":[{"asnum":42,"member_since":"2020-02-03T00:00:00Z","url":"https://example.net","name":"Example & Sons","peering_policy":"selective","member_type":"peering",` +
			`"connection_list":[{"ixp_id":1,"state":"active","if_list":[{"switch_id":1,"if_speed":500,"if_phys_speed":10000},{"switch_id":1,"if_speed":10000}],` +
			`"vlan_list":[{"vlan_id":1,"ipv4":{"address":"192.0.2.2","as_macro":"AS-EXAMPLE","routeserver":true,"mac_addresses":["00:aa:bb:cc:dd:ee"],"max_prefix":1000}}]}]},` +
			`{"asnum":2128,"member_since":"2019-01-01T00:00:00Z","name":"Test IX","peering_policy":"open","member_type":"ixp",` +
			`"connection_list":[{"ixp_id":1,"state":"active","if_list":[{"switch_id":1,"if_speed":10000}],"vlan_list":[{"vlan_id":1,"ipv4":{"address":"192.0.2.1","routeserver":false,"mac_addresses":[]` + services + `},` +
			`"ipv6":{"address":"2001:db8:1::1","routeserver":false,"mac_addresses":[]}}]}]}]}`
	}
	for version, want := range map[string]string{
		"1.0": document("1.0", lg, `,"manufacturer":"Arista","model":"DCS","software":"EOS 4.1"`,
			`,"services":[{"type":"ixrouteserver","daemon":"bird","daemon_version":"2.15","os":"Debian","os_version":"12"},{"type":"ixroutecollector","daemon":"frr"}]`),
		"0.7": document("0.7", lg, `,"manufacturer":"Arista","model":"DCS"`, `,"service_type":["ixrouteserver","ixroutecollector"]`),
	} {
		if _, got := build(t, d, Request{Version: version}); got != want {
			t.Errorf("version %s:\n%s\nwant\n%s", version, got, want)
		}
	}
	// 0.6 knows neither services nor a missing IX-F number, so the second
	// infrastructure and its member appear.
	out, got := build(t, d, Request{Version: "0.6"})
	if !strings.Contains(got, `{"shortname":"LAN Two","name":"Test IX Ltd","country":"GB",`) || !strings.Contains(got, `{"asnum":7,"name":"Zeta",`) || strings.Contains(got, "service") || strings.Contains(got, "looking_glass") || strings.Contains(got, "manufacturer") || out.Members != 3 {
		t.Errorf("version 0.6:\n%s", got)
	}
	for asked, want := range map[string]string{"": "1.0", "1.0": "1.0", "9.9": "1.0", "0.7": "0.7", "latest": "1.0"} {
		if Version(asked) != want {
			t.Errorf("asked for %q, got %s", asked, Version(asked))
		}
	}
}

func TestMissingNumber(t *testing.T) {
	d := exchange(t)
	out, got := build(t, d, Request{})
	if strings.Contains(got, "LAN Two") || strings.Contains(got, "Zeta") || !slices.Contains(out.Omissions, Omission{Kind: "infrastructure", ID: 2, Name: "LAN Two", Reason: "no_ixf_id"}) || !slices.Contains(out.Omissions, Omission{Kind: "member", ID: 3, Name: "Zeta", Reason: "infrastructure_left_out"}) {
		t.Errorf("without an IX-F number: %+v", out.Omissions)
	}
	if _, got := build(t, d, Request{IXFIDs: map[int64]int64{2: 99}}); !strings.Contains(got, `"ixf_id":99,"ixp_id":2`) || !strings.Contains(got, `"asnum":7`) {
		t.Errorf("with a number in the request: %s", got)
	}
	if _, got := build(t, d, Request{AllowNoIXFID: true}); !strings.Contains(got, `"ixf_id":0,"ixp_id":2`) {
		t.Errorf("told to ignore it: %s", got)
	}
	run(t, d, `UPDATE infrastructures SET hide_from_ixf = 1 WHERE id = 1`)
	if out, got := build(t, d, Request{Version: "0.6"}); strings.Contains(got, "LAN One") || out.Members != 1 {
		t.Errorf("hidden infrastructure: %s", got)
	}
}

func TestDetailAndTags(t *testing.T) {
	d := exchange(t)
	run(t, d, `INSERT INTO tags (id,slug,label,internal) VALUES (1,'cdn','CDN',0),(2,'watch','Watched',1); INSERT INTO member_tags VALUES (2,1),(2,2); UPDATE infrastructures SET ixf_id = 21 WHERE id = 2`)
	_, got := build(t, d, Request{Contacts: true})
	for _, want := range []string{`"member_type":"peering","contact_email":["peer@example.net"],"contact_phone":["+353"],"peering_policy_url":"https://example.net/peering","contact_hours":"24x7","connection_list"`,
		`"name":"Zeta","peering_policy":"open","member_type":"peering","contact_email":[],"contact_phone":[""],"connection_list"`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
	_, got = build(t, d, Request{Tags: true})
	for _, want := range []string{`"ixp_manager":{"tags":{"cdn":"CDN"},"in_manrs":false,"is_reseller":true,"is_resold":false}`, `"ixp_manager":{"tags":[],"in_manrs":false,"is_reseller":false,"is_resold":true,"resold_via_asn":42}`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
	if _, got = build(t, d, Request{Tags: true, InternalTags: true}); !strings.Contains(got, `"tags":{"cdn":"CDN","watch":"Watched"}`) {
		t.Errorf("internal tags: %s", got)
	}
}

func TestSelection(t *testing.T) {
	d := exchange(t)
	reason := func(want string) {
		t.Helper()
		out, got := build(t, d, Request{})
		found := slices.ContainsFunc(out.Omissions, func(o Omission) bool { return o.Kind == "member" && o.ID == 2 && o.Reason == want })
		if listed := strings.Contains(got, "Example & Sons"); found != (want != "") || listed != (want == "" || want == "no_exported_vlan") {
			t.Errorf("want %q: listed %v, %+v", want, listed, out.Omissions)
		}
	}
	reason("")
	for _, asn := range []string{"64512", "65534", "4200000000", "4294967294"} {
		run(t, d, `UPDATE members SET asn = `+asn+` WHERE id = 2`)
		reason("private_asn")
	}
	for _, asn := range []string{"64496", "64511", "65536", "65551"} {
		run(t, d, `UPDATE members SET asn = `+asn+` WHERE id = 2`)
		reason("documentation_asn")
	}
	run(t, d, `UPDATE members SET asn = 65552 WHERE id = 2`)
	reason("")
	run(t, d, `UPDATE settings SET value = json_set(value,'$.hideAsns',json('[65552]')) WHERE key = 'ixf'`)
	reason("asn_setting")
	run(t, d, `UPDATE settings SET value = '{"hideTags":["CDN"]}' WHERE key = 'ixf'; INSERT INTO tags (id,slug,label) VALUES (1,'cdn','CDN'); INSERT INTO member_tags VALUES (2,1)`)
	reason("tag_setting")
	run(t, d, `DELETE FROM member_tags; UPDATE switch_ports SET role = 'core' WHERE id IN (1,2)`)
	reason("no_peering_port")
	run(t, d, `UPDATE switch_ports SET role = 'reseller' WHERE id IN (1,2)`)
	reason("")
	run(t, d, `DELETE FROM port_vlans WHERE id = 2`)
	reason("no_exported_vlan")
	if _, got := build(t, d, Request{}); !strings.Contains(got, `"member_type":"peering","connection_list":[]}`) {
		t.Errorf("only on a private VLAN: %s", got)
	}
	// People who have left, not yet joined, or are not connected are simply not there.
	for _, change := range []string{`left_on = '2026-05-05'`, `left_on = NULL, joined_on = '2026-05-07'`, `joined_on = NULL, kind = 'associate'`} {
		run(t, d, `UPDATE members SET `+change+` WHERE id = 2`)
		if _, got := build(t, d, Request{}); strings.Contains(got, "Example & Sons") {
			t.Errorf("%s: still listed", change)
		}
	}
	run(t, d, `UPDATE members SET kind = 'full', left_on = '2026-05-06' WHERE id = 2`)
	if _, got := build(t, d, Request{}); !strings.Contains(got, "Example & Sons") || strings.Contains(got, `"asnum":65552,"member_since"`) {
		t.Error("the last day counts, and an unknown join date is left out")
	}
}

func TestSuppression(t *testing.T) {
	d := exchange(t)
	run(t, d, `UPDATE settings SET value = '{"hideExchangeKeys":["billing_email","peeringdb_id"],"hideSwitchKeys":["model","software"],"hideMemberKeys":["url"],"hideSessionKeys":["mac_addresses","routeserver"]}' WHERE key = 'ixf'`)
	_, got := build(t, d, Request{})
	for _, bad := range []string{"billing_email", "peeringdb_id", `"model"`, `"software"`, "https://example.net", "mac_addresses", `"routeserver"`} {
		if strings.Contains(got, bad) {
			t.Errorf("%s was not left out: %s", bad, got)
		}
	}
	if !strings.Contains(got, `"manufacturer":"Arista"`) {
		t.Error("too much was left out")
	}
}

func TestETagAndSettings(t *testing.T) {
	d := exchange(t)
	a, _ := build(t, d, Request{})
	b, _ := build(t, d, Request{Now: noon.Add(time.Hour)})
	if a.ETag != b.ETag || string(a.JSON) == string(b.JSON) {
		t.Error("only the time differs")
	}
	run(t, d, `UPDATE members SET name = 'Renamed' WHERE id = 2`)
	if b, _ = build(t, d, Request{}); a.ETag == b.ETag {
		t.Error("a new name needs a new tag")
	}
	run(t, d, `DELETE FROM settings WHERE key = 'exchange'`)
	if out, _ := build(t, d, Request{}); !slices.Contains(out.Missing, "exchange.website") || !slices.Contains(out.Missing, "exchange.country") {
		t.Errorf("missing settings: %v", out.Missing)
	}
	if Colons("00aabbccddee") != "00:aa:bb:cc:dd:ee" {
		t.Error("colons")
	}
}

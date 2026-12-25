package main

import (
	"strings"
	"testing"
)

// Without a key nothing is asked, and a run starts only when somebody says so.
func TestAtlasCommands(t *testing.T) {
	_, run := shell(t)
	cfg, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	box, err := boxOf(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (2,'A','a','Alpha','full',64500),(3,'B','b','Beta','full',64501);
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering LAN',10,'lan');
		INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,1,4,'192.0.2.1',randomblob(16)),(2,1,4,'192.0.2.2',randomblob(16)); INSERT INTO ports (id,member_id) VALUES (1,2),(2,3);
		INSERT INTO port_vlans (port_id,vlan_id,ipv4_enabled,ipv4_id) VALUES (1,1,1,1),(2,1,1,2);
		INSERT INTO atlas_probes (member_id,probe,asn,address_v4,ipv4,read_at) VALUES (2,1,64500,'198.51.100.1',1,'2026-01-01T00:00:00Z'),(3,2,64501,'198.51.100.2',1,'2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"probes"}, {"start", "--vlan", "1", "--family", "4", "--yes"}} {
		if out, err := run(atlasCommand(), "", args...); err == nil || !strings.Contains(err.Error(), "no key for RIPE Atlas") {
			t.Errorf("%v: %s %v", args, out, err)
		}
	}
	if out, err := run(atlasCommand(), "", "runs"); err != nil || !strings.Contains(out, "Nothing has been measured") {
		t.Error(out, err)
	}
	if _, err := d.Exec(`INSERT INTO settings (key, value) VALUES ('atlas', json_object('apiKeyEnc', ?))`, box.Seal("settings:atlas:apiKey", "k")); err != nil {
		t.Fatal(err)
	}
	for want, args := range map[string][]string{
		"--family is 4 or 6": {"--vlan", "1", "--family", "5"}, "not private": {"--vlan", "9", "--family", "4"}, "two members": {"--vlan", "1", "--family", "6"}, "in the past": {"--vlan", "1", "--family", "4", "--at", "2020-01-01T00:00:00Z"},
		"AS64999 has no probe": {"--vlan", "1", "--family", "4", "--asn", "64500,64999"},
	} {
		if out, err := run(atlasCommand(), "", append([]string{"start"}, args...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %s %v", args, out, err)
		}
	}
	count := func() (n int) {
		d.QueryRow(`SELECT count(*) FROM atlas_measurements`).Scan(&n)
		return n
	}
	if out, err := run(atlasCommand(), "", "start", "--vlan", "1", "--family", "4"); err != nil || !strings.Contains(out, "2 measurements for 120 credits") || !strings.Contains(out, "Nothing was started") || count() != 0 {
		t.Error(out, err, count())
	}
	if out, err := run(atlasCommand(), "", "start", "--vlan", "1", "--family", "4", "--asn", "64500,64501", "--yes"); err != nil || !strings.Contains(out, "Run 1 is ready") || count() != 2 {
		t.Error(out, err, count())
	}
	if out, err := run(atlasCommand(), "", "runs"); err != nil || !strings.Contains(out, "Peering LAN, IPv4: waiting, 0 of 2 measurements over") {
		t.Error(out, err)
	}
	var log string
	d.QueryRow(`SELECT action || summary || coalesce(actor_id, '-') FROM audit_log WHERE entity = 'atlas_run'`).Scan(&log)
	if log != "createPeering LAN, IPv4-" {
		t.Errorf("audit: %s", log)
	}
}

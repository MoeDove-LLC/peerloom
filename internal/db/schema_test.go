package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// The database itself must refuse states that would generate wrong configs.
func TestCoreConstraints(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	seed := `
	INSERT INTO members (id,name,short_name,display_name,kind,is_reseller) VALUES (1,'A','a','A','full',0),(2,'B','b','B','full',1);
	INSERT INTO infrastructures (id,name,short_name,is_primary) VALUES (1,'One','one',1),(2,'Two','two',0);
	INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'LAN 1',10,'lan1'),(2,1,'LAN 2',20,'lan2');
	INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,1,4,'192.0.2.1',zeroblob(16)),(2,2,4,'198.51.100.1',zeroblob(16)),(3,1,6,'2001:db8::1',x'20010db8000000000000000000000001');
	INSERT INTO ports (id,member_id) VALUES (1,1),(2,1);
	INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id) VALUES (1,1,1,1,1),(2,2,1,0,NULL),(3,2,2,0,NULL);
	INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (1,1,'001122aabbcc'),(3,2,'001122aabbcc');`
	if _, err := d.Exec(seed); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"second primary infrastructure":  {`UPDATE infrastructures SET is_primary=1 WHERE id=2`, "UNIQUE"},
		"address from another VLAN":      {`UPDATE port_vlans SET ipv4_id=2 WHERE id=2`, "FOREIGN KEY"},
		"address used twice":             {`UPDATE port_vlans SET ipv4_id=1 WHERE id=2`, "UNIQUE"},
		"IPv6 address in the IPv4 slot":  {`UPDATE port_vlans SET ipv4_id=3 WHERE id=2`, "family"},
		"enabled without an address":     {`UPDATE port_vlans SET ipv6_enabled=1 WHERE id=2`, "CHECK"},
		"address deleted while in use":   {`DELETE FROM ip_addresses WHERE id=1`, "FOREIGN KEY"},
		"MAC repeated inside one VLAN":   {`INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (2,1,'001122aabbcc')`, "UNIQUE"},
		"MAC not normalised":             {`INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (2,1,'00:11:22:aa')`, "CHECK"},
		"private VLAN exported":          {`UPDATE vlans SET private=1 WHERE id=1`, "CHECK"},
		"member deleted with live ports": {`DELETE FROM members WHERE id=1`, "FOREIGN KEY"},
		"reseller resold by itself":      {`UPDATE members SET reseller_id=2 WHERE id=2`, "CHECK"},
	} {
		if _, err := d.Exec(c[0]); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: want %s failure, got %v", name, c[1], err)
		}
	}
	if _, err := d.Exec(`DELETE FROM ports WHERE id=1`); err != nil {
		t.Fatalf("deleting a port should release its address and MACs: %v", err)
	}
	var macs, ips int
	d.QueryRow(`SELECT (SELECT count(*) FROM port_macs), (SELECT count(*) FROM ip_addresses)`).Scan(&macs, &ips)
	if macs != 1 || ips != 3 {
		t.Errorf("after delete: %d MACs, %d addresses", macs, ips)
	}
	var bad string
	if d.QueryRow(`PRAGMA integrity_check`).Scan(&bad); bad != "ok" {
		t.Error(bad)
	}
}

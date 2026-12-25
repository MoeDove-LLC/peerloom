package routerconf

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
)

func TestLoadPicksTheRightSessions(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{3}, 32))
	if _, err := d.Exec(`
	INSERT INTO members (id,name,short_name,display_name,kind,asn,max_prefixes_v4,status,left_on) VALUES
		(1,'Good','good','Good','full',64500,100,'normal',NULL),(2,'Left','left','Left','full',64501,NULL,'normal','2020-01-01'),(3,'Susp','susp','S','full',64502,NULL,'suspended',NULL),
		(4,'Quar','quar','Q','full',64503,NULL,'normal',NULL),(5,'NoRS','nors','N','full',64504,NULL,'normal',NULL),(6,'NoASN','noasn','X','associate',NULL,NULL,'normal',NULL);
	INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i');
	INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'LAN',10,'lan');
	INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,software_version) VALUES (1,'rs1',1,4,'server','RS1','rs1','185.1.0.1','185.1.0.1',65500,'bird2','2.17.1'),(2,'old',1,4,'server','O','o','185.1.0.2','185.1.0.2',65500,'bird1',NULL);
	INSERT INTO irr_prefixes VALUES (1,4,'193.0.0.0/21','x'); INSERT INTO irr_asns VALUES (1,4,64500,'x'),(1,4,64999,'x');
	INSERT INTO rs_rules (member_id,stage,position,peer_id,family,advertise_prefix,advertise,receive) VALUES (1,'live',1,5,4,'193.0.0.0/21','deny',NULL),(1,'live',2,6,NULL,NULL,'deny',NULL),(1,'live',3,NULL,NULL,NULL,'prepend2','as_is'),(1,'draft',1,NULL,NULL,NULL,'deny','deny');`); err != nil {
		t.Fatal(err)
	}
	for i, state := range []string{"connected", "connected", "connected", "quarantine", "connected"} {
		n := i + 1
		if _, err := d.Exec(`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (?1,1,4,'185.1.0.' || (10+?1), randomblob(16));
			INSERT INTO ports (id,member_id) VALUES (?1,?1); INSERT INTO port_links (port_id,state) VALUES (?1,?2);
			INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,rs_client,ipv4_md5_enc) VALUES (?1,?1,1,1,?1,?3,?4)`, n, state, n != 5, box.Seal("port_vlan:1:ipv4_md5", "hunter2")); err != nil {
			t.Fatal(err)
		}
	}
	d.Exec(`UPDATE port_vlans SET ipv4_md5_enc = NULL WHERE id > 1`)
	conf, err := Load(ctx, d, box, "rs1", at)
	if err != nil {
		t.Fatal(err)
	}
	for want, n := range map[string]int{"protocol bgp": 1, "pb_0001_as64500": 1, `password "hunter2"`: 1, "import limit 100 ": 1, "\n  64999\n": 1,
		"if to_as = 64504 && net = 193.0.0.0/21 then { return false; }": 1, "return false; }": 1, "if true then { bgp_path.prepend(64500); bgp_path.prepend(64500); return true; }": 1} {
		if got := strings.Count(conf, want); got != n {
			t.Errorf("%q appears %d times, want %d", want, got, n)
		}
	}
	d.Exec(`UPDATE routers SET quarantine = 1 WHERE id = 1`)
	if conf, err = Load(ctx, d, box, "rs1", at); err != nil || strings.Count(conf, "protocol bgp") != 1 || !strings.Contains(conf, "as64503") {
		t.Errorf("a quarantine router should serve only quarantined ports: %v", err)
	}
	if _, err := Load(ctx, d, box, "old", at); err == nil {
		t.Error("BIRD 1 should be refused")
	}
	if _, err := Load(ctx, d, box, "missing", at); err == nil {
		t.Error("unknown router should be refused")
	}
}

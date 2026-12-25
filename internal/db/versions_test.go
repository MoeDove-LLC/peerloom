package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// notCounted names the columns of versioned tables that no form shows, so a
// change of theirs must not turn a save away.
var notCounted = map[string]string{
	"ports":        "created_at",
	"port_links":   "state_changed_at previous_state",
	"users":        "password_hash peeringdb_id former_peeringdb_id follows_peeringdb created_at updated_at",
	"switches":     "serial os os_version os_date last_polled_at last_poll_error supports_mau uptime_ticks engine_time engine_boots last_attempt_at index_shift",
	"switch_ports": "if_alias if_index speed_mbps mtu mac admin_state oper_state last_change_at last_polled_at lag_if_index mau missing",
	"routers":      "paused update_started_at updated_at last_error pause_reason paused_at last_error_at last_error_stage lock_by",
	"member_notes": "member_id author_id author_name created_at updated_at",
	"documents":    "updated_at",
	"pages":        "position updated_at",
	"notices":      "place updated_at",
	"menu_links":   "position",
	"settings":     "updated_at updated_by updated_by_username",

	"registry_objects": "busy_until",
	"templates":        "updated_at",

	"external_maps": "position", // the list changes it by itself
}

// A column that is neither counted nor listed above is one that somebody added
// without deciding whether two people may overwrite each other's value.
func TestVersionTriggers(t *testing.T) {
	d := migrated(t, embedded)
	rows := func(q string, args ...any) (out []string) {
		rs, err := d.Query(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rs.Close()
		for rs.Next() {
			var s string
			if err := rs.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	triggers := rows(`SELECT name FROM sqlite_master WHERE type = 'trigger' AND name LIKE '%\_version' ESCAPE '\' AND name NOT LIKE '%\_core\_version' ESCAPE '\'`)
	if len(triggers) < 29 {
		t.Errorf("only %d version triggers", len(triggers))
	}
	for _, name := range triggers {
		table := strings.TrimSuffix(name, "_version")
		var body string
		if err := d.QueryRow(`SELECT sql FROM sqlite_master WHERE name = ?`, name).Scan(&body); err != nil {
			t.Fatal(err)
		}
		watched, _, _ := strings.Cut(body[strings.Index(body, " OF ")+4:], " ON ")
		list := strings.Split(watched, ", ")
		for _, c := range rows(`SELECT name FROM pragma_table_info(?)`, table) {
			skip := slices.Contains(append(strings.Fields(notCounted[table]), "id", "key", "version"), c)
			if counted := slices.Contains(list, c); counted == skip {
				t.Errorf("%s.%s: counted %v, listed as not shown %v", table, c, counted, skip)
			} else if counted && (!strings.Contains(body, "OLD."+c) || !strings.Contains(body, "NEW."+c)) {
				t.Errorf("%s.%s starts the trigger but is not compared", table, c)
			}
		}
	}
}

func migrated(t *testing.T, src fs.FS) *sql.DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "v.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := migrate(context.Background(), d, src); err != nil {
		t.Fatal(err)
	}
	return d
}

const versionSeed = `
	INSERT INTO members (id,name,short_name,display_name,kind) VALUES (1,'A','a','A','full'),(2,'Us','us','Us','internal');
	INSERT INTO tags (id,slug,label) VALUES (1,'t','T');
	INSERT INTO infrastructures (id,name,short_name,is_primary) VALUES (1,'One','one',1);
	INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','f');
	INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R');
	INSERT INTO vendors (id,name) VALUES (1,'V');
	INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'s1','s1.test'),(2,1,1,1,'s2','s2.test');
	INSERT INTO switch_ports (id,switch_id,name) VALUES (1,1,'1'),(2,2,'1'),(3,1,'2');
	INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'LAN',10,'lan');
	INSERT INTO subnets (vlan_id,family,prefix) VALUES (1,4,'192.0.2.0/24');
	INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,1,4,'192.0.2.1',zeroblob(16));
	INSERT INTO ports (id,member_id) VALUES (1,1),(2,2),(3,2);
	INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (1,1,3,'connected'),(2,2,1,'connected'),(3,3,2,'connected');
	INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id) VALUES (1,1,1,1,1);
	INSERT INTO core_bundles (id,kind,description,graph_title) VALUES (1,'ecmp','core','core');
	INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id) VALUES (1,1,2,3);
	INSERT INTO contacts (id,member_id,name) VALUES (1,1,'C');
	INSERT INTO contact_groups (id,name) VALUES (1,'G');
	INSERT INTO users (id,username,email,prefs) VALUES (1,'u','u@example.net','{"language":"en"}');
	INSERT INTO settings (key,value) VALUES ('ports','{"memberMacs":true,"learnedMacDays":7}'),('network','{}');`

// The migration must work where people have used the platform for a while.
func TestVersionsOnExistingData(t *testing.T) {
	before := fstest.MapFS{}
	files, _ := fs.Glob(embedded, "migrations/*.sql")
	for _, f := range files {
		if f < "migrations/0031" {
			b, _ := fs.ReadFile(embedded, f)
			before[f] = &fstest.MapFile{Data: b}
		}
	}
	d := migrated(t, before)
	if _, err := d.Exec(versionSeed); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := d.QueryRow(`SELECT group_concat(v) FROM (SELECT version AS v FROM ports UNION ALL SELECT version FROM vlans UNION ALL SELECT version FROM settings UNION ALL SELECT version FROM users)`).Scan(&got); err != nil || got != "1,1,1,1,1,1,1" {
		t.Errorf("versions %q, %v", got, err)
	}
	for value, want := range map[string]string{`true`: "managers", `false`: "off"} {
		d := migrated(t, before)
		if _, err := d.Exec(`INSERT INTO settings (key,value) VALUES ('ports',?)`, `{"memberMacs":`+value+`,"learnedMacDays":7}`); err != nil {
			t.Fatal(err)
		}
		if _, err := Migrate(context.Background(), d); err != nil {
			t.Fatal(err)
		}
		if err := d.QueryRow(`SELECT json_extract(value,'$.memberMacs') || json_extract(value,'$.learnedMacDays') FROM settings WHERE key='ports'`).Scan(&got); err != nil || got != want+"7" {
			t.Errorf("%s became %q, %v", value, got, err)
		}
	}
}

func TestVersionsCount(t *testing.T) {
	d := migrated(t, embedded)
	if _, err := d.Exec(versionSeed); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		write, version string
		counts         bool
	}{
		{`UPDATE ports SET mtu = 9000 WHERE id = 1`, `ports 1`, true},
		{`UPDATE ports SET mtu = 9000 WHERE id = 1`, `ports 1`, false}, // the same again
		{`UPDATE port_links SET state = 'disabled' WHERE id = 1`, `ports 1`, true},
		{`UPDATE port_vlans SET notes = 'x' WHERE id = 1`, `ports 1`, true},
		{`INSERT INTO port_macs (port_vlan_id,vlan_id,mac) VALUES (1,1,'001122aabbcc')`, `ports 1`, true},
		{`DELETE FROM port_macs`, `ports 1`, true},
		{`INSERT INTO sflow_targets (port_id,ip,udp_port) VALUES (1,'192.0.2.9',6343)`, `ports 1`, true},
		{`INSERT INTO learned_macs (port_id,vlan_id,mac,first_seen,last_seen) VALUES (1,1,'001122aabbcc','x','x')`, `ports 1`, false},
		{`UPDATE port_links SET speed_mbps = 1000 WHERE id = 1`, `ports 2`, false},
		{`UPDATE port_links SET speed_mbps = 1000 WHERE id = 2`, `core_bundles 1`, true},
		{`UPDATE port_links SET state = 'disabled' WHERE id = 2`, `core_bundles 1`, false},
		{`UPDATE ports SET member_id = 1 WHERE id = 3`, `core_bundles 1`, true},
		{`UPDATE core_links SET bfd = 1`, `core_bundles 1`, true},
		{`UPDATE subnets SET prefix = '198.51.100.0/24'`, `vlans 1`, true},
		{`UPDATE switches SET last_polled_at = 'now', os = 'x', uptime_ticks = 5 WHERE id = 1`, `switches 1`, false},
		{`UPDATE switches SET notes = 'x' WHERE id = 1`, `switches 1`, true},
		{`UPDATE switch_ports SET oper_state = 1, last_polled_at = 'now' WHERE id = 1`, `switch_ports 1`, false},
		{`UPDATE switch_ports SET role = 'core' WHERE id = 1`, `switch_ports 1`, true},
		{`INSERT INTO contact_group_members (contact_id,group_id) VALUES (1,1)`, `contacts 1`, true},
		{`DELETE FROM contact_groups`, `contacts 1`, true}, // takes the membership with it
		{`INSERT INTO member_tags (member_id,tag_id) VALUES (1,1)`, `members 1`, true},
		{`UPDATE users SET prefs = '{"language":"en","theme":"dark"}', password_hash = 'x'`, `users 1`, false},
		{`UPDATE users SET prefs = '{"language":"zh"}'`, `users 1`, true},
		{`UPDATE users SET disabled = 1`, `users 1`, true},
		{`UPDATE facilities SET city = 'Z' WHERE id = 1`, `facilities 1`, true},
	} {
		table, id, _ := strings.Cut(c.version, " ")
		var before, after int
		q := `SELECT version FROM ` + table + ` WHERE id = ` + id
		if err := d.QueryRow(q).Scan(&before); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(c.write); err != nil {
			t.Fatalf("%s: %v", c.write, err)
		}
		if err := d.QueryRow(q).Scan(&after); err != nil {
			t.Fatal(err)
		}
		if (after > before) != c.counts {
			t.Errorf("%s: version of %s went from %d to %d", c.write, c.version, before, after)
		}
	}
	for _, q := range []string{`DELETE FROM core_bundles`, `DELETE FROM ports`} { // parts go with the whole
		if _, err := d.Exec(q); err != nil {
			t.Errorf("%s: %v", q, err)
		}
	}
}

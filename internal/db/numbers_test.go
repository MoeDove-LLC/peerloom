package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// neverAgain lists the tables whose numbers outlive the record: in the activity
// log, in the history of cross-connects, on letters and in traffic statistics.
var neverAgain = []string{"members", "users", "ports", "port_links", "switch_ports", "patch_ports", "infrastructures", "facilities", "switches", "vlans", "core_bundles"}

const someRecords = `
	INSERT INTO members (id,name,short_name,display_name,kind) VALUES (1,'IX','ix','IX','internal'),(2,'A','a','A','full'),(7,'B','b','B','full');
	INSERT INTO users (id,username,name,email) VALUES (1,'op','Olga','o@example.net'),(4,'gone','Greta Gone','g@example.net');
	INSERT INTO memberships (user_id,member_id,role) VALUES (1,1,'operator'),(4,2,'manager');
	INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','f'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R');
	INSERT INTO infrastructures (id,name,short_name) VALUES (1,'One','one'); INSERT INTO vendors (id,name) VALUES (1,'V');
	INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,1,'s','s');
	INSERT INTO switch_ports (id,switch_id,name) VALUES (1,1,'e1'),(9,1,'e9');
	INSERT INTO ports (id,member_id) VALUES (3,2),(5,7); INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (3,3,1,'connected'),(8,5,9,'connected');
	INSERT INTO patch_panels (id,rack_id,name,colo_reference,cable,connector) VALUES (1,1,'P','P','smf','lc');
	INSERT INTO patch_ports (id,panel_id,number) VALUES (1,1,1),(2,1,2); INSERT INTO patch_ports (id,panel_id,number,pair_of_id) VALUES (6,1,3,2);
	INSERT INTO patch_history (patch_port_id,member_id,member_name,archived_at,snapshot) VALUES (1,12,'Former','2026-01-01T00:00:00Z','{}');
	INSERT INTO audit_log (actor_id,on_behalf_of,action,entity,entity_id,member_id,summary) VALUES (4,4,'update','member',2,2,'x'),(1,NULL,'delete','user',31,NULL,'x'),(1,NULL,'delete','port',41,2,'x'),(1,NULL,'delete','patch_port',51,NULL,'x'),(1,NULL,'delete','port_link',61,NULL,'x'),(1,NULL,'delete','switch_port',71,NULL,'x'),(1,NULL,'import','member',9000000000000,NULL,'nonsense');
	INSERT INTO documents (id,name,min_role,updated_at) VALUES (1,'D','viewer','2026-01-01T00:00:00Z');
	INSERT INTO document_versions (document_id,number,size,sha256,storage_key,uploaded_at) VALUES (1,1,1,'x','k','2026-01-01T00:00:00Z');
	INSERT INTO document_downloads (document_id,version,user_id,at) VALUES (1,1,4,'2026-01-02T00:00:00Z'),(1,1,1,'2026-01-03T00:00:00Z');`

// before is the schema as it was when 0032 came.
func before(t *testing.T) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	files, _ := fs.Glob(embedded, "migrations/*.sql")
	for _, f := range files {
		if strings.TrimPrefix(f, "migrations/") < "0032" {
			b, err := fs.ReadFile(embedded, f)
			if err != nil {
				t.Fatal(err)
			}
			out[f] = &fstest.MapFile{Data: b}
		}
	}
	return out
}

func healthy(t *testing.T, d *sql.DB) {
	t.Helper()
	var say string
	if err := d.QueryRow(`PRAGMA integrity_check`).Scan(&say); err != nil || say != "ok" {
		t.Errorf("integrity: %s %v", say, err)
	}
	rs, err := d.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	if rs.Next() {
		t.Error("a foreign key points nowhere")
	}
}

func TestNumbersAreNotUsedTwice(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "n.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := migrate(ctx, d, before(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(someRecords); err != nil {
		t.Fatal(err)
	}
	// A connection that already knows the old schema must notice the new one.
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var n int
	if err := other.QueryRow(`SELECT count(*) FROM members`).Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if _, err := Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	healthy(t, d)
	for _, table := range neverAgain {
		var ddl string
		if err := d.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&ddl); err != nil {
			t.Fatal(err)
		}
		if strings.Count(ddl, "AUTOINCREMENT") != 1 {
			t.Errorf("%s: %s", table, ddl)
		}
	}
	// The highest number that any history holds stays taken.
	for table, c := range map[string]struct {
		insert string
		want   int64
	}{
		"members":      {`INSERT INTO members (name,short_name,display_name,kind) VALUES ('N','n','N','full') RETURNING id`, 13},
		"users":        {`INSERT INTO users (username,email) VALUES ('n','n@example.net') RETURNING id`, 32},
		"ports":        {`INSERT INTO ports (member_id) VALUES (2) RETURNING id`, 42},
		"patch_ports":  {`INSERT INTO patch_ports (panel_id,number) VALUES (1,9) RETURNING id`, 52},
		"port_links":   {`INSERT INTO port_links (port_id,state) VALUES (3,'connected') RETURNING id`, 62},
		"switch_ports": {`INSERT INTO switch_ports (switch_id,name) VALUES (1,'new') RETURNING id`, 72},
		// These start after the highest one that is there.
		"facilities":      {`INSERT INTO facilities (name,short_name,tag) VALUES ('N','n','n') RETURNING id`, 2},
		"infrastructures": {`INSERT INTO infrastructures (name,short_name) VALUES ('N','n') RETURNING id`, 2},
		"switches":        {`INSERT INTO switches (infrastructure_id,rack_id,vendor_id,name,hostname) VALUES (1,1,1,'n','n') RETURNING id`, 2},
		"vlans":           {`INSERT INTO vlans (infrastructure_id,name,tag,config_name) VALUES (1,'N',7,'n') RETURNING id`, 1},
		"core_bundles":    {`INSERT INTO core_bundles (kind,description,graph_title) VALUES ('ecmp','N','N') RETURNING id`, 1},
	} {
		var first, second int64
		if err := other.QueryRow(c.insert).Scan(&first); err != nil || first != c.want {
			t.Errorf("%s: number %d, want %d: %v", table, first, c.want, err)
			continue
		}
		if _, err := d.Exec(`DELETE FROM `+table+` WHERE id = ?`, first); err != nil {
			t.Fatal(err)
		}
		if err := d.QueryRow(c.insert).Scan(&second); err != nil || second != first+1 {
			t.Errorf("%s: deleting %d gave its number to the next one, %d: %v", table, first, second, err)
		}
	}
	healthy(t, d)
}

// The import keeps numbers of the older system, and its log names records that
// were deleted long before.
func TestKeepNumbers(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(someRecords); err != nil {
		t.Fatal(err)
	}
	// A number that was given out here before the import stays taken as well.
	if _, err := d.Exec(`INSERT INTO users (id,username,email) VALUES (90,'x','x@example.net'); DELETE FROM users WHERE id = 90`); err != nil {
		t.Fatal(err)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := KeepNumbers(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := d.QueryRow(`INSERT INTO members (name,short_name,display_name,kind) VALUES ('N','n','N','full') RETURNING id`).Scan(&id); err != nil || id != 13 {
		t.Errorf("member %d %v", id, err)
	}
	if err := d.QueryRow(`INSERT INTO patch_ports (panel_id,number) VALUES (1,9) RETURNING id`).Scan(&id); err != nil || id != 52 {
		t.Errorf("patch port %d %v", id, err)
	}
	if err := d.QueryRow(`INSERT INTO users (username,email) VALUES ('n','n@example.net') RETURNING id`).Scan(&id); err != nil || id != 91 {
		t.Errorf("user %d %v", id, err)
	}
}

func TestDeletedPeopleKeepTheirNameInTheLog(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := migrate(ctx, d, before(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(someRecords); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM users WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	var actor sql.NullInt64
	var username, name, behalf, on string
	if err := d.QueryRow(`SELECT actor_id, actor_username, actor_name, behalf_username, behalf_name FROM audit_log WHERE entity = 'member' AND entity_id = 2`).Scan(&actor, &username, &name, &behalf, &on); err != nil {
		t.Fatal(err)
	}
	if actor.Valid || username != "gone" || name != "Greta Gone" || behalf != "gone" || on != "Greta Gone" {
		t.Errorf("activity: %v %s %s %s %s", actor, username, name, behalf, on)
	}
	var user int64
	if err := d.QueryRow(`SELECT user_id, username, name FROM document_downloads WHERE at LIKE '2026-01-02%'`).Scan(&user, &username, &name); err != nil || user != 4 || username != "gone" || name != "Greta Gone" {
		t.Errorf("download: %d %s %s %v", user, username, name, err)
	}
	healthy(t, d)
}

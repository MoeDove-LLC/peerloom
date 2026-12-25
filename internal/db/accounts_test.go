package db

import (
	"database/sql"
	"strings"
	"testing"
	"testing/fstest"
)

// A form that is still open for a deleted record must find nothing, instead of
// saving over a new record that got the same number.
func TestRecordsWithVersionsNeverShareANumber(t *testing.T) {
	d := migrated(t, embedded)
	rs, err := d.Query(`SELECT m.name, m.sql FROM sqlite_master m WHERE m.type = 'table' AND EXISTS (SELECT 1 FROM pragma_table_info(m.name) WHERE name = 'version' AND type = 'INTEGER')
		AND EXISTS (SELECT 1 FROM pragma_table_info(m.name) WHERE name = 'id' AND pk = 1) AND m.name NOT IN ('audit_log','document_downloads')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	n := 0
	for rs.Next() {
		var name, ddl string
		if err := rs.Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		if n++; !strings.Contains(ddl, "AUTOINCREMENT") {
			t.Errorf("%s gives the number of a deleted record out again", name)
		}
	}
	if n < 23 {
		t.Errorf("only %d tables with versions", n)
	}
	// Roles, invitations and keys have no version. Their numbers stand in addresses too.
	for _, name := range []string{"memberships", "invitations", "api_keys", "app_passwords"} {
		var ddl string
		if err := d.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&ddl); err != nil || !strings.Contains(ddl, "AUTOINCREMENT") {
			t.Errorf("%s: %s %v", name, ddl, err)
		}
	}
	healthy(t, d)
}

// before0034 is the schema as it was before the migration under test.
func before0034(t *testing.T) *sql.DB {
	t.Helper()
	old := fstest.MapFS{}
	all, err := embedded.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		if f.Name() < "0034" {
			b, _ := embedded.ReadFile("migrations/" + f.Name())
			old["migrations/"+f.Name()] = &fstest.MapFile{Data: b}
		}
	}
	return migrated(t, old)
}

func TestDeletedPeopleKeepTheirNameOnRecords(t *testing.T) {
	d := before0034(t)
	if _, err := d.Exec(someRecords + `
		INSERT INTO users (id,username,email) VALUES (5,'nameless','n@example.net');
		UPDATE document_versions SET uploaded_by = 4;
		INSERT INTO member_notes (id,member_id,author_id,title,body,created_at,updated_at) VALUES (1,2,4,'Call','x','2026-01-01','2026-01-01'),(2,2,5,'Call','x','2026-01-01','2026-01-01'),(3,2,1,'Call','x','2026-01-01','2026-01-01');
		INSERT INTO job_runs (job,requested_by,manual,started_at,status) VALUES ('irr-refresh',4,1,'2026-01-01','ok');
		INSERT INTO settings (key,value,updated_by) VALUES ('documents','{}',4);
		INSERT INTO invitations (member_id,email,role,digest,invited_by,created_at,sent_at,expires_at) VALUES (2,'x@example.net','viewer','d',4,'2026-01-01','2026-01-01','2026-02-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM users WHERE id IN (4,5)`); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{
		`SELECT uploaded_by_username FROM document_versions`:                                           "gone",
		`SELECT group_concat(coalesce(author_name,'-')) FROM (SELECT * FROM member_notes ORDER BY id)`: "Greta Gone,nameless,-",
		`SELECT requested_by_username FROM job_runs`:                                                   "gone",
		`SELECT updated_by_username || version FROM settings WHERE key = 'documents'`:                  "gone1", // no change of the setting
		`SELECT invited_by_name FROM invitations`:                                                      "Greta Gone",
		`SELECT group_concat(version) FROM member_notes`:                                               "1,1,1",
	} {
		var got sql.NullString
		if err := d.QueryRow(q).Scan(&got); err != nil || got.String != want {
			t.Errorf("%s: %q %v, want %q", q, got.String, err, want)
		}
	}
	healthy(t, d)
}

// Whoever stored a key or an address of their own has set the lookup up.
func TestPeeringDBStaysOnWhereItWasSetUp(t *testing.T) {
	for stored, want := range map[string]string{`{"apiKeyEnc":"x"}`: "1", `{"url":"https://pdb.example/api"}`: "1", `{"url":""}`: "", `{}`: "",
		`{"url":"https://www.peeringdb.com/api"}`: ""} { // the usual address, put back after a try
		d := before0034(t)
		if _, err := d.Exec(`INSERT INTO settings (key,value) VALUES ('peeringdb',?)`, stored); err != nil {
			t.Fatal(err)
		}
		if _, err := Migrate(t.Context(), d); err != nil {
			t.Fatal(err)
		}
		var on string
		if err := d.QueryRow(`SELECT coalesce(json_extract(value,'$.enabled'),'') FROM settings WHERE key = 'peeringdb'`).Scan(&on); err != nil || on != want {
			t.Errorf("%s: enabled %q %v", stored, on, err)
		}
	}
}

// The records of an installation that is upgraded are the ones people have open.
// SQLite remembers a number only when it hands one out, so the migration has to
// say how far each table got, or the first deletion gives a number out again.
func TestNumbersFromBeforeTheUpgradeAreNotUsedAgain(t *testing.T) {
	d := before0034(t)
	if _, err := d.Exec(someRecords + `
		INSERT INTO facilities (id,name,short_name,tag) VALUES (8,'G','g','g'); INSERT INTO racks (id,facility_id,name) VALUES (8,1,'S');
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (8,1,'Peering',100,'peering');
		INSERT INTO contacts (id,member_id,name) VALUES (8,2,'Ann'); INSERT INTO tags (id,slug,label) VALUES (8,'gold','Gold');
		INSERT INTO memberships (id,user_id,member_id,role) VALUES (8,1,2,'viewer'); INSERT INTO document_folders (id,name,description) VALUES (8,'F','x');
		INSERT INTO api_keys (id,membership_id,digest,description,expires_at) VALUES (8,8,'d','x','2027-01-01');
		INSERT INTO invitations (id,member_id,email,role,digest,created_at,sent_at,expires_at) VALUES (8,2,'x@example.net','viewer','d','2026-01-01','2026-01-01','2026-02-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	rs, err := d.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND sql LIKE '%AUTOINCREMENT%'`)
	names, err := func() (out []string, _ error) {
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		for rs.Next() {
			var name string
			if err := rs.Scan(&name); err != nil {
				return nil, err
			}
			out = append(out, name)
		}
		return out, rs.Err()
	}()
	if err != nil || len(names) < 28 {
		t.Fatal(names, err)
	}
	filled := 0
	for _, name := range names {
		var highest, kept int64
		if err := d.QueryRow(`SELECT coalesce((SELECT max(id) FROM `+name+`),0), coalesce((SELECT seq FROM sqlite_sequence WHERE name = '`+name+`'),0)`).Scan(&highest, &kept); err != nil {
			t.Fatal(err)
		}
		if highest > 0 {
			filled++
		}
		if kept < highest {
			t.Errorf("%s: number %d is given out again after a deletion", name, highest)
		}
	}
	if filled < 18 {
		t.Errorf("only %d tables have a record to try", filled)
	}
	var id int64
	if _, err := d.Exec(`DELETE FROM facilities WHERE id = 8`); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO facilities (name,short_name,tag) VALUES ('H','h','h') RETURNING id`).Scan(&id); err != nil || id != 9 {
		t.Errorf("the next facility got number %d: %v", id, err)
	}
	healthy(t, d)
}

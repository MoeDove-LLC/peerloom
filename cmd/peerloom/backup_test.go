package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"peerloom/internal/config"
	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/identity"
	"peerloom/internal/snmp"
	"peerloom/internal/traffic"
)

const patchKey, documentKey = "ab000000000000000000000000000001", "cd000000000000000000000000000002"

// stocked makes a data directory with something of every kind in it.
func stocked(t *testing.T) (config.Config, *sql.DB) {
	t.Helper()
	t.Setenv("PEERLOOM_DATA", filepath.Join(t.TempDir(), "data"))
	t.Setenv("PEERLOOM_SECRET", "")
	cfg, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := (&identity.Service{DB: d}).Bootstrap(t.Context(), "IX", "ada", "a@example.net", "the first password", identity.Locale{}); err != nil {
		t.Fatal(err)
	}
	box, err := crypt.NewBox(cfg.Secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct{ name, body string }{{"patch/ab/" + patchKey, "letter"}, {"documents/" + documentKey, "manual"}, {"documents/nobody-names-this", "x"}} {
		name := filepath.Join(cfg.FilesDir(), f.name)
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(f.body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sum := func(name string) string {
		_, s, err := digest(filepath.Join(cfg.FilesDir(), name))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, q := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO infrastructures (id, name, short_name) VALUES (1, 'LAN', 'lan')`, nil},
		{`INSERT INTO facilities (id, name, short_name, tag) VALUES (1, 'House', 'house', 'house')`, nil},
		{`INSERT INTO vendors (id, name) VALUES (1, 'Maker')`, nil},
		{`INSERT INTO racks (id, facility_id, name) VALUES (1, 1, 'R1')`, nil},
		{`INSERT INTO switches (id, name, hostname, infrastructure_id, rack_id, vendor_id, snmp_community_enc) VALUES (1, 'sw1', 'sw1.example.net', 1, 1, 1, ?)`, []any{box.Seal(snmp.CommunityPlace(1), "public")}},
		{`INSERT INTO totp (user_id, secret_enc, enabled) VALUES (1, ?, 1)`, []any{box.Seal("totp:1", "SEED")}},
		{`INSERT INTO settings (key, value) VALUES ('peeringdb', json_object('clientSecretEnc', ?))`, []any{box.Seal("settings:peeringdb:clientSecret", "s3cret")}},
		{`INSERT INTO patch_panels (id, name, colo_reference, cable, connector, rack_id) VALUES (1, 'P1', 'P1', 'smf', 'lc', 1)`, nil},
		{`INSERT INTO patch_ports (id, panel_id, number, state, member_id) VALUES (1, 1, 1, 'connected', 1)`, nil},
		{`INSERT INTO patch_files (patch_port_id, name, media_type, size, sha256, uploaded_at, storage_key) VALUES (1, 'letter.txt', 'text/plain', 6, ?, '2026-01-01T00:00:00Z', ?)`, []any{sum("patch/ab/" + patchKey), patchKey}},
		{`INSERT INTO documents (id, name, min_role, updated_at) VALUES (1, 'manual.txt', 'viewer', '2026-01-01T00:00:00Z')`, nil},
		{`INSERT INTO document_versions (document_id, number, size, sha256, storage_key, uploaded_at) VALUES (1, 1, 6, ?, ?, '2026-01-01T00:00:00Z')`, []any{sum("documents/" + documentKey), documentKey}},
		{`INSERT INTO members (id, name, short_name, display_name, kind, joined_on) VALUES (77, 'Gone', 'gone', 'Gone', 'full', '2026-01-01'); DELETE FROM members WHERE id = 77`, nil},
	} {
		if _, err := d.Exec(q.query, q.args...); err != nil {
			t.Fatalf("%s: %v", q.query, err)
		}
	}
	m, err := traffic.Open(t.Context(), cfg.TrafficPath())
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	return cfg, d
}

func runBackup(ctx context.Context, args ...string) (string, error) {
	c, out := backupCommand(), &bytes.Buffer{}
	c.SetArgs(args)
	c.SetOut(out)
	c.SetErr(out)
	err := c.ExecuteContext(ctx)
	return out.String(), err
}

func names(t *testing.T, dir string) (out []string) {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		out = append(out, e.Name())
	}
	return out
}

func TestBackupWhileTheServerWrites(t *testing.T) {
	cfg, d := stocked(t)
	measured, err := db.Open(cfg.TrafficPath())
	if err != nil {
		t.Fatal(err)
	}
	defer measured.Close()
	for _, x := range []*sql.DB{d, measured} {
		if _, err := x.Exec(`CREATE TABLE a (n INTEGER); CREATE TABLE b (n INTEGER)`); err != nil {
			t.Fatal(err)
		}
	}
	// Every transaction adds a row to both tables, so a copy taken in the
	// middle of one has a row in only one of them.
	busy, stop := context.WithCancel(t.Context())
	var writers sync.WaitGroup
	for _, x := range []*sql.DB{d, measured} {
		started := make(chan struct{})
		writers.Go(func() {
			for n := 0; busy.Err() == nil; n++ {
				tx, err := x.Begin()
				if err != nil {
					t.Error(err)
					return
				}
				for _, table := range []string{"a", "b"} {
					if _, err := tx.Exec(`INSERT INTO `+table+` SELECT ? FROM (SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3)`, n); err != nil {
						t.Error(err)
					}
				}
				if err := tx.Commit(); err != nil {
					t.Error(err)
				}
				if n == 5 {
					close(started)
				}
			}
		})
		<-started
	}
	parent := t.TempDir()
	dir := filepath.Join(parent, "a copy?")
	out, err := runBackup(t.Context(), dir)
	stop()
	writers.Wait()
	if err != nil {
		t.Fatal(out, err)
	}
	for _, want := range []string{"members: 1, people: 1", "files        2 of 2 with", "not included", "it opens every stored secret, 3 in all", "Backup complete: " + dir} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if got := names(t, parent); !slices.Equal(got, []string{"a copy?"}) {
		t.Errorf("left beside the backup: %v", got)
	}
	var found []string
	if err := filepath.WalkDir(dir, func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		i, err := e.Info()
		if err != nil {
			return err
		}
		if want := map[bool]fs.FileMode{true: 0o700, false: 0o600}[e.IsDir()]; i.Mode().Perm() != want {
			t.Errorf("%s has mode %v", name, i.Mode())
		}
		if !e.IsDir() {
			short, _ := filepath.Rel(dir, name)
			found = append(found, filepath.ToSlash(short))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"backup.json", "files/documents/" + documentKey, "files/patch/ab/" + patchKey, "peerloom.db", "traffic.db"}; !slices.Equal(found, want) {
		t.Errorf("the backup holds %v, want %v", found, want)
	}

	// Putting it back is copying it into an empty data directory with the key.
	back := filepath.Join(t.TempDir(), "restored")
	if err := os.CopyFS(back, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEERLOOM_DATA", back)
	t.Setenv("PEERLOOM_SECRET", fmt.Sprintf("%x", cfg.Secret))
	_, r, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, p, err := (&identity.Service{DB: r}).Login(t.Context(), identity.Attempt{Username: "ada", Password: "the first password"}); err != nil || !p.Pending {
		t.Errorf("sign in after the restore: %+v %v", p, err)
	}
	var next int64
	if err := r.QueryRow(`INSERT INTO members (name, short_name, display_name, kind, joined_on) VALUES ('New', 'new', 'New', 'full', '2026-01-01') RETURNING id`).Scan(&next); err != nil || next != 78 {
		t.Errorf("the number of a deleted member is given out again: %d %v", next, err)
	}
	m, err := db.Open(filepath.Join(back, "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, x := range []*sql.DB{r, m} {
		var a, b, last int
		if err := x.QueryRow(`SELECT (SELECT count(*) FROM a), (SELECT count(*) FROM b), (SELECT max(n) FROM b)`).Scan(&a, &b, &last); err != nil || a != b || a != 3*(last+1) {
			t.Errorf("not one moment: %d and %d rows, the last one from step %d: %v", a, b, last, err)
		}
	}
}

// Whoever lost the key and starts with a new one gets a backup, and is told.
func TestBackupWithANewKey(t *testing.T) {
	cfg, _ := stocked(t)
	if err := os.WriteFile(cfg.KeyPath(), []byte(strings.Repeat("0", 64)), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "copy")
	if out, err := runBackup(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "look for the former key") || !strings.Contains(out, "opens only 0 of 3 stored secrets") || !slices.Contains(names(t, dir), "backup.json") {
		t.Error(out, err)
	}
}

// The last backup before an update is what the way back needs, and by then the
// program that looks at it is the newer one.
func TestBackupOfAnEarlierVersion(t *testing.T) {
	_, d := stocked(t)
	if _, err := d.Exec(`DROP TABLE page_files; DROP TRIGGER users_leave_their_name_on_content; DROP TABLE member_logos`); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "copy")
	for _, args := range [][]string{{dir}, {"--check", dir}} {
		if out, err := runBackup(t.Context(), args...); err != nil || !strings.Contains(out, "2 of 2 with") {
			t.Error(args, out, err)
		}
	}
}

func TestBackupKey(t *testing.T) {
	cfg, _ := stocked(t)
	parent := t.TempDir()
	with, without := filepath.Join(parent, "with"), filepath.Join(parent, "without")
	if out, err := runBackup(t.Context(), "--with-key", with); err != nil || !strings.Contains(out, "It opens every stored secret, 3 in all") {
		t.Fatal(out, err)
	}
	if out, err := runBackup(t.Context(), without, "--without-traffic"); err != nil || !strings.Contains(out, "traffic.db   not included") {
		t.Fatal(out, err)
	}
	kept, _ := os.ReadFile(filepath.Join(with, "secret.key"))
	if original, _ := os.ReadFile(cfg.KeyPath()); len(kept) != 65 || !bytes.Equal(kept, original) {
		t.Errorf("the key is %q", kept)
	}
	if got := names(t, without); !slices.Equal(got, []string{"backup.json", "files", "peerloom.db"}) {
		t.Errorf("without key and history: %v", got)
	}
	// A check works anywhere, and creates nothing there.
	t.Setenv("PEERLOOM_DATA", filepath.Join(parent, "elsewhere"))
	if out, err := runBackup(t.Context(), "--check", with); err != nil || !strings.Contains(out, with+" is complete") {
		t.Error(out, err)
	}
	if out, err := runBackup(t.Context(), "--check", without); err != nil || !strings.Contains(out, "None is at hand") {
		t.Error(out, err)
	}
	t.Setenv("PEERLOOM_SECRET", strings.Repeat("0", 64))
	if out, err := runBackup(t.Context(), "--check", without); err == nil || !strings.Contains(out, "PEERLOOM_SECRET opens only 0 of 3") {
		t.Error(out, err)
	}
	if got := names(t, parent); !slices.Equal(got, []string{"with", "without"}) {
		t.Errorf("a check left %v", got)
	}
}

// Whatever goes wrong, nothing is left that could pass for a backup.
func TestBackupFails(t *testing.T) {
	cfg, _ := stocked(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "new")
	fails := func(ctx context.Context, want string, args ...string) {
		t.Helper()
		before := names(t, parent)
		if out, err := runBackup(ctx, args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: want an error with %q, got %v\n%s", args, want, err, out)
		}
		if after := names(t, parent); !slices.Equal(before, after) {
			t.Errorf("%v left %v", args, after)
		}
	}
	taken := filepath.Join(parent, "taken")
	if err := os.Mkdir(taken, 0o700); err != nil {
		t.Fatal(err)
	}
	fails(t.Context(), "exists already", taken)
	fails(t.Context(), "no such file or directory", filepath.Join(parent, "not mounted", "new"))
	over, stop := context.WithCancel(t.Context())
	stop()
	fails(over, "context canceled", dir)

	good, err := os.ReadFile(cfg.TrafficPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.TrafficPath(), []byte(strings.Repeat("no database ", 500)), 0o600); err != nil {
		t.Fatal(err)
	}
	fails(t.Context(), "--without-traffic saves everything else", dir)
	if err := os.WriteFile(cfg.TrafficPath(), good, 0o600); err != nil {
		t.Fatal(err)
	}
	broke := filepath.Join(t.TempDir(), "data")
	if err := os.CopyFS(broke, os.DirFS(cfg.DataDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broke, "peerloom.db"), []byte(strings.Repeat("no database ", 500)), 0o600); err != nil {
		t.Fatal(err)
	}
	// The write-ahead log alone would bring every record back.
	if err := os.Remove(filepath.Join(broke, "peerloom.db-wal")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEERLOOM_DATA", broke)
	fails(t.Context(), "restore the newest one that passes --check", dir)

	t.Setenv("PEERLOOM_DATA", filepath.Join(parent, "wrong"))
	fails(t.Context(), "PEERLOOM_DATA has to name", dir)
	t.Setenv("PEERLOOM_DATA", cfg.DataDir)

	// A backup that was changed later is not a good one either.
	if out, err := runBackup(t.Context(), dir); err != nil {
		t.Fatal(out, err)
	}
	broken := func(want, name string, change func(name string) error) {
		t.Helper()
		copied := filepath.Join(t.TempDir(), "copied")
		if err := os.CopyFS(copied, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
		if err := change(filepath.Join(copied, name)); err != nil {
			t.Fatal(err)
		}
		if out, err := runBackup(t.Context(), "--check", copied); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want an error with %q, got %v\n%s", name, want, err, out)
		}
	}
	flip := func(name string) error {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		b[len(b)/2] ^= 1
		return os.WriteFile(name, b, 0o600)
	}
	broken("peerloom.db has changed", "peerloom.db", flip)
	broken("traffic.db has changed", "traffic.db", flip)
	broken(documentKey+" is changed", "files/documents/"+documentKey, flip)
	broken(patchKey+" is missing", "files/patch/ab/"+patchKey, os.Remove)
	broken("never finished", "backup.json", os.Remove)
}

// A file the server has lost must not prevent every backup from then on, but
// the command has to fail: what deletes older backups after a good one would
// delete the last copy. A file that is deleted during the backup is not lost.
func TestBackupOfLostFiles(t *testing.T) {
	cfg, d := stocked(t)
	parent := t.TempDir()
	if err := os.Remove(filepath.Join(cfg.FilesDir(), "documents", documentKey)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "copy")
	out, err := runBackup(t.Context(), dir)
	if err == nil || !strings.Contains(err.Error(), "lost or changed uploaded files (1,") {
		t.Errorf("want an error about one file, got %v", err)
	}
	for _, want := range []string{"files        1 of 2 with", `version 1 of the document "manual.txt" was missing on the server already: files/documents/` + documentKey, "Backup made: " + dir} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Backup complete") {
		t.Errorf("it says complete:\n%s", out)
	}
	var note backupNote
	if raw, err := os.ReadFile(filepath.Join(dir, noteFile)); err != nil || json.Unmarshal(raw, &note) != nil || note.Faults["documents/"+documentKey] != lost {
		t.Errorf("the note says %s %v", raw, err)
	}
	if out, err := runBackup(t.Context(), "--check", dir); err != nil {
		t.Error(out, err)
	}

	// The whole directory may be gone, such as a disk that is not mounted.
	if err := os.Rename(cfg.FilesDir(), cfg.FilesDir()+".away"); err != nil {
		t.Fatal(err)
	}
	if out, err := runBackup(t.Context(), filepath.Join(parent, "without files")); err == nil || !strings.Contains(out, "files        0 of 2 with 0 kB") || !strings.Contains(out, `the cross-connect file "letter.txt" was missing`) {
		t.Error(out, err)
	}
	if err := os.Rename(cfg.FilesDir()+".away", cfg.FilesDir()); err != nil {
		t.Fatal(err)
	}

	work := filepath.Join(parent, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := copyDatabase(t.Context(), cfg.DBPath(), filepath.Join(work, mainFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM documents`); err != nil {
		t.Fatal(err)
	}
	if _, err := (&backup{cfg: cfg}).copyFiles(t.Context(), work); err != errDeleted {
		t.Errorf("a document deleted meanwhile: %v", err)
	}
}

// Whoever adds a table with uploads or with sealed secrets has to decide what
// a backup does about it.
func TestBackupKnowsEveryColumn(t *testing.T) {
	_, d := stocked(t)
	rs, err := d.Query(`SELECT m.name || '.' || c.name FROM sqlite_master m, pragma_table_info(m.name) c WHERE m.type = 'table' AND (c.name = 'storage_key' OR c.name LIKE '%\_enc' ESCAPE '\') ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var found []string
	for rs.Next() {
		var name string
		if err := rs.Scan(&name); err != nil {
			t.Fatal(err)
		}
		found = append(found, name)
	}
	// Queued mail and the configurations sent to routers are not tried: both
	// are made again.
	known := []string{"document_versions.storage_key", "member_logos.storage_key", "outbox_mails.body_enc", "page_files.storage_key", "patch_files.storage_key", "port_vlans.ipv4_md5_enc", "port_vlans.ipv6_md5_enc", "router_configs.body_enc", "switches.snmp_community_enc", "totp.secret_enc"}
	if !slices.Equal(found, known) {
		t.Errorf("columns with stored files or secrets:\n%v\nwant\n%v\nAdd new ones to storedFiles or sealed in backup.go", found, known)
	}
}

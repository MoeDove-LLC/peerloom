package db

import (
	"context"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestMigrateIsAtomicAndIdempotent(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "a b?.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	first, err := Migrate(ctx, d)
	if err != nil || len(first) == 0 {
		t.Fatalf("first run: %v %v", first, err)
	}
	if again, err := Migrate(ctx, d); err != nil || len(again) != 0 {
		t.Fatalf("second run should do nothing: %v %v", again, err)
	}
	bad := fstest.MapFS{"migrations/9999_bad.sql": {Data: []byte("CREATE TABLE half (id INTEGER); SELECT nope FROM missing;")}}
	if _, err := migrate(ctx, d, bad); err == nil {
		t.Fatal("broken migration should fail")
	}
	var n int
	d.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='half'`).Scan(&n)
	if n != 0 {
		t.Fatal("failed migration left a table behind")
	}
	var fk int
	if d.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); fk != 1 {
		t.Fatal("foreign keys are off")
	}
}

// Package db opens the SQLite database and applies schema migrations.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"modernc.org/sqlite"
)

//go:embed migrations/*.sql
var embedded embed.FS

// Open opens the database file, or creates it readable by its owner only.
func Open(path string) (*sql.DB, error) {
	if err := private(path); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	v := url.Values{}
	for _, p := range []string{fmt.Sprintf("busy_timeout(%d)", min(wait, 5*time.Second).Milliseconds()), "journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(ON)"} {
		v.Add("_pragma", p)
	}
	// Take the write lock at BEGIN so read-then-write transactions cannot
	// fail half way through with SQLITE_BUSY.
	v.Set("_txlock", "immediate")
	c, err := sqlite.NewConnector((&url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: v.Encode()}).String())
	if err != nil {
		return nil, err
	}
	d := sql.OpenDB(connector{c, make(gate, 1)})
	if err := d.Ping(); err != nil {
		d.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return d, nil
}

// private creates the file before SQLite does, which would let every account on
// the server read it. The -wal and -shm files get the same rights. An existing
// file keeps its rights, since a backup may depend on them, and is not opened
// here: closing it would release the locks this process has on it.
func private(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		return f.Close()
	}
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	if i, err := os.Stat(path); err == nil && i.Mode().Perm()&0o007 != 0 {
		slog.Warn("every account on this server can read the database; run chmod o= on it", "file", path, "mode", i.Mode().Perm().String())
	}
	return nil
}

func Migrate(ctx context.Context, d *sql.DB) ([]string, error) { return migrate(ctx, d, embedded) }

// MigrateFrom does the same for a database file with a schema of its own.
// src holds the numbered files below migrations/.
func MigrateFrom(ctx context.Context, d *sql.DB, src fs.FS) ([]string, error) {
	return migrate(ctx, d, src)
}

func migrate(ctx context.Context, d *sql.DB, src fs.FS) ([]string, error) {
	if _, err := d.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name TEXT PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))) STRICT`); err != nil {
		return nil, err
	}
	files, err := fs.Glob(src, "migrations/*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var applied []string
	for _, f := range files {
		name := strings.TrimSuffix(strings.TrimPrefix(f, "migrations/"), ".sql")
		done, err := apply(ctx, d, src, f, name)
		if err != nil {
			return applied, fmt.Errorf("migration %s: %w", name, err)
		}
		if done {
			applied = append(applied, name)
		}
	}
	return applied, nil
}

func apply(ctx context.Context, d *sql.DB, src fs.FS, file, name string) (bool, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations WHERE name = ?`, name).Scan(&n); err != nil || n > 0 {
		return false, err
	}
	body, err := fs.ReadFile(src, file)
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, string(body)); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (name) VALUES (?)`, name); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// KeepNumbers makes sure that no member, user or port created from now on gets
// a number that some history already holds; see migration 0032. Only the import
// needs it, because its history names records that never were in this database.
func KeepNumbers(ctx context.Context, tx *sql.Tx) error {
	const held = `SELECT max(number) FROM numbers_held h WHERE number < 2147483648 AND h.name = `
	for _, q := range []string{`UPDATE sqlite_sequence SET seq = max(seq, coalesce((` + held + `sqlite_sequence.name), 0))`,
		`INSERT INTO sqlite_sequence (name, seq) SELECT n.name, (` + held + `n.name) FROM (SELECT DISTINCT name FROM numbers_held WHERE number < 2147483648) n WHERE n.name NOT IN (SELECT name FROM sqlite_sequence)`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

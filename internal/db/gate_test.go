package db

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T) *sql.DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "g.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := d.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, n INTEGER UNIQUE) STRICT`); err != nil {
		t.Fatal(err)
	}
	return d
}

// isBusy asks an error the way internal/httpx does.
func isBusy(err error) bool {
	var b interface{ Busy() bool }
	return errors.As(err, &b) && b.Busy()
}

// Whoever came first writes first, whichever way it writes.
func TestWritersAreServedInOrder(t *testing.T) {
	ctx, d := context.Background(), openTest(t)
	// Opening a connection takes a while, so that is over before the queue forms.
	var conns [12]*sql.Conn
	for i := range conns {
		c, err := d.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		conns[i] = c
	}
	hold, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i, c := range conns {
		wg.Go(func() {
			if i%3 == 0 {
				if _, err := c.ExecContext(ctx, `INSERT INTO t (n) VALUES (?)`, i); err != nil {
					t.Error(err)
				}
				return
			}
			tx, err := c.BeginTx(ctx, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`INSERT INTO t (n) VALUES (?)`, i); err != nil {
				t.Error(err)
			}
			if err := tx.Commit(); err != nil {
				t.Error(err)
			}
		})
		time.Sleep(15 * time.Millisecond) // so that they arrive in this order
	}
	// Readers never wait for a writer.
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	look, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	look.Rollback()
	hold.Rollback()
	wg.Wait()
	rs, err := d.Query(`SELECT n FROM t ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var got []int
	for rs.Next() {
		rs.Scan(&n)
		got = append(got, n)
	}
	if len(got) != 12 || !slices.IsSorted(got) {
		t.Errorf("order: %v", got)
	}
}

func TestWaitingTooLongIsBusy(t *testing.T) {
	was := wait
	wait = 60 * time.Millisecond
	defer func() { wait = was }()
	ctx, d := context.Background(), openTest(t)
	hold, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.BeginTx(ctx, nil); !isBusy(err) {
		t.Errorf("transaction: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO t (n) VALUES (1)`); !isBusy(err) {
		t.Errorf("statement: %v", err)
	}
	// A request that was given up leaves the queue and is not called busy.
	gone, cancel := context.WithCancel(ctx)
	time.AfterFunc(10*time.Millisecond, cancel)
	if _, err := d.BeginTx(gone, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if err := hold.Commit(); err != nil {
		t.Fatal(err)
	}
	// The way is free again, also after errors of every kind.
	for range 3 {
		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO missing VALUES (1)`); err == nil || isBusy(err) {
			t.Error(err)
		}
		tx.Rollback()
		if _, err := d.Exec(`INSERT INTO missing VALUES (1)`); err == nil || isBusy(err) {
			t.Error(err)
		}
	}
	ends, cancel := context.WithCancel(ctx)
	if _, err := d.BeginTx(ends, nil); err != nil {
		t.Fatal(err)
	}
	cancel() // database/sql rolls back by itself
	if _, err := d.Exec(`INSERT INTO t (n) VALUES (1)`); err != nil {
		t.Errorf("after a cancelled transaction: %v", err)
	}
}

// Another process, such as a command on the server, knows nothing of the queue.
func TestLockOfAnotherProcessIsBusy(t *testing.T) {
	was := wait
	wait = 60 * time.Millisecond
	defer func() { wait = was }()
	path := filepath.Join(t.TempDir(), "g.db")
	one, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	two, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer two.Close()
	if _, err := one.Exec(`CREATE TABLE t (n INTEGER) STRICT`); err != nil {
		t.Fatal(err)
	}
	hold, err := one.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Rollback()
	if _, err := two.Begin(); !isBusy(err) {
		t.Errorf("transaction: %v", err)
	}
	if _, err := two.Exec(`INSERT INTO t VALUES (1)`); !isBusy(err) {
		t.Errorf("statement: %v", err)
	}
}

func TestDatabaseFileIsPrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "p.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`CREATE TABLE t (n INTEGER) STRICT`); err != nil {
		t.Fatal(err)
	}
	seen := 0
	filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		seen++
		if i, err := e.Info(); err != nil || i.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", filepath.Base(p), i.Mode(), err)
		}
		return nil
	})
	if seen < 2 {
		t.Errorf("only %d files, the write-ahead log is missing", seen)
	}
	// Somebody may have chosen other rights on purpose, for a backup.
	os.Chmod(path, 0o640)
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	if i, _ := os.Stat(path); i.Mode().Perm() != 0o640 {
		t.Errorf("rights of an existing file changed to %v", i.Mode())
	}
}

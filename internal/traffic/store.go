// Package traffic measures the traffic of switch ports and keeps the history.
//
// Every five minutes the counters of all polled switches are read over SNMP
// (poll.go), turned into rates (rate.go) and added up for members, switches,
// facilities and the rest (layout.go). Longer periods are made from shorter
// ones (rollup.go), so the file stays small while a day in the past remains
// readable for good. It is a database of its own: see migrations.
//
// Size for an exchange with 500 switch ports, 400 of them used by 300 members:
// about 1600 series. TestSize measures the file; docs/conventions.md quotes it.
package traffic

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"

	"peerloom/internal/db"
)

//go:embed migrations/*.sql
var schema embed.FS

// Store is the measurements database.
type Store struct {
	db      *sql.DB
	path    string
	reading sync.Mutex // held while switches are read, so that it never happens twice at once
	summing sync.Mutex // the same for adding up samples
}

// Open opens the file and brings its schema up to date. Nothing else depends on
// it, so a damaged file is put aside under another name instead of keeping the
// server from starting.
func Open(ctx context.Context, path string) (*Store, error) {
	s, err := open(ctx, path)
	if _, no := os.Stat(path + found); err == nil && no == nil {
		// Somebody may have put a good copy in its place since.
		var state string
		if err = s.db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&state); err == nil && state == "ok" {
			return s, os.Remove(path + found)
		}
		s.Close()
		if err == nil {
			err = errDamaged
		}
	}
	if !damaged(err) {
		return s, err
	}
	aside := path + ".damaged-" + time.Now().UTC().Format("20060102-150405")
	slog.Error("the traffic history is damaged; the file is put aside and a new history begins", "file", aside, "err", err)
	if err := os.Rename(path, aside); err != nil {
		return nil, fmt.Errorf("traffic database: %w", err)
	}
	for _, end := range []string{"-wal", "-shm"} { // they belong to the old file
		if err := os.Rename(path+end, aside+end); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("traffic database: %w", err)
		}
	}
	if err := os.Remove(path + found); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("traffic database: %w", err)
	}
	return open(ctx, path)
}

// found ends the name of a file that is written when damage shows while the
// server runs. The next start then looks through the whole history, which takes
// too long to be done every time.
const found = ".damage-found"

var errDamaged = errors.New("damage was found while the server was running")

func damaged(err error) bool {
	const corrupt, notADatabase = 11, 26
	var e *sqlite.Error
	return errors.Is(err, errDamaged) || errors.As(err, &e) && (e.Code()&0xff == corrupt || e.Code()&0xff == notADatabase)
}

// explain adds what to do when the file turns out to be damaged. A part of it
// that is seldom read can be broken without anything showing at the start.
func (s *Store) explain(err error) error {
	if !damaged(err) {
		return err
	}
	if err := os.WriteFile(s.path+found, nil, 0o600); err != nil {
		slog.Error("the traffic history is damaged, which could not be noted for the next start", "err", err)
	}
	return fmt.Errorf("the traffic history is damaged; the next start of the server puts the file aside and begins a new one: %w", err)
}

func open(ctx context.Context, path string) (*Store, error) {
	d, err := db.Open(path)
	if err != nil {
		return nil, err
	}
	if _, err := db.MigrateFrom(ctx, d, schema); err != nil {
		d.Close()
		return nil, fmt.Errorf("traffic database: %w", err)
	}
	return &Store{db: d, path: path}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Step is one resolution that is kept.
type Step struct {
	Seconds int64
	Keep    time.Duration // 0 keeps for good
	table   string
}

const slot = 300 // seconds between two readings

const day = 24 * time.Hour

// Steps from fine to coarse. Each is made from the one before it.
var Steps = []Step{
	{slot, 14 * day, "rates_5m"},
	{1800, 62 * day, "rates_30m"},
	{7200, 400 * day, "rates_2h"},
	{86400, 0, "rates_1d"},
}

// rateColumns are in the order of Rates.
var rateColumns = func() (out []string) {
	for _, c := range []string{"bytes", "packets", "broadcasts", "errors", "discards"} {
		out = append(out, c+"_in", c+"_out")
	}
	return out
}()

func each(columns []string, format string) string {
	out := make([]string, len(columns))
	for i, c := range columns {
		out[i] = strings.ReplaceAll(format, "$", c)
	}
	return strings.Join(out, ", ")
}

// closed is the end of the last period of that length which is over at t.
func closed(t, seconds int64) int64 { return t - t%seconds }

// ids returns the number of each series, and gives one to those that have none.
func ids(ctx context.Context, tx *sql.Tx, want map[Subject]bool) (map[Subject]int64, error) {
	rs, err := tx.QueryContext(ctx, `SELECT id, kind, ref, mark FROM subjects`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := make(map[Subject]int64, len(want))
	for rs.Next() {
		var s Subject
		var id int64
		if err := rs.Scan(&id, &s.Kind, &s.Ref, &s.Mark); err != nil {
			return nil, err
		}
		if want[s] {
			out[s] = id
		}
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	var fresh []Subject
	for s := range want {
		if out[s] == 0 {
			fresh = append(fresh, s)
		}
	}
	slices.SortFunc(fresh, func(a, b Subject) int {
		return strings.Compare(string(a.Kind), string(b.Kind))*4 + int(min(max(a.Ref-b.Ref, -1), 1))
	})
	for _, s := range fresh {
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO subjects (kind, ref, mark) VALUES (?,?,?) RETURNING id`, s.Kind, s.Ref, s.Mark).Scan(&id); err != nil {
			return nil, err
		}
		out[s] = id
	}
	return out, nil
}

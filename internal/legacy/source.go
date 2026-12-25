package legacy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

// column describes one source column. The older system writes its own local
// time into DATETIME and TIMESTAMP columns alike and never tells the server
// which zone that is. The server converts a TIMESTAMP from and to the zone of
// the session, so with the usual zone of the server the text that was written
// comes back, whatever that zone is.
type column struct {
	name  string
	clock bool // filled by the server's own clock; arrives as seconds since 1970
}

// clocked are the columns that no program of the older system writes a time
// into: a trigger and the MAC address collector say NOW() there.
var clocked = map[string]string{"bgp_sessions": "last_seen", "macaddress": "firstseen"}

// source is what the importer needs from a database. Tests use a map.
type source interface {
	tables() map[string][]column
	each(ctx context.Context, table string, fn func([]sql.NullString) error) error
	count(ctx context.Context, table string) (int, error)
}

type mysqlSource struct {
	db      *sql.DB
	conn    *sql.Conn
	name    string
	version string
	table   map[string][]column
	loose   []string // tables outside the snapshot, because their engine has none
}

// openMySQL starts a read-only transaction whose view of the data does not
// change, even while the other system stays in use.
func openMySQL(ctx context.Context, dsn, ca string) (*mysqlSource, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return nil, fmt.Errorf("source address: %w (expected user:password@tcp(host:3306)/database or user@unix(/path/to.sock)/database)", err)
	}
	if cfg.DBName == "" {
		return nil, errors.New("source address: it must end with the database name, as in user@tcp(host:3306)/ixp")
	}
	// Dates arrive as text, because 0000-00-00 has no time.Time equivalent.
	cfg.ParseTime, cfg.MultiStatements = false, false
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	if err := cfg.Apply(mysql.Charset("utf8mb4", "")); err != nil {
		return nil, err
	}
	if ca != "" {
		pem, err := os.ReadFile(ca)
		if err != nil {
			return nil, fmt.Errorf("certificate authority: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("certificate authority: %s holds no certificate", ca)
		}
		cfg.TLS = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, fmt.Errorf("source address: %w", err)
	}
	s := &mysqlSource{db: sql.OpenDB(connector), name: cfg.DBName, table: map[string][]column{}}
	if s.conn, err = s.db.Conn(ctx); err != nil {
		s.close()
		return nil, fmt.Errorf("connect to the source: %w", err)
	}
	for _, q := range []string{
		`SET SESSION net_write_timeout = 3600`, // a slow disk here must not end a long read
		`SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ`,
		`START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY`,
	} {
		if _, err := s.conn.ExecContext(ctx, q); err != nil {
			s.close()
			return nil, fmt.Errorf("prepare the source: %w", err)
		}
	}
	if err := s.introspect(ctx); err != nil {
		s.close()
		return nil, fmt.Errorf("read the source schema: %w", err)
	}
	return s, nil
}

func (s *mysqlSource) introspect(ctx context.Context) error {
	if err := s.conn.QueryRowContext(ctx, `SELECT version()`).Scan(&s.version); err != nil {
		return err
	}
	rs, err := s.conn.QueryContext(ctx, `SELECT c.table_name, c.column_name, coalesce(t.engine, '')
		FROM information_schema.columns c JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = database() AND t.table_type = 'BASE TABLE' ORDER BY c.table_name, c.ordinal_position`)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var table, engine string
		var c column
		if err := rs.Scan(&table, &c.name, &engine); err != nil {
			return err
		}
		c.clock = strings.EqualFold(c.name, clocked[table])
		if s.table[table] == nil && !strings.EqualFold(engine, "InnoDB") {
			s.loose = append(s.loose, table)
		}
		s.table[table] = append(s.table[table], c)
	}
	return rs.Err()
}

func (s *mysqlSource) tables() map[string][]column { return s.table }

func quoted(name string) string { return "`" + strings.ReplaceAll(name, "`", "``") + "`" }

// each streams a table. The callback must not query the source: the snapshot
// lives on one connection, which is busy until the last row was read.
func (s *mysqlSource) each(ctx context.Context, table string, fn func([]sql.NullString) error) error {
	cols := s.table[table]
	names := make([]string, len(cols))
	order := ""
	for i, c := range cols {
		if names[i] = quoted(c.name); c.clock {
			names[i] = "unix_timestamp(" + names[i] + ")"
		}
		if c.name == "id" {
			order = " ORDER BY `id`"
		}
	}
	rs, err := s.conn.QueryContext(ctx, "SELECT "+strings.Join(names, ", ")+" FROM "+quoted(table)+order)
	if err != nil {
		return err
	}
	defer rs.Close()
	values := make([]sql.NullString, len(cols))
	into := make([]any, len(cols))
	for i := range values {
		into[i] = &values[i]
	}
	for rs.Next() {
		if err := rs.Scan(into...); err != nil {
			return err
		}
		if err := fn(values); err != nil {
			return err
		}
	}
	return rs.Err()
}

func (s *mysqlSource) count(ctx context.Context, table string) (n int, err error) {
	return n, s.conn.QueryRowContext(ctx, "SELECT count(*) FROM "+quoted(table)).Scan(&n)
}

func (s *mysqlSource) close() {
	if s.conn != nil {
		// Ending the session rolls the read-only transaction back.
		_ = s.conn.Close()
	}
	_ = s.db.Close()
}

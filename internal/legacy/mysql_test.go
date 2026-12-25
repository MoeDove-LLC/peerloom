package legacy

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// loadInto puts a fixture into a database of its own on a real server, written
// by sessions in the given zone, or in that of the server when it is empty. It
// needs an account that may create databases whose names begin with legacy_test_:
//
//	PEERLOOM_TEST_MYSQL='root@unix(/run/mysqld/mysqld.sock)/' go test ./internal/legacy
func loadInto(t *testing.T, src memory, zone string) (*mysql.Config, func(string, ...any)) {
	t.Helper()
	server := os.Getenv("PEERLOOM_TEST_MYSQL")
	if server == "" {
		t.Skip("PEERLOOM_TEST_MYSQL is not set")
	}
	cfg, err := mysql.ParseDSN(server)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Params = map[string]string{}
	if zone != "" {
		cfg.Params["time_zone"] = zone
	}
	open := func(cfg *mysql.Config) *sql.DB {
		connector, err := mysql.NewConnector(cfg)
		if err != nil {
			t.Fatal(err)
		}
		d := sql.OpenDB(connector)
		d.SetMaxOpenConns(1) // what a statement sets holds for the next one
		return d
	}
	admin := open(cfg.Clone())
	// Several copies of the tests may use one server.
	cfg.DBName = fmt.Sprintf("legacy_test_%d_%d", os.Getpid(), time.Now().UnixNano())
	if _, err := admin.ExecContext(t.Context(), "CREATE DATABASE "+cfg.DBName+" CHARACTER SET utf8mb4"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP DATABASE "+cfg.DBName); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	loose := cfg.Clone() // zero dates need a session that is not strict
	loose.Params = maps.Clone(cfg.Params)
	loose.Params["sql_mode"] = "''"
	d := open(loose)
	t.Cleanup(func() { d.Close() })
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, d := range src.defs {
		cols := strings.ReplaceAll(d.cols, "timestamp", "timestamp NULL DEFAULT NULL")
		exec("CREATE TABLE `" + d.name + "` (" + cols + ") ENGINE=InnoDB")
		for _, r := range d.rows {
			exec("INSERT INTO `"+d.name+"` VALUES (?"+strings.Repeat(",?", len(r)-1)+")", r...)
		}
	}
	return cfg, exec
}

// TestTimesFromServersInAnyZone writes rows the way the older system does: it
// formats the time of its own zone as text and leaves the zone of the session
// alone. One column is filled by the database server with NOW() instead.
func TestTimesFromServersInAnyZone(t *testing.T) {
	src := edgeCases()
	for i, d := range src.defs {
		if slices.Contains([]string{"user_logins", "log", "cust_notes", "macaddress"}, d.name) {
			src.defs[i].rows = nil
		}
	}
	// Summer, winter, and both sides of each change of the clocks in Dublin.
	// The hour that comes twice in autumn is left out: neither system can tell
	// which of the two was meant.
	moments := []string{"2025-07-01T12:00:00Z", "2025-12-25T03:00:00Z", "2025-03-30T00:59:59Z", "2025-03-30T01:00:00Z", "2025-10-25T23:59:59Z", "2025-10-26T01:00:00Z", "2025-10-26T02:00:00Z"}
	for _, x := range []struct{ server, app string }{{"'+00:00'", "Asia/Shanghai"}, {"'+00:00'", "Europe/Dublin"}, {"'+08:00'", "Asia/Shanghai"}, {"'-05:00'", "Europe/Dublin"}, {"'+08:00'", "UTC"}, {"", "Europe/Dublin"}} {
		t.Run(strings.Trim(x.server, "'")+" "+x.app, func(t *testing.T) {
			cfg, exec := loadInto(t, src, x.server)
			zone, err := time.LoadLocation(x.app)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{}
			for i, m := range moments {
				at, err := time.Parse(time.RFC3339, m)
				if err != nil {
					t.Fatal(err)
				}
				local, id := at.In(zone).Format(time.DateTime), i+1
				exec("INSERT INTO user_logins (id, user_id, ip, via, at) VALUES (?, 1, '192.0.2.9', 'Login', ?)", id, local)
				exec("INSERT INTO log (id, user_id, model, model_id, action, message, models, created_at) VALUES (?, 1, 'Customer', 2, 'UPDATED', 'x', '{}', ?)", id, local)
				exec("INSERT INTO cust_notes (id, customer_id, private, title, note, created_at) VALUES (?, 2, 1, 'x', 'x', ?)", id, local)
				exec(fmt.Sprintf("SET timestamp = %d", at.Unix())) // what NOW() returns
				exec("INSERT INTO macaddress (id, virtualinterfaceid, mac, firstseen) VALUES (?, 1, ?, NOW())", id, fmt.Sprintf("00aabbccdd%02x", id))
				want = append(want, fmt.Sprintf("%d|%s|%s|%s|%s", id, m, m, m, m))
			}
			o := target(t)
			o.DSN, o.Zone = cfg.FormatDSN(), x.app
			if _, err := Run(t.Context(), o); err != nil {
				t.Fatal(err)
			}
			expect(t, o.DB, strings.Join(want, "\n"), `SELECT l.id, l.at, a.at, n.created_at, m.first_seen FROM login_events l JOIN audit_log a ON a.id = l.id JOIN member_notes n ON n.id = l.id JOIN learned_macs m ON m.mac = printf('00aabbccdd%02x', l.id) ORDER BY l.id`)
		})
	}
}

package settings

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"peerloom/internal/db"
)

func TestDay(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 11, 30, 0, 0, time.UTC)
	for _, c := range []struct{ stored, day string }{
		{``, "2026-12-24"}, {`{"siteName":"x"}`, "2026-12-24"}, {`{"timeZone":"UTC"}`, "2026-12-24"},
		{`{"timeZone":"Pacific/Auckland"}`, "2026-12-25"}, {`{"timeZone":"Asia/Shanghai"}`, "2026-12-24"},
		{`{"timeZone":"Pacific/Pago_Pago"}`, "2026-12-24"}, {`{"timeZone":"Mars/Olympus"}`, "2026-12-24"},
		{`{"timeZone":8}`, "2026-12-24"}, {`{"timeZone":null}`, "2026-12-24"}, {`{"siteName":8,"timeZone":"Pacific/Auckland"}`, "2026-12-25"}, {`{"timezone":"Pacific/Auckland"}`, "2026-12-24"},
	} {
		if c.stored != "" {
			if _, err := d.Exec(`INSERT INTO settings (key,value) VALUES ('exchange',?1) ON CONFLICT (key) DO UPDATE SET value = ?1`, c.stored); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := Day(ctx, d, now); got != c.day || err != nil {
			t.Errorf("%s: Go says %s %v", c.stored, got, err)
		}
		var got string
		if err := d.QueryRow(`SELECT `+DayAt(`?`), now.Format("2006-01-02T15:04:05Z")).Scan(&got); got != c.day || err != nil {
			t.Errorf("%s: SQL says %s %v", c.stored, got, err)
		}
		before, _ := Day(ctx, d, time.Now())
		err := d.QueryRow(`SELECT ` + Today).Scan(&got)
		if after, _ := Day(ctx, d, time.Now()); err != nil || got != before && got != after {
			t.Errorf("%s: today is %s, not %s: %v", c.stored, got, before, err)
		}
	}
	// A bare date would hide that the caller had already chosen a day itself.
	var got sql.NullString
	if err := d.QueryRow(`SELECT `+DayAt(`?`), "2026-12-24").Scan(&got); err == nil {
		t.Errorf("a date instead of a time gives %v", got)
	}
}

func TestTimeZoneField(t *testing.T) {
	f, ok := find("exchange.timeZone")
	if !ok || f.Kind != TimeZone {
		t.Fatalf("%+v", f)
	}
	for v, want := range map[string]string{`"Asia/Shanghai"`: "", `"UTC"`: "", `" Europe/Dublin "`: "", `"Local"`: "timezone", `"local"`: "timezone", `"GMT+8"`: "timezone", `"../etc/passwd"`: "timezone", `""`: "timezone", `8`: "type"} {
		if got, code := f.check([]byte(v)); code != want {
			t.Errorf("%s: %v %q, want %q", v, got, code, want)
		}
	}
}

// Every calendar date comes from this package. SQLite's own date('now') is the
// day in Greenwich, and a bare format of the clock is the day of the server.
func TestNobodyElseDecidesWhatDayItIs(t *testing.T) {
	own := regexp.MustCompile(`date\('now'|(Now\(\)|tamp\([^()]*(\(\))?\))\[:10\]|[nN]ow(\(\))?(\.UTC\(\)|\.Local\(\))?\.Format\((time\.DateOnly|"2006-01-02")\)`)
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			b, err := os.ReadFile(path)
			for i, line := range strings.Split(string(b), "\n") {
				if own.MatchString(line) && !strings.HasSuffix(line, "// UTC on purpose") {
					t.Errorf("%s:%d: use settings.Day, settings.Today or settings.DayAt", path, i+1)
				}
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

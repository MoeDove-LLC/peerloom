package settings

import (
	"context"
	"path/filepath"
	"testing"

	"peerloom/internal/db"
)

// Whoever names the site has renamed the exchange everywhere, unless the other
// two names are filled in as well.
func TestExchangeNames(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO members (name, short_name, display_name, kind) VALUES ('Old Exchange Ltd', 'old', 'Old IX', 'internal')`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ stored, site, legal, org string }{
		{`{}`, "Old IX", "Old Exchange Ltd", "Old Exchange Ltd"},
		{`{"siteName":"Bay IX"}`, "Bay IX", "Bay IX", "Bay IX"},
		{`{"siteName":"Bay IX","legalName":"Bay Exchange Ltd"}`, "Bay IX", "Bay Exchange Ltd", "Bay IX"},
		{`{"orgName":"Bay Exchange"}`, "Old IX", "Old Exchange Ltd", "Bay Exchange"},
	} {
		if _, err := d.Exec(`INSERT INTO settings (key,value) VALUES ('exchange',?1) ON CONFLICT (key) DO UPDATE SET value = ?1`, c.stored); err != nil {
			t.Fatal(err)
		}
		x, err := ReadExchange(ctx, d)
		if err != nil || x.SiteName != c.site || x.LegalName != c.legal || x.OrgName != c.org {
			t.Errorf("%s: %q, %q, %q %v", c.stored, x.SiteName, x.LegalName, x.OrgName, err)
		}
	}
}

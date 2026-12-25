package legacy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"peerloom/internal/settings"
)

// change sets one column of the row with the given id.
func (m memory) change(t *testing.T, table string, id int, column string, v any) memory {
	t.Helper()
	i := slices.IndexFunc(m.defs, func(d def) bool { return d.name == table })
	at := slices.IndexFunc(strings.Split(m.defs[i].cols, ", "), func(c string) bool { return strings.HasPrefix(c, column+" ") })
	n := slices.IndexFunc(m.defs[i].rows, func(r []any) bool { return r[0] == id })
	if i < 0 || at < 0 || n < 0 {
		t.Fatalf("no %s in row %d of %s", column, id, table)
	}
	rows := slices.Clone(m.defs[i].rows)
	rows[n] = slices.Clone(rows[n])
	rows[n][at] = v
	m.defs[i].rows = rows
	return m
}

// Peerloom asks PeeringDB only where the older system was set up to do so.
func TestPeeringDBComesAlongOnlyWhenSetUp(t *testing.T) {
	for env, want := range map[string]struct{ url, key, stored string }{
		"":                                  {"", "", "0"},
		"IXP_API_PEERING_DB_API_KEY=\n":     {"", "", "0"},
		"IXP_API_PEERING_DB_API_KEY=null\n": {"", "", "0"},
		"IXP_API_PEERING_DB_URL=https://www.peeringdb.com/api\n":                                                   {"", "", "0"}, // what it does anyway
		"IXP_API_PEERING_DB_API_KEY=\"secret-pdb\"\n":                                                              {"-", "secret-pdb", "1"},
		"IXP_API_PEERING_DB_URL=https://pdb.example/api\n":                                                         {"https://pdb.example/api", "", "1"},
		"IXP_API_PEERING_DB_URL=http://pdb.example/api\nexport IXP_API_PEERING_DB_API_KEY='secret-pdb' # mirror\n": {"http://pdb.example/api", "", "1"}, // the key would travel in the clear
	} {
		o := target(t)
		o.Files = oldInstallation(t)
		f, err := os.OpenFile(filepath.Join(o.Files, ".env"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(env)
		f.Close()
		rep := &Report{}
		if err := run(t.Context(), o, edgeCases(), rep); err != nil {
			t.Fatal(err)
		}
		expect(t, o.DB, want.stored, `SELECT count(*) FROM settings WHERE key = 'peeringdb'`)
		if strings.Contains(text(t, rep), "secret-pdb") {
			t.Error("the report shows the key")
		}
		if want.stored == "0" {
			continue
		}
		expect(t, o.DB, "1|"+want.url, `SELECT value->>'enabled', value->>'url' FROM settings WHERE key = 'peeringdb'`)
		sealed := value(t, o.DB, `SELECT coalesce(value->>'apiKeyEnc','') FROM settings WHERE key = 'peeringdb'`)
		if want.key == "" && sealed != "" {
			t.Errorf("%q: stored a key", env)
		} else if got, err := o.Box.Open("settings:peeringdb:apiKey", sealed); want.key != "" && (err != nil || got != want.key) {
			t.Errorf("%q: key %q %v", env, got, err)
		}
		if !strings.Contains(strings.Join(rep.Notes, "\n"), "Lookups in PeeringDB are switched on") {
			t.Errorf("%q: the report does not say that lookups are on", env)
		}
		if told := strings.Contains(strings.Join(rep.Actions, "\n"), "PeeringDB key"); told != strings.Contains(env, "http://") {
			t.Errorf("%q: told about the key %v", env, told)
		}
	}
}

// Sign-in with PeeringDB goes on where it was on, with the same registration.
func TestPeeringDBSignInComesAlong(t *testing.T) {
	const id, secret = "PEERINGDB_OAUTH_CLIENT_ID=abc", `PEERINGDB_OAUTH_CLIENT_SECRET="s3cret pdb"`
	for _, c := range []struct {
		env          []string
		stored, says string
	}{
		{[]string{"AUTH_PEERINGDB_ENABLED=true", id, secret}, "1|abc||s3cret pdb", "stays on. The registration at PeeringDB stays valid only if"},
		{[]string{"AUTH_PEERINGDB_ENABLED=(true)", "AUTH_PEERINGDB_PRIVS=2", id, secret, "PEERINGDB_OAUTH_REDIRECT=https://old.example/auth/login/peeringdb/callback"}, "1|abc|manager|s3cret pdb", "stays on"},
		{[]string{"AUTH_PEERINGDB_ENABLED=true", "AUTH_PEERINGDB_PRIVS=3", id, secret}, "1|abc||s3cret pdb", "stays on"}, // the older system took 1 then
		{[]string{"AUTH_PEERINGDB_ENABLED=false", id, secret}, "|abc||s3cret pdb", "stays off"},
		{[]string{"AUTH_PEERINGDB_ENABLED=true", id}, "|abc||", "is missing in .env"},
		{[]string{"AUTH_PEERINGDB_ENABLED=true", "PEERINGDB_OAUTH_CLIENT_ID=null", secret}, "|||s3cret pdb", "is missing in .env"},
		{[]string{"APP_TIMEZONE=UTC"}, "", "stays off"},
		{nil, "", "Sign-in with PeeringDB is off, because"},
	} {
		o, out := moveWith(t, edgeCases(), c.env...)
		got := value(t, o.DB, `SELECT coalesce(value->>'signIn','') || '|' || coalesce(value->>'clientId','') || '|' || coalesce(value->>'newPeople','') || '|' FROM settings WHERE key = 'peeringdb'`)
		if key, err := settings.OpenSecret(t.Context(), o.DB, o.Box, "peeringdb.clientSecret"); err != nil {
			t.Error(err)
		} else if got+key != c.stored {
			t.Errorf("%v: %q, want %q", c.env, got+key, c.stored)
		}
		expect(t, o.DB, "0", `SELECT count(*) FROM settings WHERE key = 'peeringdb' AND value->>'enabled'`) // lookups are another matter
		if !strings.Contains(out, c.says) || strings.Contains(out, "s3cret") {
			t.Errorf("%v: the report does not say %q, or it says the secret\n%s", c.env, c.says, out)
		}
	}

	// Accounts that this sign-in had created go on following name and address.
	src := edgeCases()
	i := slices.IndexFunc(src.defs, func(d def) bool { return d.name == "user" })
	src.defs = slices.Clone(src.defs)
	src.defs[i].cols += ", creator varchar(255)"
	rows := slices.Clone(src.defs[i].rows)
	for n, creator := range []any{"OAuth-PeeringDB", "OAuth-PeeringDB", "OAuth-PeeringDB", nil} { // only the second has a number of its own
		rows[n] = append(slices.Clone(rows[n]), creator)
	}
	src.defs[i].rows = rows
	// Its history does not tell a password from PeeringDB.
	i = slices.IndexFunc(src.defs, func(d def) bool { return d.name == "user_logins" })
	src.defs[i].rows = [][]any{{1, nil, 1, "192.0.2.9", "Login", "2022-07-01 12:00:00"}, {2, nil, 2, "192.0.2.9", "Login", "2022-07-01 12:00:00"}, {3, nil, 2, "192.0.2.9", "SwitchCustomer", "2022-07-01 12:00:00"}}
	o, _ := moveWith(t, src, "APP_TIMEZONE=UTC")
	expect(t, o.DB, "admin|0\nbob|1\ncarol|0", `SELECT username, follows_peeringdb FROM users ORDER BY id`)
	expect(t, o.DB, "admin|password\nbob|unknown\nbob|switched", `SELECT username, method FROM login_events e JOIN users u ON u.id = e.user_id ORDER BY e.id`)
}

// Names hold one line here. Notes keep theirs.
func TestLineBreaksInNames(t *testing.T) {
	o := target(t)
	o.Files = oldInstallation(t)
	src := edgeCases().change(t, "cust", 2, "name", "Alpha\r\nBcc: evil@example.org").change(t, "cust", 2, "abbreviatedName", "Al\tpha").change(t, "user", 1, "name", "Ad\x1b[31mmin").
		change(t, "patch_panel_port", 42, "notes", "first\nsecond")
	rep := &Report{}
	if err := run(t.Context(), o, src, rep); err != nil {
		t.Fatal(err)
	}
	expect(t, o.DB, "Alpha Bcc: evil@example.org|Al pha", `SELECT name, display_name FROM members WHERE id = 2`)
	expect(t, o.DB, "Ad [31mmin", `SELECT name FROM users WHERE id = 1`)
	expect(t, o.DB, "1", `SELECT count(*) FROM patch_ports WHERE id = 42 AND notes = 'first'||char(10)||'second'`)
	if want := "cust: 1 × line breaks or control characters in name were replaced by spaces (2)"; !strings.Contains(text(t, rep), want) {
		t.Errorf("the report does not say %q\n%s", want, text(t, rep))
	}
}

// Old passwords are compared with the rules at the first sign-in, so whoever
// imports has to be ready for the people who are sent for a new one.
func TestReportSaysWhatHappensToWeakPasswords(t *testing.T) {
	rep := &Report{}
	if err := run(t.Context(), target(t), edgeCases(), rep); err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(rep.Actions, "\n"); !strings.Contains(all, "fewer than 12 characters") || !strings.Contains(all, "sudo peerloom-run user set-password NAME") {
		t.Errorf("to do: %q", rep.Actions)
	}
}

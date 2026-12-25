package db

import (
	"testing"
	"testing/fstest"
)

// Imports from before the mailing lists left what people had joined among their
// preferences.
func TestMailingListsFromPreferences(t *testing.T) {
	old := fstest.MapFS{}
	all, err := embedded.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		if f.Name() < "0041" {
			b, _ := embedded.ReadFile("migrations/" + f.Name())
			old["migrations/"+f.Name()] = &fstest.MapFile{Data: b}
		}
	}
	d := migrated(t, old)
	if _, err := d.Exec(`INSERT INTO users (id,username,email,prefs) VALUES (1,'a','a@example.net','{"mailingLists":["News","tech","Dev Ops"],"noteMail":"all"}'),(2,'b','b@example.net','{"mailingLists":["news","-rf x"]}'),(3,'c','c@example.net','{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{
		`SELECT group_concat(l.handle || ' ' || l.name || ' ' || a.user_id || a.wanted, ', ' ORDER BY l.handle, a.user_id) FROM mailing_lists l JOIN mailing_list_answers a ON a.list_id = l.id`: "dev-ops dev-ops 11, news news 11, news news 21, tech tech 11",
		`SELECT group_concat(prefs, ' ' ORDER BY id) FROM users`:   `{"noteMail":"all"} {} {}`,
		`SELECT group_concat(version, ' ' ORDER BY id) FROM users`: "1 1 1", // nothing that a form shows
	} {
		var got string
		if err := d.QueryRow(q).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", q, got, err, want)
		}
	}
	healthy(t, d)
}

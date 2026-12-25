package oui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"peerloom/internal/db"
)

const sample = "OUI/MA-L                                                    Organization\n" +
	"00-11-22   (hex)\t\tExample Systems\n001122     (base 16)\t\tExample Systems  \r\n\t\t\t\t1 Street\n\nAABBCC     (base 16)\t\tOther & Sons\n"

func TestList(t *testing.T) {
	ctx := context.Background()
	body, status := sample, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status); w.Write([]byte(body)) }))
	defer srv.Close()
	list, err := Fetch(ctx, srv.URL)
	if err != nil || len(list) != 2 || list["001122"] != "Example Systems" || list["aabbcc"] != "Other & Sons" {
		t.Fatalf("%v %v", list, err)
	}
	d, err := db.Open(filepath.Join(t.TempDir(), "o.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	db.Migrate(ctx, d)
	save := func(list map[string]string, replace bool) string {
		tx, _ := d.Begin()
		if err := Store(ctx, tx, list, replace); err != nil {
			t.Fatal(err)
		}
		tx.Commit()
		var all string
		d.QueryRow(`SELECT group_concat(prefix || '=' || organisation, ',' ORDER BY prefix) FROM oui`).Scan(&all)
		return all
	}
	if got := save(list, false); got != "001122=Example Systems,aabbcc=Other & Sons" {
		t.Error(got)
	}
	if got := save(map[string]string{"001122": "Renamed"}, false); got != "001122=Renamed,aabbcc=Other & Sons" {
		t.Errorf("update keeps the rest: %s", got)
	}
	if got := save(map[string]string{"001122": "Only"}, true); got != "001122=Only" {
		t.Errorf("replace drops the rest: %s", got)
	}
	status = 503
	if _, err := Fetch(ctx, srv.URL); err == nil {
		t.Error("a server error must not look like a list")
	}
	status, body = 200, "<html>maintenance</html>"
	if _, err := Fetch(ctx, srv.URL); err == nil || !strings.Contains(err.Error(), "no vendor prefixes") {
		t.Errorf("a web page is not a list: %v", err)
	}
}

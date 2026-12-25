package server

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/config"
	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/identity"
)

var update = flag.Bool("update", false, "write testdata/access.txt again")

// TestAccess lists the lowest role that every address asks for and compares it
// with testdata/access.txt. A new or changed line there deserves a second
// look. The handlers are not run: "public" ones check more by themselves.
func TestAccess(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{9}, 32))
	id := &identity.HTTP{Service: &identity.Service{DB: d, Box: box}}
	if err := id.Bootstrap(t.Context(), "Test IX", "operator", "op@example.net", "test password one", identity.Locale{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (2,'Example Net','example','Example','full',64500);
		INSERT INTO users (id,username,email,password_hash) SELECT 2,'manager','m@example.net',password_hash FROM users WHERE id=1; INSERT INTO users (id,username,email,password_hash) SELECT 3,'viewer','v@example.net',password_hash FROM users WHERE id=1;
		INSERT INTO memberships (user_id,member_id,role) VALUES (2,2,'manager'),(3,2,'viewer')`); err != nil {
		t.Fatal(err)
	}
	roles := []string{"public", "viewer", "manager", "operator"}
	cookie := map[string]*http.Cookie{}
	for _, u := range roles[1:] {
		token, _, err := id.Login(t.Context(), identity.Attempt{Username: u, Password: "test password one", IP: "192.0.2.1"})
		if err != nil {
			t.Fatal(err)
		}
		cookie[u] = &http.Cookie{Name: "peerloom", Value: token}
	}
	routes := (&Server{Cfg: config.Config{DataDir: t.TempDir()}, DB: d, Box: box, ID: id, UI: fstest.MapFS{"index.html": {}}}).Routes().(chi.Routes)

	methods := map[string][]string{} // by role and address
	err = chi.Walk(routes, func(method, route string, _ http.Handler, wrap ...func(http.Handler) http.Handler) error {
		lowest, open := "nobody", false
		for _, u := range roles {
			reached := false
			var h http.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })
			for _, w := range slices.Backward(wrap) {
				h = w(h)
			}
			at := chi.NewRouteContext() // the router would add it
			at.Routes = routes
			r := httptest.NewRequest(method, "/x", nil).WithContext(context.WithValue(t.Context(), chi.RouteCtxKey, at))
			if c := cookie[u]; c != nil {
				r.AddCookie(c)
			}
			h.ServeHTTP(httptest.NewRecorder(), r)
			switch {
			case reached && !open:
				lowest, open = u, true
			case !reached && open:
				t.Errorf("%s %s lets %s in but not %s", method, route, lowest, u)
			}
		}
		key := fmt.Sprintf("%-8s %%-6s %s\n", lowest, route)
		methods[key] = append(methods[key], method)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for key, all := range methods {
		if slices.Contains(all, "TRACE") {
			all = []string{"any"} // nobody registers that one by itself
		}
		for _, m := range all {
			lines = append(lines, fmt.Sprintf(key, m))
		}
	}
	slices.Sort(lines)
	got := strings.Join(lines, "")
	const file = "testdata/access.txt"
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if !strings.Contains(string(want), l) {
			t.Errorf("not in %s: %s", file, strings.TrimSpace(l))
		}
	}
	for l := range strings.Lines(string(want)) {
		if !strings.Contains(got, l) {
			t.Errorf("only in %s: %s", file, strings.TrimSpace(l))
		}
	}
}

// Every job shows up on the background jobs page, so it needs a name there.
func TestJobsHaveNames(t *testing.T) {
	for _, language := range []string{"en", "zh"} {
		raw, err := os.ReadFile("../../web/src/locales/parts/platform." + language + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var texts struct {
			Platform struct{ Job, JobAbout map[string]string }
		}
		if err := json.Unmarshal(raw, &texts); err != nil {
			t.Fatal(err)
		}
		jobs := (&Server{}).API().Jobs()
		for _, j := range jobs {
			if texts.Platform.Job[j.Name] == "" || texts.Platform.JobAbout[j.Name] == "" {
				t.Errorf("%s: job %q has no text", language, j.Name)
			}
		}
		if len(texts.Platform.Job) != len(jobs) {
			t.Errorf("%s: %d jobs but %d names", language, len(jobs), len(texts.Platform.Job))
		}
	}
}

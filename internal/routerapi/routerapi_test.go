package routerapi

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/db"
)

func TestUpdateContract(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'L',1,'l');
		INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software) VALUES (1,'rs1',1,4,'server','1','1','192.0.2.1','192.0.2.1',65500,'bird2'),(2,'rs2',1,4,'server','2','2','192.0.2.2','192.0.2.2',65500,'bird2'),(3,'old',1,4,'server','3','3','192.0.2.3','192.0.2.3',65500,'bird1');
		UPDATE routers SET pair_id = 2 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := chi.NewRouter()
	(&API{DB: d, Now: func() time.Time { return clock }}).Mount(r)
	call := func(method, path string) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	expect := func(step, method, path string, status int, body string) {
		t.Helper()
		if c, b := call(method, path); c != status || !strings.Contains(b, body) {
			t.Errorf("%s: got %d %q", step, c, b)
		}
	}
	expect("nothing stale yet", "GET", "/updated-before/60", 200, "[]")
	// Deployed scripts compare the empty answer with the two characters "[]",
	// so not even a line break may follow.
	for _, path := range []string{"/updated-before/60", "/locked-longer-than/60"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if got := w.Body.String(); w.Code != 200 || got != "[]" || w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %q %s", path, w.Code, got, w.Header().Get("Content-Type"))
		}
	}
	expect("unknown handle", "POST", "/get-update-lock/nope", 404, "Unknown router handle")
	expect("first lock", "POST", "/get-update-lock/rs1", 200, `"last_update_started":"2026-01-02T03:04:05+00:00"`)
	expect("already locked", "POST", "/get-update-lock/rs1", 423, "Router not available for update")
	expect("pair blocked although only rs1 names it", "POST", "/get-update-lock/rs2", 423, "not available")
	clock = clock.Add(3 * time.Hour)
	expect("stuck lock reported", "GET", "/locked-longer-than/7200", 200, `"rs1"`)
	expect("release", "POST", "/release-update-lock/rs1", 200, `"last_update_started":null`)
	expect("no stuck locks", "GET", "/locked-longer-than/7200", 200, "[]")
	expect("pair may go now", "POST", "/get-update-lock/rs2", 200, "")
	expect("finished", "POST", "/updated/rs2", 200, `"last_updated_unix":1767333845`)
	expect("lock again in the same instant", "POST", "/get-update-lock/rs2", 200, "")
	expect("and it really is held", "POST", "/get-update-lock/rs1", 423, "")
	expect("finish again", "POST", "/updated/rs2", 200, "")
	d.Exec(`UPDATE routers SET paused = 1 WHERE id = 1`)
	expect("paused", "POST", "/get-update-lock/rs1", 423, "")
	expect("config still readable while paused", "GET", "/gen-config/rs1", 200, "END_OF_CONFIG_MARKER_FOR_rs1")
	expect("unsupported software explains itself", "GET", "/gen-config/old", 422, "BIRD 2.14")
	expect("bad number", "GET", "/updated-before/-5", 404, "")

	d.Exec(`UPDATE routers SET paused = 0, update_started_at = NULL, updated_at = NULL`)
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for i := range 16 {
		wg.Go(func() {
			if c, _ := call("POST", []string{"/get-update-lock/rs1", "/get-update-lock/rs2"}[i%2]); c == 200 {
				mu.Lock()
				won++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Errorf("%d routers of one pair got the lock at once", won)
	}
}

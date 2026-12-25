package routerops

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/identity"
	"peerloom/internal/routerapi"
)

func TestCompare(t *testing.T) {
	text := func(l []string) string { return strings.Join(l, "\n") + "\n" }
	r := rand.New(rand.NewPCG(1, 2))
	for n := range 400 {
		a := make([]string, r.IntN(60))
		for i := range a {
			a[i] = fmt.Sprint(r.IntN(8)) // few distinct lines, so runs repeat
		}
		b := slices.Clone(a)
		for range r.IntN(12) {
			if at := r.IntN(len(b) + 1); r.IntN(2) == 0 || at == len(b) {
				b = slices.Insert(b, at, fmt.Sprint(r.IntN(8)))
			} else {
				b = slices.Delete(b, at, at+1)
			}
		}
		if len(a) == 0 || len(b) == 0 {
			continue
		}
		d := Compare(text(a), text(b))
		// Replaying the hunks on a must give b.
		var got []string
		next, added, removed := 0, 0, 0
		for _, h := range d.Hunks {
			for _, l := range h {
				if l.Op != "+" {
					got = append(got, a[next:l.Old-1]...)
					next = l.Old
					if a[l.Old-1] != l.Text {
						t.Fatalf("case %d: old line %d is %q, not %q", n, l.Old, a[l.Old-1], l.Text)
					}
				}
				switch l.Op {
				case "+":
					added++
				case "-":
					removed++
					continue
				}
				if b[l.New-1] != l.Text {
					t.Fatalf("case %d: new line %d is %q, not %q", n, l.New, b[l.New-1], l.Text)
				}
				got = append(got, l.Text)
			}
		}
		got = append(got, a[next:]...)
		if !slices.Equal(got, b) || added != d.Added || removed != d.Removed {
			t.Fatalf("case %d: replay of %v on %v gave %v", n, d, a, got)
		}
	}
	d := Compare("a\npassword \"one\";\nb\n# Generated: 1\n", "a\npassword \"two\";\nb\n# Generated: 2\n")
	if d.Added != 1 || d.Removed != 1 || strings.Contains(fmt.Sprint(d), "two") || strings.Contains(fmt.Sprint(d), "one") {
		t.Errorf("a changed password shows without its value: %+v", d)
	}
	if d := Compare("x\n# Generated: 1\n", "x\n# Generated: 2\n"); len(d.Hunks) != 0 {
		t.Errorf("the time of generation is not a change: %+v", d)
	}
	var old, cur []string
	for i := range 30000 {
		old, cur = append(old, fmt.Sprint("old ", i)), append(cur, fmt.Sprint("new ", i))
	}
	began := time.Now()
	if d := Compare(text(old), text(cur)); !d.Truncated || d.Added != 30000 || d.Removed != 30000 || time.Since(began) > 5*time.Second {
		t.Errorf("texts with nothing in common: %d+ %d- %v in %s", d.Added, d.Removed, d.Truncated, time.Since(began))
	}
}

type host struct {
	t        *testing.T
	db       *sql.DB
	box      *crypt.Box
	url      string
	dir, key string
	breakIt  atomic.Bool  // serve a config the fake BIRD refuses
	cut      atomic.Bool  // serve only half of it
	deadly   atomic.Bool  // serve a config that BIRD accepts and then dies of
	outage   atomic.Int32 // answer 503 to this many requests after a lock was given
	local    atomic.Int64 // listen on this port of the loopback address instead
	conf     string       // CONF_DIR and RUN_DIR; dir unless a test changes them
	run_     string
	logs     string // where the config says that BIRD should log
}

// newHost runs the real contract over HTTP and prepares a router host's files.
func newHost(t *testing.T) *host {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "o.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{5}, 32))
	id := &identity.HTTP{Service: &identity.Service{DB: d, Box: box}}
	if err := id.Bootstrap(ctx, "IX", "op", "op@example.net", "test password one", identity.Locale{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'L',1,'l');
		INSERT INTO routers (id,handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software) VALUES (1,'rs1-v4',1,4,'server','1','1','192.0.2.1','192.0.2.1',65500,'bird2'),(2,'rs2-v4',1,4,'server','2','2','192.0.2.2','192.0.2.2',65500,'bird2');
		UPDATE routers SET pair_id = 3 - id;
		INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (9,'Net','net','Net','full',64500); INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,1,4,'192.0.2.9',randomblob(16));
		INSERT INTO ports (id,member_id) VALUES (1,9); INSERT INTO port_links (port_id,state) VALUES (1,'connected')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,rs_client,ipv4_md5_enc) VALUES (1,1,1,1,1,1,?)`, box.Seal("port_vlan:1:ipv4_md5", "s3cret")); err != nil {
		t.Fatal(err)
	}
	key, err := id.CreateKey(ctx, 1, "router", time.Now().Add(time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &host{t: t, db: d, box: box, dir: t.TempDir(), key: key}
	h.conf, h.run_, h.logs = h.dir, h.dir, h.dir
	rec := &Recorder{DB: d, Box: box, ClientIP: id.ClientIP}
	r := chi.NewRouter()
	r.Route("/admin/api/v4/router", func(r chi.Router) {
		r.Use(id.Load, id.LoadKey, identity.Require(identity.Operator), rec.Record)
		(&routerapi.API{DB: d, Box: box}).Mount(r)
		rec.Mount(r)
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b := httptest.NewRecorder()
		if !strings.Contains(req.URL.Path, "get-update-lock") && h.outage.Add(-1) >= 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		r.ServeHTTP(b, req)
		body := b.Body.String()
		if strings.Contains(req.URL.Path, "gen-config") && b.Code == 200 {
			body = strings.ReplaceAll(strings.ReplaceAll(body, "/var/log/bird/", h.logs+"/"), "log syslog", "# log syslog")
			if h.breakIt.Load() {
				body = "BROKEN;\n" + body
			}
			if h.cut.Load() {
				body = body[:len(body)/2]
			}
			if port := h.local.Load(); port != 0 {
				body = strings.ReplaceAll(body, "local LOCAL_IP as LOCAL_AS;", fmt.Sprintf("local 127.0.0.1 port %d as LOCAL_AS; multihop;", port))
			}
			if h.deadly.Load() {
				// The fake BIRD looks for the comment, BIRD 3 crashes on the key.
				body = strings.Replace(body, "\nlog ", "\ntimeformat base iso long; # DEADLY\nlog ", 1)
				body = strings.ReplaceAll(body, "s3cret", strings.Repeat("k", 81))
			}
		}
		w.WriteHeader(b.Code)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	h.url = srv.URL
	h.write("key", key+"\n", 0o600)
	h.write("update.sh", Script, 0o755)
	// The stand-ins keep a copy of the config that BIRD has loaded in the file
	// loaded. Files named refuse, kill, flap, taken and dying make them misbehave.
	h.write("bird", `#!/bin/sh
cd `+h.dir+`
echo "bird $*" >>calls
case $1 in
  -p) echo "$3:9:9 Missing authentication option, assuming MD5" >&2
    if grep -q '^BROKEN' "$3"; then echo "$3:1:1 syntax error" >&2; exit 1; fi; exit ;;
esac
[ ! -f running ] || { echo "I found another BIRD running" >&2; exit 1; }
log=$(sed -n 's/^log "\(.*\)" all;/\1/p' "$2"); : >>"$log" || { echo "Cannot open new log file" >&2; exit 1; }
: >"$4" || exit 1
[ ! -f nostart ] || { echo "cannot start" >&2; exit 1; }
cp "$2" loaded; echo "$2" >running
! grep -q DEADLY "$2" || cat delay >dying
`, 0o755)
	h.write("birdc", `#!/bin/sh
cd `+h.dir+`
echo "birdc $3 $4" >>calls
[ -f running ] || { echo "Unable to connect to server control socket" >&2; exit 1; }
[ ! -f hung ] || exit 124 # what timeout answers
case "$3 $4" in
  "show status") if [ -s dying ]; then sed 1d dying >dying.new; mv dying.new dying; elif [ -f dying ]; then rm dying running; exit 1; fi ;;
  "show protocols") is=up up=Established
    if [ -s flap ]; then up=Active; sed 1d flap >flap.new; mv flap.new flap; fi
    if [ -f taken ]; then is=down up="Error: No listening socket"; fi
    echo "pb_0001_as64500 BGP --- $is 2026-01-01 00:00:00 $up" ;;
  configure*)
    # Without a name, BIRD reads the file again that it was started with.
    file=$(cat running); echo "Reading configuration from $file"
    [ "$4" != check ] || { echo "Configuration OK"; exit; }
    if [ -f kill ]; then rm kill; kill -9 "$(cat pid)"; exit; fi
    if [ -f refuse ]; then rm refuse; echo "out of memory"; exit; fi
    [ -z "$4" ] || file=$(echo "$4" | sed -n 's/^"\(.*\)"$/\1/p')
    cp "$file" loaded; ! grep -q DEADLY loaded || cat delay >dying
    [ ! -f flaps ] || mv flaps flap
    echo "Reconfigured" ;;
  down*) rm running; echo "Shutdown requested" ;;
esac
`, 0o755)
	h.write("delay", "1\n", 0o600) // how many times BIRD answers before it dies of a DEADLY config
	h.settings(h.dir+"/bird", h.dir+"/birdc")
	return h
}

func (h *host) settings(bird, birdc string) {
	h.write("conf", fmt.Sprintf("PEERLOOM_URL=%s/\nPEERLOOM_KEY_FILE=%s/key\nBIRD=%s\nBIRDC=%s\nCONF_DIR=%s\nRUN_DIR=%s\nRETRIES=3\nRETRY_WAIT=0\nSETTLE_TIME=2\nSESSION_TIME=5\n", h.url, h.dir, bird, birdc, h.conf, h.run_), 0o600)
}

func (h *host) write(name, body string, mode os.FileMode) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, name), []byte(body), mode); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) has(name string) bool {
	_, err := os.Stat(filepath.Join(h.dir, name))
	return err == nil
}

func (h *host) run(args ...string) (string, int) {
	h.t.Helper()
	os.Remove(filepath.Join(h.dir, "calls"))
	cmd := exec.Command("sh", append([]string{"-c", `echo $$ >"$0/pid"; exec sh "$0/update.sh" -c "$0/conf" "$@"`, h.dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		h.t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func (h *host) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(h.dir, name))
	return string(b)
}

func (h *host) calls() string { return h.read("calls") }

func (h *host) want(step, q, want string) {
	h.t.Helper()
	var got sql.NullString
	if err := h.db.QueryRow(q).Scan(&got); err != nil {
		h.t.Fatal(err)
	}
	if got.String != want {
		h.t.Errorf("%s: got %q, want %q", step, got.String, want)
	}
}

const (
	locked   = `SELECT update_started_at IS NOT NULL AND (updated_at IS NULL OR update_started_at > updated_at) FROM routers WHERE id = 1`
	versions = `SELECT count(*) || '/' || count(applied_at) FROM router_configs WHERE router_id = 1`
	reported = `SELECT last_error_stage || ': ' || last_error FROM routers WHERE id = 1`
)

func (h *host) expect(step, out string, code, wantCode int, words ...string) {
	h.t.Helper()
	for _, w := range words {
		if !strings.Contains(out, w) {
			h.t.Errorf("%s: %q is missing from:\n%s", step, w, out)
		}
	}
	if code != wantCode {
		h.t.Errorf("%s: exit %d, want %d:\n%s", step, code, wantCode, out)
	}
	if strings.Contains(out, h.key) || strings.Contains(out, "s3cret") {
		h.t.Errorf("%s: a secret was printed:\n%s", step, out)
	}
}

func TestScript(t *testing.T) {
	h := newHost(t)
	out, code := h.run("rs1-v4")
	h.expect("first run starts BIRD", out, code, 0, "updated")
	if c := h.calls(); !strings.Contains(c, "bird -c") {
		t.Errorf("calls:\n%s", c)
	}
	h.want("lock returned", locked, "0")
	h.want("fetched and applied", versions, "1/1")
	if st, _ := os.Stat(filepath.Join(h.dir, "bird-rs1-v4.conf")); st == nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the config holds passwords and must be private: %v", st)
	}

	out, code = h.run("rs1-v4")
	h.expect("nothing changed", out, code, 0, "already current")
	if strings.Contains(h.calls(), "configure") {
		t.Errorf("reloaded without a change:\n%s", h.calls())
	}
	h.want("same text stored once", versions, "1/1")
	out, code = h.run("-f", "rs1-v4")
	h.expect("forced", out, code, 0, "updated")

	h.db.Exec(`UPDATE routers SET paused = 1 WHERE id = 1`)
	out, code = h.run("rs1-v4", "rs2-v4")
	h.expect("a paused router does not stop the next one", out, code, 0, "rs1-v4: busy or paused", "rs2-v4: updated")
	h.db.Exec(`UPDATE routers SET paused = 0`)

	h.cut.Store(true)
	out, code = h.run("rs1-v4")
	h.expect("half a file", out, code, 1, "incomplete")
	h.want("nothing reached BIRD, so the lock is free", locked, "0")
	h.cut.Store(false)

	h.breakIt.Store(true)
	out, code = h.run("rs1-v4")
	h.expect("refused by BIRD", out, code, 1, "BIRD refused", "syntax error")
	h.want("the lock stays", locked, "1")
	h.want("the reason reaches the operator", `SELECT last_error_stage || (last_error LIKE '%syntax error%') FROM routers WHERE id = 1`, "check1")
	h.want("the lock holder is known", `SELECT lock_by FROM routers WHERE id = 1`, "127.0.0.1")
	if b, _ := os.ReadFile(filepath.Join(h.dir, "bird-rs1-v4.conf")); strings.Contains(string(b), "BROKEN") {
		t.Error("the live config was replaced by one that BIRD refused")
	}
	h.breakIt.Store(false)
	out, code = h.run("rs2-v4")
	h.expect("the pair is protected", out, code, 0, "busy")

	h.db.Exec(`UPDATE routers SET update_started_at = updated_at, asn = 65400`)
	h.write("refuse", "", 0o600)
	out, code = h.run("rs1-v4")
	h.expect("reload fails", out, code, 1, "did not load; the previous one is running again")
	h.want("not reported as updated", locked, "1")
	h.want("the applied version is still the old one", `SELECT count(*) FROM router_configs WHERE router_id = 1 AND applied_at IS NULL`, "1")
	if b, _ := os.ReadFile(filepath.Join(h.dir, "bird-rs1-v4.conf")); !strings.Contains(string(b), "LOCAL_AS = 65500") {
		t.Error("the previous config was not restored")
	}
	h.db.Exec(`UPDATE routers SET update_started_at = updated_at`)
	out, code = h.run("rs1-v4")
	h.expect("next run", out, code, 0, "updated")
	h.want("the old failure is cleared", reported, "")

	h.db.Exec(`UPDATE routers SET software = 'bird1' WHERE id = 1`)
	out, code = h.run("rs1-v4")
	h.expect("Peerloom cannot generate it", out, code, 1, "HTTP 422", "BIRD 2.14")
	h.want("lock returned", locked, "0")
	for _, bad := range []string{"../etc", "RS1", "a b", "nope"} {
		out, code = h.run(bad)
		h.expect("handle "+bad, out, code, 1)
	}
	if out, code = h.run(); code != 2 || !strings.Contains(out, "Usage") {
		t.Errorf("no handle: %d %s", code, out)
	}
	h.write("key", "plm_wrong", 0o600)
	out, code = h.run("rs2-v4")
	h.expect("wrong key", out, code, 1, "HTTP 401")
}

func TestRecorder(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	call := func(method, path, key, body string) int {
		req, _ := http.NewRequest(method, h.url+"/admin/api/v4/router/"+path, strings.NewReader(body))
		if key != "" {
			req.Header.Set("X-IXP-Manager-API-Key", key)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if c := call("POST", "update-failed/rs1-v4?stage=check", "", "x"); c != 401 {
		t.Errorf("anonymous report: %d", c)
	}
	if c := call("POST", "update-failed/rs1-v4?stage=other", h.key, "x"); c != 422 {
		t.Errorf("unknown stage: %d", c)
	}
	if c := call("POST", "update-failed/nope?stage=check", h.key, "x"); c != 404 {
		t.Errorf("unknown router: %d", c)
	}
	if c := call("POST", "update-failed/rs1-v4?stage=check", h.key, "line 1\x1b[31m\n  password \"s3cret\";\n"+strings.Repeat("x", 20000)); c != 204 {
		t.Errorf("report: %d", c)
	}
	h.want("cleaned, masked and cut", `SELECT (last_error LIKE 'line 1[31m%') || (last_error LIKE '%s3cret%') || (length(last_error) < 8200) FROM routers WHERE id = 1`, "101")
	if c := call("GET", "update-script", h.key, ""); c != 200 {
		t.Errorf("script: %d", c)
	}

	// Many versions: only the newest and the one in use stay.
	rec := &Recorder{DB: h.db, Box: h.box}
	for i := range keepVersions + 5 {
		if err := rec.Fetched(ctx, "rs1-v4", fmt.Sprintf("# Generated: %d\nversion %d password \"p\";\n", i, i)); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := rec.applied(ctx, "rs1-v4"); err != nil {
				t.Fatal(err)
			}
		}
	}
	h.want("versions kept", versions, fmt.Sprintf("%d/1", keepVersions+1))
	v, err := Applied(ctx, h.db, h.box, 1)
	if err != nil || v == nil || !strings.Contains(v.Body, "version 1 ") {
		t.Errorf("applied: %+v %v", v, err)
	}
	h.want("sealed at rest", `SELECT count(*) FROM router_configs WHERE body_enc NOT LIKE 'v1:%'`, "0")
	if v, err := Latest(ctx, h.db, h.box, 2); v != nil || err != nil {
		t.Errorf("another router has none: %+v %v", v, err)
	}
	other, _ := crypt.NewBox(bytes.Repeat([]byte{6}, 32))
	if err := (&Recorder{DB: h.db, Box: other}).Fetched(ctx, "rs1-v4", "after a change of key\n"); err != nil {
		t.Errorf("a lost key must not stop recording: %v", err)
	}
	if n := Sessions("protocol bgp pb_0001_as64500 {\n  description \"AS64500 - Net\";\n}\n"); n["pb_0001_as64500"] != "AS64500 - Net" {
		t.Errorf("sessions: %v", n)
	}
	if err := rec.Fetched(ctx, "nope", "x"); err == nil {
		t.Error("an unknown router should be an error")
	}
}

// loads checks which config the stand-in for BIRD runs, by the exchange's ASN,
// and that it is the one that BIRD would read again.
func (h *host) loads(step string, asn int) {
	h.t.Helper()
	want := fmt.Sprintf("LOCAL_AS = %d;", asn)
	if !h.has("running") {
		h.t.Errorf("%s: BIRD is not running", step)
	} else if got := h.read("loaded"); !strings.Contains(got, want) {
		h.t.Errorf("%s: BIRD does not run the config with %s", step, want)
	}
	if b, _ := os.ReadFile(filepath.Join(h.conf, "bird-rs1-v4.conf")); !strings.Contains(string(b), want) {
		h.t.Errorf("%s: the file on disk is not the config with %s", step, want)
	}
}

// A route server that worked keeps working, whatever happens around it.
func TestScriptFailsSafe(t *testing.T) {
	const free = `UPDATE routers SET update_started_at = updated_at`
	setASN := func(h *host, asn int) { h.db.Exec(`UPDATE routers SET asn = ?`, asn) }
	// ready is a host whose BIRD runs the config of AS65500.
	ready := func(t *testing.T) *host {
		t.Parallel()
		h := newHost(t)
		out, code := h.run("rs1-v4")
		h.expect("first run", out, code, 0, "updated")
		h.loads("first run", 65500)
		return h
	}
	restart := func(h *host) { // of the whole machine
		os.Remove(filepath.Join(h.dir, "running"))
		os.Remove(filepath.Join(h.dir, "loaded"))
		os.Remove(filepath.Join(h.dir, "dying"))
	}

	for name, x := range map[string]struct {
		cause func(h *host)
		code  int
		words []string
	}{
		"paused": {func(h *host) { h.db.Exec(`UPDATE routers SET paused = 1`) }, 0, []string{"busy or paused"}},
		"locked by pair": {func(h *host) {
			h.db.Exec(`UPDATE routers SET update_started_at = '2999-01-01T00:00:00.000Z' WHERE id = 2`)
		}, 0, []string{"busy or paused"}},
		"unreachable": {func(h *host) { h.url = "http://127.0.0.1:1"; h.settings(h.dir+"/bird", h.dir+"/birdc") }, 1, []string{"no update lock (HTTP 000)"}},
	} {
		t.Run("host restarted while "+name, func(t *testing.T) {
			h := ready(t)
			setASN(h, 65400) // a newer config exists, but cannot be had now
			restart(h)
			x.cause(h)
			out, code := h.run("rs1-v4")
			h.expect(name, out, code, x.code, append(x.words, "BIRD was not running")...)
			h.loads(name, 65500)
			out, code = h.run("rs1-v4")
			h.expect("BIRD runs again", out, code, x.code, x.words...)
			if strings.Contains(out, "not running") || strings.Contains(h.calls(), "bird -c") {
				t.Errorf("a running BIRD was started again:\n%s\n%s", out, h.calls())
			}
		})
	}
	t.Run("nothing can start while paused", func(t *testing.T) {
		h := ready(t)
		h.db.Exec(`UPDATE routers SET paused = 1`)
		restart(h)
		h.write("nostart", "", 0o600)
		out, code := h.run("rs1-v4")
		h.expect("BIRD cannot start", out, code, 1, "busy or paused", "BIRD is not running")
		h.conf = filepath.Join(h.dir, "elsewhere")
		h.settings(h.dir+"/bird", h.dir+"/birdc")
		out, code = h.run("rs1-v4")
		h.expect("no config yet", out, code, 1, "busy or paused", "BIRD is not running")
	})
	t.Run("empty host", func(t *testing.T) {
		t.Parallel()
		h := newHost(t)
		h.conf, h.run_, h.logs = h.dir+"/etc/bird", h.dir+"/run/bird", h.dir+"/var/log/bird"
		h.settings(h.dir+"/bird", h.dir+"/birdc")
		out, code := h.run("rs1-v4")
		h.expect("first start", out, code, 0, "updated")
		h.loads("first start", 65500)
		h.want("lock returned", locked, "0")
		// Control sockets live in memory, so their directory is gone after a restart.
		os.RemoveAll(h.dir + "/run")
		restart(h)
		out, code = h.run("rs1-v4")
		h.expect("after a restart", out, code, 0, "BIRD was not running", "already current")
	})
	t.Run("killed just before the reload", func(t *testing.T) {
		h := ready(t)
		setASN(h, 65400)
		h.write("kill", "", 0o600)
		if out, code := h.run("rs1-v4"); code != -1 {
			t.Fatalf("the script survived: %d %s", code, out)
		}
		if !strings.Contains(h.read("loaded"), "LOCAL_AS = 65500;") || !strings.Contains(h.read("bird-rs1-v4.conf"), "LOCAL_AS = 65400;") {
			t.Fatal("the test did not stop the script between the new file and the reload")
		}
		out, code := h.run("rs1-v4")
		h.expect("the lock waits for an operator", out, code, 0, "busy")
		h.db.Exec(free)
		out, code = h.run("rs1-v4")
		h.expect("next run", out, code, 0, "updated")
		h.loads("next run", 65400)
		out, code = h.run("rs1-v4")
		h.expect("and then nothing", out, code, 0, "already current")
	})
	t.Run("killed before the reload and restarted without Peerloom", func(t *testing.T) {
		h := ready(t)
		setASN(h, 65400)
		h.write("kill", "", 0o600)
		h.run("rs1-v4")
		restart(h)
		out, code := h.run("rs1-v4")
		h.expect("the config that worked before", out, code, 0, "BIRD was not running", "busy")
		h.loads("the config that worked before", 65500)
	})
	t.Run("BIRD dies after the reload", func(t *testing.T) {
		h := ready(t)
		setASN(h, 65400)
		h.deadly.Store(true)
		out, code := h.run("rs1-v4")
		h.expect("deadly config", out, code, 1, "did not load; the previous one is running again")
		h.loads("deadly config", 65500)
		h.want("not reported as updated", locked, "1")
		h.want("the stage", `SELECT last_error_stage FROM routers WHERE id = 1`, "reload")
		out, code = h.run("rs2-v4")
		h.expect("the paired router must not load it", out, code, 0, "busy")
		// The next run after somebody looked at it ends the same way.
		h.db.Exec(free)
		out, code = h.run("rs1-v4")
		h.expect("again", out, code, 1, "the previous one is running again")
		h.loads("again", 65500)
		h.deadly.Store(false)
		h.db.Exec(free)
		out, code = h.run("rs1-v4")
		h.expect("repaired", out, code, 0, "updated")
		h.loads("repaired", 65400)
	})
	t.Run("BIRD dies long after the update", func(t *testing.T) {
		h := ready(t)
		setASN(h, 65400)
		h.deadly.Store(true)
		h.write("delay", strings.Repeat("x\n", 1000), 0o600)
		out, code := h.run("rs1-v4")
		h.expect("nothing is wrong yet", out, code, 0, "updated")
		restart(h)
		h.write("delay", "1\n", 0o600) // from now on it dies at once
		h.db.Exec(`UPDATE routers SET paused = 1`)
		out, code = h.run("rs1-v4")
		h.expect("a config that does not start", out, code, 0, "BIRD was not running", "the one before it", "busy or paused")
		h.loads("a config that does not start", 65500)
		// Trying it again must not cost the one that works.
		h.db.Exec(`UPDATE routers SET paused = 0`)
		for _, step := range []string{"tried again", "and again"} {
			h.db.Exec(free)
			out, code = h.run("rs1-v4")
			h.expect(step, out, code, 1, "did not load; the previous one is running again")
			h.loads(step, 65500)
			h.want(step, locked, "1")
		}
	})
	t.Run("nothing starts for a while", func(t *testing.T) {
		h := ready(t)
		setASN(h, 65400)
		out, code := h.run("rs1-v4")
		h.expect("two configs on disk", out, code, 0, "updated")
		h.db.Exec(`UPDATE routers SET paused = 1`)
		restart(h)
		h.write("nostart", "", 0o600)
		for range 2 {
			out, code = h.run("rs1-v4")
			h.expect("no room on the disk, for example", out, code, 1, "did not start", "BIRD is not running")
		}
		os.Remove(filepath.Join(h.dir, "nostart"))
		out, code = h.run("rs1-v4")
		h.expect("later", out, code, 0, "BIRD was not running; it runs again")
		if !h.has("running") {
			t.Error("BIRD is still down")
		}
		h.db.Exec(`UPDATE routers SET paused = 0`)
		out, code = h.run("rs1-v4")
		h.expect("and then the newest", out, code, 0)
		h.loads("and then the newest", 65400)
	})
	// On the day of the switch, BIRD runs what the former tools started, with a
	// file of their own.
	t.Run("BIRD was started by something else", func(t *testing.T) {
		start := func(t *testing.T) *host {
			t.Parallel()
			h := newHost(t)
			h.write("former.conf", "log \""+h.dir+"/former.log\" all;\ndefine LOCAL_AS = 65300;\n", 0o600)
			if out, err := exec.Command(h.dir+"/bird", "-c", h.dir+"/former.conf", "-s", h.dir+"/bird-rs1-v4.ctl").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			return h
		}
		t.Run("good", func(t *testing.T) {
			h := start(t)
			out, code := h.run("rs1-v4")
			h.expect("first run", out, code, 0, "updated")
			h.loads("first run", 65500)
			setASN(h, 65400)
			out, code = h.run("rs1-v4")
			h.expect("next change", out, code, 0, "updated")
			h.loads("next change", 65400)
		})
		// The former configuration logged elsewhere, so nobody has made the directory.
		t.Run("no directory for the log", func(t *testing.T) {
			h := start(t)
			h.logs = h.dir + "/var/log/bird"
			out, code := h.run("rs1-v4")
			h.expect("first run", out, code, 0, "updated")
			if _, err := os.Stat(h.logs); err != nil {
				t.Error(err)
			}
		})
		t.Run("deadly", func(t *testing.T) {
			h := start(t)
			h.deadly.Store(true)
			out, code := h.run("rs1-v4")
			h.expect("first run", out, code, 1, "did not load; the previous one is running again")
			h.loads("first run", 65300)
			if !strings.Contains(h.read("former.conf"), "65300") {
				t.Error("the file of the former tools was changed")
			}
		})
	})
	t.Run("BIRD dies after its first start", func(t *testing.T) {
		t.Parallel()
		h := newHost(t)
		h.deadly.Store(true)
		out, code := h.run("rs1-v4")
		h.expect("deadly config", out, code, 1, "did not load; there was no previous one")
		h.want("not reported as updated", locked, "1")
	})
	t.Run("BIRD dies when the sessions come back", func(t *testing.T) {
		h := ready(t)
		setASN(h, 65400)
		h.deadly.Store(true)
		h.write("delay", "1\n2\n", 0o600) // enough for SETTLE_TIME
		out, code := h.run("rs1-v4")
		h.expect("a late death", out, code, 1, "did not load; the previous one is running again")
		h.loads("a late death", 65500)
		h.want("not reported as updated", locked, "1")
	})
	t.Run("killed while keeping the previous config", func(t *testing.T) {
		h := ready(t)
		live := filepath.Join(h.dir, "bird-rs1-v4.conf")
		if err := os.Link(live, live+".old"); err != nil {
			t.Fatal(err)
		}
		setASN(h, 65400)
		out, code := h.run("rs1-v4")
		h.expect("both names lead to one file", out, code, 0, "updated")
		h.loads("both names lead to one file", 65400)
		if b := h.read("bird-rs1-v4.conf.old"); !strings.Contains(b, "LOCAL_AS = 65500;") {
			t.Error("the previous config was not kept")
		}
	})
	// The BIRD of a former handle still has the address.
	t.Run("another BIRD has the address", func(t *testing.T) {
		t.Parallel()
		h := newHost(t)
		h.write("taken", "", 0o600)
		out, code := h.run("rs1-v4")
		h.expect("first run", out, code, 1, "did not load; there was no previous one", "cannot listen on its address")
		h.want("not reported as updated", `SELECT (updated_at IS NULL) || last_error_stage || (last_error LIKE '%stop that one%') FROM routers WHERE id = 1`, "1reload1")
		h.want("the lock stays", locked, "1")
		if h.has("running") {
			t.Error("the second BIRD was left running beside the first")
		}
		out, code = h.run("rs1-v4")
		h.expect("while the other one runs", out, code, 1, "BIRD was not running and did not start", "BIRD is not running")
		os.Remove(filepath.Join(h.dir, "taken"))
		h.db.Exec(free)
		out, code = h.run("rs1-v4")
		h.expect("after it was stopped", out, code, 0, "updated")
		h.loads("after it was stopped", 65500)
	})
	// The script looked for the control socket in the wrong place. With the right
	// one it takes over the BIRD of the former tools, and can go back to it.
	t.Run("the running BIRD is found at the second try", func(t *testing.T) {
		t.Parallel()
		h := newHost(t)
		h.write("taken", "", 0o600)
		out, code := h.run("rs1-v4")
		h.expect("first run", out, code, 1, "there was no previous one")
		os.Remove(filepath.Join(h.dir, "taken"))
		h.write("former.conf", "log \""+h.dir+"/former.log\" all;\ndefine LOCAL_AS = 65300;\n", 0o600)
		h.write("running", h.dir+"/former.conf\n", 0o600)
		h.db.Exec(free)
		h.deadly.Store(true)
		out, code = h.run("rs1-v4")
		h.expect("second run", out, code, 1, "the previous one is running again")
		h.loads("second run", 65300)
	})
	t.Run("a BIRD that ran before loses its address", func(t *testing.T) {
		h := ready(t)
		h.write("taken", "", 0o600)
		out, code := h.run("rs1-v4")
		h.expect("nothing changed, but nobody can connect", out, code, 1, "the previous one could not be loaded either", "cannot listen on its address")
		if !h.has("running") {
			t.Error("the script stopped a BIRD that it had not started")
		}
	})
	t.Run("sessions reset by the reload", func(t *testing.T) {
		h := ready(t)
		setASN(h, 65400)
		h.write("flaps", "1\n2\n", 0o600)
		out, code := h.run("rs1-v4")
		h.expect("sessions come back", out, code, 0, "updated")
		if h.read("flap") != "" || strings.Contains(out, "not come back") {
			t.Errorf("the lock was returned before the sessions were back:\n%s", h.calls())
		}
		setASN(h, 65500)
		h.write("flaps", strings.Repeat("x\n", 1000), 0o600)
		out, code = h.run("rs1-v4")
		h.expect("a member that stays away does not block the exchange", out, code, 0, "pb_0001_as64500", "not come back", "updated")
		h.want("lock returned", locked, "0")
	})
	t.Run("Peerloom goes away after giving the lock", func(t *testing.T) {
		h := ready(t)
		h.outage.Store(3) // the config, the report and the first try to return the lock
		out, code := h.run("rs1-v4")
		h.expect("short outage", out, code, 1, "could not be fetched (HTTP 503)")
		h.want("lock returned", locked, "0")
	})
	t.Run("BIRD hangs", func(t *testing.T) {
		h := ready(t)
		h.db.Exec(`UPDATE routers SET paused = 1`)
		h.write("hung", "", 0o600)
		out, code := h.run("rs1-v4")
		h.expect("a hung BIRD", out, code, 0, "busy or paused")
		if c := h.calls(); strings.Contains(c, "bird -c") {
			t.Errorf("a second BIRD was started:\n%s", c)
		}
	})
	t.Run("two runs at once", func(t *testing.T) {
		h := ready(t)
		// Whoever holds this file is another run, as after a slow start.
		hold := exec.Command("flock", h.dir+"/bird-rs1-v4.lock", "sleep", "20")
		if err := hold.Start(); err != nil {
			t.Skip("flock is not installed")
		}
		defer func() { hold.Process.Kill(); hold.Wait() }()
		time.Sleep(300 * time.Millisecond)
		restart(h)
		out, code := h.run("rs1-v4")
		h.expect("second run", out, code, 0, "another run")
		if h.has("running") {
			t.Error("both runs would have started BIRD")
		}
	})
	t.Run("harmless warnings", func(t *testing.T) {
		h := ready(t)
		h.breakIt.Store(true)
		h.run("rs1-v4")
		h.want("the report holds the reason only", `SELECT (last_error LIKE '%syntax error%') || (last_error LIKE '%authentication%') FROM routers WHERE id = 1`, "10")
	})
}

// Scripts need the MD5 keys; a person who opens the address in a browser has
// a session instead of a key and must not see them.
func TestKeysAreHiddenFromSessions(t *testing.T) {
	h := newHost(t)
	id := &identity.HTTP{Service: &identity.Service{DB: h.db, Box: h.box}}
	session, _, err := id.Login(t.Context(), identity.Attempt{Username: "op", Password: "test password one", IP: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path, header, value string) (int, string) {
		req, _ := http.NewRequest("GET", h.url+"/admin/api/v4/router/"+path, nil)
		req.Header.Set(header, value)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	for _, path := range []string{"gen-config/rs1-v4", "gen_config/rs1-v4"} {
		code, body := get(path, "Cookie", "peerloom="+session)
		if code != 200 || strings.Contains(body, "s3cret") || !strings.Contains(body, `password "********";`) || !strings.HasPrefix(body, "# MD5 keys are hidden") || !strings.Contains(body, "END_OF_CONFIG_MARKER_FOR_rs1-v4") {
			t.Errorf("%s in a browser: %d\n%s", path, code, body)
		}
		for header, value := range map[string]string{"X-IXP-Manager-API-Key": h.key, "Authorization": "Bearer " + h.key} {
			if code, body := get(path, header, value); code != 200 || !strings.Contains(body, `password "s3cret";`) || !strings.HasPrefix(body, "# rs1-v4") {
				t.Errorf("%s with %s: %d\n%s", path, header, code, body)
			}
		}
	}
	h.want("only the script's requests are recorded", versions, "1/0")
	if code, body := get("gen-config/nope", "Cookie", "peerloom="+session); code != 404 || body != "Unknown router handle" {
		t.Errorf("an unknown router in a browser: %d %q", code, body)
	}
}

// The same steps against BIRD itself.
func TestScriptWithBIRD(t *testing.T) {
	ran := false
	for _, env := range []string{"BIRD2_BIN", "BIRD3_BIN"} {
		bird := os.Getenv(env)
		if bird == "" {
			continue
		}
		ran = true
		t.Run(env, func(t *testing.T) {
			h := newHost(t)
			if env == "BIRD3_BIN" {
				h.db.Exec(`UPDATE routers SET software = 'bird3'`)
			}
			birdc := filepath.Join(filepath.Dir(bird), "birdc")
			h.settings(bird, birdc)
			t.Cleanup(func() { exec.Command(birdc, "-s", h.dir+"/bird-rs1-v4.ctl", "down").Run() })
			out, code := h.run("rs1-v4")
			h.expect("start", out, code, 0, "updated")
			out, code = h.run("rs1-v4")
			h.expect("again", out, code, 0, "already current")
			h.db.Exec(`UPDATE members SET asn = 64511 WHERE id = 9`)
			out, code = h.run("rs1-v4")
			h.expect("change", out, code, 0, "updated")
			if o, _ := exec.Command(birdc, "-s", h.dir+"/bird-rs1-v4.ctl", "show", "protocols").CombinedOutput(); !strings.Contains(string(o), "pb_0001_as64511") {
				t.Errorf("BIRD does not run the new config:\n%s", o)
			}
			h.want("two versions applied", versions, "2/2")
			h.breakIt.Store(true)
			out, code = h.run("-f", "rs1-v4")
			h.expect("syntax error", out, code, 1, "BIRD refused", "syntax error")
			h.want("the lock stays", locked, "1")
			if o, _ := exec.Command(birdc, "-s", h.dir+"/bird-rs1-v4.ctl", "show", "protocols").CombinedOutput(); !strings.Contains(string(o), "pb_0001_as64511") {
				t.Errorf("BIRD lost the working config:\n%s", o)
			}

			// The host restarts while the lock is held.
			h.breakIt.Store(false)
			exec.Command(birdc, "-s", h.dir+"/bird-rs1-v4.ctl", "down").Run()
			out, code = h.run("rs1-v4")
			h.expect("restart without a lock", out, code, 0, "BIRD was not running; it runs again", "busy")
			if o, _ := exec.Command(birdc, "-s", h.dir+"/bird-rs1-v4.ctl", "show", "protocols").CombinedOutput(); !strings.Contains(string(o), "pb_0001_as64511") {
				t.Errorf("BIRD does not run the config on disk:\n%s", o)
			}

			// The former tools started BIRD with a file of their own.
			exec.Command(birdc, "-s", h.dir+"/bird-rs1-v4.ctl", "down").Run()
			h.db.Exec(`UPDATE routers SET update_started_at = updated_at`)
			h.write("former.conf", "log \""+h.dir+"/former.log\" all;\nrouter id 192.0.2.1;\nprotocol device {}\n", 0o600)
			h.conf = h.dir + "/new" // Peerloom's files are not on this host yet
			h.settings(bird, birdc)
			if o, err := exec.Command(bird, "-c", h.dir+"/former.conf", "-s", h.dir+"/bird-rs1-v4.ctl").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, o)
			}
			out, code = h.run("rs1-v4")
			h.expect("switch from the former tools", out, code, 0, "updated")
			if o, _ := exec.Command(birdc, "-s", h.dir+"/bird-rs1-v4.ctl", "show", "protocols").CombinedOutput(); !strings.Contains(string(o), "pb_0001_as64511") {
				t.Errorf("BIRD still runs the file of the former tools:\n%s", o)
			}
			if b, _ := os.ReadFile(h.conf + "/bird-rs1-v4.conf.old"); string(b) != h.read("former.conf") {
				t.Errorf("the config that BIRD ran before was not kept:\n%s", b)
			}
		})
		// The handle was changed while the BIRD of the old one runs. A member
		// that is reached over other networks needs no address of the exchange
		// on this machine, and a high port no rights.
		t.Run(env+"/new handle", func(t *testing.T) {
			h := newHost(t)
			if env == "BIRD3_BIN" {
				h.db.Exec(`UPDATE routers SET software = 'bird3'`)
			}
			free, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			h.local.Store(int64(free.Addr().(*net.TCPAddr).Port))
			free.Close()
			birdc := filepath.Join(filepath.Dir(bird), "birdc")
			h.settings(bird, birdc)
			ask := func(handle string, words ...string) string {
				o, _ := exec.Command(birdc, append([]string{"-s", h.dir + "/bird-" + handle + ".ctl"}, words...)...).CombinedOutput()
				return string(o)
			}
			t.Cleanup(func() { ask("rs1-v4", "down"); ask("rs1b-v4", "down") })
			out, code := h.run("rs1-v4")
			h.expect("before the change", out, code, 0, "updated")
			h.db.Exec(`UPDATE routers SET handle = 'rs1b-v4', updated_at = NULL, update_started_at = NULL WHERE id = 1`)
			// BIRD 3.1 crashes when a session with a key finds no socket, so the
			// second round goes without.
			for _, reason := range []string{"Address already in use", "cannot listen on its address"} {
				out, code = h.run("rs1b-v4")
				h.expect("the old BIRD has the address", out, code, 1, "did not load; there was no previous one", reason)
				h.want("not reported as updated", `SELECT (updated_at IS NULL) || last_error_stage FROM routers WHERE id = 1`, "1reload")
				if o := ask("rs1b-v4", "show", "status"); !strings.Contains(o, "Unable to connect") {
					t.Errorf("the second BIRD still runs:\n%s", o)
				}
				h.db.Exec(`UPDATE port_vlans SET ipv4_md5_enc = NULL; UPDATE routers SET update_started_at = updated_at`)
			}
			if o := ask("rs1-v4", "show", "protocols"); !strings.Contains(o, "start") || strings.Contains(o, "No listening socket") {
				t.Errorf("the old BIRD should serve on:\n%s", o)
			}
			// Somebody starts the new one by hand, stops the old one after that and
			// wakes the sessions. BIRD shows their last error until they are up.
			if o, err := exec.Command(bird, "-c", h.dir+"/bird-rs1b-v4.conf", "-s", h.dir+"/bird-rs1b-v4.ctl").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, o)
			}
			time.Sleep(time.Second)
			ask("rs1-v4", "down")
			ask("rs1b-v4", "enable", "all")
			out, code = h.run("rs1b-v4")
			h.expect("after the old BIRD was stopped", out, code, 0, "updated")
			if o := ask("rs1b-v4", "show", "protocols"); !strings.Contains(o, "start") {
				t.Errorf("the new BIRD does not listen:\n%s", o)
			}
		})
		if os.Getenv("PEERLOOM_LAB") == "" {
			continue // needs a private network namespace
		}
		// What an MD5 key over 80 bytes does to BIRD itself. Peerloom writes
		// none, so this is the real case of a config that kills BIRD.
		t.Run(env+"/deadly key", func(t *testing.T) {
			h := newHost(t)
			if env == "BIRD3_BIN" {
				h.db.Exec(`UPDATE routers SET software = 'bird3'`)
			}
			// BIRD loads the key once the member's address is on a connected network.
			h.write("lan-bird", `#!/bin/sh
[ "$1" != -p ] || exec `+bird+` "$@"
exec unshare -Urn sh -c 'ip link set lo up; ip link add lan type veth peer name far; ip addr add 192.0.2.1/24 dev lan; ip link set lan up; ip link set far up; exec "$0" "$@"' `+bird+` "$@"
`, 0o755)
			birdc := filepath.Join(filepath.Dir(bird), "birdc")
			h.settings(h.dir+"/lan-bird", birdc)
			t.Cleanup(func() { exec.Command(birdc, "-s", h.dir+"/bird-rs1-v4.ctl", "down").Run() })
			out, code := h.run("rs1-v4")
			h.expect("start", out, code, 0, "updated")
			h.deadly.Store(true)
			out, code = h.run("rs1-v4")
			if env == "BIRD2_BIN" { // only the session with this key fails
				h.expect("long key", out, code, 0, "updated")
			} else {
				h.expect("long key", out, code, 1, "did not load; the previous one is running again")
				h.want("the lock stays", locked, "1")
				if strings.Contains(h.read("bird-rs1-v4.conf"), "kkkk") {
					t.Error("the config that kills BIRD is still there")
				}
			}
			if o, err := exec.Command(birdc, "-s", h.dir+"/bird-rs1-v4.ctl", "show", "status").CombinedOutput(); err != nil {
				t.Errorf("BIRD is gone: %s", o)
			}
		})
	}
	if !ran {
		t.Skip("set BIRD2_BIN or BIRD3_BIN to run the script against BIRD")
	}
}

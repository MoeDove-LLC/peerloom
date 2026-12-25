package irr

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/db"
)

func TestArguments(t *testing.T) {
	for want, q := range map[string]Query{
		"-6 -S RIPE,RIPE-NONAUTH -h whois.radb.net -l pl -j -m 48 AS-NET": {Kind: Prefix, Family: 6, Object: "as-net", Host: "whois.radb.net", Sources: "RIPE, RIPE-NONAUTH", MaxLen: 48},
		"-l pl -j -m 24 AS64500":                                {Kind: Prefix, Family: 4, Object: "AS64500", MaxLen: 24},
		"-S RADB -h h.example -3j -l pl -f 999 AS1:AS-A_B:AS-C": {Kind: ASN, Family: 6, Object: "RADB::AS1:AS-A_B:AS-C", Host: "h.example", Sources: "RIPE"},
	} {
		args, err := q.Args()
		if err != nil || strings.Join(args, " ") != want {
			t.Errorf("got %q (%v), want %q", strings.Join(args, " "), err, want)
		}
	}
	for _, q := range []Query{
		{Object: "-h evil"}, {Object: "AS-X; rm -rf /"}, {Object: ""}, {Object: "AS1:AS2"}, {Object: "AS0"}, {Object: "FOO"}, {Object: "AS-X\n-h"},
		{Object: "-X::AS-X"}, {Object: "AS-X", Sources: "RIPE -h evil"}, {Object: "AS-X", Sources: "-RIPE"}, {Object: "AS-X", Host: "-oops"}, {Object: "AS-X", Host: "a b"}, {Object: "AS-X", Host: "whois;id"},
	} {
		for _, kind := range []string{Prefix, ASN} {
			q.Kind = kind
			if args, err := q.Args(); err == nil {
				t.Errorf("accepted %+v as %q", q, args)
			}
		}
	}
}

func TestParse(t *testing.T) {
	a, err := parse([]byte(`{"pl":[{"prefix":"194.0.0.0\/16","exact":true},{"prefix":"9.0.0.0/8"},{"prefix":"9.0.0.0/8"},{"prefix":"10.0.0.1/8"},{"prefix":"2001:db8::/32"},{"prefix":"192.0.2.0/25"},{"nope":1},7]}`), Query{Kind: Prefix, Family: 4, MaxLen: 24})
	if err != nil || !slices.Equal(a.Entries, []string{"9.0.0.0/8", "194.0.0.0/16"}) || a.Dropped != 5 {
		t.Errorf("prefixes: %+v %v", a, err)
	}
	// A default route or a very short prefix would let a member announce
	// everybody's addresses.
	a, err = parse([]byte(`{"pl":[{"prefix":"0.0.0.0/0"},{"prefix":"0.0.0.0/1"},{"prefix":"32.0.0.0/7"},{"prefix":"44.0.0.0/8"}]}`), Query{Kind: Prefix, Family: 4, MaxLen: 24})
	if err != nil || !slices.Equal(a.Entries, []string{"44.0.0.0/8"}) || a.Dropped != 3 {
		t.Errorf("short IPv4 prefixes: %+v %v", a, err)
	}
	a, err = parse([]byte(`{"pl":[{"prefix":"::/0"},{"prefix":"2000::/3"},{"prefix":"2a00::/15"},{"prefix":"2a00::/16"}]}`), Query{Kind: Prefix, Family: 6, MaxLen: 48})
	if err != nil || !slices.Equal(a.Entries, []string{"2a00::/16"}) || a.Dropped != 3 {
		t.Errorf("short IPv6 prefixes: %+v %v", a, err)
	}
	a, err = parse([]byte(`{"pl":[42310,112,0,4294967296,"x",-1,1.5,4294967295]}`), Query{Kind: ASN})
	if err != nil || !slices.Equal(a.Entries, []string{"112", "42310", "4294967295"}) || a.Dropped != 5 {
		t.Errorf("ASNs: %+v %v", a, err)
	}
	for _, bad := range []string{``, `{}`, `[]`, `{"pl":null}`, `ERROR`, `{"pl":{}}`} {
		if _, err := parse([]byte(bad), Query{Kind: ASN}); err == nil {
			t.Errorf("%q should be an error, not an empty list", bad)
		}
	}
}

// fake stands in for bgpq4. It prints dir/prefix4, dir/prefix6 or dir/asn and
// logs its arguments and environment.
func fake(t *testing.T) (path, dir string) {
	dir = t.TempDir()
	path = filepath.Join(dir, "bgpq4")
	script := `#!/bin/sh
echo "$*" >> ` + dir + `/args
env > ` + dir + `/env
f=prefix4
case " $* " in *" -6 "*) f=prefix6;; *" -3j "*) f=asn;; esac
[ -f ` + dir + `/slow ] && sleep 2
[ -f ` + dir + `/fail ] && { echo "cannot connect to registry" >&2; exit 1; }
[ -f ` + dir + `/big ] && { yes | head -c 200000; exit 0; }
cat ` + dir + `/$f
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, dir
}

type world struct {
	*testing.T
	*Updater
	dir   string
	clock time.Time
}

func newWorld(t *testing.T) *world {
	d, err := db.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO irr_sources (id,host,sources) VALUES (1,'whois.example.net','RIPE');
		INSERT INTO members (id,name,short_name,display_name,kind,asn,as_set_v4,irr_source_id) VALUES (1,'A','a','A','full',64500,'AS-SHARED',1),(2,'B','b','B','full',64501,'AS-SHARED',1);
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'L',1,'l');
		INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (1,1,4,'192.0.2.1',randomblob(16)),(2,1,6,'2001:db8::1',randomblob(16)),(3,1,4,'192.0.2.3',randomblob(16));
		INSERT INTO ports (id,member_id) VALUES (1,1),(2,2);
		INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv6_enabled,ipv6_id,rs_client) VALUES (1,1,1,1,1,1,2,1),(2,2,1,1,3,0,NULL,0)`); err != nil {
		t.Fatal(err)
	}
	path, dir := fake(t)
	w := &world{T: t, dir: dir, clock: time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)}
	w.Updater = &Updater{DB: d, Path: path, Timeout: 10 * time.Second, Now: func() time.Time { return w.clock }}
	w.say("prefix4", nets(5)...)
	w.say("prefix6", "2001:db8:1::/48", "2001:db8:2::/48")
	w.write("asn", `{"pl":[64500,64999]}`)
	return w
}

func nets(n int) (out []string) {
	for i := range n {
		out = append(out, fmt.Sprintf("20.%d.%d.0/24", i/256, i%256))
	}
	return out
}

func (w *world) write(name, body string) {
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(body), 0o644); err != nil {
		w.Fatal(err)
	}
}

func (w *world) say(name string, prefixes ...string) {
	var b strings.Builder
	for i, p := range prefixes {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"prefix":%q,"exact":true}`, p)
	}
	w.write(name, `{"pl":[`+b.String()+`]}`)
}

func (w *world) run(force bool) map[string]Item {
	w.Helper()
	j, err := w.Start(w.Context(), 1, force)
	if err != nil {
		w.Fatal(err)
	}
	r := j.Run(w.Context())
	if r.Error != "" {
		w.Fatalf("run: %+v", r)
	}
	out := map[string]Item{}
	for _, i := range r.Items {
		out[listKey(i.Kind, i.Family)] = i
	}
	w.clock = w.clock.Add(time.Minute)
	return out
}

func (w *world) scalar(q string) (v sql.NullString) {
	w.Helper()
	if err := w.DB.QueryRow(q).Scan(&v); err != nil {
		w.Fatal(err)
	}
	return v
}

func (w *world) want(what, q, want string) {
	w.Helper()
	if got := w.scalar(q).String; got != want {
		w.Errorf("%s: got %q, want %q", what, got, want)
	}
}

const (
	v4 = `SELECT count(*) FROM irr_prefixes WHERE member_id = 1 AND family = 4`
	v6 = `SELECT count(*) FROM irr_prefixes WHERE member_id = 1 AND family = 6`
	ok = `SELECT succeeded_at FROM irr_runs WHERE member_id = 1 AND kind = 'prefix' AND family = `
)

func TestRefresh(t *testing.T) {
	w := newWorld(t)
	r := w.run(false)
	if i := r["prefix4"]; i.Code != "updated" || i.Added != 5 || i.Entries != 5 {
		t.Errorf("first load: %+v", i)
	}
	args, _ := os.ReadFile(filepath.Join(w.dir, "args"))
	if n := strings.Count(string(args), "-3j"); n != 1 {
		t.Errorf("both families share one ASN question, asked %d times:\n%s", n, args)
	}
	if env, _ := os.ReadFile(filepath.Join(w.dir, "env")); strings.Contains(string(env), "HOME=") {
		t.Errorf("the environment was passed on:\n%s", env)
	}
	w.want("ASNs for both families", `SELECT group_concat(family || ':' || asn) FROM irr_asns WHERE member_id = 1`, "4:64500,4:64999,6:64500,6:64999")
	w.want("the other member with the same set is untouched", `SELECT count(*) FROM irr_prefixes WHERE member_id = 2`, "0")

	w.say("prefix4", nets(3)...)
	if i := w.run(false)["prefix4"]; i.Removed != 2 || i.Added != 0 || i.Entries != 3 || !slices.Equal(i.Gone, []string{"20.0.3.0/24", "20.0.4.0/24"}) {
		t.Errorf("shrink: %+v", i)
	}
	w.want("first seen is kept", `SELECT count(DISTINCT first_seen) FROM irr_prefixes WHERE member_id = 1 AND family = 4`, "1")
	w.say("prefix4", append(nets(4), "20.0.0.1/24", "junk")...)
	if i := w.run(false)["prefix4"]; i.Added != 1 || i.Dropped != 2 {
		t.Errorf("malformed entries: %+v", i)
	}

	before := w.scalar(ok + "6").String
	w.say("prefix6")
	r = w.run(false)
	if r["prefix6"].Code != "empty" || r["prefix6"].Entries != 2 || r["prefix4"].Code != "unchanged" {
		t.Errorf("empty answer: %+v", r)
	}
	w.want("an empty answer keeps the list", v6, "2")
	w.want("and does not count as success", ok+"6", before)
	w.write("prefix6", `{"pl":[{"prefix":"junk"}]}`)
	if r = w.run(true); r["prefix6"].Code != "empty" {
		t.Errorf("an answer with nothing usable is empty too, even when forced: %+v", r)
	}
	w.want("list kept", v6, "2")

	w.DB.Exec(`UPDATE port_vlans SET ipv6_enabled = 0 WHERE id = 1`)
	if i := w.run(false)["prefix6"]; i.Code != "wiped" || i.Removed != 2 {
		t.Errorf("family switched off: %+v", i)
	}
	w.want("IPv6 is gone", v6, "0")
	w.want("IPv4 is not", v4, "4")
	w.want("no state left for IPv6", `SELECT count(*) FROM irr_runs WHERE family = 6`, "0")
}

func TestFailuresKeepData(t *testing.T) {
	w := newWorld(t)
	defer func(n int) { maxOutput = n }(maxOutput)
	maxOutput = 100_000
	w.run(false)
	for name, c := range map[string]struct{ setup, undo, code string }{
		"registry down": {"fail", "fail", "failed"}, "too much output": {"big", "big", "too_large"},
	} {
		w.write(c.setup, "")
		if i := w.run(false)["prefix4"]; i.Code != c.code {
			t.Errorf("%s: %+v", name, i)
		}
		os.Remove(filepath.Join(w.dir, c.undo))
		w.want(name, v4, "5")
	}
	w.write("fail", "")
	if i := w.run(false)["asn4"]; !strings.Contains(i.Detail, "cannot connect to registry") {
		t.Errorf("the reason is missing: %+v", i)
	}
	w.want("reason stored", `SELECT error || ' ' || (detail LIKE '%cannot connect%') FROM irr_runs WHERE family = 4 AND kind = 'prefix'`, "failed 1")
	os.Remove(filepath.Join(w.dir, "fail"))

	w.write("slow", "")
	w.Timeout = 200 * time.Millisecond
	began := time.Now()
	if i := w.run(false)["prefix4"]; i.Code != "timeout" || time.Since(began) > 15*time.Second {
		t.Errorf("timeout: %+v after %s", i, time.Since(began))
	}
	os.Remove(filepath.Join(w.dir, "slow"))
	w.Timeout = 10 * time.Second

	w.write("prefix4", "not json")
	if i := w.run(false)["prefix4"]; i.Code != "bad_answer" {
		t.Errorf("broken output: %+v", i)
	}
	w.Path = ""
	t.Setenv("PEERLOOM_BGPQ4", "/nonexistent/bgpq4")
	if i := w.run(false)["prefix4"]; i.Code != "tool_missing" {
		t.Errorf("missing program: %+v", i)
	}
	t.Setenv("PEERLOOM_BGPQ4", "./bgpq4")
	if _, err := Locate(); err == nil {
		t.Error("a relative path depends on where the server was started")
	}
	w.DB.Exec(`UPDATE members SET irr_source_id = NULL WHERE id = 1`)
	if i := w.run(false)["prefix4"]; i.Code != "no_source" {
		t.Errorf("no registry chosen: %+v", i)
	}
	w.want("after every failure", v4, "5")
}

func TestShrinkIsHeld(t *testing.T) {
	w := newWorld(t)
	w.say("prefix4", nets(100)...)
	w.run(false)
	w.say("prefix4", nets(40)...)
	if i := w.run(false)["prefix4"]; i.Code != "shrunk" || i.Entries != 100 || i.Detail != "100 > 40" {
		t.Errorf("held: %+v", i)
	}
	w.want("list kept", v4, "100")
	if i := w.run(true)["prefix4"]; i.Code != "updated" || i.Removed != 60 {
		t.Errorf("accepted by a person: %+v", i)
	}
	w.want("list applied", v4, "40")
}

func TestOneRunPerMember(t *testing.T) {
	w := newWorld(t)
	first, err := w.Start(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Start(t.Context(), 1, false); !errors.Is(err, ErrBusy) {
		t.Errorf("second run: %v", err)
	}
	if other, err := w.Start(t.Context(), 2, false); err != nil {
		t.Errorf("another member is independent: %v", err)
	} else {
		other.Run(t.Context())
	}
	// The first process hangs past its lease and somebody else takes over.
	w.clock = w.clock.Add(time.Hour)
	second, err := w.Start(t.Context(), 1, false)
	if err != nil {
		t.Fatalf("an abandoned claim should expire: %v", err)
	}
	if r := first.Run(t.Context()); r.Error != "interrupted" {
		t.Errorf("the late run must not write: %+v", r)
	}
	if r := second.Run(t.Context()); r.Failed() {
		t.Errorf("the new owner: %+v", r)
	}
	w.want("claim returned", `SELECT coalesce(owner, 'free') FROM irr_jobs WHERE member_id = 1`, "free")

	// The AS-SET changes while the registry is answering.
	j, _ := w.Start(t.Context(), 1, false)
	w.say("prefix4", nets(9)...)
	w.write("slow", "")
	go func() {
		time.Sleep(time.Second)
		w.DB.Exec(`UPDATE members SET as_set_v4 = 'AS-OTHER' WHERE id = 1`)
		os.Remove(filepath.Join(w.dir, "slow"))
	}()
	if r := j.Run(t.Context()); r.Items[0].Code != "changed" {
		t.Errorf("an answer to an old question must be dropped: %+v", r)
	}
	w.want("list kept", v4, "5")
}

func TestDue(t *testing.T) {
	w := newWorld(t)
	due := func() []int64 {
		t.Helper()
		d, err := w.Due(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	expect := func(step string, want ...int64) {
		t.Helper()
		if got := due(); !slices.Equal(got, want) {
			t.Errorf("%s: due %v, want %v", step, got, want)
		}
	}
	expect("never asked; member 2 does not use the route servers", 1)
	if n, failed, err := w.RunDue(t.Context()); n != 1 || failed != nil || err != nil {
		t.Fatalf("run: %d %v %v", n, failed, err)
	}
	expect("just done")
	w.DB.Exec(`UPDATE members SET as_set_v6 = 'AS-SIX' WHERE id = 1`)
	expect("AS-SET changed", 1)
	w.RunDue(t.Context())
	w.DB.Exec(`UPDATE port_vlans SET rs_client = 1 WHERE id = 2`)
	expect("new route-server client", 2)
	w.RunDue(t.Context())
	w.DB.Exec(`UPDATE port_vlans SET irr_filter = 0 WHERE id = 2`)
	expect("filter switched off", 2)
	w.RunDue(t.Context())
	expect("cleaned up")
	w.write("fail", "")
	w.clock = w.clock.Add(7 * time.Hour)
	expect("old data", 1)
	if _, failed, _ := w.RunDue(t.Context()); !slices.Equal(failed, []int64{1}) {
		t.Errorf("failures are reported: %v", failed)
	}
	expect("not again at once")
	// Times written by a clock that ran ahead count for nothing.
	w.DB.Exec(`UPDATE irr_runs SET attempted_at = '2099-01-01T00:00:00.000Z'; UPDATE irr_jobs SET lease_until = '2099-01-01T00:05:00.000Z', owner = 'dead'`)
	expect("asked in the future", 1)
	w.RunDue(t.Context())
	expect("asked now")
	w.clock = w.clock.Add(retryAfter)
	expect("failure retried", 1)
	w.DB.Exec(`UPDATE members SET status = 'suspended' WHERE id = 1`)
	expect("suspended members are left alone")
	w.want("and keep their data", v4, "5")
	w.Path = ""
	t.Setenv("PEERLOOM_BGPQ4", "no-such-program")
	if _, _, err := w.RunDue(t.Context()); err != nil {
		t.Errorf("the program is not needed while nobody is due: %v", err)
	}
	w.DB.Exec(`UPDATE members SET status = 'normal', as_set_v6 = 'AS-OTHER' WHERE id = 1`)
	var e *Error
	if _, _, err := w.RunDue(t.Context()); !errors.As(err, &e) || e.Code != "tool_missing" {
		t.Errorf("missing program: %v", err)
	}
}

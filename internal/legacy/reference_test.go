package legacy

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"peerloom/internal/routerconf"
)

// session is what a member notices of a router: who talks to whom, the limit,
// the key, and which origins and prefixes are registered.
type session struct {
	asn, limit, key  string
	origins, allowed string
}

var (
	neighbour   = regexp.MustCompile(`neighbor ([0-9a-fA-F.:]+) as (\d+);`)
	limited     = regexp.MustCompile(`import limit (\d+) action`)
	keyed       = regexp.MustCompile(`password "([^"]*)"`)
	oldFilter   = regexp.MustCompile(`(?s)\n(?:filter|function) f_import_(?:\d+_)?as(\d+)\b.*?\n}`)
	oldOrigins  = regexp.MustCompile(`(?s)allas = \[(.*?)\];`)
	oldPrefixes = regexp.MustCompile(`(?s)allnet = \[(.*?)\];`)
	newSet      = regexp.MustCompile(`(?s)define (ORIGINS|PREFIXES)_\w*?(?:as)(\d+)\w* = \[(.*?)\];`)
)

// set sorts a BIRD set and writes each entry one way. "2001:db8::/48" and
// "2001:db8::/48{48,48}" mean the same.
func set(s string) string {
	var out []string
	depth := 0
	for _, x := range strings.FieldsFunc(s, func(c rune) bool {
		switch c {
		case '{':
			depth++
		case '}':
			depth--
		}
		return c == ',' && depth == 0 || c == ' ' || c == '\n' || c == '\t'
	}) {
		x = strings.TrimSpace(x)
		p, span, _ := strings.Cut(x, "{")
		if pre, err := netip.ParsePrefix(p); err == nil {
			p = pre.String()
			if span == fmt.Sprintf("%d,%d}", pre.Bits(), pre.Bits()) {
				span = ""
			}
		}
		if span != "" {
			p += "{" + span
		}
		out = append(out, p)
	}
	slices.Sort(out)
	return strings.Join(slices.Compact(out), " ")
}

func sessions(conf string) map[string]session {
	origins, allowed := map[string]string{}, map[string]string{}
	for _, m := range oldFilter.FindAllStringSubmatch(conf, -1) {
		if s := oldOrigins.FindStringSubmatch(m[0]); s != nil {
			origins[m[1]] = set(s[1])
		}
		if s := oldPrefixes.FindStringSubmatch(m[0]); s != nil {
			allowed[m[1]] = set(s[1])
		}
	}
	for _, m := range newSet.FindAllStringSubmatch(conf, -1) {
		map[string]map[string]string{"ORIGINS": origins, "PREFIXES": allowed}[m[1]][m[2]] = set(m[3])
	}
	out := map[string]session{}
	for _, part := range strings.Split(conf, "\nprotocol bgp ")[1:] {
		body, _, _ := strings.Cut(part, "\n}")
		m := neighbour.FindStringSubmatch(body)
		if m == nil {
			continue
		}
		s := session{asn: m[2], origins: origins[m[2]], allowed: allowed[m[2]]}
		if x := limited.FindStringSubmatch(body); x != nil {
			s.limit = x[1]
		}
		if x := keyed.FindStringSubmatch(body); x != nil {
			s.key = x[1]
		}
		out[netip.MustParseAddr(m[1]).String()] = s
	}
	return out
}

// TestReferenceInstallation imports a complete installation and generates the
// configuration of every router. It needs
//
//	PEERLOOM_LEGACY_DSN  the database to read
//	PEERLOOM_REFERENCE   optional: a directory of configurations the older
//	                     system made from the same data, as ci-apiv4-<handle>.conf
//	BIRD2_BIN, BIRD3_BIN optional: used to parse the result
func TestReferenceInstallation(t *testing.T) {
	o := target(t)
	if o.DSN = os.Getenv("PEERLOOM_LEGACY_DSN"); o.DSN == "" {
		t.Skip("PEERLOOM_LEGACY_DSN is not set")
	}
	o.Files = t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(o.Files, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(body), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	write(".env", "APP_TIMEZONE=Europe/Dublin\nIXP_RPKI_RTR1_HOST=10.39.5.123\nIXP_RPKI_RTR1_PORT=3323\nIXP_RPKI_RTR2_HOST=10.39.5.124\nIXP_RPKI_RTR2_PORT=3323\n")
	write("storage/app/.keep", "")
	// The database names documents that are not part of the sample.
	src, err := openMySQL(t.Context(), o.DSN, "")
	if err != nil {
		t.Fatal(err)
	}
	peek := &importer{ctx: t.Context(), src: src}
	for _, table := range []string{"docstore_files", "docstore_customer_files"} {
		if err := peek.preview(table, func(r *row) { write(path.Join("storage", r.text("disk"), r.text("path")), table) }); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]int{}
	for table := range src.tables() {
		if want[table], err = src.count(t.Context(), table); err != nil {
			t.Fatal(err)
		}
	}
	src.close()
	rep, err := Run(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	balanced(t, rep)
	expect(t, o.DB, "", `PRAGMA foreign_key_check`)
	d := o.DB
	for table, n := range want {
		if x := rep.table(table); n > 0 && (x == nil || x.Read != n) {
			t.Errorf("%s has %d rows and the report says %+v", table, n, x)
		} else if n > 0 && left[table] == "" && x.Written != n {
			t.Errorf("%s: only %d of %d rows were imported", table, x.Written, n)
		}
	}
	for table, into := range map[string]string{"cust": "members", "user": "users", "customer_to_users": "memberships", "user_logins": "login_events", "vlaninterface": "port_vlans", "physicalinterface": "port_links",
		"virtualinterface": "ports", "switchport": "switch_ports", "irrdb_prefix": "irr_prefixes", "irrdb_asn": "irr_asns", "routers": "routers"} {
		expect(t, d, strconv.Itoa(want[table]), `SELECT count(*) FROM `+into)
	}
	expect(t, d, strconv.Itoa(want["ipv4address"]+want["ipv6address"]), `SELECT count(*) FROM ip_addresses`)
	if dir := os.Getenv("PEERLOOM_REFERENCE"); dir != "" {
		t.Run("mrtg", func(t *testing.T) { referenceMRTG(t, o, filepath.Join(dir, "ci-services-grapher-mrtg.conf")) })
	}

	dir := t.TempDir()
	parse := func(t *testing.T, bin, name, conf string) {
		f := filepath.Join(dir, name+".conf")
		if err := os.WriteFile(f, []byte(strings.ReplaceAll(conf, "/var/log/bird/", dir+"/")), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.CommandContext(t.Context(), bin, "-p", "-c", f).CombinedOutput(); err != nil {
			t.Errorf("%s does not accept %s: %v\n%s", filepath.Base(filepath.Dir(bin)), name, err, out)
		}
	}
	reference := os.Getenv("PEERLOOM_REFERENCE")
	compared, sets, parsed := 0, 0, 0
	all := func(where string) []string {
		return strings.Fields(value(t, d, `SELECT handle FROM routers WHERE kind <> 'other' AND `+where+` ORDER BY id`))
	}
	generate := func(t *testing.T, handle string) string {
		conf, err := routerconf.Load(t.Context(), d, o.Box, handle, now)
		if err != nil {
			t.Fatal(err)
		}
		return conf
	}
	check := func(t *testing.T, handle string) {
		conf := generate(t, handle)
		if bin := os.Getenv("BIRD2_BIN"); bin != "" {
			parse(t, bin, handle, conf)
			parsed++
		}
		if reference == "" {
			return
		}
		got := sessions(conf)
		for _, name := range slices.Compact([]string{handle, strings.Replace(handle, "b2-", "b2-2025-", 1)}) {
			old, err := os.ReadFile(filepath.Join(reference, "ci-apiv4-"+name+".conf"))
			if err != nil {
				continue
			}
			want := sessions(string(old))
			if a, b := slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)); !slices.Equal(a, b) || len(b) == 0 {
				t.Errorf("%s: sessions with %v, want %v", name, a, b)
				continue
			}
			for addr, w := range want {
				g := got[addr]
				if w.limit == "" {
					g.limit = "" // the older system set no limit there
				}
				if g.limit == "" && w.limit == "100000" {
					w.limit = "" // its BIRD 1 template capped the exchange's own route servers, its BIRD 2 template did not
				}
				if w.origins == "" && w.allowed == "" {
					g.origins, g.allowed = "", ""
				}
				if w.origins != "" && w.allowed != "" {
					sets++
				}
				if g != w {
					t.Errorf("%s: session with %s\n got %+v\nwant %+v", name, addr, g, w)
				}
				compared++
			}
		}
	}
	two := all(`software = 'bird2'`)
	if len(two) == 0 {
		t.Fatal("no BIRD 2 router was imported")
	}
	for _, handle := range two {
		t.Run(handle, func(t *testing.T) { check(t, handle) })
	}
	// Routers on BIRD 1 get their configuration after an upgrade.
	one := all(`software = 'bird1'`)
	for _, handle := range one {
		if _, err := routerconf.Load(t.Context(), d, o.Box, handle, now); err == nil {
			t.Errorf("%s runs BIRD 1 and got a configuration", handle)
		}
	}
	if _, err := d.ExecContext(t.Context(), `UPDATE routers SET software = 'bird2' WHERE software = 'bird1'`); err != nil {
		t.Fatal(err)
	}
	for _, handle := range one {
		t.Run(handle+"-upgraded", func(t *testing.T) { check(t, handle) })
	}
	three := 0
	if bin := os.Getenv("BIRD3_BIN"); bin != "" {
		if _, err := d.ExecContext(t.Context(), `UPDATE routers SET software = 'bird3', software_version = NULL`); err != nil {
			t.Fatal(err)
		}
		for _, handle := range slices.Concat(two, one) {
			t.Run(handle+"-bird3", func(t *testing.T) { parse(t, bin, handle+"-3", generate(t, handle)); three++ })
		}
	}
	if reference != "" && (compared == 0 || sets == 0) {
		t.Errorf("compared %d sessions and %d registered sets; the reference was not understood", compared, sets)
	}
	t.Logf("%d routers on BIRD 2 and %d upgraded from BIRD 1; parsed with BIRD 2: %d, with BIRD 3: %d; sessions compared: %d, with registered origins and prefixes: %d", len(two), len(one), parsed, three, compared, sets)
}

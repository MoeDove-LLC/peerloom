package routerconf

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
)

// labScript starts BIRD once for every *.conf file, in a private network
// namespace per host. The first number in the file name is the last part of the
// host's addresses. All hosts share one LAN with an RTR server. The script says
// that it is done with a file named ready and runs until its input is closed.
// It needs no root and touches nothing outside.
const labScript = `set -eu
cd "$1"; bird=$2; pids=""; hosts=" "
trap 'kill $pids 2>/dev/null || true' EXIT
for f in *.conf; do $bird -p -c $f; done # fail at once on a syntax error
ip link set lo up; ip link add ixbr type bridge; ip addr add 185.6.36.1/24 dev ixbr; ip link set ixbr up
PEERLOOM_LAB_RTR=$1 "$3" -test.run '^TestLabRTR$' >rtr.err 2>&1 & pids="$pids $!"
until [ -e rtr.up ]; do sleep 0.05; done
for f in *.conf; do
  name=${f%.conf}; n=${name#"${name%%[0-9]*}"}; n=${n%%[!0-9]*}
  case $hosts in *" $n "*) eval "p=\$host$n" ;; *)
    unshare -n sleep 900 & p=$!; pids="$pids $p"; hosts="$hosts$n "; eval "host$n=$p"
    while [ "$(readlink /proc/$p/ns/net)" = "$(readlink /proc/$$/ns/net)" ]; do sleep 0.05; done
    ip link add port$n type veth peer name lan$n; ip link set lan$n netns $p; ip link set port$n master ixbr up
    nsenter -t $p -n sh -c "ip link set lo up; ip addr add 185.6.36.$n/24 dev lan$n; ip addr add 2001:7f8:18::$n/64 dev lan$n nodad; ip link set lan$n up" ;;
  esac
  nsenter -t $p -n $bird -f -c $f -s $name.ctl 2>$name.err & pids="$pids $!"
done
touch ready
read -r _ || :
`

var labRouters = []string{"server8-v4", "server8-v6", "collector9-v4", "collector9-v6", "collector7-v4", "collector7-v6", "dns6-v4", "dns6-v6"}

type lab struct {
	t                  *testing.T
	dir, bird, control string        // control is the path of birdc
	done               chan struct{} // closed when the script ended
	out                bytes.Buffer
	own                string // SQL that adds lines of the exchange
}

func (l *lab) write(name, body string) {
	l.t.Helper()
	// Written under another name first, so that nobody reads half a file.
	tmp := filepath.Join(l.dir, "."+name)
	if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
		l.t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(l.dir, name)); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lab) birdc(who string, command ...string) string {
	out, _ := exec.Command(l.control, append([]string{"-s", filepath.Join(l.dir, who+".ctl")}, command...)...).CombinedOutput()
	return string(out)
}

func (l *lab) start() {
	cmd := exec.Command("unshare", "-Urnm", "sh", "-c", labScript, "lab", l.dir, l.bird, os.Args[0])
	cmd.Stdout, cmd.Stderr = &l.out, &l.out
	in, err := cmd.StdinPipe()
	if err != nil {
		l.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		l.t.Fatal(err)
	}
	l.done = make(chan struct{})
	go func() { _ = cmd.Wait(); close(l.done) }()
	l.t.Cleanup(func() { in.Close(); <-l.done })
	l.wait("the lab to start", 20*time.Second, func() string {
		if _, err := os.Stat(filepath.Join(l.dir, "ready")); err != nil {
			return err.Error()
		}
		return ""
	})
}

// wait repeats a check until it returns "", and fails with its last answer.
func (l *lab) wait(what string, limit time.Duration, check func() string) {
	l.t.Helper()
	var last string
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if last = check(); last == "" {
			return
		}
		select {
		case <-l.done:
			l.t.Fatalf("the lab ended early: %s", l.out.String())
		default:
		}
	}
	l.t.Fatalf("waited %s for %s: %s", limit, what, last)
}

// sessions maps the BGP sessions of one router to what BIRD says about them.
func (l *lab) sessions(who string) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(l.birdc(who, "show", "protocols")) {
		if f := strings.Fields(line); len(f) > 4 && f[1] == "BGP" {
			out[f[0]] = strings.Join(f[3:], " ")
		}
	}
	return out
}

var labRoute = regexp.MustCompile(`(?m)^[0-9a-f][0-9a-f.:]*/\d+`)

// routes maps every prefix that a router holds from one session to its details.
func (l *lab) routes(who, session string) map[string]string {
	b := l.birdc(who, "show", "route", "all", "protocol", session)
	at, out := labRoute.FindAllStringIndex(b, -1), map[string]string{}
	for i, m := range at {
		end := len(b)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		out[b[m[0]:m[1]]] = b[m[0]:end]
	}
	return out
}

func labPrefix(family, block, n int) string {
	if family == 6 {
		return fmt.Sprintf("2a%02d:%d::/32", block-99, n)
	}
	return fmt.Sprintf("%d.%d.0.0/16", block, n)
}

const (
	labA, labB, labC, labD = 100, 101, 102, 103 // first part of each member's own prefixes
)

// labLongest is the longest MD5 key that works.
var labLongest = ("odd;}characters#" + strings.Repeat("-", MaxMD5))[:MaxMD5]

// configs fills a database with a small exchange, and writes what Peerloom
// generates for its routers and what the members run.
//
//	10 AS1213    filters by IRR, uses MD5, tells the route servers to skip AS64999
//	20 AS200000  a 32-bit ASN, steers its routes with large communities
//	30 AS64999   the longest MD5 key, steers its routes with standard communities
//	40 AS64510   in quarantine
//	50 AS64511   an MD5 key that is too long, as an import can leave behind
//	60 AS64512   uses another MD5 key than Peerloom
func (l *lab) configs(v Version) {
	t := l.t
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "lab.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatalf("%v in %s", err, q)
		}
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{3}, 32))
	exec(`INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Lab',10,'lab');
		INSERT INTO settings (key, value) VALUES ('routing', '{"maxLen4":24,"maxLen6":48,"maxPrefixes4":50,"maxPrefixes6":50,"transitAsns":[174],"rtr":[{"host":"185.6.36.1","port":3323}],"strictNobody":false}')`)
	for _, m := range []struct {
		n, asn    int
		name, md5 string
		rs, irr   bool
		state     string
	}{
		{8, 65501, "Route servers", "", false, false, "connected"},
		{9, 65502, "Collectors", "", true, false, "connected"},
		{10, 1213, "A", "k3y;}#of A", true, true, "connected"},
		{20, 200000, "B", "", true, false, "connected"},
		{30, 64999, "C", labLongest, true, false, "connected"},
		{40, 64510, "D", "quarantine", true, false, "quarantine"},
		{50, 64511, "E", labLongest + "!", true, false, "connected"},
		{60, 64512, "F", "the right key", true, false, "connected"},
	} {
		short := fmt.Sprintf("m%d", m.n)
		exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (?1,?2,?3,?3,'full',?4)`, m.n, m.name, short, m.asn)
		exec(`INSERT INTO ip_addresses (id,vlan_id,family,address,sort_key) VALUES (?1,1,4,?2,randomblob(16)),(1000+?1,1,6,?3,randomblob(16))`, m.n, fmt.Sprintf("185.6.36.%d", m.n), fmt.Sprintf("2001:7f8:18::%d", m.n))
		exec(`INSERT INTO ports (id,member_id) VALUES (?1,?1); INSERT INTO port_links (port_id,state) VALUES (?1,?2)`, m.n, m.state)
		exec(`INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv4_md5_enc,ipv6_enabled,ipv6_id,ipv6_md5_enc,rs_client,irr_filter,as112_client) VALUES (?1,?1,1,1,?1,nullif(?2,''),1,1000+?1,nullif(?3,''),?4,?5,?1 = 20)`,
			m.n, box.Seal(fmt.Sprintf("port_vlan:%d:ipv4_md5", m.n), m.md5), box.Seal(fmt.Sprintf("port_vlan:%d:ipv6_md5", m.n), m.md5), m.rs, m.irr)
	}
	exec(`INSERT INTO rs_rules (member_id,stage,position,peer_id,advertise) VALUES (10,'live',1,30,'deny')`)
	for _, f := range []int{4, 6} {
		exec(`INSERT INTO irr_prefixes VALUES (10,?,?,'x')`, f, labPrefix(f, labA, 1))
		exec(`INSERT INTO rs_rules (member_id,stage,position,peer_id,family,receive_prefix,receive) VALUES (30,'live',?1,20,?1,?2,'deny')`, f, labPrefix(f, labB, 1))
		for _, r := range []struct {
			kind       string
			n, asn     int
			quarantine bool
		}{{"server", 8, 65501, false}, {"collector", 9, 65502, false}, {"collector", 7, 65503, true}, {"as112", 6, 112, false}} {
			name := strings.Replace(r.kind, "as112", "dns", 1) // the first number in a handle is the host
			handle, address := fmt.Sprintf("%s%d-v%d", name, r.n, f), fmt.Sprintf("185.6.36.%d", r.n)
			if f == 6 {
				address = fmt.Sprintf("2001:7f8:18::%d", r.n)
			}
			exec(`INSERT INTO routers (handle,vlan_id,family,kind,name,short_name,router_id,peering_ip,asn,software,software_version,rpki,quarantine) VALUES (?1,1,?2,?3,?1,?1,?4,?5,?6,?7,?8,1,?9)`,
				handle, f, r.kind, fmt.Sprintf("185.6.36.%d", r.n), address, r.asn, fmt.Sprintf("bird%d", v.Major), fmt.Sprintf("%d.%d", v.Major, v.Minor), r.quarantine)
		}
	}
	if l.own != "" {
		exec(l.own)
	}
	for _, handle := range labRouters {
		// The IPv6 route server treats the community 0:RS strictly.
		exec(`UPDATE settings SET value = json_set(value, '$.strictNobody', json(?)) WHERE key = 'routing'`, fmt.Sprint(handle == "server8-v6"))
		conf, err := Load(ctx, d, box, handle, at)
		if err != nil {
			t.Fatal(err)
		}
		l.write(handle+".conf", strings.ReplaceAll(strings.ReplaceAll(conf, "/var/log/bird/", l.dir+"/"), "log syslog", "# log syslog"))
	}
}

// member writes the config of one member's router. Every route may come with
// statements that run before it is announced.
func (l *lab) member(n, asn int, md5 string, routers []int, routes func(family int) [][2]string) {
	var b strings.Builder
	fmt.Fprintf(&b, "router id 185.6.36.%d;\nlog \"%s/m%[1]d.log\" all;\nprotocol device {}\n", n, l.dir)
	for _, f := range []int{4, 6} {
		fmt.Fprintf(&b, "protocol static static%d {\n  ipv%[1]d;\n", f)
		filter := ""
		for _, r := range routes(f) {
			fmt.Fprintf(&b, "  route %s blackhole;\n", r[0])
			filter += fmt.Sprintf("  if net = %s then { %s }\n", r[0], r[1])
		}
		fmt.Fprintf(&b, "}\nfilter out%d {\n  if source != RTS_STATIC then reject;\n%s  accept;\n}\n", f, filter)
		for _, r := range routers {
			local, remote := fmt.Sprintf("185.6.36.%d", n), fmt.Sprintf("185.6.36.%d", r)
			if f == 6 {
				local, remote = fmt.Sprintf("2001:7f8:18::%d", n), fmt.Sprintf("2001:7f8:18::%d", r)
			}
			key := ""
			if md5 != "" {
				key = "authentication md5; password \"" + md5 + "\";"
			}
			fmt.Fprintf(&b, "protocol bgp to%d_v%d {\n  local %s as %d;\n  neighbor %s as %d;\n  connect delay time 1; connect retry time 2; error wait time 1, 2; enforce first as off; %s\n  ipv%[2]d { import all; export filter out%[2]d; };\n}\n",
				r, f, local, asn, remote, map[int]int{6: 112, 7: 65503, 8: 65501, 9: 65502}[r], key)
		}
	}
	l.write(fmt.Sprintf("m%d.conf", n), b.String())
}

// TestPolicyWithLiveSessions checks the generated configs with real BGP
// sessions over IPv4 and IPv6 and a real RTR server.
func TestPolicyWithLiveSessions(t *testing.T) {
	ran := false
	for env, v := range map[string]Version{"BIRD2_BIN": {2, 17}, "BIRD3_BIN": {3, 1}} {
		bird := os.Getenv(env)
		if os.Getenv("PEERLOOM_LAB") == "" || bird == "" {
			continue
		}
		ran = true
		t.Run(env, func(t *testing.T) { t.Parallel(); livePolicy(t, bird, v) })
	}
	if !ran {
		t.Skip("set PEERLOOM_LAB=1 and BIRD2_BIN or BIRD3_BIN to run live BGP sessions")
	}
}

func livePolicy(t *testing.T, bird string, v Version) {
	l := &lab{t: t, dir: t.TempDir(), bird: bird, control: filepath.Join(filepath.Dir(bird), "birdc")}
	l.configs(v)
	none := func(int) [][2]string { return nil }
	odd := map[int]map[string]string{ // what member A should not announce, and the reason
		4: {"100.1.5.0/24": "9", labPrefix(4, labA, 2): "9", "10.5.0.0/16": "3", "100.1.0.0/25": "1"},
		6: {"2a01:1:5::/48": "9", labPrefix(6, labA, 2): "9", "fc00:5::/32": "3", "2a01:1::/49": "1"},
	}
	l.member(10, 1213, "k3y;}#of A", []int{8, 9}, func(f int) (out [][2]string) {
		for _, p := range append(slices.Sorted(maps.Keys(odd[f])), labPrefix(f, labA, 1)) {
			out = append(out, [2]string{p, "bgp_large_community.add((65501, 1000, 1));"}) // claims to be checked
		}
		return out
	})
	large := func(value string) string { return "bgp_large_community.add((" + value + "));" }
	standard := func(value string) string { return "bgp_community.add((" + value + "));" }
	l.member(20, 200000, "", []int{8, 9, 6}, func(f int) [][2]string {
		return [][2]string{
			{labPrefix(f, labB, 1), ""},
			{labPrefix(f, labB, 2), large("65501, 0, 1213")},                              // not to A
			{labPrefix(f, labB, 3), large("65501, 0, 0") + large("65501, 1, 1213")},       // only to A
			{labPrefix(f, labB, 4), large("65501, 102, 0")},                               // twice longer for everybody
			{labPrefix(f, labB, 5), large("65501, 101, 1213")},                            // once longer for A
			{labPrefix(f, labB, 6), "bgp_path.prepend(174);"},                             // leaks a transit network
			{labPrefix(f, labB, 7), ""},                                                   // for the ROAs
			{labPrefix(f, labB, 8), large("65501, 0, 1213") + large("65501, 103, 64999")}, // not to A, much longer for C
		}
	})
	l.member(30, 64999, labLongest, []int{8, 9}, func(f int) [][2]string {
		return [][2]string{
			{labPrefix(f, labC, 1), ""},
			{labPrefix(f, labC, 2), standard("0, 1213")},                            // not to A
			{labPrefix(f, labC, 3), standard("0, 65501") + standard("65501, 1213")}, // only to A
			{labPrefix(f, labC, 4), standard("0, 65501")},                           // to nobody
		}
	})
	l.member(40, 64510, "quarantine", []int{7, 8}, func(f int) [][2]string { return [][2]string{{labPrefix(f, labD, 1), ""}} })
	l.member(50, 64511, "", []int{8}, none)
	l.member(60, 64512, "the wrong key", []int{8}, none)
	l.start()

	each := func(run func(family int)) { run(4); run(6) }
	session := func(router string, n, asn, family int) string {
		if router == "server8" {
			return fmt.Sprintf("pb_%04d_as%d", n, asn)
		}
		return fmt.Sprintf("pb_as%d_vli%d_ipv%d", asn, n, family)
	}
	up := func(router string, n, asn int) {
		each(func(f int) {
			who, name := fmt.Sprintf("%s-v%d", router, f), session(router, n, asn, f)
			l.wait(who+" "+name, 40*time.Second, func() string {
				if s := l.sessions(who)[name]; !strings.Contains(s, "Established") {
					return "the session is " + s
				}
				return ""
			})
		})
	}
	// received waits until a member holds exactly these prefixes from the
	// route server.
	received := func(when string, n, family int, want ...string) {
		t.Helper()
		slices.Sort(want)
		l.wait(fmt.Sprintf("%s: IPv%d routes of member %d", when, family, n), 15*time.Second, func() string {
			got := slices.Sorted(maps.Keys(l.routes(fmt.Sprintf("m%d", n), fmt.Sprintf("to8_v%d", family))))
			if !slices.Equal(got, want) {
				return fmt.Sprintf("got %v, want %v", got, want)
			}
			return ""
		})
	}
	marked := func(when, router string, n, asn, family int, prefix string, marks ...string) {
		t.Helper()
		who := fmt.Sprintf("%s-v%d", router, family)
		l.wait(fmt.Sprintf("%s: %s at %s", when, prefix, who), 15*time.Second, func() string {
			text := l.routes(who, session(router, n, asn, family))[prefix]
			for _, m := range marks {
				if bad, found := strings.CutPrefix(m, "!"); found && strings.Contains(text, bad) || !found && !strings.Contains(text, m) {
					return fmt.Sprintf("want %s in %q", m, text)
				}
			}
			return ""
		})
	}
	b := func(family int, ns ...int) (out []string) {
		for _, n := range ns {
			out = append(out, labPrefix(family, labB, n))
		}
		return out
	}
	c := func(family int, ns ...int) (out []string) {
		for _, n := range ns {
			out = append(out, labPrefix(family, labC, n))
		}
		return out
	}

	for _, m := range [][2]int{{10, 1213}, {20, 200000}, {30, 64999}} { // A and C with MD5 keys
		up("server8", m[0], m[1])
		up("collector9", m[0], m[1])
	}
	up("dns6", 20, 200000)
	up("collector7", 40, 64510)
	up("collector9", 8, 65501) // the collector and the route server also talk to each other

	// The RTR server is connected but has not answered. Routes that will turn
	// out to be invalid are accepted for now.
	each(func(f int) {
		received("no ROAs yet", 10, f, append(b(f, 1, 3, 4, 5, 7), c(f, 1, 3)...)...)
		marked("no ROAs yet", "server8", 20, 200000, f, labPrefix(f, labB, 7), "(65501, 1000, 2)")
		marked("no ROAs yet", "collector9", 20, 200000, f, labPrefix(f, labB, 7), "(65502, 1000, 2)")
		marked("no ROAs yet", "dns6", 20, 200000, f, labPrefix(f, labB, 7), "200000")
	})
	roas := func(serial int, origins map[int]int) {
		text := fmt.Sprintln(serial)
		each(func(f int) {
			for n, asn := range origins {
				text += fmt.Sprintln(labPrefix(f, labB, n), map[int]int{4: 16, 6: 32}[f], asn)
			}
		})
		l.write("roas", text)
	}

	// What everybody gets apart from the routes whose ROAs change.
	rest := func(when string, extra ...int) {
		t.Helper()
		each(func(f int) {
			received(when, 10, f, append(b(f, append(extra, 3, 4, 5)...), c(f, 1, 3)...)...)
			forB := append(c(f, 1, 2), labPrefix(f, labA, 1))
			if f == 4 { // a standard community cannot name a 32-bit peer
				forB = append(forB, c(f, 3, 4)...)
			}
			received(when, 20, f, forB...)
			forC := b(f, 2, 4, 5, 8) // A's rule keeps its route from C, and C refuses the first route of B
			if slices.Contains(extra, 7) {
				forC = append(forC, b(f, 7)...)
			}
			received(when, 30, f, forC...)
		})
	}

	roas(1, map[int]int{1: 200000, 4: 200000, 7: 9999})
	rest("late first answer", 1)
	each(func(f int) {
		marked("late first answer", "server8", 20, 200000, f, labPrefix(f, labB, 7), "(65501, 1101, 13)")
		marked("late first answer", "server8", 20, 200000, f, labPrefix(f, labB, 1), "(65501, 1000, 1)")
		marked("late first answer", "collector9", 20, 200000, f, labPrefix(f, labB, 7), "(65502, 1101, 13)")
		marked("late first answer", "dns6", 20, 200000, f, labPrefix(f, labB, 7), "!200000")
	})

	roas(2, map[int]int{1: 9999, 4: 200000, 7: 200000})
	rest("changed ROAs", 7)
	each(func(f int) {
		marked("changed ROAs", "server8", 20, 200000, f, labPrefix(f, labB, 1), "(65501, 1101, 13)")
		marked("changed ROAs", "server8", 20, 200000, f, labPrefix(f, labB, 7), "(65501, 1000, 1)", "!(65501, 1101, 13)")
		marked("changed ROAs", "collector9", 20, 200000, f, labPrefix(f, labB, 1), "(65502, 1101, 13)")
		marked("changed ROAs", "collector9", 20, 200000, f, labPrefix(f, labB, 7), "(65502, 1000, 1)", "!(65502, 1101, 13)")
		marked("changed ROAs", "dns6", 20, 200000, f, labPrefix(f, labB, 1), "!200000")
		marked("changed ROAs", "dns6", 20, 200000, f, labPrefix(f, labB, 7), "200000")
	})

	each(func(f int) {
		// BIRD 2 prints BGP.as_path, BIRD 3 prints bgp_path.
		for _, x := range []struct {
			member, route int
			path          string
		}{{10, 4, "200000 200000 200000"}, {10, 5, "200000 200000"}, {30, 4, "200000 200000 200000"}, {30, 5, "200000"}, {30, 8, "200000 200000 200000 200000"}} {
			if text := l.routes(fmt.Sprintf("m%d", x.member), fmt.Sprintf("to8_v%d", f))[labPrefix(f, labB, x.route)]; !strings.Contains(text, "path: "+x.path+"\n") {
				t.Errorf("member %d should see the path %s: %s", x.member, x.path, text)
			}
		}
		for who, name := range map[string]string{"m20": fmt.Sprintf("to8_v%d", f), "m10": fmt.Sprintf("to8_v%d", f)} {
			for p, text := range l.routes(who, name) {
				if strings.Contains(text, "65501, ") || strings.Contains(text, "65501,") {
					t.Errorf("internal communities leaked to %s with %s: %s", who, p, text)
				}
			}
		}
		// Rejected routes stay at the route server with their reason. The
		// collector notes every reason, and that a route came from the server.
		for p, why := range odd[f] {
			marked("reasons", "server8", 10, 1213, f, p, "(65501, 1101, "+why+")", "!(65501, 1000, 1)")
			marked("reasons", "collector9", 10, 1213, f, p, "(65502, 1101, "+why+")", "(65502, 1101, 9)")
		}
		marked("transit", "server8", 20, 200000, f, labPrefix(f, labB, 6), "(65501, 1101, 14)")
		marked("transit", "collector9", 20, 200000, f, labPrefix(f, labB, 6), "(65502, 1101, 14)")
		marked("from the server", "collector9", 8, 65501, f, labPrefix(f, labA, 1), "(65502, 1001, 1100)")
		if got := l.routes("m10", fmt.Sprintf("to9_v%d", f)); len(got) != 0 {
			t.Errorf("the collector announced something: %v", got)
		}
		if got := len(l.routes("m20", fmt.Sprintf("to6_v%d", f))); got != 2 {
			t.Errorf("AS112 announced %d routes, want 2", got)
		}
		// Quarantine is a world of its own.
		marked("quarantine", "collector7", 40, 64510, f, labPrefix(f, labD, 1), "(65503, 1000, 2)")
		if got := l.sessions(fmt.Sprintf("collector7-v%d", f)); len(got) != 1 {
			t.Errorf("the quarantine router has other sessions: %v", got)
		}
		for _, router := range []string{"server8", "collector9"} {
			if got, there := l.sessions(fmt.Sprintf("%s-v%d", router, f))[session(router, 40, 64510, f)]; there {
				t.Errorf("%s talks to a port in quarantine: %s", router, got)
			}
		}
		// Different keys never meet, and a key that BIRD cannot load costs its
		// own session only.
		servers := l.sessions(fmt.Sprintf("server8-v%d", f))
		if got := servers["pb_0060_as64512"]; got == "" || strings.Contains(got, "Established") {
			t.Errorf("a session with the wrong MD5 key is %q", got)
		}
		if got := servers["pb_0050_as64511"]; !strings.HasPrefix(got, "down") {
			t.Errorf("a session with a key that is too long is %q, want down", got)
		}
	})
	for _, r := range labRouters {
		if got := l.birdc(r, "show", "status"); !strings.Contains(got, "Daemon is up and running") {
			t.Errorf("%s: %s", r, got)
		}
		if b, err := os.ReadFile(filepath.Join(l.dir, r+".log")); err != nil || strings.Contains(string(b), "RPKI reload not active") {
			t.Errorf("%s does not check its routes again when ROAs change (%v)", r, err)
		}
	}
}

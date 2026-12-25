package api

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/cloudflare"
	"peerloom/internal/cloudflare/cloudflaretest"
	"peerloom/internal/jobs"
)

const (
	ptrLAN   = "2.0.192.in-addr.arpa"
	ptrOther = "3.0.192.in-addr.arpa"
	ptrSix   = "1.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa"
)

type ptrLab struct {
	*harness
	there *cloudflaretest.Standin
}

// newPTRLab has a VLAN with both families and hosts .10 to .12, and a second
// VLAN with a subnet of its own. The zones are at the stand-in, a token is
// stored, and nothing is switched on.
func newPTRLab(t *testing.T) *ptrLab {
	pause, wait := ptrPause, ptrWait
	ptrPause, ptrWait = 0, 0
	t.Cleanup(func() { ptrPause, ptrWait = pause, wait })
	h := newHarness(t)
	h.BaseURL = "https://ixp.example.net"
	there := &cloudflaretest.Standin{Zones: []cloudflare.Zone{{ID: "z4", Name: ptrLAN, Status: "active"}, {ID: "z5", Name: ptrOther, Status: "active"}, {ID: "z6", Name: ptrSix, Status: "active"}, {ID: "zz", Name: "example.net", Status: "active"}}}
	h.Cloudflare = there
	h.exec(`INSERT INTO infrastructures (id,name,short_name,is_primary) VALUES (1,'LAN One','one',1);
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'Peering LAN',10,'peering'),(2,1,'Second LAN',20,'second');
		INSERT INTO subnets (vlan_id,family,prefix) VALUES (1,4,'192.0.2.0/24'),(1,6,'2001:db8:1::/64'),(2,4,'192.0.3.0/24');
		INSERT INTO jobs (name, every_seconds, next_run_at) VALUES ('ptr-records', 21600, '2099-01-01T00:00:00.000Z')`)
	l := &ptrLab{h, there}
	for i := range 3 {
		l.host(i+1, fmt.Sprintf("192.0.2.%d", 10+i), fmt.Sprintf("h%d.example.net", 10+i))
	}
	l.ok("PUT", "/ptr/settings", map[string]any{"ttl": 1, "token": cloudflaretest.Token}, nil)
	return l
}

// host gives member 2 another port on VLAN 1, with an IPv4 address and a name.
func (l *ptrLab) host(id int, ip, name string) {
	l.t.Helper()
	l.address(int64(id), 1, ip)
	l.exec(`INSERT INTO ports (id,member_id) VALUES (?1,2); INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv4_hostname) VALUES (?1,?1,1,1,?1,?2)`, id, name)
}

func (l *ptrLab) ok(method, path string, body, out any) {
	l.t.Helper()
	var raw json.RawMessage
	if c := l.call("op", method, path, body, &raw); c != 200 {
		l.t.Fatalf("%s %s: %d %s", method, path, c, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			l.t.Fatal(err)
		}
	}
}

func (l *ptrLab) refused(status int, code, method, path string, body any) map[string]any {
	l.t.Helper()
	var got struct {
		Error struct {
			Code    string
			Details map[string]any
			Fields  map[string]string
		}
	}
	if c := l.call("op", method, path, body, &got); c != status || got.Error.Code != code {
		l.t.Fatalf("%s %s: %d %+v, want %d %s", method, path, c, got, status, code)
	}
	return got.Error.Details
}

func (l *ptrLab) run() ptrOutcome {
	l.t.Helper()
	out, err := l.ptrSync(l.t.Context(), 0)
	if err != nil {
		l.t.Fatal(err)
	}
	return out
}

func (l *ptrLab) on(vlan int64, family int) PTRSubnet {
	l.t.Helper()
	in := map[string]any{"vlanId": vlan, "family": family}
	l.ok("POST", "/ptr/plan", in, nil)
	var page ptrPageReply
	l.ok("POST", "/ptr/subnets", in, &page)
	return l.subnet(vlan, family)
}

func (l *ptrLab) subnet(vlan int64, family int) PTRSubnet {
	l.t.Helper()
	var page ptrPageReply
	l.ok("GET", "/ptr", nil, &page)
	i := slices.IndexFunc(page.Subnets, func(s PTRSubnet) bool { return s.VLANID == vlan && s.Family == family })
	if i < 0 {
		return PTRSubnet{}
	}
	return page.Subnets[i]
}

// lines are "address state step here|there reason", as the list shows them.
func (l *ptrLab) lines(query string) (out []string) {
	l.t.Helper()
	var page Page[PTRLine]
	l.ok("GET", "/ptr/records"+query, nil, &page)
	for _, x := range page.Items {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s %s %s|%s %s", x.Address, x.State, x.Step, x.Here, strings.Join(x.There, ","), x.Reason)))
	}
	return out
}

func (l *ptrLab) holds(zone string, want ...string) {
	l.t.Helper()
	slices.Sort(want)
	if got := l.there.Say(zone); !slices.Equal(got, want) {
		l.t.Errorf("%s holds\n  %s\nwant\n  %s", zone, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// asked tells whether a run was asked for, and takes the request back.
func (l *ptrLab) asked() bool {
	l.t.Helper()
	res, err := l.DB.Exec(`UPDATE jobs SET requested_at = NULL WHERE name = 'ptr-records' AND requested_at IS NOT NULL`)
	if err != nil {
		l.t.Fatal(err)
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func TestPTRZones(t *testing.T) {
	for prefix, want := range map[string][]string{
		"192.0.2.0/24":     {"2.0.192.in-addr.arpa"},
		"192.0.2.128/25":   {"2.0.192.in-addr.arpa"}, // the zone of the whole /24
		"192.0.2.6/31":     {"2.0.192.in-addr.arpa"},
		"192.0.2.0/23":     {"2.0.192.in-addr.arpa", "3.0.192.in-addr.arpa"},
		"10.20.0.0/16":     {"20.10.in-addr.arpa"},
		"2001:db8:1::/64":  {"0.0.0.0.1.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa"},
		"2001:db8::/47":    {"0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa", "1.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa"},
		"2001:db8::10/127": {strings.TrimPrefix(ptrName(netip.MustParseAddr("2001:db8::10")), "0.")},
	} {
		var got []string
		for _, p := range ptrPieces(netip.MustParsePrefix(prefix)) {
			got = append(got, ptrZoneName(p))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s needs %v, want %v", prefix, got, want)
		}
	}
	if n := len(ptrPieces(netip.MustParsePrefix("255.255.240.0/20"))); n != 16 {
		t.Errorf("a /20 at the end has %d zones", n)
	}
	// Subnets of every size: each address in one lies in exactly one of its zones.
	r := rand.New(rand.NewPCG(1, 1))
	for _, all := range []int{32, 128} {
		for bits := 1; bits <= all; bits++ {
			b := make([]byte, all/8)
			random := func() netip.Addr {
				for i := range b {
					b[i] = byte(r.Uint32())
				}
				ip, _ := netip.AddrFromSlice(b)
				return ip
			}
			p, _ := random().Prefix(bits)
			for range 20 {
				in, net := random().AsSlice(), p.Addr().AsSlice()
				for i := range in { // the bits of the subnet, then random ones
					mask := byte(0xff << max(0, min(8, 8*(i+1)-bits)))
					in[i] = net[i]&mask | in[i]&^mask
				}
				ip, _ := netip.AddrFromSlice(in)
				n := 0
				for _, piece := range ptrPieces(p) {
					if strings.HasSuffix(ptrName(ip), "."+ptrZoneName(piece)) {
						n++
					}
				}
				if back, ok := ptrAddress(ptrName(ip)); !p.Contains(ip) || n != 1 || !ok || back != ip {
					t.Fatalf("%s in %s lies in %d of its zones %v, and its name means %s", ip, p, n, ptrPieces(p), back)
				}
			}
		}
	}
	for _, ip := range []string{"192.0.2.1", "2001:db8:1::a1"} {
		if got, ok := ptrAddress(strings.ToUpper(ptrName(netip.MustParseAddr(ip)))); !ok || got.String() != ip {
			t.Errorf("%s became %s", ip, got)
		}
	}
	// Names of divided zones and of whole zones are no addresses.
	for _, name := range []string{"0-25.2.0.192.in-addr.arpa", "2.0.192.in-addr.arpa", "1.0/25.2.0.192.in-addr.arpa", "01.2.0.192.in-addr.arpa", "1.2.0.192.example.net", "0.8.b.d.ip6.arpa"} {
		if ip, ok := ptrAddress(name); ok {
			t.Errorf("%s was read as %s", name, ip)
		}
	}
	zones := []cloudflare.Zone{{ID: "wide", Name: "0.192.in-addr.arpa", Status: "active"}, {ID: "old", Name: ptrLAN, Status: "moved"}, {ID: "new", Name: ptrLAN, Status: "active"}, {ID: "not", Name: "12.0.192.in-addr.arpa", Status: "active"},
		{ID: "soon", Name: ptrOther, Status: "pending"}, {ID: "alone", Name: "4.0.193.in-addr.arpa", Status: "pending"}}
	// The world does not ask a zone that is still pending, so a wider one in use goes first.
	for name, want := range map[string]string{"9." + ptrLAN: "new", "9.9.0.192.in-addr.arpa": "wide", "9.2.0.193.in-addr.arpa": "", "9.112.0.192.in-addr.arpa": "wide", "9." + ptrOther: "wide", "9.4.0.193.in-addr.arpa": "alone"} {
		if z, _ := ptrZone(zones, name); z.ID != want {
			t.Errorf("%s is in %q, want %q", name, z.ID, want)
		}
	}
}

// Nothing is asked before a token is stored and a subnet is switched on, and
// looking at the page never asks.
func TestPTRAsksNobodyUntold(t *testing.T) {
	l := newPTRLab(t)
	for _, path := range []string{"/ptr", "/ptr/records", "/ptr/marks?port=1", "/ptr/marks?vlan=1"} {
		l.ok("GET", path, nil, nil)
	}
	l.exec(`UPDATE port_vlans SET ipv4_hostname = 'new.example.net' WHERE id = 1`)
	if l.asked() {
		t.Error("a run was asked for although nothing is switched on")
	}
	if said, err := l.ptrJob(t.Context()); err != nil || said != jobs.Say("ptr_off") {
		t.Errorf("the job said %s %v", said, err)
	}
	l.ok("POST", "/ptr/compare", nil, nil)
	if same, err := l.PTRRun(t.Context(), &strings.Builder{}, true); err != nil || !same {
		t.Errorf("from the shell: %v %v", same, err)
	}
	if len(l.there.Calls) > 0 {
		t.Errorf("asked without being told to: %v", l.there.Calls)
	}
	l.exec(`DELETE FROM settings WHERE key = 'ptr'`)
	in := map[string]any{"vlanId": 1, "family": 4}
	for path, body := range map[string]any{"/ptr/test": nil, "/ptr/plan": in, "/ptr/compare": nil, "/ptr/sync": nil, "/ptr/subnets": in} {
		l.refused(409, "ptr_no_token", "POST", path, body)
	}
	for method, paths := range map[string][]string{"GET": {"/ptr", "/ptr/records", "/ptr/marks"}, "POST": {"/ptr/test", "/ptr/plan", "/ptr/compare", "/ptr/sync", "/ptr/subnets", "/ptr/choices", "/ptr/subnets/1/off", "/ptr/subnets/1/deletions"}, "PUT": {"/ptr/settings"}} {
		for _, path := range paths {
			for user, want := range map[string]int{"": 401, "view": 403, "mgr": 403} {
				if got := l.call(user, method, path, map[string]any{}, nil); got != want {
					t.Errorf("%s %s as %q: %d", method, path, user, got)
				}
			}
		}
	}
	if len(l.there.Calls) > 0 {
		t.Errorf("asked without a token: %v", l.there.Calls)
	}
}

func TestPTRToken(t *testing.T) {
	l := newPTRLab(t)
	var raw json.RawMessage
	l.ok("GET", "/ptr", nil, &raw)
	var stored string
	l.DB.QueryRow(`SELECT value FROM settings WHERE key = 'ptr'`).Scan(&stored)
	if strings.Contains(string(raw), cloudflaretest.Token) || strings.Contains(stored, cloudflaretest.Token) || !strings.Contains(stored, `"tokenEnc":"v1:`) {
		t.Errorf("the token can be read: %s %s", raw, stored)
	}
	for ttl, want := range map[int]int{0: 422, 59: 422, 86401: 422, 60: 200, 86400: 200, 1: 200} {
		if c := l.call("op", "PUT", "/ptr/settings", map[string]any{"ttl": ttl}, nil); c != want {
			t.Errorf("TTL %d: %d", ttl, c)
		}
	}
	test := func() (string, string) {
		t.Helper()
		var page ptrPageReply
		l.ok("POST", "/ptr/test", nil, &page)
		return page.Problem, page.Detail
	}
	if problem, detail := test(); problem != "" {
		t.Fatalf("a good token: %s %s", problem, detail)
	}
	s := l.there
	zones := s.Zones
	for name, c := range map[string]struct {
		set    func()
		want   string
		detail string
	}{
		"disabled":      {func() { s.Status = "disabled" }, "token_disabled", "Invalid access token (9109)"},
		"run out":       {func() { s.Status = "expired" }, "token_expired", ""},
		"no zone right": {func() { s.NoZones = true }, "no_zone_right", "Unauthorized"},
		"no zones":      {func() { s.Zones = nil }, "no_zones", ""},
		"no reverse":    {func() { s.Zones = zones[3:] }, "no_reverse", ""},
		"cannot change": {func() { s.ReadOnly = []string{"z4", "z6"} }, "no_write", ptrLAN + ", " + ptrSix},
		"busy":          {func() { s.Busy, s.After = 1, 90 }, "busy", "throttling"},
		"down":          {func() { s.Down = true }, "unreachable", "connection refused"},
		"of an account": {func() { s.Account = true }, "", ""},
	} {
		s.Status, s.NoZones, s.Zones, s.ReadOnly, s.Busy, s.Down, s.Account = "", false, zones, nil, 0, false, false
		c.set()
		if problem, detail := test(); problem != c.want || !strings.Contains(detail, c.detail) {
			t.Errorf("%s: %q %q", name, problem, detail)
		}
	}
	s.Status, s.NoZones, s.Zones, s.ReadOnly, s.Busy, s.Down, s.Account = "", false, zones, nil, 0, false, false
	for _, b := range s.Batches {
		if len(b.Deletes)+len(b.Patches)+len(b.Posts) > 0 {
			t.Errorf("the test of the token changed something: %+v", b)
		}
	}
	l.ok("PUT", "/ptr/settings", map[string]any{"ttl": 1, "token": "another"}, nil)
	if problem, _ := test(); problem != "token_wrong" {
		t.Errorf("a wrong token: %s", problem)
	}
	// With another secret key the stored token is lost, and the page says so.
	l.exec(`UPDATE settings SET value = json_set(value, '$.tokenEnc', 'v1:AAAA') WHERE key = 'ptr'`)
	var page ptrPageReply
	if l.ok("GET", "/ptr", nil, &page); !page.TokenLost {
		t.Error("nothing says that the token cannot be read")
	}
	l.refused(409, "ptr_token_lost", "POST", "/ptr/test", nil)
}

// The life of a subnet: look ahead, switch on, conflicts, changes by others.
func TestPTRSubnet(t *testing.T) {
	l := newPTRLab(t)
	same := l.there.Add("z4", "10."+ptrLAN, "H10.example.net", "made by hand")
	l.there.Add("z4", "11."+ptrLAN, "old.example.net", "")
	l.there.Add("z4", "77."+ptrLAN, "printer.example.net", "")
	l.there.Records["z4"] = append(l.there.Records["z4"], cloudflare.Record{ID: "ns", Type: "NS", Name: ptrLAN, Content: "ns.example.net"})

	var plan struct {
		Counts map[string]int
		Lines  []PTRLine
		Zones  []PTRZone
	}
	in := map[string]any{"vlanId": 1, "family": 4}
	l.ok("POST", "/ptr/plan", in, &plan)
	if want := map[string]int{"take": 1, "conflict": 1, "add": 1, "unknown": 1}; !reflect.DeepEqual(plan.Counts, want) || len(plan.Lines) != 4 || plan.Zones[0] != (PTRZone{ptrLAN, "active"}) {
		t.Errorf("the look ahead: %+v", plan)
	}
	if len(l.there.Batches) > 0 || l.subnet(1, 4).ID != 0 {
		t.Error("looking ahead changed something")
	}
	l.on(1, 4)
	if !l.asked() {
		t.Error("switching on asks for a run")
	}
	if got := l.subnet(1, 4); !got.On || got.Counts["waiting"] != 3 || got.Names != 3 {
		t.Errorf("before the first run: %+v", got)
	}
	out := l.run()
	if out.added != 1 || out.taken != 1 || out.changed+out.removed+out.failed != 0 || out.conflicts != 1 {
		t.Errorf("first run: %+v", out)
	}
	l.holds("z4", "10."+ptrLAN+" H10.example.net", "11."+ptrLAN+" old.example.net", "12."+ptrLAN+" h12.example.net", "77."+ptrLAN+" printer.example.net", ptrLAN+" ns.example.net")
	for _, r := range l.there.Records["z4"] {
		if want := map[string]string{"12." + ptrLAN: "Peerloom", "10." + ptrLAN: "made by hand"}[r.Name]; r.Comment != want {
			t.Errorf("%s has the comment %q", r.Name, r.Comment)
		}
	}
	if got, want := l.lines("?state="), []string{"192.0.2.10 ok  h10.example.net|", "192.0.2.11 conflict  h11.example.net|old.example.net", "192.0.2.12 ok  h12.example.net|", "192.0.2.77 unknown  |printer.example.net"}; !slices.Equal(got, want) {
		t.Errorf("the list:\n%s", strings.Join(got, "\n"))
	}
	if got := l.lines("?q=printer"); len(got) != 1 || len(l.lines("?state=ok&subnet=99")) != 0 || len(l.lines("?size=2&page=2")) != 2 {
		t.Errorf("filters: %v", got)
	}
	// A run that finds nothing to do sends nothing and logs nothing.
	batches := len(l.there.Batches)
	if out := l.run(); out.same != 2 || len(l.there.Batches) != batches {
		t.Errorf("second run: %+v", out)
	}
	var entries int
	var summary, changes string
	l.DB.QueryRow(`SELECT count(*), max(summary), max(changes) FROM audit_log WHERE entity = 'ptr' AND action = 'sync'`).Scan(&entries, &summary, &changes)
	if entries != 1 || summary != "192.0.2.10, 192.0.2.12" || changes != `{"recordsAdded":[null,1],"recordsTaken":[null,1]}` {
		t.Errorf("the log: %d %s %s", entries, summary, changes)
	}

	// The conflict: left alone, asked again, taken over.
	id := l.subnet(1, 4).ID
	choose := func(choice string, there string, want int) {
		t.Helper()
		var got map[string]int
		if l.ok("POST", "/ptr/choices", map[string]any{"choice": choice, "records": []any{map[string]any{"subnetId": id, "address": "192.0.2.11", "there": []string{there}}, map[string]any{"subnetId": id, "address": "192.0.2.77", "there": []string{"printer.example.net"}}}}, &got); got["changed"] != want {
			t.Errorf("%s: %v", choice, got)
		}
	}
	choose("leave", "old.example.net", 1)
	if out := l.run(); out.conflicts != 0 || l.lines("?state=left")[0] != "192.0.2.11 left  h11.example.net|old.example.net" {
		t.Errorf("left alone: %+v", out)
	}
	// With another name there the question is a new one.
	l.there.Records["z4"][1].Content = "newer.example.net"
	if out := l.run(); out.conflicts != 1 {
		t.Errorf("a decision about another name was used: %+v", out)
	}
	choose("take", "old.example.net", 0) // a page that was loaded before
	choose("take", "newer.example.net", 1)
	if got := l.lines("?q=192.0.2.11"); got[0] != "192.0.2.11 waiting change h11.example.net|newer.example.net" {
		t.Errorf("after the decision: %v", got)
	}
	l.there.Records["z4"][1].Content = "newest.example.net"
	if out := l.run(); out.conflicts != 1 || out.changed != 0 {
		t.Errorf("taken over although nobody saw this name: %+v", out)
	}
	choose("take", "newest.example.net", 1)
	if out := l.run(); out.changed != 1 || out.conflicts != 0 {
		t.Errorf("taken over: %+v", out)
	}
	l.holds("z4", "10."+ptrLAN+" H10.example.net", "11."+ptrLAN+" h11.example.net", "12."+ptrLAN+" h12.example.net", "77."+ptrLAN+" printer.example.net", ptrLAN+" ns.example.net")

	// Somebody changes one of ours, deletes another and adds one beside the third.
	records := l.there.Records["z4"]
	records[0].Content = "wrong.example.net"
	l.there.Records["z4"] = slices.DeleteFunc(records, func(r cloudflare.Record) bool { return r.Name == "12."+ptrLAN })
	l.there.Add("z4", "11."+ptrLAN, "beside.example.net", "")
	if out := l.run(); out.changed != 1 || out.added != 1 || out.conflicts != 1 {
		t.Errorf("put right: %+v", out)
	}
	l.holds("z4", "10."+ptrLAN+" h10.example.net", "11."+ptrLAN+" beside.example.net", "11."+ptrLAN+" h11.example.net", "12."+ptrLAN+" h12.example.net", "77."+ptrLAN+" printer.example.net", ptrLAN+" ns.example.net")
	if r := l.there.Records["z4"][0]; r.ID != same || r.Comment != "Peerloom" {
		t.Errorf("the record that was put right: %+v", r)
	}
	choose("take", "beside.example.net", 1)
	l.run()
	if got := l.there.Say("z4"); slices.Contains(got, "11."+ptrLAN+" beside.example.net") || !slices.Contains(got, "11."+ptrLAN+" h11.example.net") {
		t.Errorf("the one beside: %v", got)
	}
	// The host name goes, the record goes; that of somebody else never does.
	l.exec(`UPDATE port_vlans SET ipv4_hostname = NULL WHERE id = 2`)
	if got := l.lines("?q=192.0.2.11"); len(got) != 1 || got[0] != "192.0.2.11 waiting remove |h11.example.net" {
		t.Errorf("before the next run: %v", got)
	}
	l.run()
	l.holds("z4", "10."+ptrLAN+" h10.example.net", "12."+ptrLAN+" h12.example.net", "77."+ptrLAN+" printer.example.net", ptrLAN+" ns.example.net")
	// Another TTL reaches the records.
	l.ok("PUT", "/ptr/settings", map[string]any{"ttl": 3600}, nil)
	if !l.asked() || l.run().changed != 2 || l.there.Records["z4"][0].TTL != 3600 {
		t.Errorf("another TTL: %+v", l.there.Records["z4"])
	}
}

// Whatever changes an address or a host name leads to a run, whoever does it.
func TestPTRFollowsChanges(t *testing.T) {
	l := newPTRLab(t)
	l.address(50, 1, "192.0.2.50")
	l.on(1, 4)
	l.run()
	l.asked()
	step := func(what string, change func(), want ...string) {
		t.Helper()
		change()
		if !l.asked() {
			t.Errorf("%s: nobody asked for a run", what)
		}
		l.run()
		for i, x := range want {
			want[i] = strings.Replace(x, " ", "."+ptrLAN+" ", 1)
		}
		l.holds("z4", want...)
	}
	put := func(path string, body map[string]any) {
		t.Helper()
		var port Port
		l.ok("GET", "/ports/1", nil, &port)
		body["version"], body["vlanId"] = port.Version, 1
		l.ok("PUT", path, body, nil)
	}
	step("a host name on the page", func() {
		put("/ports/1/vlans/1", map[string]any{"ipv4": map[string]any{"enabled": true, "address": "192.0.2.10", "hostname": "ten.example.net"}, "ipv6": map[string]any{}})
	}, "10 ten.example.net", "11 h11.example.net", "12 h12.example.net")
	step("an address on the page", func() {
		put("/ports/1/vlans/1", map[string]any{"ipv4": map[string]any{"enabled": true, "address": "192.0.2.50", "hostname": "ten.example.net"}, "ipv6": map[string]any{}})
	}, "50 ten.example.net", "11 h11.example.net", "12 h12.example.net")
	step("a new port", func() { l.host(4, "192.0.2.13", "h13.example.net") }, "50 ten.example.net", "11 h11.example.net", "12 h12.example.net", "13 h13.example.net")
	step("a port that is deleted", func() {
		if c := l.call("op", "DELETE", "/ports/4", nil, nil); c != 200 && c != 204 {
			t.Fatal(c)
		}
	}, "50 ten.example.net", "11 h11.example.net", "12 h12.example.net")
	step("a move to another VLAN", func() {
		l.address(60, 2, "192.0.3.60")
		l.exec(`UPDATE port_vlans SET vlan_id = 2, ipv4_id = 60 WHERE id = 3`)
	}, "50 ten.example.net", "11 h11.example.net")
	// The other VLAN is not switched on, so its zone stays as it is.
	l.holds("z5")
	// What has nothing to do with it asks for nothing.
	l.exec(`UPDATE port_vlans SET notes = 'x', ipv4_max_prefixes = 5 WHERE id = 1; UPDATE port_vlans SET ipv4_hostname = 'else.example.net' WHERE id = 3`)
	if l.asked() {
		t.Error("a run was asked for without a reason")
	}

	// Another subnet for the VLAN: what lies outside goes, also to another zone.
	step("another subnet", func() {
		l.exec(`UPDATE subnets SET prefix = '192.0.2.32/27' WHERE vlan_id = 1 AND family = 4`)
	}, "50 ten.example.net")
	if got := l.lines("?state=failed"); len(got) != 1 || got[0] != "192.0.2.11 failed  h11.example.net| outside" {
		t.Errorf("an address outside the subnet: %v", got)
	}
	step("no subnet", func() { l.exec(`DELETE FROM subnets WHERE vlan_id = 1 AND family = 4`) })
	var left int
	if l.DB.QueryRow(`SELECT count(*) FROM ptr_subnets`).Scan(&left); left != 0 {
		t.Error("something is still switched on for a subnet that is gone")
	}
}

// A VLAN can go before anybody looked at Cloudflare again.
func TestPTRVLANDeleted(t *testing.T) {
	l := newPTRLab(t)
	l.on(1, 4)
	l.run()
	l.exec(`DELETE FROM port_vlans; DELETE FROM ip_addresses`)
	l.asked()
	l.exec(`DELETE FROM vlans WHERE id = 1`)
	if !l.asked() {
		t.Error("nobody asked for a run")
	}
	var page ptrPageReply
	l.ok("GET", "/ptr", nil, &page)
	i := slices.IndexFunc(page.Subnets, func(s PTRSubnet) bool { return s.Gone })
	if i < 0 || page.Subnets[i].VLAN != "Peering LAN" || page.Subnets[i].Prefix != "192.0.2.0/24" {
		t.Fatalf("the VLAN is not named any more: %+v", page.Subnets)
	}
	l.run()
	l.holds("z4")
	if l.ok("GET", "/ptr", nil, &page); slices.ContainsFunc(page.Subnets, func(s PTRSubnet) bool { return s.Gone }) {
		t.Error("nothing is left to do, but the VLAN is still listed")
	}
}

func TestPTRManyDeletions(t *testing.T) {
	l := newPTRLab(t)
	for i := range 27 {
		l.host(100+i, fmt.Sprintf("192.0.2.%d", 100+i), fmt.Sprintf("m%d.example.net", i))
	}
	id := l.on(1, 4).ID
	l.run()
	// Ten are done without a question, however large their part is.
	l.exec(`UPDATE port_vlans SET ipv4_hostname = NULL WHERE id BETWEEN 100 AND 109`)
	if out := l.run(); out.removed != 10 || out.held != 0 {
		t.Fatalf("ten: %+v", out)
	}
	// Eleven of the twenty that are left are not. Everything else is.
	l.exec(`UPDATE port_vlans SET ipv4_hostname = NULL WHERE id BETWEEN 110 AND 120; UPDATE port_vlans SET ipv4_hostname = 'other.example.net' WHERE id = 1`)
	if out := l.run(); out.removed != 0 || out.held != 11 || out.changed != 1 {
		t.Fatalf("eleven: %+v", out)
	}
	if len(l.there.Say("z4")) != 20 || l.subnet(1, 4).Held != 11 {
		t.Error("records were deleted without an answer")
	}
	var queue struct{ Groups []queueGroup }
	l.ok("GET", "/home/queue?kind=ptr_question", nil, &queue)
	if len(queue.Groups) != 1 || queue.Groups[0].Items[0].Reason != "ptr_held" || queue.Groups[0].Items[0].ID != id {
		t.Errorf("the home page: %+v", queue)
	}
	answer := fmt.Sprintf("/ptr/subnets/%d/deletions", id)
	l.refused(409, "ptr_changed", "POST", answer, map[string]any{"records": "go", "count": 10})
	l.ok("POST", answer, map[string]any{"records": "go", "count": 11}, nil)
	if out := l.run(); out.removed != 11 || out.held != 0 || len(l.there.Say("z4")) != 9 {
		t.Errorf("after the answer: %+v", out)
	}
	// The other answer: they stay there and are no longer ours.
	for i := range 11 {
		l.host(200+i, fmt.Sprintf("192.0.2.%d", 200+i), fmt.Sprintf("n%d.example.net", i))
	}
	l.run()
	l.exec(`UPDATE port_vlans SET ipv4_hostname = NULL WHERE id >= 200`)
	l.run()
	l.ok("POST", answer, map[string]any{"records": "stay", "count": 11}, nil)
	if out := l.run(); out.removed+out.held != 0 || len(l.there.Say("z4")) != 20 || len(l.lines("?state=unknown")) != 11 {
		t.Errorf("kept there: %+v", out)
	}
}

// One record that Cloudflare does not want must not hold up the others.
func TestPTRCulprits(t *testing.T) {
	l := newPTRLab(t)
	l.exec(`UPDATE port_vlans SET ipv4_hostname = 'bad_name.example.net' WHERE id = 3`)
	for i := range 20 {
		l.host(100+i, fmt.Sprintf("192.0.2.%d", 100+i), fmt.Sprintf("m%d.example.net", i))
	}
	l.there.Refuse = "m7.example.net"
	l.on(1, 4)
	if out := l.run(); out.added != 21 || out.failed != 2 {
		t.Errorf("%+v", out)
	}
	if got := l.lines("?state=failed"); len(got) != 2 || got[0] != "192.0.2.12 failed  bad_name.example.net| bad_name" || got[1] != "192.0.2.107 failed add m7.example.net| refused" {
		t.Errorf("the list: %v", got)
	}
	var mark struct{ Items map[string]PTRMark }
	l.ok("GET", "/ptr/marks?port=107", nil, &mark)
	if m := mark.Items["192.0.2.107"]; m.State != "failed" || !strings.Contains(m.Detail, "DNS Validation Error (1004)") {
		t.Errorf("beside the host name: %+v", mark)
	}
	if n := len(l.there.Calls); n > 20 {
		t.Errorf("it took %d requests", n)
	}
	// Looking again without another attempt does not make it better.
	l.ok("POST", "/ptr/compare", nil, nil)
	if got := l.lines("?state=failed"); len(got) != 2 || got[1] != "192.0.2.107 failed add m7.example.net| refused" {
		t.Errorf("after another look: %v", got)
	}
	// It is for the home page only when it lasts.
	var queue struct{ Groups []queueGroup }
	if l.ok("GET", "/home/queue?kind=ptr_failed", nil, &queue); len(queue.Groups) != 0 {
		t.Errorf("too early: %+v", queue)
	}
	l.exec(`UPDATE ptr_findings SET since = '2026-01-01T00:00:00Z' WHERE state = 'failed'`)
	l.run()
	if l.ok("GET", "/home/queue?kind=ptr_failed", nil, &queue); len(queue.Groups) != 1 || queue.Groups[0].Items[0].Reason != "ptr_records" {
		t.Errorf("too late: %+v", queue)
	}
}

func TestPTRFullZone(t *testing.T) {
	l := newPTRLab(t)
	for i := range 30 {
		l.host(100+i, fmt.Sprintf("192.0.2.%d", 100+i), fmt.Sprintf("m%d.example.net", i))
	}
	l.there.Most = 12
	l.on(1, 4)
	if out := l.run(); out.added != 12 || out.failed != 21 || !strings.HasSuffix(l.lines("?state=failed")[20], " full") {
		t.Errorf("%+v", out)
	}
	if n := len(l.there.Calls); n > 25 {
		t.Errorf("it took %d requests to find out that the zone is full", n)
	}
	l.there.Most = 200
	if out := l.run(); out.added != 21 || out.failed != 0 {
		t.Errorf("after there was room: %+v", out)
	}
}

// Without an answer nobody knows whether a change was made. It must be neither
// lost nor made twice.
func TestPTRLostAnswers(t *testing.T) {
	l := newPTRLab(t)
	l.on(1, 4)
	l.there.Lose = 1
	if out := l.run(); out.failed != 0 || out.same != 3 {
		t.Errorf("one answer was lost: %+v", out)
	}
	l.holds("z4", "10."+ptrLAN+" h10.example.net", "11."+ptrLAN+" h11.example.net", "12."+ptrLAN+" h12.example.net")
	var ours, known int
	if l.DB.QueryRow(`SELECT count(*), count(record_id) FROM ptr_records WHERE made = 1`).Scan(&ours, &known); ours != 3 || known != 3 {
		t.Errorf("%d are ours, %d with their number", ours, known)
	}
	// The name changes while the answers stay away: the record must be found again.
	l.exec(`UPDATE port_vlans SET ipv4_hostname = NULL; UPDATE port_vlans SET ipv4_hostname = 'first.example.net' WHERE id = 1`)
	l.run()
	l.exec(`UPDATE port_vlans SET ipv4_hostname = 'later.example.net' WHERE id = 2`)
	l.there.Lose = 2
	if _, err := l.ptrSync(t.Context(), 0); err != nil {
		t.Errorf("the second look found it: %v", err)
	}
	l.there.Lose = 0
	l.exec(`UPDATE port_vlans SET ipv4_hostname = 'last.example.net' WHERE id = 2`)
	l.run()
	l.holds("z4", "10."+ptrLAN+" first.example.net", "11."+ptrLAN+" last.example.net")

	// A list that stops in the middle must not look like deleted records.
	l.there.Cut = 1
	if _, err := l.ptrSync(t.Context(), 0); cloudflare.Code(err) != "unreadable" {
		t.Errorf("a cut list: %v", err)
	}
	if got := l.subnet(1, 4).Counts["ok"]; got != 2 {
		t.Errorf("%d in step after a failure", got)
	}
}

func TestPTRJob(t *testing.T) {
	l := newPTRLab(t)
	id := l.on(1, 4).ID
	next := func() time.Duration {
		t.Helper()
		var at string
		l.DB.QueryRow(`SELECT next_run_at FROM jobs WHERE name = 'ptr-records'`).Scan(&at)
		l.exec(`UPDATE jobs SET next_run_at = '2099-01-01T00:00:00.000Z' WHERE name = 'ptr-records'`)
		x, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		return time.Until(x).Round(time.Minute)
	}
	l.there.Down = true
	_, err := l.ptrJob(t.Context())
	if p, ok := err.(*jobs.Problem); !ok || p.Code != "ptr_unreachable" || next() != 5*time.Minute {
		t.Errorf("no connection: %v", err)
	}
	var page ptrPageReply
	if l.ok("GET", "/ptr", nil, &page); page.Problem != "unreachable" || page.RanAt != "" {
		t.Errorf("the page: %+v", page)
	}
	l.exec(`UPDATE jobs SET failures = 3 WHERE name = 'ptr-records'`)
	l.ptrJob(t.Context())
	if n := next(); n != 40*time.Minute {
		t.Errorf("the fourth attempt comes after %s", n)
	}
	l.there.Down, l.there.ReadOnly = false, []string{"z4"}
	if _, err = l.ptrJob(t.Context()); err == nil || err.(*jobs.Problem).Code != "ptr_no_right" {
		t.Errorf("no right to change: %v", err)
	}
	l.there.ReadOnly = nil
	said, err := l.ptrJob(t.Context())
	if err != nil || !strings.Contains(said, `"code":"ptr_synced"`) || !strings.Contains(said, `{"name":"added","n":3}`) {
		t.Errorf("%s %v", said, err)
	}
	if l.ok("GET", "/ptr", nil, &page); page.Problem != "" || page.RanAt == "" {
		t.Errorf("the page afterwards: %+v", page)
	}
	// Two at once would add everything twice.
	_, release, err := l.ptrHold(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	next()
	if said, err := l.ptrJob(t.Context()); err != nil || said != jobs.Say("ptr_busy") || next() != time.Minute {
		t.Errorf("while another one runs: %s %v", said, err)
	}
	l.refused(409, "ptr_busy", "POST", "/ptr/compare", nil)
	l.refused(409, "ptr_busy", "POST", fmt.Sprintf("/ptr/subnets/%d/off", id), map[string]any{"records": "stay"})
	release()
	l.ok("POST", "/ptr/compare", nil, nil)

	// A change that comes while the job runs leads to another run.
	l.asked()
	l.exec(`UPDATE jobs SET lease_until = strftime('%Y-%m-%dT%H:%M:%fZ','now','+30 seconds') WHERE name = 'ptr-records'`)
	l.ok("POST", "/ptr/sync", nil, &page)
	if !page.Requested || !l.asked() {
		t.Error("the request was lost")
	}
}

func TestPTROff(t *testing.T) {
	l := newPTRLab(t)
	id := l.on(1, 4).ID
	l.run()
	// Another VLAN with the same addresses would undo everything again.
	l.exec(`UPDATE subnets SET prefix = '192.0.2.0/25' WHERE vlan_id = 2`)
	if d := l.refused(409, "ptr_overlap", "POST", "/ptr/subnets", map[string]any{"vlanId": 2, "family": 4}); d["vlan"] != "Peering LAN" {
		t.Errorf("%v", d)
	}
	l.exec(`UPDATE subnets SET prefix = '192.0.3.0/24' WHERE vlan_id = 2`)
	if c := l.call("op", "POST", fmt.Sprintf("/ptr/subnets/%d/off", id), map[string]any{"records": "maybe"}, nil); c != 422 {
		t.Errorf("neither stay nor go: %d", c)
	}
	calls := len(l.there.Calls)
	l.ok("POST", fmt.Sprintf("/ptr/subnets/%d/off", id), map[string]any{"records": "stay"}, nil)
	if l.subnet(1, 4).On || len(l.there.Say("z4")) != 3 || len(l.there.Calls) != calls {
		t.Error("switched off, and the records stay")
	}
	// Switched on again they are taken over, and can go.
	id = l.on(1, 4).ID
	if out := l.run(); out.taken != 3 || out.added != 0 {
		t.Errorf("on again: %+v", out)
	}
	c := l.call("op", "PUT", "/ptr/settings", map[string]any{"ttl": 1, "token": ""}, nil)
	if c != 422 {
		t.Errorf("the token was removed while it is needed: %d", c)
	}
	l.ok("POST", fmt.Sprintf("/ptr/subnets/%d/off", id), map[string]any{"records": "go"}, nil)
	if s := l.subnet(1, 4); s.On || !s.Ending || !l.asked() {
		t.Errorf("on the way out: %+v", s)
	}
	l.run()
	l.holds("z4")
	if s := l.subnet(1, 4); s.ID != 0 {
		t.Errorf("over: %+v", s)
	}
	l.ok("PUT", "/ptr/settings", map[string]any{"ttl": 1, "token": ""}, nil)
	l.refused(409, "ptr_no_token", "POST", "/ptr/compare", nil)
	l.refused(422, "invalid", "PUT", "/ptr/settings", map[string]any{"ttl": 1, "token": ""})
}

// Zones that are missing, not in use yet, or out of reach.
func TestPTRZonesMissing(t *testing.T) {
	l := newPTRLab(t)
	l.there.Zones[0].Status = "pending"
	l.exec(`UPDATE subnets SET prefix = '192.0.8.0/23' WHERE vlan_id = 2`)
	l.ok("POST", "/ptr/test", nil, nil)
	if d := l.refused(409, "ptr_no_zone", "POST", "/ptr/subnets", map[string]any{"vlanId": 2, "family": 4}); d != nil {
		t.Errorf("%v", d)
	}
	if s := l.subnet(2, 4); !reflect.DeepEqual(s.Zones, []PTRZone{{"8.0.192.in-addr.arpa", "missing"}, {"9.0.192.in-addr.arpa", "missing"}}) {
		t.Errorf("which zones are needed: %+v", s.Zones)
	}
	// Records can be made before the registry leads there, so nothing is missing then.
	id := l.on(1, 4).ID
	if out := l.run(); out.added != 3 || l.subnet(1, 4).Problem != "pending" {
		t.Errorf("a zone that waits: %+v", l.subnet(1, 4))
	}
	// The zone is out of reach: its records are named until somebody says otherwise.
	zones := l.there.Zones
	l.there.Zones = zones[1:]
	if out := l.run(); out.failed != 6 {
		t.Errorf("without the zone: %+v %v", out, l.lines(""))
	}
	l.ok("POST", "/ptr/choices", map[string]any{"choice": "forget", "records": []any{map[string]any{"subnetId": id, "address": "192.0.2.10"}}}, nil)
	if got := l.lines("?q=192.0.2.10"); !slices.Equal(got, []string{"192.0.2.10 failed  h10.example.net| no_zone"}) {
		t.Errorf("%v", got)
	}
	// Deleted and set up again, it has another number and no records.
	l.there.Zones = append(slices.Clone(zones[1:]), cloudflare.Zone{ID: "z4b", Name: ptrLAN, Status: "active"})
	if out := l.run(); out.added != 3 || out.failed != 0 || len(l.there.Say("z4b")) != 3 {
		t.Errorf("set up again: %+v", out)
	}
	// A closer zone takes over the addresses below it, as in the DNS.
	l.there.Zones = append(l.there.Zones, cloudflare.Zone{ID: "six", Name: "0.0.0.0." + ptrSix, Status: "active"})
	l.address(70, 1, "2001:db8:1::10")
	l.exec(`UPDATE port_vlans SET ipv6_enabled = 1, ipv6_id = 70, ipv6_hostname = 'v6.example.net' WHERE id = 1`)
	l.on(1, 6)
	l.run()
	if len(l.there.Say("six")) != 1 || len(l.there.Say("z6")) != 0 {
		t.Errorf("IPv6: %v %v", l.there.Say("six"), l.there.Say("z6"))
	}
}

// Cloudflare takes 200 changes in one call and lists many records in pages.
func TestPTRLargeSubnet(t *testing.T) {
	l := newPTRLab(t)
	l.exec(`UPDATE subnets SET prefix = '192.0.2.0/23' WHERE vlan_id = 1 AND family = 4; DELETE FROM subnets WHERE vlan_id = 2`)
	for i := range 450 {
		l.host(1000+i, netip.AddrFrom4([4]byte{192, 0, byte(2 + (i+20)/256), byte((i + 20) % 256)}).String(), fmt.Sprintf("m%d.example.net", i))
	}
	l.there.Most, l.there.Page = 1000, 100
	l.on(1, 4)
	if out := l.run(); out.added != 453 {
		t.Fatalf("%+v", out)
	}
	for _, b := range l.there.Batches {
		if len(b.Posts) > cloudflare.PerCall {
			t.Errorf("%d changes in one call", len(b.Posts))
		}
	}
	if a, b := len(l.there.Say("z4")), len(l.there.Say("z5")); a != 239 || b != 214 {
		t.Errorf("%d and %d records in the two zones of the /23", a, b)
	}
	if out := l.run(); out.same != 453 || out.added+out.changed+out.removed != 0 {
		t.Errorf("afterwards: %+v", out)
	}
}

// Members read their host name as before and nothing about Cloudflare.
func TestPTRMembersSeeNothing(t *testing.T) {
	l := newPTRLab(t)
	l.on(1, 4)
	l.run()
	for _, user := range []string{"mgr", "view"} {
		w := l.get(user, "/ports/1")
		if body := strings.ToLower(w.Body.String()); w.Code != http.StatusOK || !strings.Contains(body, "h10.example.net") || strings.Contains(body, "cloudflare") || strings.Contains(body, "ptr") {
			t.Errorf("as %s: %d %s", user, w.Code, body)
		}
	}
}

func TestPTRShell(t *testing.T) {
	l := newPTRLab(t)
	l.there.Add("z4", "11."+ptrLAN, "old.example.net", "")
	l.on(1, 4)
	said := func(do func(*strings.Builder) error) string {
		t.Helper()
		var b strings.Builder
		if err := do(&b); err != nil {
			fmt.Fprintln(&b, "Error:", err)
		}
		return b.String()
	}
	diff := said(func(b *strings.Builder) error { _, err := l.PTRRun(t.Context(), b, false); return err })
	if !strings.Contains(diff, "waiting, add       192.0.2.10  h10.example.net") || !strings.Contains(diff, "conflict           192.0.2.11  here h11.example.net, there old.example.net") || len(l.there.Batches) != 0 {
		t.Errorf("diff:\n%s", diff)
	}
	if got := said(func(b *strings.Builder) error { _, err := l.PTRRun(t.Context(), b, true); return err }); !strings.Contains(got, "2 added, 0 changed") || !strings.Contains(got, "2 in step, 0 waiting, 0 failed, 1 in conflict") {
		t.Errorf("sync:\n%s", got)
	}
	if got := said(func(b *strings.Builder) error { return l.PTRStatus(t.Context(), b) }); !strings.Contains(got, "Peering LAN, 192.0.2.0/24: 2 in step, 0 waiting, 0 failed, 1 in conflict") {
		t.Errorf("status:\n%s", got)
	}
	l.there.Status = "expired"
	if got := said(func(b *strings.Builder) error { _, err := l.PTRRun(t.Context(), b, true); return err }); !strings.Contains(got, "Error: the token has run out") {
		t.Errorf("run out:\n%s", got)
	}
}

// A slip in the form of one VLAN gives it the addresses of another one that is
// switched on as well. The records of both must outlast that.
func TestPTROverlapLater(t *testing.T) {
	l := newPTRLab(t)
	l.address(50, 2, "192.0.3.50")
	l.exec(`INSERT INTO ports (id,member_id) VALUES (50,2); INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv4_hostname) VALUES (50,50,2,1,50,'fifty.example.net')`)
	l.on(1, 4)
	l.on(2, 4)
	l.run()
	l.exec(`UPDATE subnets SET prefix = '192.0.3.0/24' WHERE vlan_id = 1`)
	l.run()
	l.holds("z5", "50."+ptrOther+" fifty.example.net")
	if s := l.subnet(2, 4); s.Problem != "overlap" || s.Counts["failed"] != 1 {
		t.Errorf("the second VLAN: %+v", s)
	}
	if got := l.lines("?q=192.0.3.50"); len(got) != 1 || got[0] != "192.0.3.50 failed  |fifty.example.net overlap" {
		t.Errorf("%v", got)
	}
	// The first one gets the same address and a name for it: still no second record.
	l.host(60, "192.0.3.50", "sixty.example.net")
	l.run()
	l.holds("z5", "50."+ptrOther+" fifty.example.net")
	l.exec(`DELETE FROM ports WHERE id = 60; UPDATE subnets SET prefix = '192.0.2.0/24' WHERE vlan_id = 1`)
	l.run()
	l.holds("z5", "50."+ptrOther+" fifty.example.net")
	l.holds("z4", "10."+ptrLAN+" h10.example.net", "11."+ptrLAN+" h11.example.net", "12."+ptrLAN+" h12.example.net")
}

// An agreement to delete records ends when somebody wants them again.
func TestPTROldAgreement(t *testing.T) {
	l := newPTRLab(t)
	for i := range 12 {
		l.host(100+i, fmt.Sprintf("192.0.2.%d", 100+i), fmt.Sprintf("m%d.example.net", i))
	}
	id := l.on(1, 4).ID
	l.run()
	l.exec(`CREATE TABLE kept AS SELECT id AS of, ipv4_hostname AS name FROM port_vlans; UPDATE port_vlans SET ipv4_hostname = NULL`)
	l.run()
	l.ok("POST", fmt.Sprintf("/ptr/subnets/%d/deletions", id), map[string]any{"records": "go", "count": 15}, nil)
	l.exec(`UPDATE port_vlans SET ipv4_hostname = (SELECT name FROM kept WHERE of = port_vlans.id)`)
	l.run()
	l.exec(`UPDATE port_vlans SET ipv4_hostname = NULL`)
	if out := l.run(); out.removed != 0 || out.held != 15 {
		t.Errorf("deleted because of an answer to another question: %+v", out)
	}
}

// After a pause everything is looked at again, and nothing is sent before it is over.
func TestPTRPause(t *testing.T) {
	l := newPTRLab(t)
	l.there.Refuse = "h11."
	id := l.on(1, 4).ID
	changes := 0
	l.there.Hook = func(call string) {
		if strings.HasSuffix(call, "/batch") {
			if changes++; changes == 2 {
				l.there.Busy, l.there.After = 9, 600
			}
		}
	}
	if _, err := l.ptrSync(t.Context(), time.Minute); cloudflare.Code(err) != "busy" || changes != 2 {
		t.Errorf("%d calls for changes, %v", changes, err)
	}
	// During a short one the record of somebody else gets another name.
	l.there.Hook, l.there.Busy, l.there.Refuse = nil, 0, ""
	l.there.Records = map[string][]cloudflare.Record{}
	l.there.Add("z4", "10."+ptrLAN, "old.example.net", "")
	l.run()
	l.ok("POST", "/ptr/choices", map[string]any{"choice": "take", "records": []any{map[string]any{"subnetId": id, "address": "192.0.2.10", "there": []string{"old.example.net"}}}}, nil)
	l.there.Hook = func(call string) {
		if strings.HasSuffix(call, "/batch") {
			l.there.Records["z4"][0].Content = "new.example.net"
			l.there.Busy, l.there.After, l.there.Hook = 1, 1, nil
		}
	}
	if out, err := l.ptrSync(t.Context(), time.Minute); err != nil || out.conflicts != 1 || !slices.Contains(l.there.Say("z4"), "10."+ptrLAN+" new.example.net") {
		t.Errorf("%+v %v %v", out, err, l.there.Say("z4"))
	}
}

// Records that Cloudflare never accepts must not take the turns of the others.
func TestPTRRefusedForGood(t *testing.T) {
	l := newPTRLab(t)
	for i := range 200 {
		l.host(100+i, fmt.Sprintf("192.0.2.%d", 20+i), fmt.Sprintf("bad%d.example.net", i))
	}
	l.address(50, 2, "192.0.3.50")
	l.exec(`INSERT INTO ports (id,member_id) VALUES (50,2); INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv4_hostname) VALUES (50,50,2,1,50,'fifty.example.net')`)
	l.there.Refuse = "bad"
	l.on(1, 4)
	l.on(2, 4)
	for i := range 3 {
		l.there.Calls = nil
		_, err := l.ptrSync(t.Context(), 0)
		if n := len(l.there.Calls); i == 2 && (err != nil || n > 40) {
			t.Errorf("the third run takes %d requests, %v", n, err)
		}
	}
	l.holds("z5", "50."+ptrOther+" fifty.example.net")
	if s := l.subnet(1, 4); s.Counts["ok"] != 3 || s.Counts["failed"] != 200 {
		t.Errorf("%+v", s.Counts)
	}
	// Later they are accepted after all, a few in each run.
	l.there.Refuse, l.there.Most = "", 1000
	l.run()
	if s := l.subnet(1, 4); s.Counts["ok"] != 3+ptrTries {
		t.Errorf("%+v", s.Counts)
	}
}

func TestPTRZoneWithoutRight(t *testing.T) {
	l := newPTRLab(t)
	l.address(50, 2, "192.0.3.50")
	l.exec(`INSERT INTO ports (id,member_id) VALUES (50,2); INSERT INTO port_vlans (id,port_id,vlan_id,ipv4_enabled,ipv4_id,ipv4_hostname) VALUES (50,50,2,1,50,'fifty.example.net')`)
	l.there.ReadOnly = []string{"z4"}
	l.on(1, 4)
	l.on(2, 4)
	if _, err := l.ptrSync(t.Context(), 0); cloudflare.Code(err) != "no_write" {
		t.Errorf("%v", err)
	}
	l.holds("z5", "50."+ptrOther+" fifty.example.net")
}

// A change whose answer never came can still arrive after the second look.
func TestPTRLateArrival(t *testing.T) {
	l := newPTRLab(t)
	l.on(1, 4)
	changes := 0
	l.there.Hook = func(call string) {
		if strings.HasSuffix(call, "/batch") {
			changes++
			l.there.Down = changes == 1
			if changes == 2 {
				l.there.Add("z4", "10."+ptrLAN, "h10.example.net", "Peerloom")
			}
		} else {
			l.there.Down = false
		}
	}
	if out := l.run(); out.failed != 0 || out.same != 3 {
		t.Errorf("%+v", out)
	}
	var made int
	if l.DB.QueryRow(`SELECT count(*) FROM ptr_records WHERE made = 1`).Scan(&made); made != 3 {
		t.Errorf("%d of our records count as made here", made)
	}
}

// Whoever slept longer than the lease has lost it, and must not end that of others.
func TestPTRLease(t *testing.T) {
	l := newPTRLab(t)
	_, first, err := l.ptrHold(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	l.exec(`UPDATE ptr_state SET lease_until = '2020-01-01T00:00:00.000000000Z'`)
	_, second, err := l.ptrHold(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	first()
	if _, _, err := l.ptrHold(t.Context()); err == nil {
		t.Error("a third one began while the second one worked")
	}
	second()
	// Left behind by a clock that ran ahead.
	l.exec(`UPDATE ptr_state SET lease_until = '2090-01-01T00:00:00.000000000Z'`)
	_, third, err := l.ptrHold(t.Context())
	if err != nil {
		t.Fatalf("blocked until 2090: %v", err)
	}
	third()
}

// Whatever happens here and there, and whatever goes wrong on the way: in the end
// the zones say what the lines for BIND say, and records of others are untouched.
func TestPTRSameAsBIND(t *testing.T) {
	l := newPTRLab(t)
	r := rand.New(rand.NewPCG(20, 26))
	for n := 20; n < 60; n++ {
		l.host(n, fmt.Sprintf("192.0.2.%d", n), "x.example.net")
		l.address(int64(100+n), 1, fmt.Sprintf("192.0.2.%d", 100+n)) // free
		l.address(int64(200+n), 1, fmt.Sprintf("2001:db8:1::%x", n))
		l.exec(`UPDATE port_vlans SET ipv6_id = ?1 + 200 WHERE id = ?1`, n)
	}
	id4, id6 := l.on(1, 4).ID, l.on(1, 6).ID
	zones, others := map[string]string{"4": "z4", "6": "z6"}, map[string]bool{}
	for step := range 200 {
		id, name := 20+r.IntN(40), any(fmt.Sprintf("h%d.example.net", step))
		switch r.IntN(6) {
		case 0:
			name = nil
		case 1:
			name = []string{"bad_name.example.net", "UPPER.example.net", " dot.example.net. "}[r.IntN(3)]
		}
		zone := []string{"z4", "z6"}[r.IntN(2)]
		there := l.there.Records[zone]
		switch r.IntN(8) {
		case 0, 1, 2:
			l.exec(`UPDATE port_vlans SET ipv4_hostname = ? WHERE id = ?`, name, id)
		case 3, 4:
			l.exec(`UPDATE port_vlans SET ipv6_hostname = ? WHERE id = ?`, name, id)
		case 5: // from one address to the other and back
			l.exec(`UPDATE port_vlans SET ipv4_id = iif(ipv4_id = ?1, ?1 + 100, ?1) WHERE id = ?1`, id)
		case 6:
			arpa := map[string]string{"z4": fmt.Sprintf("%d.%s", id, ptrLAN), "z6": ptrName(netip.MustParseAddr(fmt.Sprintf("2001:db8:1::%x", id)))}[zone]
			other := fmt.Sprintf("other%d.example.org", step)
			l.there.Add(zone, arpa, other, "")
			others[arpa+" "+other] = true
		case 7: // somebody is at work on ours
			if len(there) > 0 {
				i := r.IntN(len(there))
				if others[there[i].Name+" "+there[i].Content] {
					break
				}
				if step%2 == 0 {
					there[i].Content = "wrong.example.net"
				} else {
					l.there.Records[zone] = slices.Delete(slices.Clone(there), i, i+1)
				}
			}
		}
		if r.IntN(4) == 0 {
			l.there.Lose, l.there.Cut, l.there.Busy = r.IntN(4), 0, r.IntN(8)/7
			if r.IntN(6) == 0 {
				l.there.Cut = 1
			}
			l.ptrSync(t.Context(), 0)
		}
	}
	l.there.Lose, l.there.Cut, l.there.Busy = 0, 0, 0
	l.run()
	for _, id := range []int64{id4, id6} { // if there are that many
		l.exec(`UPDATE ptr_records SET may_go = 1 WHERE id IN (SELECT record FROM ptr_findings WHERE subnet_id = ? AND reason = 'held')`, id)
	}
	l.run()
	m := chi.NewRouter()
	m.Use(l.ID.Load)
	l.MountMachine(m)
	l.h = m
	for family, zone := range zones {
		want := map[string]string{}
		for line := range strings.Lines(l.get("op", "/dns/arpa/1/"+family+"/bind").Body.String()) {
			if f := strings.Fields(line); len(f) == 4 && f[2] == "PTR" {
				want[strings.TrimSuffix(f[0], ".")] = strings.TrimSuffix(f[3], ".")
			}
		}
		if len(want) < 20 {
			t.Fatalf("only %d lines for BIND", len(want))
		}
		taken := map[string]bool{}
		for _, x := range l.there.Records[zone] {
			if line := x.Name + " " + x.Content; others[line] {
				taken[x.Name] = true
				delete(others, line)
			} else if want[x.Name] != x.Content {
				t.Errorf("%s says %s, BIND says %q", x.Name, x.Content, want[x.Name])
			} else {
				delete(want, x.Name)
			}
		}
		for arpa, name := range want {
			if !taken[arpa] {
				t.Errorf("%s %s is missing", arpa, name)
			}
		}
	}
	if len(others) > 0 {
		t.Errorf("records of others were changed or deleted: %v", others)
	}
}

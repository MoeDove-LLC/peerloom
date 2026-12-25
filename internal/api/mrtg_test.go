package api

import (
	"encoding/json"
	"maps"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
	"peerloom/internal/snmp"
)

// newMrtgLab has the ports of the sample data of IXP Manager on switch 1, whose
// sums are known from the file that it wrote for them, and everything that
// file had no answer for on the others.
func newMrtgLab(t *testing.T) *harness {
	h := newHarness(t)
	h.BaseURL = "https://ixp.example.net"
	r := chi.NewRouter()
	r.Route("/admin/api/v4", func(r chi.Router) {
		r.Use(h.ID.Load, h.ID.LoadKey, identity.Require(identity.Operator))
		h.mrtgMachine(r)
	})
	r.Group(func(r chi.Router) { r.Use(h.ID.Load); h.Mount(r) })
	h.h = r
	h.exec(`UPDATE members SET kind = 'internal' WHERE id = 1;
		INSERT INTO members (id,name,short_name,display_name,kind,asn) VALUES (26,'Evil','evil','100% <Evil> & Co' || char(10) || 'WorkDir: /etc','full',64526);
		INSERT INTO infrastructures (id,name,short_name,is_primary) VALUES (1,'LAN One','one',1),(1234,'LAN Two','two',0); INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North House','nh','NH'),(2,'South House','sh','SH');
		INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R 01'),(2,2,'R 02'); INSERT INTO vendors (id,name) VALUES (1,'Arista')`)
	for _, s := range []struct {
		id, infra, rack, port, active, poll int
		host, os, community                 string
	}{
		{1, 1, 1, 161, 1, 1, "sw1", "EOS", "qwe rty@123"}, {2, 1234, 2, 1161, 1, 1, "2001:db8::2", "ExtremeXOS", "public"}, {3, 1, 1, 161, 1, 1, "sw3", "", ""}, {4, 1, 1, 161, 0, 1, "sw4", "", "public"},
		{5, 1, 1, 161, 1, 0, "sw5", "", "public"}, {6, 1, 1, 161, 1, 1, "sw6", "", "pub\nWorkDir: /etc"}, {7, 1, 1, 161, 1, 1, "sw7", "", "public"},
	} {
		sealed := ""
		if s.community != "" {
			sealed = h.Box.Seal(snmp.CommunityPlace(int64(s.id)), s.community)
		}
		if s.id == 7 {
			sealed = h.Box.Seal("elsewhere", s.community)
		}
		h.exec(`INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,snmp_port,snmp_community_enc,os,active,poll) VALUES (?1,?2,?3,1,'switch' || ?1,?4,?5,?6,?7,?8,?9)`, s.id, s.infra, s.rack, s.host, s.port, sealed, s.os, s.active, s.poll)
	}
	// Port n is number n on switch 1 and number n-100 on switch 2, and so on.
	port := func(id int, role string, speed int) {
		h.exec(`INSERT INTO switch_ports (id,switch_id,role,name,if_name,if_index,speed_mbps) VALUES (?1,1+?1/100,?2,'GigabitEthernet' || (?1%100),'Gi1/' || (?1%100) || ':1',?1%100,nullif(?3,0))`, id, role, speed)
	}
	h.exec(`INSERT INTO ports (id,member_id,lag) VALUES (1,2,1),(3,3,0),(4,3,0),(6,3,0),(8,1,1),(9,1,1),(11,3,0),(20,26,1),(21,26,0),(22,26,0),(23,26,0),(24,26,0),(25,26,0),(26,26,0)`)
	link := func(id, port, switchPort, speed int, state string) {
		h.exec(`INSERT INTO port_links (id,port_id,switch_port_id,speed_mbps,state) VALUES (?,?,?,nullif(?,0),?)`, id, port, switchPort, speed, state)
	}
	for i, speed := range []int{1000, 1000, 100, 10, 1000, 1000} {
		port(i+1, "peering", 0)
		link([]int{1, 2, 4, 5, 7, 14}[i], []int{1, 1, 3, 4, 6, 11}[i], i+1, speed, "connected")
	}
	for i := range 6 { // two at work and four free
		port(20+i, "core", 0)
	}
	port(120, "core", 1000)
	port(320, "core", 1000)
	link(9, 8, 20, 1000, "connected")
	link(10, 9, 120, 1000, "connected")
	link(11, 8, 21, 1000, "disabled")
	link(12, 9, 320, 1000, "connected") // switch 4 is not in use
	h.exec(`INSERT INTO core_bundles (id,kind,description,graph_title,enabled) VALUES (1,'ecmp','North to south','Core one',0),(2,'ecmp','Empty','Core two',1); INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id,enabled) VALUES (1,1,9,10,1),(2,1,11,12,0)`)
	for id, role := range map[int]string{101: "peering", 102: "peering", 103: "fanout", 104: "peering", 105: "peering", 106: "reseller", 107: "peering"} {
		port(id, role, 10000)
	}
	link(20, 20, 101, 0, "connected") // a LAG that has one port at work
	link(21, 20, 102, 0, "awaitingxconnect")
	link(22, 21, 103, 0, "connected")
	link(23, 22, 104, 0, "quarantine")
	link(24, 23, 105, 0, "connected")
	link(25, 24, 107, 0, "disabled")
	h.exec(`UPDATE switch_ports SET if_name = NULL WHERE id = 105; UPDATE switch_ports SET speed_mbps = NULL WHERE id = 101;
		INSERT INTO switch_ports (id,switch_id,role,name) VALUES (110,2,'peering','By hand'),(111,2,'core','Uplink by hand'),(112,2,'peering','Unused'),(201,3,'peering','Gi1');
		INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (26,25,110,'connected'),(27,26,201,'connected')`)
	return h
}

var (
	mrtgDirective = regexp.MustCompile(`^(WorkDir|RunAsDaemon|Interval|IconDir|LogFormat|(?:Options|WithPeak|PageTop|PageFoot|Target|Title|YLegend|MaxBytes|Directory)\[([a-z0-9_-]+)\]): *(.*)$`)
	mrtgOnePort   = regexp.MustCompile(`^[\d.]+#((?:\\.|[^\s:&@\\])+)&[\d.]+#((?:\\.|[^\s:&@\\])+):((?:\\[@ ]|[^\s@])+)@((?:\[[0-9a-f:]+\]|[a-z0-9.-]+):\d*::::2)$`)
)

// mrtgLoad reads a file the way MRTG does: a line that begins with a blank goes
// on with the one before, and a target without a port it can ask is an error.
func mrtgLoad(t *testing.T, text string) map[string]map[string]string {
	t.Helper()
	out, last := map[string]map[string]string{}, [2]string{}
	for line := range strings.Lines(text) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || line[0] == '#' {
			continue
		}
		if line[0] == ' ' && last[0] != "" {
			out[last[0]][last[1]] += " " + strings.TrimSpace(line)
			continue
		}
		m := mrtgDirective.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("MRTG cannot read this line: %q", line)
		}
		what, _, _ := strings.Cut(m[1], "[")
		if out[m[2]] == nil {
			out[m[2]] = map[string]string{}
		}
		if _, twice := out[m[2]][what]; twice {
			t.Fatalf("%s is there twice", m[1])
		}
		out[m[2]][what], last = strings.TrimSpace(m[3]), [2]string{m[2], what}
	}
	for label, x := range out {
		if label == "" || label == "_" {
			continue
		}
		if len(x) != 6 {
			t.Errorf("%s: %v", label, x)
		}
		seen := map[string]bool{}
		for one := range strings.SplitSeq(x["Target"], " + ") {
			one = strings.TrimSpace(one)
			if m := mrtgOnePort.FindStringSubmatch(one); m == nil || m[1] != m[2] || seen[one] {
				t.Errorf("%s: target %q", label, one)
			}
			seen[one] = true
		}
		if x["MaxBytes"] == "0" {
			t.Errorf("%s: MRTG would drop every value", label)
		}
	}
	return out
}

// Whoever keeps MRTG keeps its files, as long as labels, directories, WorkDir
// and LogFormat are the ones of IXP Manager.
func TestMrtgConfig(t *testing.T) {
	h := newMrtgLab(t)
	code, kind, text := h.v4("GET", "grapher/config", nil)
	if code != 200 || kind != "text/plain; charset=utf-8" {
		t.Fatalf("%d %v", code, kind)
	}
	got := mrtgLoad(t, text)
	want := map[string]string{
		"ixp001-infra001": "infras/001", "ixp001-infra1234": "infras/1234", "ixp001": "ixp", "location-aggregate-00001": "locations/001", "location-aggregate-00002": "locations/002",
		"switch-aggregate-00001": "switches/001", "switch-aggregate-00002": "switches/002",
		"pi00001": "members/2/00002/ints", "pi00002": "members/2/00002/ints", "vi00001": "members/2/00002/lags", "aggregate-00002": "members/2/00002",
		"pi00004": "members/3/00003/ints", "pi00005": "members/3/00003/ints", "pi00007": "members/3/00003/ints", "pi00014": "members/3/00003/ints", "aggregate-00003": "members/3/00003",
		"pi00020": "members/a/00026/ints", "pi00022": "members/a/00026/ints", "pi00023": "members/a/00026/ints", "vi00020": "members/a/00026/lags", "aggregate-00026": "members/a/00026",
		"cl00009-sidea": "corebundles/00001/ints", "cl00011-sidea": "corebundles/00001/ints", "cl00010-sideb": "corebundles/00001/ints", "cb-aggregate-00001-sidea": "corebundles/00001", "cb-aggregate-00001-sideb": "corebundles/00001",
	}
	for label, directory := range want {
		for _, c := range []string{"bits", "pkts", "errs", "discs", "bcasts"} {
			if at := got[label+"-"+c]["Directory"]; at != directory {
				t.Errorf("%s-%s: directory %q, want %q", label, c, at, directory)
			}
			delete(got, label+"-"+c)
		}
	}
	delete(got, "")
	delete(got, "_")
	if len(got) > 0 {
		t.Errorf("nobody asked for %v", slices.Sorted(maps.Keys(got)))
	}

	got = mrtgLoad(t, text)
	for label, want := range map[string][2]string{ // MaxBytes and title
		"ixp001-infra001-bits": {"513750000", "Test IX Bits / second on LAN One"}, "ixp001-infra001-pkts": {"8027344", "Test IX Packets / second on LAN One"},
		"switch-aggregate-00001-bits": {"764250000", "Test IX - Peering Bits / second on switch1"}, "location-aggregate-00001-errs": {"8027344", "Test IX - Peering Errors / second on North House"},
		// 100 Gbit/s for the port whose speed nobody knows, nothing for fanout and quarantine.
		"ixp001-infra1234-bits": {"12500000000", "Test IX Bits / second on LAN Two"}, "ixp001-discs": {"203339844", "Test IX - Discards / second"},
		"pi00001-bits": {"125000000", "Example -- GigabitEthernet1 -- switch1 -- Bits / second"}, "pi00001-bcasts": {"1953125", "Example -- GigabitEthernet1 -- switch1 -- Broadcasts / second"},
		"vi00001-bits": {"250000000", "Example -- LAG Aggregate Bits / second"}, "aggregate-00002-bits": {"250000000", "Example -- IXP Total Aggregate -- Bits / second"},
		"vi00020-bits":         {"12500000000", "100% &lt;Evil&gt; &amp; Co WorkDir: /etc -- LAG Aggregate Bits / second"},
		"aggregate-00026-bits": {"15000000000", "100% &lt;Evil&gt; &amp; Co WorkDir: /etc -- IXP Total Aggregate -- Bits / second"},
		"cl00009-sidea-bits":   {"125000000", "Core one -- Side A -- GigabitEthernet20 -- switch1 -- Bits / second"}, "cl00010-sideb-pkts": {"1953125", "Core one -- Side B -- GigabitEthernet20 -- switch2 -- Packets / second"},
		"cb-aggregate-00001-sidea-bits": {"250000000", "Core one -- Side A -- Bits / second"}, "cb-aggregate-00001-sideb-bits": {"125000000", "Core one -- Side B -- Bits / second"},
	} {
		if x := got[label]; x["MaxBytes"] != want[0] || x["Title"] != want[1] {
			t.Errorf("%s: %q %q, want %q", label, x["MaxBytes"], x["Title"], want)
		}
	}
	for label, want := range map[string]int{"ixp001-bits": 7, "switch-aggregate-00001-bits": 12, "switch-aggregate-00002-bits": 5, "location-aggregate-00002-bits": 1, "aggregate-00026-bits": 3} {
		if n := strings.Count(got[label]["Target"], "::::2"); n != want {
			t.Errorf("%s adds up %d ports, want %d: %s", label, n, want, got[label]["Target"])
		}
	}
	// The order of IXP Manager: members first, then uplinks by number, and core
	// links with both ends one after the other.
	names := func(s, pattern string) (out []string) {
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		return out
	}
	if x := names(got["switch-aggregate-00001-bits"]["Target"], `\.6#Gi1/(\d+)`); !slices.Equal(x, []string{"1", "2", "3", "4", "5", "6", "20", "21", "22", "23", "24", "25"}) {
		t.Errorf("ports of switch 1: %v", x)
	}
	if x := names(text, `\nTarget\[(c.*)-bits\]`); !slices.Equal(x, []string{"cl00009-sidea", "cl00010-sideb", "cl00011-sidea", "cb-aggregate-00001-sidea", "cb-aggregate-00001-sideb"}) {
		t.Errorf("core links: %v", x)
	}
	// Every blank here is one that scripts and MRTG have read for years.
	if want := `
Target[pi00001-bits]:    1.3.6.1.2.1.31.1.1.1.6#Gi1/1\:1&1.3.6.1.2.1.31.1.1.1.10#Gi1/1\:1:qwe\ rty\@123@sw1:::::2
Title[pi00001-bits]:     Example -- GigabitEthernet1 -- switch1 -- Bits / second
Options[pi00001-bits]:   growright,bits , pngdate
YLegend[pi00001-bits]:   Bits / Second
MaxBytes[pi00001-bits]:  125000000
Directory[pi00001-bits]: members/2/00002/ints
`; !strings.Contains(text, want) {
		t.Errorf("the block of a port is not\n%s", want)
	}
	if !strings.Contains(text, "\nTarget[vi00001-errs]:    \n          1.3.6.1.2.1.2.2.1.14#Gi1/1\\:1&1.3.6.1.2.1.2.2.1.20#Gi1/1\\:1:qwe\\ rty\\@123@sw1:::::2 + \n          1.3.6.1.2.1.2.2.1.14#Gi1/2") ||
		!strings.Contains(text, "\nOptions[vi00001-errs]:   growright , pngdate\n") {
		t.Errorf("two ports:\n%s", text)
	}
	// Another port for SNMP, IPv6, and a make that counts what it drops elsewhere.
	if x := got["pi00020-discs"]["Target"]; x != `1.3.6.1.2.1.2.2.1.13#Gi1/1\:1&1.3.6.1.4.1.1916.1.4.14.1.1#Gi1/1\:1:public@[2001:db8::2]:1161::::2` {
		t.Error(x)
	}
	for _, x := range []string{"\nWorkDir: /var/lib/mrtg\nRunAsDaemon:Yes\nInterval:5\nIconDir: /images/\n", "\nLogFormat: rrdtool\n", "\nOptions[_]: growright, bits\nWithPeak[_]: ym\nPageTop[_]: <h1>Test IX Traffic Analysis</h1>\n", "\n     Based on configuration last generated by "} {
		if !strings.Contains(text, x) {
			t.Errorf("no %q in\n%.900s", x, text)
		}
	}
	// Whatever is left out is named, and the reason has words in the interface.
	var check struct {
		Ports   int
		Address string
		Skipped []MRTGSkipped
	}
	raw := h.get("op", "/settings/mrtg-check")
	json.Unmarshal(raw.Body.Bytes(), &check)
	if len(check.Skipped) != 6 || check.Ports != 17 || check.Address != "https://ixp.example.net/admin/api/v4/grapher/mrtg-config" || strings.Contains(raw.Body.String(), "qwe") {
		t.Errorf("%s", raw.Body)
	}
	for i, x := range []string{"switch2 port 105 (GigabitEthernet5): it has no ifName", "switch2 port 110 (By hand): the switch does not report it, so it has no ifIndex", "switch2 port 111 (Uplink by hand): the switch does not report it, so it has no ifIndex",
		"switch3: it has no SNMP community", "switch6: its SNMP community holds a character that MRTG cannot read", "switch7: its SNMP community cannot be read"} {
		if !strings.Contains(text, "\n# skipped: "+x+"\n") || i < len(check.Skipped) && mrtgReasons[check.Skipped[i].Reason] != x[strings.Index(x, ": ")+2:] {
			t.Errorf("not named: %s", x)
		}
	}
	if strings.Contains(text, "\nWorkDir: /etc") {
		t.Error("a name or a community begins a line of its own")
	}
}

// Scripts leave out comments and the line about the last generation, and load
// the file when something else has changed.
func TestMrtgConfigChangesOnlyWithThePorts(t *testing.T) {
	h := newMrtgLab(t)
	p, err := h.mrtgRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	strip := func(s string) string {
		return regexp.MustCompile(`(?m)^(#| +Based on configuration last generated by).*\n`).ReplaceAllString(s, "")
	}
	first := p.text(h.BaseURL, time.Unix(1e9, 0).UTC())
	for range 5 {
		again, err := h.MRTGConfig(t.Context())
		if err != nil || strip(again) != strip(first) || again == first {
			t.Fatalf("the same ports give another file: %v", err)
		}
	}
	h.exec(`UPDATE switch_ports SET speed_mbps = 10000 WHERE id = 1`)
	if again, _ := h.MRTGConfig(t.Context()); strip(again) == strip(first) {
		t.Error("a faster port gives the same file, and MRTG drops what is above the old speed")
	}
	if c := h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"traffic.mrtgWorkDir": "/srv/mrtg", "traffic.mrtgFormat": "log"}}, nil); c != 200 {
		t.Fatal(c)
	}
	if text, _ := h.MRTGConfig(t.Context()); !strings.Contains(text, "\nWorkDir: /srv/mrtg\n") || strings.Contains(text, "LogFormat") {
		t.Errorf("%.500s", text)
	}
	// An empty field shows what the file has in its place.
	h.call("op", "PUT", "/settings", map[string]any{"changes": map[string]any{"traffic.mrtgWorkDir": " "}}, nil)
	var form struct{ Fallbacks map[string]string }
	h.call("op", "GET", "/settings", nil, &form)
	if text, _ := h.MRTGConfig(t.Context()); !strings.Contains(text, "\nWorkDir: /var/lib/mrtg\n") || form.Fallbacks["traffic.mrtgWorkDir"] != "/var/lib/mrtg" {
		t.Errorf("%v\n%.500s", form.Fallbacks, text)
	}
}

// One target that MRTG cannot read keeps it from starting, and it runs what it
// reads there as a calculation. So a name either goes in whole or stays out.
func TestMrtgNamesThatMeanSomething(t *testing.T) {
	h := newMrtgLab(t)
	file := func() string {
		t.Helper()
		text, err := h.MRTGConfig(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	set := func(community, host, name string) {
		h.exec(`UPDATE switches SET snmp_community_enc = ?, hostname = ? WHERE id = 1`, h.Box.Seal(snmp.CommunityPlace(1), community), host)
		h.exec(`UPDATE switch_ports SET if_name = ? WHERE id = 1`, name)
	}
	const other = "\nTarget[pi00002-bits]:"
	for name, want := range map[string]string{
		"xe-0/0/1.0": "xe-0/0/1.0", "Po 1": `Po\ 1`, "a:b&c@d": `a\:b\&c\@d`, "#1 + 2 * [3] `id` $x %d \"y\"": "#1\\ +\\ 2\\ *\\ [3]\\ `id`\\ $x\\ %d\\ \"y\"", `a\b`: `a\b`, "端口 1": `端口\ 1`,
		`a\`: "", `a\ b`: "", `a\&1:x`: "", "a\tb": "", "a\u00a0b": "", "a\nWorkDir: /etc": "", "a\u2028b": "",
	} {
		set("public", "sw1", name)
		text := file()
		mrtgLoad(t, text)
		if line := "\nTarget[pi00001-bits]:    1.3.6.1.2.1.31.1.1.1.6#" + want + "&1.3.6.1.2.1.31.1.1.1.10#" + want + ":public@sw1:::::2\n"; strings.Contains(text, "Target[pi00001-") != (want != "") || want != "" && !strings.Contains(text, line) || !strings.Contains(text, other) {
			t.Errorf("port %q, want %q:\n%.900s", name, want, text)
		}
		if strings.Contains(text, "# skipped: switch1 port 1 (GigabitEthernet1): its ifName holds a character that MRTG cannot read\n") != (want == "") {
			t.Errorf("port %q is not named", name)
		}
	}
	for community, want := range map[string]string{"pu:b&l#i+c": "pu:b&l#i+c", " a@b ": `\ a\@b\ `, `a\b`: `a\b`, `a\`: "", `a\@b`: "", "a\rb": "", "a\u00a0b": ""} {
		set(community, "sw1", "Gi1")
		text := file()
		if strings.Contains(text, "#Gi1:"+want+"@sw1:::::2") != (want != "") || strings.Contains(text, other) != (want != "") || strings.Contains(text, "# skipped: switch1: its SNMP community holds a character that MRTG cannot read\n") != (want == "") {
			t.Errorf("community %q, want %q:\n%.900s", community, want, text)
		}
	}
	// Imported switches without a hostname have their name there.
	for host, want := range map[string]string{"sw1.example.net": "sw1.example.net", "192.0.2.1": "192.0.2.1", "2001:db8::1": "[2001:db8::1]", "Switch 1": "", "sw1:161": "", "sw1@x": "", "fe80::1%eth0": "", "": ""} {
		set("public", host, "Gi1")
		text := file()
		if strings.Contains(text, ":public@"+want+":::::2") != (want != "") || strings.Contains(text, other) != (want != "") || strings.Contains(text, "# skipped: switch1: its hostname is neither a name nor an address\n") != (want == "") {
			t.Errorf("host %q, want %q:\n%.900s", host, want, text)
		}
	}
}

func TestMrtgAddresses(t *testing.T) {
	h := newMrtgLab(t)
	const base = "/admin/api/v4/grapher/"
	// The interface shows no community anywhere, and a session gets none here.
	for _, path := range []string{"config", "mrtg-config"} {
		w := h.get("op", base+path)
		if s := w.Body.String(); w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(s, ":HIDDEN@sw1:::::2") || strings.Contains(s, "qwe") || !strings.Contains(s, "# Requests with an API key get them.") {
			t.Errorf("%s in a browser:\n%.600s", path, s)
		}
		if _, _, s := h.v4("GET", "grapher/"+path, nil); !strings.Contains(s, `:qwe\ rty\@123@sw1:::::2`) || strings.Contains(s, "HIDDEN") || strings.Contains(s, "hidden") {
			t.Errorf("%s with a key:\n%.600s", path, s)
		}
	}
	for path, want := range map[string]int{"config": 200, "config?backend=mrtg": 200, "config?backend=": 200, "mrtg-config": 200, "config?backend=sflow": 404, "config?backend=dummy": 404, "config?backend=x": 404} {
		w := h.get("op", base+path)
		if w.Code != want || want == 200 && !strings.Contains(w.Body.String(), "Target[ixp001-bits]") {
			t.Errorf("%s: %d want %d", path, w.Code, want)
		}
		h.allow("GET", base+path, nil, [4]int{401, 403, 403, want})
	}
	h.allow("GET", "/settings/mrtg-check", nil, [4]int{401, 403, 403, 200})
	for who, membership := range map[string]int64{"manager": 2, "viewer": 3} {
		r := httptest.NewRequest("GET", base+"mrtg-config", nil)
		r.Header.Set("X-IXP-Manager-API-Key", h.apiKey(membership))
		if w := h.send("", r); w.Code != 403 || strings.Contains(w.Body.String(), "Target") {
			t.Errorf("with the key of a %s: %d", who, w.Code)
		}
	}
	for body, want := range map[string]int{"backend=mrtg": 200, "": 200, "backend=sflow": 404} {
		r := httptest.NewRequest("POST", base+"config", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-IXP-Manager-API-Key", h.apiKey(1))
		if w := h.send("", r); w.Code != want {
			t.Errorf("post %q: %d want %d", body, w.Code, want)
		}
	}
	// A new exchange has no port. A target without any would stop MRTG.
	h.exec(`DELETE FROM core_links; DELETE FROM port_links; DELETE FROM switch_ports`)
	text := h.get("op", base+"config").Body.String()
	if len(mrtgLoad(t, text)) != 2 || !strings.Contains(text, "\n# There is no connected port to measure yet\n") {
		t.Errorf("without a port:\n%s", text)
	}
}

// The page of the settings shows these reasons.
func TestMrtgReasonsHaveWords(t *testing.T) {
	for _, language := range []string{"en", "zh"} {
		words := texts(t, "mrtg", language)
		for reason := range mrtgReasons {
			if words["mrtg.reason."+reason] == "" {
				t.Errorf("%s: no words for %s", language, reason)
			}
		}
	}
}

// The highest value of each month, by the days of UTC, for the two addresses
// that websites of exchanges read.
func TestMrtgOverallByMonth(t *testing.T) {
	l := newTrafficLab(t)
	const path, public = "/v4/statistics/overall-by-month", "/v4/public/statistics/overall-by-month"
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	month := func(n int) time.Time { return first.AddDate(0, -n, 0) }
	// More in the last five minutes of one month than in any of the next.
	l.measure(month(3).Add(-10*time.Minute), 3)
	trafficWeight[3] = 10
	defer func() { trafficWeight[3] = 40 }()
	l.measure(month(3).Add(5*time.Minute), 3)
	l.measure(month(1).Add(36*time.Hour), 3)
	if _, err := l.Traffic.Maintain(t.Context(), now); err != nil { // the days of old are made from the minutes
		t.Fatal(err)
	}
	type row struct {
		Start, End     string
		StartTs, EndTs int64
		Max            float64
	}
	var got []row
	w := l.raw("view", "GET", path, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got) != 6 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for n, x := range got {
		i := 5 - n // months ago: the present one stands last
		max := map[int]float64{4: (10 + 20 + 40) * 8e6, 3: (10 + 20 + 10) * 8e6, 1: (10 + 20 + 10) * 8e6}[i]
		end := month(i - 1).Add(-time.Second)
		if want := (row{month(i).Format(time.RFC3339), end.Format(time.RFC3339), month(i).Unix(), end.Unix(), max}); x != want {
			t.Errorf("month %d: %+v, want %+v", i, x, want)
		}
	}
	// What was measured a moment ago is there, not only days that are over.
	if now.Sub(first) > time.Hour {
		trafficWeight[3] = 100
		l.measure(now.Add(-20*time.Minute), 3)
		var again []row
		if json.Unmarshal(l.raw("view", "GET", path, nil).Body.Bytes(), &again); len(again) != 6 || again[5].Max != (10+20+100)*8e6 || again[4] != got[4] {
			t.Errorf("after another reading: %+v", again)
		}
	}
	for level, want := range map[string][2][4]int{"public": {{200, 200, 200, 200}, {200, 200, 200, 200}}, "viewer": {{403, 200, 200, 200}, {403, 403, 403, 403}}, "operator": {{403, 403, 403, 200}, {403, 403, 403, 403}}} {
		l.audience("exchange", level)
		l.allow("GET", path, nil, want[0])
		l.allow("GET", public, nil, want[1]) // the same for everybody
	}
	l.audience("exchange", "operator")
	if w := l.get("", l.apiKey(1), path); w.Code != 200 {
		t.Errorf("with the key of an operator: %d", w.Code)
	}
	if w := l.get("", l.apiKey(3), path); w.Code != 403 {
		t.Errorf("with the key of a member: %d", w.Code)
	}
	if w := l.get("", "wrong", path); w.Code != 401 {
		t.Errorf("with a wrong key: %d", w.Code)
	}
}

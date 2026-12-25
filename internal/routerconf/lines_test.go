package routerconf

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"peerloom/internal/texts"
)

func withLines(kind Kind, family int, v Version, own ...Lines) (string, error) {
	r, p, s := sample(kind, family, v)
	r.Name, r.VLANID, r.VLANTag, r.VLANConfig = "Route server 1", 3, 10, "peering"
	r.Own = own
	return Generate(r, p, s, at)
}

// Without lines of its own an exchange gets the text it always got.
func TestNoOwnLines(t *testing.T) {
	for _, kind := range []Kind{Server, Collector, AS112} {
		r, p, s := sample(kind, 4, Version{2, 17})
		plain, err := Generate(r, p, s, at)
		if err != nil {
			t.Fatal(err)
		}
		// Neither do lines that write nothing, or that are for somebody who is not here.
		same, err := withLines(kind, 4, Version{2, 17}, Lines{Place: Head, Body: "{{/* later */}}\n"}, Lines{Place: ImportFirst, ASN: 4711, Body: "reject;"}, Lines{Place: ImportLast, Body: "{{if eq .Session.ASN 4711}}reject;{{end}}"})
		if err != nil || same != plain {
			t.Errorf("%s: another text, %v", kind, err)
		}
	}
}

func section(t *testing.T, conf, from, to string) string {
	t.Helper()
	_, rest, ok := strings.Cut(conf, from)
	if !ok {
		t.Fatalf("no %q in\n%s", from, conf)
	}
	part, _, _ := strings.Cut(rest, to)
	return part
}

// inOrder says that the parts follow each other, each once.
func inOrder(t *testing.T, conf string, parts ...string) {
	t.Helper()
	at := 0
	for _, p := range parts {
		i := strings.Index(conf[at:], p)
		if i < 0 {
			t.Errorf("%q is missing or in the wrong place in\n%s", p, conf)
			return
		}
		at += i + len(p)
	}
}

func TestOwnLinesPlaces(t *testing.T) {
	all := func(asn uint32) []Lines {
		return []Lines{
			{ID: 1, Place: Head, Name: "Local\nneighbours", Body: `include "/usr/local/etc/bird/{{.Router.Handle}}-local.conf"; # {{.VLAN.ConfigName}} {{len .Sessions}}`},
			{ID: 2, Place: ImportFirst, ASN: asn, Name: "Tag", Body: "bgp_community.add((0,64500)); # {{.Session.ASN}} {{.Session.ProtocolName}} {{.Session.Address}}"},
			{ID: 3, Place: ImportLast, ASN: asn, Name: "Late", Body: "bgp_local_pref = 50;"},
			{ID: 4, Place: Export, ASN: asn, Name: "Withhold", Body: "if (bgp_path.first = 64500 ) then reject;"},
			{ID: 5, Place: Foot, Name: "End", Body: "protocol static own_{{.Router.Family}} { ipv{{.Router.Family}}; }\r\n\r\n"},
			{ID: 6, Place: Foot, Name: "End too", Body: "define X = {{range .Sessions}}{{.ID}}{{break}}{{end}};"},
		}
	}
	conf, err := withLines(Server, 4, Version{2, 17}, all(1213)...)
	if err != nil {
		t.Fatal(err)
	}
	inOrder(t, conf, "define SIBLING_NEXT_HOP", "\n# Own lines: Localneighbours\ninclude \"/usr/local/etc/bird/rs1-test-local.conf\"; # peering 4\n# End of own lines\n", "filter to_master", "# Own lines: End\nprotocol static own_4 { ipv4; }\n# End of own lines\n# Own lines: End too\ndefine X = 3;\n", "\n## END_OF_CONFIG_MARKER_FOR_rs1-test\n")
	in := section(t, conf, "filter in_0001_as1213 {", "\n}\n")
	inOrder(t, in, "(LOCAL_AS, 1101, *)]);\n", "# Own lines: Tag\nbgp_community.add((0,64500)); # 1213 pb_0001_as1213 185.6.36.10\n# End of own lines\n", "(65535, 0)", "BAD_TOO_LONG",
		"= ROA_VALID then bgp_large_community.add(RPKI_VALID);\n  else {", "RPKI_UNKNOWN", "IRR_VALID", "  }\n  if bgp_large_community ~ [(LOCAL_AS, 1101, *)] then accept;\n# Own lines: Late\nbgp_local_pref = 50;\n# End of own lines\n  accept;")
	// The member's rules keep their order, and what they let through reaches the lines.
	out := section(t, conf, "filter out_0001_as1213 {", "\n}\n")
	inOrder(t, out, "bgp_community.delete", "  if bgp_path.first = 200000 then { bgp_path.prepend(bgp_path.first); }\n  else if net = 193.242.111.0/24 then { reject; }\n# Own lines: Withhold\nif (bgp_path.first = 64500 ) then reject;\n# End of own lines\n  accept;")
	for _, other := range []string{"filter in_0007_as200000 {", "filter out_0007_as200000 {", "filter in_0003_as174 {"} {
		if strings.Contains(section(t, conf, other, "\n}\n"), "Own lines") {
			t.Errorf("%s got the lines of another member", other)
		}
	}

	conf, err = withLines(Collector, 6, Version{3, 1}, all(0)...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(conf, "Withhold") {
		t.Error("a collector announces nothing")
	}
	inOrder(t, section(t, conf, "filter in_0001_as1213 {", "\n}\n"), "Own lines: Tag\n", "pb_as1213_vli1_ipv6", "BAD_TOO_LONG", "IRR_VALID", "Own lines: Late\n", "accept;")
	// The older system left out its own route servers, whose routes were checked there.
	if ours := section(t, conf, "filter in_0005_as65502 {", "\n}\n"); strings.Contains(ours, "Own lines") {
		t.Error("lines for members at a route server")
	}

	conf, err = withLines(AS112, 4, Version{2, 17}, all(0)...)
	if err != nil {
		t.Fatal(err)
	}
	inOrder(t, conf, "protocol rpki", "Own lines: Local", "protocol static static_as112", "Own lines: End\n", "END_OF_CONFIG_MARKER")
	if strings.Contains(conf, "Own lines: Tag") {
		t.Error("AS112 has no filter for each member")
	}
}

func TestOwnLinesRefused(t *testing.T) {
	for body, code := range map[string]string{
		"if net.len > 20 then { reject;":         "unbalanced",
		"accept; } filter x {":                   "unbalanced",
		"accept;\n}":                             "unbalanced",
		`log "x;`:                                "unbalanced",
		"/* off":                                 "unbalanced",
		"(1, 2];":                                "unbalanced",
		"\x00":                                   "control",
		"## END_OF_CONFIG_MARKER_FOR_rs1-test":   "marker",
		`protocol bgp x { password "hunter2"; }`: "password",
		`# password "hunter2"`:                   "password", // the audit log has remarks as well
		"protocol bgp x { description \"x\"; password\n \"hunter2\"; }": "password",
		"if net.len > 20 then return true;":                             "return",
		"{{.Session.MD5}}":                                              "unknown_field",
		"{{.Password}}":                                                 "unknown_field",
		"{{if .Session.HasMD5}}{{range 9}}{{else}}":                     "wrong",
	} {
		_, err := withLines(Server, 4, Version{2, 17}, Lines{ID: 9, Place: ImportFirst, Name: "Mine", Body: body})
		var who *LinesError
		var why *texts.Error
		if !errors.As(err, &who) || who.Lines.ID != 9 || !errors.As(err, &why) || why.Code != code {
			t.Errorf("%q: %v", body, err)
		}
	}
	for _, body := range []string{"# don't { worry\naccept;", `/* } */ print "}";`, "# return true;\nprint \"return\"; /* return */", "if net ~ [1.0.0.0/8{8,24}] then { reject; }"} {
		if _, err := withLines(Server, 4, Version{2, 17}, Lines{Place: ImportFirst, Body: body}); err != nil {
			t.Errorf("%q: %v", body, err)
		}
	}
}

// A function ends with return, a filter does not.
func TestReturn(t *testing.T) {
	const f = "function own_f(int n) -> bool { return n > 5; }"
	if _, err := withLines(Server, 4, Version{2, 17}, Lines{Place: Head, Body: f}); err != nil {
		t.Error(err)
	}
	if err := CheckLines("return true;"); err != nil { // of an import, for somebody to look at
		t.Error(err)
	}
	for body, want := range map[string]bool{"accept;": true, "if net.len = 8 then { accept; }": true, "reject;": false, "# accept\nprint \"accept\"; /* accept */": false, "{{/* don't */}}accept;": true} {
		if got := (Lines{Place: ImportFirst, Body: body}).Unchecked(); got != want {
			t.Errorf("%q: %v", body, got)
		}
		if (Lines{Place: ImportLast, Body: body}).Unchecked() {
			t.Errorf("%q after the checks", body)
		}
	}
}

// BIRD itself reads lines at every place, on every kind of router.
func TestBIRDAcceptsOwnLines(t *testing.T) {
	own := []Lines{
		{Place: Head, Name: "Function", Body: "function own_tag(int n) -> bool { bgp_large_community.add((LOCAL_AS, 9, n)); return true; }\nprotocol static own_static { ipv{{.Router.Family}}; }"},
		{Place: ImportFirst, Name: "First", Body: "own_tag({{.Session.ID}});\nif bgp_path.len > 30 then { bgp_community.add((0,64500)); reject; }"},
		{Place: ImportLast, Name: "Last", Body: "if net.len = 20 then bgp_local_pref = 90;"},
		{Place: Export, Name: "Out", Body: "if (bgp_path.first = 64500 ) then reject;"},
		{Place: Foot, Name: "Foot", Body: "protocol static own_too { ipv{{.Router.Family}}; {{range .Sessions}}\n # {{.Name}} {{.Address}}{{end}}\n}"},
	}
	ran := false
	for env, v := range map[string]Version{"BIRD2_BIN": {2, 17}, "BIRD3_BIN": {3, 1}} {
		if os.Getenv(env) == "" {
			continue
		}
		ran = true
		for _, kind := range []Kind{Server, Collector, AS112} {
			for _, family := range []int{4, 6} {
				for _, rpki := range []bool{true, false} {
					r, p, s := sample(kind, family, v)
					r.RPKI, r.Own = rpki, slices.Clone(own)
					if kind == AS112 { // it defines no names for communities
						r.Own[0].Body = "protocol static own_static { ipv{{.Router.Family}}; }"
					}
					conf, err := Generate(r, p, s, at)
					if err != nil {
						t.Fatal(err)
					}
					cmd := exec.Command(os.Getenv(env), "-p", "-c", "/dev/stdin")
					cmd.Stdin = strings.NewReader(strings.ReplaceAll(conf, `log "/var/log/bird/`, `# log "`))
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Errorf("%s %s IPv%d rpki %v: %v\n%s\n%s", env, kind, family, rpki, err, out, conf)
					}
				}
			}
		}
	}
	if !ran {
		t.Skip("set BIRD2_BIN or BIRD3_BIN to parse the output with BIRD")
	}
}

// The answer of a real BIRD, and of one that is not there.
func TestCheck(t *testing.T) {
	ctx := t.Context()
	t.Setenv("PEERLOOM_BIRD", os.Getenv("BIRD2_BIN")+":"+os.Getenv("BIRD3_BIN"))
	conf, err := withLines(Server, 4, Version{2, 17}, Lines{Place: Head, Body: "include \"/etc/shadow\";\nmrtdump \"/tmp/never-written-here\";"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range []Version{{2, 17}, {3, 1}} {
		got, err := Check(ctx, v, conf)
		if err != nil {
			t.Fatal(err)
		}
		if got.BIRD == "" {
			continue
		}
		found = true
		if got.Error != "" || !got.Include || !strings.HasPrefix(got.BIRD, string(rune('0'+v.Major))+".") {
			t.Errorf("a good text: %+v", got)
		}
		if _, err := os.Stat("/tmp/never-written-here"); err == nil {
			t.Error("the check wrote a file")
		}
		got, err = Check(ctx, v, "router id 1.2.3.4;\nprotocl device { }\n")
		if err != nil || got.Line != 2 || !strings.Contains(got.Error, "syntax error") || got.Include {
			t.Errorf("a bad text: %+v, %v", got, err)
		}
	}
	if got, err := Check(ctx, Version{Major: 9}, conf); err != nil || got.BIRD != "" || got.Error != "" {
		t.Errorf("no such BIRD: %+v, %v", got, err)
	}
	if !found {
		t.Skip("no BIRD here")
	}
}

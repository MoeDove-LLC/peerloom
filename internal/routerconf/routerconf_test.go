package routerconf

import (
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var at = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func sample(kind Kind, family int, v Version) (Router, Policy, []Session) {
	ip, pfx := netip.MustParseAddr, netip.MustParsePrefix
	addr := func(n int) netip.Addr {
		if family == 6 {
			return ip(fmt.Sprintf("2001:7f8:18::%d", n))
		}
		return ip(fmt.Sprintf("185.6.36.%d", n))
	}
	net1, net2 := pfx("193.1.0.0/16"), pfx("193.242.111.0/24")
	if family == 6 {
		net1, net2 = pfx("2001:770::/32"), pfx("2001:7f8:18::/48")
	}
	r := Router{Handle: "rs1-test", VLAN: "Peering LAN", Kind: kind, Family: family, ASN: 65501, ID: ip("185.6.36.8"), Address: addr(8), BIRD: v, LargeCommunities: true, RPKI: true}
	p := Policy{MaxLen4: 24, MaxLen6: 48, Transit: []uint32{174, 3356}, RTR: []RTR{{"192.0.2.53", 3323}, {"rtr.example.net", 8282}}}
	return r, p, []Session{
		{ID: 7, ASN: 200000, Name: `Bad "name"` + "\n}", Address: addr(20), MaxPrefixes: 50, IRR: true, RSClient: true},
		{ID: 1, ASN: 1213, Name: "HEAnet", Address: addr(10), Siblings: []netip.Addr{addr(10), addr(11)}, MaxPrefixes: 250, MD5: "s3cret;}", IRR: true, MoreSpecifics: true, RSClient: true,
			Origins: []uint32{2128, 1213}, Prefixes: []netip.Prefix{net2, net1, net1},
			Advertise: []Rule{{Peer: 200000, Prefix: net1, Action: Deny}, {Peer: 200000, Action: AsIs}, {Action: Prepend, Times: 2}},
			Receive:   []Rule{{Peer: 200000, Action: Prepend, Times: 1}, {Prefix: net2, Action: Deny}}},
		{ID: 3, ASN: 174, Name: "Transit member", Address: addr(12), MaxPrefixes: 10, RSClient: true},
		{ID: 4, ASN: 65501, Name: "Self", Address: addr(8), MaxPrefixes: 10},
		{ID: 5, ASN: 65502, Name: "Route server", Address: addr(9), MaxPrefixes: 10, IsServer: true},
	}
}

func TestBIRDAcceptsEveryVariant(t *testing.T) {
	bins := map[string]Version{"BIRD2_BIN": {2, 17}, "BIRD3_BIN": {3, 1}}
	ran := false
	for env, v := range bins {
		bin := os.Getenv(env)
		if bin == "" {
			continue
		}
		ran = true
		for _, kind := range []Kind{Server, Collector, AS112} {
			for _, family := range []int{4, 6} {
				for _, plain := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%s/v%d/plain=%v", env, kind, family, plain), func(t *testing.T) {
						t.Parallel()
						r, p, s := sample(kind, family, v)
						if plain {
							r.RPKI, r.LargeCommunities, r.PassWellKnown, p.Transit, p.StrictNobody = false, false, true, nil, true
							p.MaxLen4, p.MaxLen6 = 32, 128
							for i := range s {
								s[i].MD5 = strings.Repeat("k", MaxMD5+i%2) // the longest key, and one that is too long
							}
						}
						conf, err := Generate(r, p, s, at)
						if err != nil {
							t.Fatal(err)
						}
						conf = strings.ReplaceAll(conf, "/var/log/bird/", t.TempDir()+"/")
						f := filepath.Join(t.TempDir(), "bird.conf")
						os.WriteFile(f, []byte(conf), 0o600)
						if out, err := exec.Command(bin, "-p", "-c", f).CombinedOutput(); err != nil {
							t.Errorf("%v\n%s", err, out)
						}
					})
				}
			}
		}
	}
	if !ran {
		t.Skip("set BIRD2_BIN or BIRD3_BIN to parse the output with BIRD")
	}
}

func TestDeterministicAndContained(t *testing.T) {
	r, p, s := sample(Server, 4, Version{2, 17})
	a, err := Generate(r, p, s, at)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(s)
	b, _ := Generate(r, p, s, at.Add(time.Hour))
	strip := func(c string) string {
		return strings.Join(slices.DeleteFunc(strings.Split(c, "\n"), func(l string) bool { return strings.HasPrefix(l, "#") }), "\n")
	}
	if strip(a) != strip(b) {
		t.Error("input order or time changed the effective config")
	}
	if strings.Count(a, "END_OF_CONFIG_MARKER_FOR_rs1-test") != 1 {
		t.Error("the marker must appear exactly once")
	}
	for want, n := range map[string]int{
		"pb_0004_as65501": 0, `description "AS200000 - Bad name}"`: 1, "193.1.0.0/16{16,24}": 1, "193.242.111.0/24": 2,
		"bgp_path ~ [174, 3356]": 3, "bgp_path ~ [3356]": 1, "bgp_large_community.add(IRR_EMPTY)": 1, "authentication md5": 1,
	} {
		if got := strings.Count(a, want); got != n {
			t.Errorf("%q appears %d times, want %d", want, got, n)
		}
	}
	// An entry that was stored before short prefixes were dropped.
	s[slices.IndexFunc(s, func(x Session) bool { return x.ID == 1 })].Prefixes = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("193.0.0.0/7").Masked(), netip.MustParsePrefix("193.0.0.0/8")}
	if c, _ := Generate(r, p, s, at); !strings.Contains(c, "define PREFIXES_0001_as1213 = [\n  193.0.0.0/8{8,24}\n];") {
		t.Error("a very short registry prefix switched the filter off")
	}
	r.BIRD = Version{2, 16}
	if c, _ := Generate(r, p, s, at); strings.Contains(c, "authentication md5") || !strings.Contains(c, "password") {
		t.Error("2.16 does not know the authentication keyword")
	}
}

// block returns the BGP session of one member, up to its closing brace.
func block(t *testing.T, conf, name string) string {
	t.Helper()
	_, rest, found := strings.Cut(conf, "\nprotocol bgp "+name+" {\n")
	body, _, closed := strings.Cut(rest, "\n}")
	if !found || !closed {
		t.Fatalf("no session %s in:\n%s", name, conf)
	}
	return body
}

// BIRD 3 dies when it loads a key over 80 bytes, although "bird -p" accepts
// it. One such record must cost its own session and nothing else.
func TestLongMD5Key(t *testing.T) {
	long := strings.Repeat("k", MaxMD5+1)
	for _, kind := range []Kind{Server, Collector, AS112} {
		r, p, s := sample(kind, 4, Version{3, 1})
		name := map[int64]string{1: "pb_as1213_vli1_ipv4", 5: "pb_as65502_vli5_ipv4", 7: "pb_as200000_vli7_ipv4"}
		if kind == Server {
			name = map[int64]string{1: "pb_0001_as1213", 5: "pb_0005_as65502", 7: "pb_0007_as200000"}
		}
		for i := range s {
			switch s[i].ID {
			case 1, 5:
				s[i].MD5 = long
			case 7:
				s[i].MD5 = long[1:]
			}
		}
		conf, err := Generate(r, p, s, at)
		if err != nil {
			t.Fatalf("%s: one long key stopped the whole router: %v", kind, err)
		}
		if strings.Contains(conf, long) {
			t.Errorf("%s: a key that crashes BIRD 3 was written", kind)
		}
		for _, id := range []int64{1, 5} {
			if b := block(t, conf, name[id]); !strings.Contains(b, "\n  disabled yes;") || strings.Contains(b, "password") || strings.Contains(b, "authentication") || !strings.Contains(b, "\n# ") {
				t.Errorf("%s: session %d should be off and say why:\n%s", kind, id, b)
			}
		}
		if b := block(t, conf, name[7]); strings.Contains(b, "disabled") || !strings.Contains(b, `password "`+long[1:]+`";`) {
			t.Errorf("%s: a key of %d bytes works and must stay:\n%s", kind, MaxMD5, b)
		}
		r.SkipMD5 = true
		if conf, _ := Generate(r, p, s, at); strings.Contains(conf, "disabled yes") {
			t.Errorf("%s: without MD5 no session has to be off", kind)
		}
	}
}

// BIRD checks a route against new ROAs only when it still holds the route as
// the member sent it.
func TestRPKIKeepsTheReceivedRoutes(t *testing.T) {
	for _, kind := range []Kind{Server, Collector, AS112} {
		for _, family := range []int{4, 6} {
			r, p, s := sample(kind, family, Version{2, 17})
			for _, r.RPKI = range []bool{true, false} {
				conf, err := Generate(r, p, s, at)
				if err != nil {
					t.Fatal(err)
				}
				sessions := 0
				for _, part := range strings.Split(conf, "\nprotocol bgp ")[1:] {
					body, _, _ := strings.Cut(part, "\n}")
					name, _, _ := strings.Cut(body, " ")
					_, filter, _ := strings.Cut(body, "import filter ")
					filter, _, _ = strings.Cut(filter, ";")
					_, rules, _ := strings.Cut(conf, "\nfilter "+filter+" {")
					rules, _, _ = strings.Cut(rules, "\n}")
					checks := filter != "" && strings.Contains(rules, "roa_check(")
					if keeps := strings.Contains(body, "\n    import table on;"); keeps != checks {
						t.Errorf("%s v%d %s: looks at ROAs: %v, keeps received routes: %v", kind, family, name, checks, keeps)
					}
					if checks {
						sessions++
					}
				}
				if r.RPKI != (sessions > 0) {
					t.Errorf("%s v%d RPKI %v: %d sessions look at ROAs", kind, family, r.RPKI, sessions)
				}
			}
		}
	}
}

func TestRefusesUnsafeInput(t *testing.T) {
	for name, breakIt := range map[string]func(*Router, *Policy, []Session){
		"old BIRD":            func(r *Router, _ *Policy, _ []Session) { r.BIRD = Version{1, 6} },
		"quote in MD5 key":    func(_ *Router, _ *Policy, s []Session) { s[1].MD5 = `a"; }` },
		"host bits in a rule": func(_ *Router, _ *Policy, s []Session) { s[1].Receive[1].Prefix = netip.MustParsePrefix("10.0.0.1/8") },
		"duplicate address":   func(_ *Router, _ *Policy, s []Session) { s[2].Address = s[1].Address },
		"missing address":     func(_ *Router, _ *Policy, s []Session) { s[2].Address = netip.Addr{} },
		"wrong family":        func(_ *Router, _ *Policy, s []Session) { s[2].Address = netip.MustParseAddr("2001:db8::1") },
		"RPKI without cache":  func(_ *Router, p *Policy, _ []Session) { p.RTR = nil },
		"injected handle":     func(r *Router, _ *Policy, _ []Session) { r.Handle = `x"; include "/etc/passwd` },
	} {
		r, p, s := sample(Server, 4, Version{2, 17})
		breakIt(&r, &p, s)
		if c, err := Generate(r, p, s, at); err == nil || c != "" {
			t.Errorf("%s: generated anyway", name)
		}
	}
}

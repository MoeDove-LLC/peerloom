// Package routerconf turns exchange data into BIRD 2.14+ and 3.x
// configuration. Generation is pure: equal input gives equal bytes, which lets
// a router skip reloads when nothing changed.
package routerconf

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
)

type Kind string

const (
	Server    Kind = "server"
	Collector Kind = "collector"
	AS112     Kind = "as112"
)

type Version struct{ Major, Minor int }

func (v Version) atLeast(two, three int) bool {
	return (v.Major == 2 && v.Minor >= two) || (v.Major == 3 && v.Minor >= three) || v.Major > 3
}

type Router struct {
	Handle, VLAN     string
	Kind             Kind
	Family           int
	ASN              uint32
	ID, Address      netip.Addr
	BIRD             Version
	LargeCommunities bool // honour large action communities from members
	RPKI             bool
	PassWellKnown    bool // hand well-known communities on instead of acting on them
	SkipMD5          bool

	// For lines of the exchange, which can name them.
	Name, VLANConfig string
	VLANID           int64
	VLANTag          int
	Quarantine       bool
	Own              []Lines
	try              *Lines // the ones among them that nobody has saved yet
}

type RTR struct {
	Host string
	Port int
}

type Policy struct {
	MaxLen4, MaxLen6 int // longest prefix a member may announce
	Transit          []uint32
	RTR              []RTR
	// StrictNobody makes the standard community 0:RS withhold a route from
	// 32-bit peers too. Without it only 16-bit peers honour that community.
	StrictNobody bool
}

type Action string

const (
	AsIs    Action = "as_is"
	Deny    Action = "deny"
	Prepend Action = "prepend"
)

// Rule is one line of a member's route-server policy. The first match wins.
type Rule struct {
	Peer   uint32 // 0 matches every peer
	Prefix netip.Prefix
	Action Action
	Times  int
}

type Session struct {
	ID                 int64
	ASN                uint32
	Name               string
	Address            netip.Addr
	Siblings           []netip.Addr // every address of this ASN on the VLAN
	MaxPrefixes        int
	MD5                string
	RSClient, IsServer bool
	IRR, MoreSpecifics bool
	Origins            []uint32
	Prefixes           []netip.Prefix
	Advertise, Receive []Rule
}

func (s Session) tag() string { return fmt.Sprintf("%04d_as%d", s.ID, s.ASN) }

type gen struct {
	strings.Builder
	r      Router
	p      Policy
	maxLen int
	bits   int

	sessions []Session
	failed   error // of the first lines of the exchange that cannot be used
	seen     any   // what the lines that are only tried got to work with
}

func (g *gen) line(format string, a ...any) { fmt.Fprintf(g, format+"\n", a...) }

// Generate validates the input and renders one router. It returns an error
// instead of a config that BIRD would refuse, since a refused config also
// blocks the paired router from updating.
func Generate(r Router, p Policy, sessions []Session, now time.Time) (string, error) {
	return (&gen{r: r, p: p, maxLen: p.MaxLen4, bits: 32}).generate(sessions, now)
}

func (g *gen) generate(sessions []Session, now time.Time) (string, error) {
	r, p := g.r, g.p
	if r.Family == 6 {
		g.maxLen, g.bits = p.MaxLen6, 128
	}
	sessions = slices.Clone(sessions)
	slices.SortFunc(sessions, func(a, b Session) int { return cmp.Or(cmp.Compare(a.ASN, b.ASN), cmp.Compare(a.ID, b.ID)) })
	if err := g.validate(sessions); err != nil {
		return "", err
	}
	// Volatile text must start with # in column one: routers ignore such lines
	// when they decide whether a reload is needed.
	g.line("# %s: AS%d %s for %s, IPv%d\n# Generated: %s\n", r.Handle, r.ASN, r.Kind, clean(r.VLAN), r.Family, now.UTC().Format(time.DateTime))
	g.common()
	g.sessions = sessions
	if own := g.own(Head, nil); own != "" {
		g.WriteString("\n" + own)
	}
	switch r.Kind {
	case Server:
		g.server(sessions)
	case Collector:
		g.collector(sessions)
	case AS112:
		g.as112(sessions)
	}
	if own := g.own(Foot, nil); own != "" {
		g.WriteString("\n" + own)
	}
	if g.failed != nil {
		return "", g.failed
	}
	g.line("\n## END_OF_CONFIG_MARKER_FOR_%s", r.Handle)
	return g.String(), nil
}

func (g *gen) validate(sessions []Session) error {
	r := g.r
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !r.BIRD.atLeast(14, 0) {
		bad("router %s: BIRD %d.%d is not supported; 2.14 or newer is required", r.Handle, r.BIRD.Major, r.BIRD.Minor)
	}
	if strings.Trim(r.Handle, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || r.Handle == "" {
		bad("router handle %q may only hold a-z, 0-9 and -", r.Handle)
	}
	if r.Family != 4 && r.Family != 6 {
		bad("router %s: unknown address family %d", r.Handle, r.Family)
	}
	if !slices.Contains([]Kind{Server, Collector, AS112}, r.Kind) {
		bad("router %s: unknown kind %q", r.Handle, r.Kind)
	}
	if !r.ID.Is4() || r.ASN == 0 || !g.fits(r.Address) {
		bad("router %s: needs an ASN, an IPv4 router id and an IPv%d peering address", r.Handle, r.Family)
	}
	if g.maxLen < 1 || g.maxLen > g.bits {
		bad("longest accepted IPv%d prefix length %d is out of range", r.Family, g.maxLen)
	}
	if r.RPKI && len(g.p.RTR) == 0 {
		bad("router %s: RPKI is on but no RTR server is configured", r.Handle)
	}
	for _, s := range g.p.RTR {
		if s.Host == "" || strings.ContainsFunc(s.Host, unsafe) || s.Port < 1 || s.Port > 65535 {
			bad("RTR server %q port %d is not valid", s.Host, s.Port)
		}
	}
	seen := map[netip.Addr]int64{}
	for _, s := range sessions {
		who := fmt.Sprintf("AS%d session %d", s.ASN, s.ID)
		if s.ASN == 0 || !g.fits(s.Address) {
			bad("%s: needs an ASN and an IPv%d address", who, r.Family)
		}
		if other, dup := seen[s.Address]; dup {
			bad("%s: address %s is already used by session %d", who, s.Address, other)
		}
		seen[s.Address] = s.ID
		if s.MaxPrefixes < 1 {
			bad("%s: needs a prefix limit", who)
		}
		if strings.ContainsFunc(s.MD5, unsafe) {
			bad("%s: the MD5 key holds a quote or control character that BIRD cannot read", who)
		}
		for _, p := range s.Prefixes {
			if !g.fits(p.Addr()) || p != p.Masked() {
				bad("%s: IRR prefix %s is not valid here", who, p)
			}
		}
		for _, l := range [][]Rule{s.Advertise, s.Receive} {
			for _, x := range l {
				if x.Prefix.IsValid() && (!g.fits(x.Prefix.Addr()) || x.Prefix != x.Prefix.Masked()) {
					bad("%s: rule prefix %s is not valid here", who, x.Prefix)
				}
				if x.Action == Prepend && (x.Times < 1 || x.Times > 3) {
					bad("%s: a rule may prepend 1 to 3 times, not %d", who, x.Times)
				}
			}
		}
	}
	return errors.Join(errs...)
}

func (g *gen) fits(a netip.Addr) bool {
	return a.IsValid() && a.Zone() == "" && !a.Is4In6() && a.Is4() == (g.r.Family == 4)
}

// BIRD strings have no escape sequences, so these cannot be represented.
func unsafe(c rune) bool { return c == '"' || unicode.IsControl(c) || c == unicode.ReplacementChar }

func clean(s string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if unsafe(c) {
			return -1
		}
		return c
	}, s))
}

func list[T any](items []T, render func(T) string) string {
	out := make([]string, len(items))
	for i, v := range items {
		out[i] = "\n  " + render(v)
	}
	return "[" + strings.Join(out, ",") + "\n]"
}
func asn(n uint32) string { return fmt.Sprint(n) }

var martians = map[int][]string{
	4: {"0.0.0.0/0{0,7}", "0.0.0.0/8+", "10.0.0.0/8+", "100.64.0.0/10+", "127.0.0.0/8+", "169.254.0.0/16+", "172.16.0.0/12+", "192.0.0.0/24+", "192.0.2.0/24+",
		"192.168.0.0/16+", "198.18.0.0/15+", "198.51.100.0/24+", "203.0.113.0/24+", "224.0.0.0/3+"},
	6: {"::/0", "::/8+", "100::/64+", "200::/7+", "2001:2::/48+", "2001:10::/28+", "2001:db8::/32+", "2002:a00::/24+", "2002:7f00::/24+", "2002:ac10::/28+",
		"2002:c0a8::/32+", "2002:e000::/20+", "2002:ff00::/24+", "2002::/24+", "3ffe::/16+", "fc00::/7+", "fe80::/10+", "fec0::/10+", "ff00::/8+"},
}

func (g *gen) common() {
	r := g.r
	g.line(`log "/var/log/bird/%[1]s.log" all;
log syslog name "bird-%[1]s" all;
timeformat base iso long;
timeformat log iso long;
timeformat protocol iso long;
timeformat route iso long;

router id %[2]s;
define LOCAL_AS = %[3]d;
define LOCAL_IP = %[4]s;
define MARTIANS = %[5]s;

protocol device { }`, r.Handle, r.ID, r.ASN, r.Address, list(martians[r.Family], func(s string) string { return s }))
	if r.RPKI {
		g.line("\nroa%d table t_roa;", r.Family)
		for i, s := range g.p.RTR {
			g.line("protocol rpki rpki%d {\n  roa%d { table t_roa; };\n  remote \"%s\" port %d;\n}", i+1, r.Family, s.Host, s.Port)
		}
	}
	if r.Kind != AS112 {
		g.communities()
	}
}

// Numbers are a published interface: members, looking glasses and monitoring
// read them, so they never change.
func (g *gen) communities() {
	g.WriteString("\n# Why a route was filtered, and what is known about it.\n")
	for _, c := range []struct {
		name string
		a, b int
	}{
		{"BAD_TOO_LONG", 1101, 1}, {"BAD_MARTIAN", 1101, 3}, {"BAD_PATH_LONG", 1101, 5}, {"BAD_PATH_EMPTY", 1101, 6}, {"BAD_FIRST_AS", 1101, 7},
		{"BAD_NEXT_HOP", 1101, 8}, {"BAD_IRR_PREFIX", 1101, 9}, {"BAD_IRR_ORIGIN", 1101, 10}, {"BAD_RPKI", 1101, 13}, {"BAD_TRANSIT", 1101, 14},
		{"RPKI_VALID", 1000, 1}, {"RPKI_UNKNOWN", 1000, 2}, {"RPKI_UNCHECKED", 1000, 3},
		{"IRR_ONLY_RPKI", 1001, 0}, {"IRR_VALID", 1001, 1}, {"IRR_UNCHECKED", 1001, 2}, {"IRR_LOOSE", 1001, 1000}, {"IRR_STRICT", 1001, 1001}, {"IRR_EMPTY", 1001, 1002},
		{"FROM_SERVER", 1001, 1100}, {"SIBLING_NEXT_HOP", 1001, 1200},
	} {
		g.line("define %s = (LOCAL_AS, %d, %d);", c.name, c.a, c.b)
	}
}

func (g *gen) tooLong() string {
	if g.maxLen == g.bits {
		return "" // host routes are allowed, so nothing is too specific
	}
	return fmt.Sprintf("net.len > %d", g.maxLen)
}

// ShortestIRR is the shortest registered prefix that counts. Nobody at an
// exchange holds more address space than this, and a member with 0.0.0.0/0 or
// a few very short prefixes in its AS-SET could announce anything.
func ShortestIRR(family int) int {
	if family == 6 {
		return 16
	}
	return 8
}

// allowed renders the registered prefixes, or "" when none remain.
func (g *gen) allowed(s Session) string {
	ps := slices.Clone(s.Prefixes)
	slices.SortFunc(ps, func(a, b netip.Prefix) int {
		return cmp.Or(a.Addr().Compare(b.Addr()), cmp.Compare(a.Bits(), b.Bits()))
	})
	ps = slices.Compact(ps)
	var out []string
	for _, p := range ps {
		switch {
		case p.Bits() < ShortestIRR(g.r.Family): // stored before they were dropped
		case !s.MoreSpecifics || p.Bits() == g.maxLen:
			out = append(out, p.String())
		case p.Bits() < g.maxLen:
			out = append(out, fmt.Sprintf("%s{%d,%d}", p, p.Bits(), g.maxLen))
		}
	}
	if len(out) == 0 {
		return ""
	}
	return list(out, func(v string) string { return v })
}

func (g *gen) sets(s Session) (hasPrefixes bool) {
	origins := slices.Clone(s.Origins)
	if len(origins) == 0 {
		origins = []uint32{s.ASN}
	}
	slices.Sort(origins)
	g.line("define ORIGINS_%s = %s;", s.tag(), list(slices.Compact(origins), asn))
	if p := g.allowed(s); p != "" {
		g.line("define PREFIXES_%s = %s;", s.tag(), p)
		return true
	}
	return false
}

func (g *gen) siblings(s Session) string {
	own := slices.DeleteFunc(slices.Clone(s.Siblings), func(a netip.Addr) bool { return !g.fits(a) || a == s.Address })
	slices.SortFunc(own, netip.Addr.Compare)
	out := []string{}
	for _, a := range slices.Compact(own) {
		out = append(out, a.String())
	}
	return strings.Join(out, ", ")
}

// transit skips the member's own ASN: such a network may announce its own routes.
func (g *gen) transit(s Session) string {
	var out []string
	t := slices.Clone(g.p.Transit)
	slices.Sort(t)
	for _, n := range slices.Compact(t) {
		if n != s.ASN {
			out = append(out, asn(n))
		}
	}
	return strings.Join(out, ", ")
}

// received makes a channel keep every route as the member sent it. Without
// that, BIRD does not look at a route again when a ROA changes or when the RTR
// server answers after the sessions are up, not even after a reload. It costs
// memory, so channels whose filter does not look at ROAs go without.
func (g *gen) received() string {
	if !g.r.RPKI {
		return ""
	}
	return "    import table on;\n"
}

// MaxMD5 is the longest MD5 key in bytes that the Linux kernel takes. BIRD 2
// then leaves the session down, BIRD 3.1 crashes.
const MaxMD5 = 80

func (g *gen) auth(s Session) {
	if s.MD5 == "" || g.r.SkipMD5 {
		return
	}
	if len(s.MD5) > MaxMD5 {
		// Refusing the whole config would let one record stop every session.
		g.line("# The MD5 key is longer than %d bytes. BIRD 3 crashes on such a key, so the\n# session is off until somebody sets a new one.\n  disabled yes;", MaxMD5)
		return
	}
	if g.r.BIRD.atLeast(17, 1) {
		g.line("  authentication md5;")
	}
	g.line("  password \"%s\";", s.MD5)
}

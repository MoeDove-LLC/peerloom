package ipam

import (
	"errors"
	"net/netip"
	"testing"
)

func TestBlocks(t *testing.T) {
	p := netip.MustParsePrefix
	if all, err := All(p("192.0.2.0/29")); err != nil || len(all) != 8 || all[7].String() != "192.0.2.7" {
		t.Errorf("a /29 has 8 addresses: %v %v", all, err)
	}
	if u, _ := Usable(p("192.0.2.0/29")); len(u) != 6 || u[0].String() != "192.0.2.1" {
		t.Errorf("usable /29: %v", u)
	}
	if u, _ := Usable(p("192.0.2.0/31")); len(u) != 2 {
		t.Errorf("a /31 has no edges: %v", u)
	}
	if _, err := All(p("10.0.0.0/15")); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a /15 must be refused: %v", err)
	}
	if all, _ := All(p("255.255.255.255/32")); len(all) != 1 {
		t.Errorf("the last address: %v", all)
	}
	var h HostBits
	if _, err := ParseBlock("192.0.2.1/29"); !errors.As(err, &h) || h.Want != p("192.0.2.0/29") {
		t.Errorf("host bits: %v", err)
	}
	for _, bad := range []string{"", "192.0.2.300", "::ffff:192.0.2.1", "fe80::1%eth0", "192.0.2.0/33"} {
		if _, err := ParseBlock(bad); !errors.Is(err, ErrSyntax) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestDecimal(t *testing.T) {
	for _, c := range []struct {
		block    string
		overflow bool
		n        int
		last     string
	}{
		{"2001:db8::/120", true, 256, "2001:db8::255"}, {"2001:db8::/120", false, 100, "2001:db8::99"},
		{"2001:db8::10/125", false, 8, "2001:db8::17"}, {"2001:db8::5/128", false, 1, "2001:db8::5"}, {"2001:db8::8/125", false, 2, "2001:db8::9"},
	} {
		got, err := Decimal(netip.MustParsePrefix(c.block), c.overflow)
		if err != nil || len(got) != c.n || got[len(got)-1].String() != c.last {
			t.Errorf("%s overflow=%v: %d addresses, %v", c.block, c.overflow, len(got), err)
		}
	}
}

func TestMirror(t *testing.T) {
	p, a := netip.MustParsePrefix, netip.MustParseAddr
	for _, c := range [][4]string{
		{"2001:db8::/64", "192.0.2.0/24", "192.0.2.10", "2001:db8::10"}, {"2001:db8::/64", "192.0.2.0/24", "192.0.2.254", "2001:db8::254"},
		{"2001:db8::/64", "10.0.0.0/22", "10.0.3.10", "2001:db8::3:10"}, {"2001:db8::/64", "10.0.0.0/22", "10.0.0.10", "2001:db8::10"},
	} {
		if got, err := Mirror(p(c[0]), p(c[1]), a(c[2])); err != nil || got.String() != c[3] {
			t.Errorf("%s in %s: %v %v, want %s", c[2], c[0], got, err, c[3])
		}
	}
	if _, err := Mirror(p("2001:db8::/120"), p("192.0.2.0/24"), a("192.0.2.200")); !errors.Is(err, ErrTooSmall) {
		t.Errorf("a /120 cannot hold ::200: %v", err)
	}
}

func TestNeighbours(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"192.0.2.9", "192.0.2.10", true}, {"2001:db8::9", "2001:db8::10", true}, {"2001:db8::9", "2001:db8::a", true}, {"2001:db8::9", "2001:db8::11", false}, {"192.0.2.9", "192.0.2.11", false}} {
		if got := Follows(netip.MustParseAddr(c.a), netip.MustParseAddr(c.b)); got != c.want {
			t.Errorf("%s then %s: %v", c.a, c.b, got)
		}
	}
	for in, want := range map[string][2]string{"10.0.0.0/31": {"10.0.0.0/31", "10.0.0.1/31"}, "10.0.0.0/30": {"10.0.0.1/30", "10.0.0.2/30"}, "10.0.0.5/30": {"10.0.0.5/30", "10.0.0.6/30"}} {
		if a, b := Ends(netip.MustParsePrefix(in)); a.String() != want[0] || b.String() != want[1] {
			t.Errorf("%s: %s %s", in, a, b)
		}
	}
}

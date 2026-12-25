// Package ipam does the address arithmetic for VLAN pools: which addresses a
// block holds, which are free, and which IPv4 and IPv6 address belong together.
package ipam

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
)

// MaxBlock is the most addresses one step may add.
const MaxBlock = 1 << 16

var (
	ErrSyntax   = errors.New("not an address or prefix")
	ErrTooLarge = errors.New("the block is too large")
	ErrTooSmall = errors.New("the IPv6 subnet is too small to mirror the IPv4 addresses")
)

// HostBits reports a prefix whose address is not the first of its block.
type HostBits struct{ Want netip.Prefix }

func (e HostBits) Error() string { return "the block starts at " + e.Want.String() }

// Key is the 16-byte form stored as sort_key, so that text order never matters.
func Key(a netip.Addr) []byte { b := a.As16(); return b[:] }

func Family(a netip.Addr) int {
	if a.Is4() {
		return 4
	}
	return 6
}

// ParseBlock reads a prefix, or a bare address as a block of one.
func ParseBlock(text string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(text)
	if err != nil {
		a, err := netip.ParseAddr(text)
		if err != nil || a.Zone() != "" || a.Is4In6() {
			return netip.Prefix{}, ErrSyntax
		}
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	if p.Addr().Is4In6() {
		return netip.Prefix{}, ErrSyntax
	}
	if m := p.Masked(); m != p {
		return netip.Prefix{}, HostBits{m}
	}
	return p, nil
}

// Last is the highest address of a block.
func Last(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().AsSlice()
	for i := p.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	a, _ := netip.AddrFromSlice(b)
	return a
}

// Edge reports the network and broadcast address of an IPv4 subnet, which no
// router may use. A /31 or /32 has neither.
func Edge(subnet netip.Prefix, a netip.Addr) bool {
	return a.Is4() && subnet.IsValid() && subnet.Bits() < 31 && (a == subnet.Masked().Addr() || a == Last(subnet))
}

// size returns the number of addresses, or MaxBlock+1 when there are more.
func size(p netip.Prefix) int {
	host := p.Addr().BitLen() - p.Bits()
	if host > 16 {
		return MaxBlock + 1
	}
	return 1 << host
}

// All lists every address of a block in order.
func All(p netip.Prefix) ([]netip.Addr, error) {
	n := size(p)
	if n > MaxBlock {
		return nil, ErrTooLarge
	}
	out := make([]netip.Addr, 0, n)
	for a := p.Masked().Addr(); len(out) < n; a = a.Next() {
		out = append(out, a)
	}
	return out, nil
}

// Usable lists the addresses of an IPv4 subnet without its edges.
func Usable(p netip.Prefix) ([]netip.Addr, error) {
	all, err := All(p)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, a := range all {
		if !Edge(p, a) {
			out = append(out, a)
		}
	}
	return out, nil
}

// decimal reports whether the last group is written with digits only, which
// lets it equal the last IPv4 number: 192.0.2.10 and 2001:db8::10.
func decimal(group uint16) bool {
	for ; group > 0; group >>= 4 {
		if group&0xf > 9 {
			return false
		}
	}
	return true
}

func lastGroup(a netip.Addr) uint16 { b := a.As16(); return uint16(b[14])<<8 | uint16(b[15]) }

func withLast(a netip.Addr, group uint16) netip.Addr {
	b := a.As16()
	b[14], b[15] = byte(group>>8), byte(group)
	return netip.AddrFrom16(b)
}

// Decimal lists the IPv6 addresses of a block whose last group uses digits
// only. With overflow it returns as many addresses as the block is large, even
// where that runs past its end; without, it stops at the end of the block.
func Decimal(p netip.Prefix, overflow bool) ([]netip.Addr, error) {
	n := size(p)
	if n > MaxBlock || p.Addr().Is4() {
		return nil, ErrTooLarge
	}
	first, end := p.Masked().Addr(), lastGroup(Last(p))
	var out []netip.Addr
	for g := int(lastGroup(first)); g <= 0x9999 && len(out) < n && (overflow || g <= int(end)); g++ {
		if decimal(uint16(g)) {
			out = append(out, withLast(first, uint16(g)))
		}
	}
	if overflow && len(out) < n {
		return nil, ErrTooLarge
	}
	return out, nil
}

// Mirror returns the IPv6 address that reads like the IPv4 one. The last number
// becomes the last group. In an IPv4 subnet larger than /24 the third number
// becomes the group before it, so that two hosts never share an address.
func Mirror(v6, v4 netip.Prefix, a netip.Addr) (netip.Addr, error) {
	group := func(n byte) uint16 { v, _ := strconv.ParseUint(strconv.Itoa(int(n)), 16, 16); return uint16(v) }
	host, b := a.As4(), v6.Masked().Addr().As16()
	put := func(at int, n byte) { b[at], b[at+1] = b[at]|byte(group(n)>>8), b[at+1]|byte(group(n)) }
	put(14, host[3])
	if v4.Bits() < 24 {
		put(12, host[2])
	}
	out := netip.AddrFrom16(b)
	if !v6.Contains(out) || v6.Bits() > 112 || (v4.Bits() < 24 && v6.Bits() > 96) {
		return netip.Addr{}, ErrTooSmall
	}
	return out, nil
}

// Follows reports whether b comes right after a, counting digits-only
// addresses as neighbours, so ::9 and ::10 form one range.
func Follows(a, b netip.Addr) bool {
	if a.Next() == b {
		return true
	}
	if a.Is4() || b.Is4() || withLast(a, 0) != withLast(b, 0) || !decimal(lastGroup(a)) {
		return false
	}
	for g := int(lastGroup(a)) + 1; g <= 0x9999; g++ {
		if decimal(uint16(g)) {
			return uint16(g) == lastGroup(b)
		}
	}
	return false
}

// Ends returns the two addresses of a point-to-point subnet, side A first. The
// block is worked out from any address inside it.
func Ends(p netip.Prefix) (a, b netip.Prefix) {
	first := p.Masked().Addr()
	if p.Bits() != 31 {
		first = first.Next()
	}
	return netip.PrefixFrom(first, p.Bits()), netip.PrefixFrom(first.Next(), p.Bits())
}

// Capacity writes the number of addresses members can use, in words where the
// number would say nothing.
func Capacity(p netip.Prefix) string {
	host := p.Addr().BitLen() - p.Bits()
	switch {
	case host > 32:
		return fmt.Sprintf("2^%d", host)
	case p.Addr().Is4() && p.Bits() < 31:
		return strconv.FormatInt(1<<host-2, 10)
	}
	return strconv.FormatInt(1<<host, 10)
}

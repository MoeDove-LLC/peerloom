// Package fdb reads the forwarding tables of switches over SNMP, to learn which
// MAC addresses are really seen on each member port.
package fdb

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Walker reads one SNMP subtree. An absent subtree yields no values and no error.
type Walker interface {
	Walk(root string, each func(suffix string, value any)) error
	Close() error
}

// Object identifiers, without a leading dot. Q-BRIDGE and BRIDGE come from
// RFC 4363 and RFC 4188, the jnx ones from the Juniper enterprise MIBs.
const (
	sysDescr      = "1.3.6.1.2.1.1.1"
	ifDescr       = "1.3.6.1.2.1.2.2.1.2"
	bridgeIfIndex = "1.3.6.1.2.1.17.1.4.1.2"
	bridgeFdb     = "1.3.6.1.2.1.17.4.3.1.2"
	vlanFdbID     = "1.3.6.1.2.1.17.7.1.4.2.1.3"
	vlanFdbPort   = "1.3.6.1.2.1.17.7.1.2.2.1.2"
	jnxExVlanTag  = "1.3.6.1.4.1.2636.3.40.1.5.1.5.1.5"
	jnxL2aldTag   = "1.3.6.1.4.1.2636.3.48.1.3.1.1.3"
	jnxL2aldFdbID = "1.3.6.1.4.1.2636.3.48.1.3.1.1.5"
)

// Seen is one address in a forwarding table.
type Seen struct {
	VLAN    int // 802.1Q tag
	IfIndex int // 0 when the switch does not say
	IfName  string
	MAC     string // 12 hex digits
}

var ciscoOS = regexp.MustCompile(`(?i)cisco (ios|nx-os)`)
var unit = regexp.MustCompile(`\.\d+$`)

// Read returns the addresses seen on the given VLANs. perVLAN opens a session
// scoped to one VLAN, which Cisco devices need; it may be nil.
func Read(w Walker, vlans []int, perVLAN func(tag int) (Walker, error)) ([]Seen, error) {
	var descr string
	if err := w.Walk(sysDescr, func(_ string, v any) { descr = text(v) }); err != nil {
		return nil, err
	}
	names := map[int]string{}
	if err := w.Walk(ifDescr, func(s string, v any) {
		if i, err := strconv.Atoi(s); err == nil {
			names[i] = text(v)
		}
	}); err != nil {
		return nil, err
	}
	juniper := strings.Contains(strings.ToLower(descr), "juniper")
	collect := func(w Walker, root string, tags map[int]int, fixed int, into *[]Seen) error {
		ports, err := numbers(w, bridgeIfIndex)
		if err != nil {
			return err
		}
		return w.Walk(root, func(s string, v any) {
			fdb, mac, ok := address(s, fixed == 0)
			port, isNumber := number(v)
			tag := fixed
			if fixed == 0 {
				tag = tags[fdb]
			}
			if !ok || !isNumber || port == 0 || tag == 0 {
				return
			}
			index := ports[strconv.Itoa(port)]
			name := names[index]
			if juniper {
				name = unit.ReplaceAllString(name, "")
			}
			*into = append(*into, Seen{VLAN: tag, IfIndex: index, IfName: name, MAC: mac})
		})
	}

	var out []Seen
	if ciscoOS.MatchString(descr) && perVLAN != nil {
		for _, tag := range vlans {
			err := func() error {
				v, err := perVLAN(tag)
				if err != nil {
					return err
				}
				defer v.Close()
				return collect(v, bridgeFdb, nil, tag, &out)
			}()
			if err != nil {
				return nil, fmt.Errorf("VLAN %d: %w", tag, err)
			}
		}
		return out, nil
	}
	tags, err := databases(w, vlans)
	if err != nil {
		return nil, err
	}
	// One walk over all databases: some devices answer only that, and it costs
	// less than a walk for each VLAN.
	if err := collect(w, vlanFdbPort, tags, 0, &out); err != nil {
		return nil, err
	}
	if len(out) == 0 && len(vlans) == 1 {
		// The older table names no VLAN, so it is usable only without a choice.
		err = collect(w, bridgeFdb, nil, vlans[0], &out)
	}
	return out, err
}

// databases maps a forwarding database to the VLAN tag it serves. A VLAN the
// switch does not list uses its own tag, as most devices do.
func databases(w Walker, vlans []int) (map[int]int, error) {
	out, wanted, listed := map[int]int{}, map[int]bool{}, map[int]bool{}
	for _, v := range vlans {
		wanted[v] = true
	}
	add := func(fdb, tag int) {
		if wanted[tag] {
			out[fdb], listed[tag] = tag, true
		}
	}
	if err := w.Walk(vlanFdbID, func(s string, v any) {
		_, tag, found := strings.Cut(s, ".") // the first part is a time mark
		n, err := strconv.Atoi(tag)
		if fdb, ok := number(v); ok && found && err == nil {
			add(fdb, n)
		}
	}); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		index, err := numbers(w, jnxExVlanTag)
		if err != nil {
			return nil, err
		}
		for s, tag := range index {
			if fdb, err := strconv.Atoi(s); err == nil {
				add(fdb, tag)
			}
		}
	}
	if len(out) == 0 {
		tags, err := numbers(w, jnxL2aldTag)
		if err != nil {
			return nil, err
		}
		fdbs, err := numbers(w, jnxL2aldFdbID)
		if err != nil {
			return nil, err
		}
		for s, tag := range tags {
			if fdb, ok := fdbs[s]; ok {
				add(fdb, tag)
			}
		}
	}
	for v := range wanted {
		if _, used := out[v]; !listed[v] && !used {
			out[v] = v
		}
	}
	return out, nil
}

func numbers(w Walker, root string) (map[string]int, error) {
	out := map[string]int{}
	return out, w.Walk(root, func(s string, v any) {
		if n, ok := number(v); ok {
			out[s] = n
		}
	})
}

// address reads "[database.]a.b.c.d.e.f" with decimal parts.
func address(suffix string, withDatabase bool) (fdb int, mac string, ok bool) {
	parts := strings.Split(suffix, ".")
	if withDatabase {
		n, err := strconv.Atoi(parts[0])
		if err != nil {
			return 0, "", false
		}
		fdb, parts = n, parts[1:]
	}
	if len(parts) != 6 {
		return 0, "", false
	}
	for _, p := range parts {
		n, err := strconv.ParseUint(p, 10, 8)
		if err != nil {
			return 0, "", false
		}
		mac += fmt.Sprintf("%02x", n)
	}
	return fdb, mac, true
}

func text(v any) string {
	switch v := v.(type) {
	case []byte:
		return string(v)
	case string:
		return v
	}
	return ""
}

func number(v any) (int, bool) {
	switch v := v.(type) {
	case int:
		return v, true
	case uint:
		return int(v), true
	case uint32:
		return int(v), true
	case int64:
		return int(v), true
	case uint64:
		return int(v), true
	}
	return 0, false
}

// Target is one device to ask.
type Target struct{ Host, Community string }

var errNoCommunity = errors.New("no SNMP community is stored")

// split accepts a host name, an address or either with a port.
func split(host string) (string, uint16) {
	if ap, err := netip.ParseAddrPort(host); err == nil {
		return ap.Addr().String(), ap.Port()
	}
	if name, port, ok := strings.Cut(host, ":"); ok && !strings.Contains(port, ":") {
		if n, err := strconv.ParseUint(port, 10, 16); err == nil {
			return name, uint16(n)
		}
	}
	return host, 161
}

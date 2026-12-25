// Package snmp reads switches over SNMP v2c and keeps the port list current.
//
// Reading (session.go, read.go) never touches the database, and storing
// (match.go, poller.go) never touches the network, so a slow or broken device
// cannot hold a write lock or lose stored data.
package snmp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Target is one device to read.
type Target struct {
	Host      string
	Port      uint16 // 161 when zero
	Community string
	Timeout   time.Duration // for one request; 3 s when zero
	Retries   int
	Types     []int // interface types to keep; DefaultTypes when empty
}

// DefaultTypes are ethernetCsmacd, l2vlan and l3ipvlan. Aggregates (161) are
// left out: members are attached to the ports inside them.
var DefaultTypes = []int{6, 135, 136}

// Error says why a device could not be read. Code is stable for translation.
type Error struct {
	Code string // dns, timeout, refused or protocol
	Err  error
}

func (e *Error) Error() string { return e.Code + ": " + e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func classify(err error) error {
	var known *Error
	var netErr net.Error
	switch {
	case err == nil || errors.As(err, &known):
		return err
	case errors.Is(err, syscall.ECONNREFUSED):
		return &Error{"refused", err}
	case errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, gosnmp.ErrMaxRetriesExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return &Error{"timeout", err}
	}
	return &Error{"protocol", err}
}

// Resolve returns the addresses of a host, IPv4 first.
func Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip}, nil
	}
	found, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, &Error{"dns", err}
	}
	for i := range found {
		found[i] = found[i].Unmap()
	}
	slices.SortStableFunc(found, func(a, b netip.Addr) int { return cmp.Compare(a.BitLen(), b.BitLen()) })
	return found, nil
}

const (
	oidDescr    = ".1.3.6.1.2.1.1.1.0"
	oidObjectID = ".1.3.6.1.2.1.1.2.0"
	oidUptime   = ".1.3.6.1.2.1.1.3.0"
	oidBoots    = ".1.3.6.1.6.3.10.2.1.2.0"
	oidEngTime  = ".1.3.6.1.6.3.10.2.1.3.0"

	maxRows = 20_000 // no real interface table is longer; stops a faulty agent
)

type session struct {
	*gosnmp.GoSNMP
	system []gosnmp.SnmpPDU // sysDescr, sysObjectID and sysUpTime, read while connecting
}

// connect finds the first address that answers. UDP gives no sign of life by
// itself, so the first read is part of connecting.
func connect(ctx context.Context, t Target) (*session, error) {
	addrs, err := Resolve(ctx, t.Host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, &Error{"dns", fmt.Errorf("%s has no address", t.Host)}
	}
	try := addrs[:1]
	if last := addrs[len(addrs)-1]; last.BitLen() != addrs[0].BitLen() {
		try = []netip.Addr{addrs[0], last}
	}
	for _, a := range try {
		s := &session{GoSNMP: &gosnmp.GoSNMP{
			Target: a.String(), Port: cmp.Or(t.Port, 161), Transport: "udp", Version: gosnmp.Version2c, Community: t.Community,
			Timeout: cmp.Or(t.Timeout, 3*time.Second), Retries: t.Retries, MaxOids: gosnmp.MaxOids, MaxRepetitions: 25, Context: ctx,
		}}
		if err = s.Connect(); err == nil {
			if s.system, err = s.get(oidDescr, oidObjectID, oidUptime); err == nil {
				return s, nil
			}
			s.Close()
		}
	}
	return nil, classify(err)
}

func (s *session) get(oids ...string) ([]gosnmp.SnmpPDU, error) {
	r, err := s.Get(oids)
	if err != nil {
		return nil, classify(err)
	}
	if r.Error != gosnmp.NoError || len(r.Variables) != len(oids) {
		return nil, &Error{"protocol", fmt.Errorf("device answered %s", r.Error)}
	}
	return r.Variables, nil
}

// walk visits every value below root. The library's own walk ends quietly
// when the device reports an error, which would look like missing ports.
func (s *session) walk(root string, visit func(index []int64, v gosnmp.SnmpPDU)) error {
	next, reps, seen := root, s.MaxRepetitions, 0
	for {
		r, err := s.GetBulk([]string{next}, 0, reps)
		if err != nil {
			return classify(err)
		}
		if r.Error == gosnmp.TooBig && reps > 1 {
			reps /= 2
			continue
		}
		if r.Error == gosnmp.NoSuchName {
			return nil
		}
		if r.Error != gosnmp.NoError {
			return &Error{"protocol", fmt.Errorf("reading %s: device answered %s", root, r.Error)}
		}
		if len(r.Variables) == 0 {
			return nil
		}
		for _, v := range r.Variables {
			rest, inside := strings.CutPrefix(v.Name, root+".")
			if !inside || v.Type == gosnmp.EndOfMibView || v.Type == gosnmp.NoSuchObject || v.Type == gosnmp.NoSuchInstance {
				return nil
			}
			index := parseIndex(rest)
			if index == nil || compareOID(v.Name, next) <= 0 {
				return &Error{"protocol", fmt.Errorf("reading %s: values out of order", root)}
			}
			if seen++; seen > maxRows {
				return &Error{"protocol", fmt.Errorf("reading %s: more than %d values", root, maxRows)}
			}
			visit(index, v)
			next = v.Name
		}
	}
}

func parseIndex(s string) []int64 {
	var out []int64
	for part := range strings.SplitSeq(strings.Trim(s, "."), ".") {
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

func compareOID(a, b string) int { return slices.Compare(parseIndex(a), parseIndex(b)) }

func number(v gosnmp.SnmpPDU) (int64, bool) {
	switch v.Type {
	case gosnmp.Integer, gosnmp.Counter32, gosnmp.Gauge32, gosnmp.TimeTicks, gosnmp.Counter64, gosnmp.Uinteger32:
		return gosnmp.ToBigInt(v.Value).Int64(), true
	}
	return 0, false
}

func optional(v gosnmp.SnmpPDU) *int64 {
	if n, ok := number(v); ok {
		return &n
	}
	return nil
}

// text drops control characters and broken encoding, both of which real
// devices send, but keeps line breaks for the parsers.
func text(v gosnmp.SnmpPDU) string {
	switch b := v.Value.(type) {
	case []byte:
		return strings.TrimSpace(strings.Map(func(r rune) rune {
			if (r < ' ' && r != '\n') || r == 0x7f {
				return -1
			}
			return r
		}, strings.ToValidUTF8(string(b), "")))
	case string:
		return strings.TrimPrefix(b, ".")
	}
	return ""
}

package snmp

import (
	"context"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Counted is something a port counts, in one direction.
type Counted int

const (
	OctetsIn Counted = iota // received by the switch
	OctetsOut
	UnicastIn
	UnicastOut
	MulticastIn
	MulticastOut
	BroadcastIn
	BroadcastOut
	ErrorsIn
	ErrorsOut
	DiscardsIn
	DiscardsOut
	CounterKinds
)

// Counter is a raw value. Bits is its width, 32 or 64, and 0 when the device
// has no such counter.
type Counter struct {
	Value uint64
	Bits  int
}

type InterfaceCounters struct {
	Name          string // ifName, or ifDescr where the device has no ifName
	SpeedMbps     int64
	Discontinuity uint64 // sysUpTime when the counters last lost their meaning
	Values        [CounterKinds]Counter
}

// Counters is what one device counted, by ifIndex.
type Counters struct {
	At         time.Time // when the device answered, not when the job began
	Uptime     *uint32   // hundredths of a second, wraps after 497 days
	Interfaces map[int64]*InterfaceCounters
}

// ReadCounters collects the traffic counters of every interface in a single
// session. Wide counters are preferred; narrow ones fill in where a device has
// nothing else, and the caller decides whether their width is enough.
func ReadCounters(ctx context.Context, t Target) (*Counters, error) {
	s, err := connect(ctx, t)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	c := &Counters{Interfaces: map[int64]*InterfaceCounters{}}
	const table, extended = ".1.3.6.1.2.1.2.2.1.", ".1.3.6.1.2.1.31.1.1.1."
	at := func(i []int64) *InterfaceCounters {
		if c.Interfaces[i[0]] == nil {
			c.Interfaces[i[0]] = &InterfaceCounters{}
		}
		return c.Interfaces[i[0]]
	}
	column := func(root string, k Counted) error {
		return s.walk(root, func(i []int64, v gosnmp.SnmpPDU) {
			if value, ok := counter(v); ok && at(i).Values[k].Bits == 0 {
				at(i).Values[k] = value
			}
		})
	}
	// The names come first, so that interfaces without wide counters are known.
	for _, d := range []struct {
		oid string
		set func(*InterfaceCounters, gosnmp.SnmpPDU)
	}{
		{extended + "1", func(p *InterfaceCounters, v gosnmp.SnmpPDU) { p.Name = clip(text(v)) }},
		{table + "2", func(p *InterfaceCounters, v gosnmp.SnmpPDU) {
			if p.Name == "" {
				p.Name = clip(text(v))
			}
		}},
		{extended + "15", func(p *InterfaceCounters, v gosnmp.SnmpPDU) { p.SpeedMbps, _ = number(v) }},
		{extended + "19", func(p *InterfaceCounters, v gosnmp.SnmpPDU) {
			n, _ := number(v)
			p.Discontinuity = uint64(n)
		}},
	} {
		if err := s.walk(d.oid, func(i []int64, v gosnmp.SnmpPDU) { d.set(at(i), v) }); err != nil {
			return nil, err
		}
	}
	clock, err := s.get(oidUptime)
	if err != nil {
		return nil, err
	}
	c.At = time.Now().UTC()
	if n := optional(clock[0]); n != nil {
		ticks := uint32(*n)
		c.Uptime = &ticks
	}
	extreme := strings.HasPrefix(text(s.system[1]), "1.3.6.1.4.1.1916.")
	// Octets come right after the clock, so their rates are exact.
	for _, k := range []struct {
		kind         Counted
		wide, narrow string
	}{
		{OctetsIn, extended + "6", table + "10"}, {OctetsOut, extended + "10", table + "16"},
		{UnicastIn, extended + "7", table + "11"}, {UnicastOut, extended + "11", table + "17"},
		{MulticastIn, extended + "8", extended + "2"}, {MulticastOut, extended + "12", extended + "4"},
		{BroadcastIn, extended + "9", extended + "3"}, {BroadcastOut, extended + "13", extended + "5"},
		{ErrorsIn, "", table + "14"}, {ErrorsOut, "", table + "20"},
		{DiscardsIn, "", table + "13"}, {DiscardsOut, "", table + "19"},
	} {
		if k.kind == DiscardsOut && extreme {
			// These devices leave ifOutDiscards at zero and count frames lost
			// to congestion in a table of their own.
			if err := column(".1.3.6.1.4.1.1916.1.4.14.1.1", k.kind); err != nil {
				return nil, err
			}
		}
		if k.wide != "" {
			if err := column(k.wide, k.kind); err != nil {
				return nil, err
			}
		}
		if k.wide == "" || c.lacks(k.kind) {
			if err := column(k.narrow, k.kind); err != nil {
				return nil, err
			}
		}
	}
	return c, nil
}

// lacks says whether some interface has no such value yet.
func (c *Counters) lacks(k Counted) bool {
	for _, p := range c.Interfaces {
		if p.Values[k].Bits == 0 {
			return true
		}
	}
	return false
}

func counter(v gosnmp.SnmpPDU) (Counter, bool) {
	switch v.Type {
	case gosnmp.Counter64:
		return Counter{gosnmp.ToBigInt(v.Value).Uint64(), 64}, true
	case gosnmp.Counter32, gosnmp.Gauge32, gosnmp.Uinteger32:
		return Counter{gosnmp.ToBigInt(v.Value).Uint64(), 32}, true
	}
	return Counter{}, false
}

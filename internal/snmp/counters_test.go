package snmp

import (
	"errors"
	"testing"

	"peerloom/internal/snmp/snmptest"
)

func TestReadCounters(t *testing.T) {
	d := snmptest.Device{Descr: "x", ObjectID: "1.3.6.1.4.1.9.1", Uptime: 4242, EngineTime: -1, NoMAU: true, NoLAG: true,
		Ports: []snmptest.Port{{Index: 1, Descr: "Ethernet1", Name: "Et1", Mbps: 400_000}, {Index: 2, Descr: "Old2", NoIfName: true, Mbps: 100}, {Index: 7, Descr: "Quiet"}},
		Counters: map[int]snmptest.Counters{
			1: {Octets: [2]uint64{1<<63 + 5, 1<<64 - 1}, Unicast: [2]uint64{7, 8}, Broadcast: [2]uint64{1, 2}, Errors: [2]uint32{3, 4}, Discards: [2]uint32{5, 6}, Discontinuity: 99},
			2: {Octets: [2]uint64{1<<32 - 1, 12}, Multicast: [2]uint64{21, 22}, Narrow: true},
		}}
	a := agent(t, d)
	c, err := ReadCounters(t.Context(), quick(a))
	if err != nil {
		t.Fatal(err)
	}
	one, two := c.Interfaces[1], c.Interfaces[2]
	if len(c.Interfaces) < 2 || c.Uptime == nil || *c.Uptime != 4242 || c.At.IsZero() || one == nil || two == nil {
		t.Fatalf("%+v", c)
	}
	if one.Name != "Et1" || one.SpeedMbps != 400_000 || one.Discontinuity != 99 || one.Values[OctetsIn] != (Counter{1<<63 + 5, 64}) || one.Values[OctetsOut] != (Counter{1<<64 - 1, 64}) ||
		one.Values[UnicastOut] != (Counter{8, 64}) || one.Values[BroadcastIn] != (Counter{1, 64}) || one.Values[ErrorsOut] != (Counter{4, 32}) || one.Values[DiscardsIn] != (Counter{5, 32}) {
		t.Errorf("wide counters: %+v", one)
	}
	if two.Name != "Old2" || two.Values[OctetsIn] != (Counter{1<<32 - 1, 32}) || two.Values[MulticastOut] != (Counter{22, 32}) {
		t.Errorf("narrow counters: %+v", two)
	}
	if quiet := c.Interfaces[7]; quiet == nil || quiet.Values[OctetsIn].Bits != 0 {
		t.Errorf("a port that counts nothing must not look like zero: %+v", quiet)
	}

	wrong := quick(a)
	wrong.Community = "other"
	var failed *Error
	if _, err := ReadCounters(t.Context(), wrong); !errors.As(err, &failed) || failed.Code != "timeout" {
		t.Errorf("wrong community: %v", err)
	}
}

// Extreme switches count frames lost to congestion in a table of their own.
func TestCongestionDrops(t *testing.T) {
	d := snmptest.Device{Descr: "x", ObjectID: "1.3.6.1.4.1.1916.2.1", EngineTime: -1, NoMAU: true, NoLAG: true, Ports: []snmptest.Port{{Index: 1001, Descr: "1:1", Mbps: 10_000}}, Counters: map[int]snmptest.Counters{1001: {Discards: [2]uint32{1, 0}}}}
	v := d.Values()
	v["1.3.6.1.4.1.1916.1.4.14.1.1.1001"] = snmptest.Counter64(1234)
	a := agent(t, d)
	a.Serve(v)
	c, err := ReadCounters(t.Context(), quick(a))
	if err != nil || c.Interfaces[1001].Values[DiscardsOut] != (Counter{1234, 64}) || c.Interfaces[1001].Values[DiscardsIn].Value != 1 {
		t.Errorf("%+v %v", c, err)
	}
}

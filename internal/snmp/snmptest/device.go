package snmptest

import "fmt"

// Device describes a made-up switch.
type Device struct {
	Descr, ObjectID, Serial, Model string
	Uptime                         uint32 // hundredths of a second
	EngineTime                     int    // seconds; -1 leaves SNMP-FRAMEWORK-MIB out
	Ports                          []Port
	NoMAU, NoLAG                   bool
	Counters                       map[int]Counters // by interface index
}

// Counters are the traffic counters of one port, received and sent.
type Counters struct {
	Octets, Unicast, Multicast, Broadcast [2]uint64
	Errors, Discards                      [2]uint32
	Discontinuity                         uint32
	Narrow                                bool // the device has 32-bit counters only
}

type Port struct {
	Index             int
	Descr, Name       string
	Alias             string
	Type              int // 6 when zero
	Mbps              int
	Oper              int // 1 when zero
	MAU               int // number below dot3MauType; 0 for an empty socket
	LAG               int
	ChangedAt         uint32 // sysUpTime at the last change
	MAC               []byte
	NoIfName, NoSpeed bool
}

// Arista returns a switch with n 10G ports, an aggregate over the first two
// and a management port. Every fourth socket is empty and down.
func Arista(n int) Device {
	d := Device{
		Descr: "Arista Networks EOS version 4.30.1F running on an Arista Networks DCS-7050SX3-48YC8", ObjectID: "1.3.6.1.4.1.30065.1.3011.7050",
		Serial: "JPE00000001", Model: "DCS-7050SX3-48YC8", Uptime: 90 * 24 * 360_000, EngineTime: 90 * 86_400,
	}
	for i := 1; i <= n; i++ {
		p := Port{Index: i, Descr: fmt.Sprintf("Ethernet%d", i), Mbps: 10_000, MAU: 35, ChangedAt: uint32(i) * 6000, MAC: []byte{0x02, 0, 0, 0, byte(i >> 8), byte(i)}}
		if i <= 2 {
			p.LAG, p.Alias = 1_000_001, "uplink"
		}
		if i%4 == 0 {
			p.MAU, p.Oper = 0, 2
		}
		d.Ports = append(d.Ports, p)
	}
	d.Ports = append(d.Ports,
		Port{Index: 999_001, Descr: "Management1", Mbps: 1000, MAU: 30, MAC: []byte{0x02, 0, 0, 1, 0, 1}},
		Port{Index: 1_000_001, Descr: "Port-Channel1", Type: 161, Mbps: 20_000})
	return d
}

// Values lists every object the device answers for.
func (d Device) Values() map[string]any {
	v := map[string]any{
		"1.3.6.1.2.1.1.1.0": d.Descr, "1.3.6.1.2.1.1.2.0": OID("." + d.ObjectID), "1.3.6.1.2.1.1.3.0": Ticks(d.Uptime),
		"1.3.6.1.2.1.47.1.1.1.1.5.1": 3, "1.3.6.1.2.1.47.1.1.1.1.5.7": 9, "1.3.6.1.2.1.47.1.1.1.1.11.1": d.Serial, "1.3.6.1.2.1.47.1.1.1.1.13.1": d.Model,
	}
	if d.EngineTime >= 0 {
		v["1.3.6.1.6.3.10.2.1.2.0"], v["1.3.6.1.6.3.10.2.1.3.0"] = 7, d.EngineTime
	}
	or := func(n, fallback int) int {
		if n == 0 {
			return fallback
		}
		return n
	}
	for i, c := range d.Counters {
		row := func(root string, value any) { v[fmt.Sprintf("%s.%d", root, i)] = value }
		const table, extended = "1.3.6.1.2.1.2.2.1.", "1.3.6.1.2.1.31.1.1.1."
		for at, value := range map[[2]string]uint64{
			{extended + "6", table + "10"}: c.Octets[0], {extended + "10", table + "16"}: c.Octets[1],
			{extended + "7", table + "11"}: c.Unicast[0], {extended + "11", table + "17"}: c.Unicast[1],
			{extended + "8", extended + "2"}: c.Multicast[0], {extended + "12", extended + "4"}: c.Multicast[1],
			{extended + "9", extended + "3"}: c.Broadcast[0], {extended + "13", extended + "5"}: c.Broadcast[1],
		} {
			if !c.Narrow {
				row(at[0], Counter64(value))
			}
			row(at[1], Counter32(uint32(value))) // the low half, as devices do
		}
		row(table+"14", Counter32(c.Errors[0]))
		row(table+"20", Counter32(c.Errors[1]))
		row(table+"13", Counter32(c.Discards[0]))
		row(table+"19", Counter32(c.Discards[1]))
		row(extended+"19", Ticks(c.Discontinuity))
	}
	for _, p := range d.Ports {
		row := func(root string, value any) { v[fmt.Sprintf("%s.%d", root, p.Index)] = value }
		row("1.3.6.1.2.1.2.2.1.1", p.Index)
		row("1.3.6.1.2.1.2.2.1.2", p.Descr)
		row("1.3.6.1.2.1.2.2.1.3", or(p.Type, 6))
		row("1.3.6.1.2.1.2.2.1.4", 9214)
		row("1.3.6.1.2.1.2.2.1.6", p.MAC)
		row("1.3.6.1.2.1.2.2.1.7", 1)
		row("1.3.6.1.2.1.2.2.1.8", or(p.Oper, 1))
		row("1.3.6.1.2.1.2.2.1.9", Ticks(p.ChangedAt))
		if !p.NoIfName {
			name := p.Name
			if name == "" {
				name = p.Descr
			}
			row("1.3.6.1.2.1.31.1.1.1.1", name)
		}
		if !p.NoSpeed {
			row("1.3.6.1.2.1.31.1.1.1.15", Gauge(p.Mbps))
		}
		row("1.3.6.1.2.1.31.1.1.1.18", p.Alias)
		if p.Type != 0 && p.Type != 6 {
			continue
		}
		if !d.NoMAU {
			mau := func(root string, value any) { v[fmt.Sprintf("%s.%d.1", root, p.Index)] = value }
			kind := OID(".0.0")
			if p.MAU != 0 {
				kind = OID(fmt.Sprintf(".1.3.6.1.2.1.26.4.%d", p.MAU))
			}
			mau("1.3.6.1.2.1.26.2.1.1.3", kind)
			mau("1.3.6.1.2.1.26.2.1.1.4", 3)
			mau("1.3.6.1.2.1.26.2.1.1.5", or(p.Oper, 1)+2)
			mau("1.3.6.1.2.1.26.2.1.1.12", 2)
			mau("1.3.6.1.2.1.26.5.1.1.1", 2)
			v[fmt.Sprintf("1.3.6.1.2.1.26.2.2.1.2.%d.1.1", p.Index)] = 14
		}
		if !d.NoLAG {
			row("1.2.840.10006.300.43.1.2.1.1.13", p.LAG)
			alone := 2
			if p.LAG != 0 {
				alone = 1
			}
			row("1.2.840.10006.300.43.1.2.1.1.24", alone)
		}
	}
	return v
}

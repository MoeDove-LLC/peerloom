package snmp

import (
	"context"
	"encoding/hex"
	"slices"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Device is what a switch says about itself.
type Device struct {
	Description string `json:"description"`
	ObjectID    string `json:"objectId"`
	Platform
	UptimeTicks *int64 `json:"uptimeTicks"` // hundredths of a second, wraps after 497 days
	EngineTime  *int64 `json:"engineTime"`  // seconds
	EngineBoots *int64 `json:"engineBoots"`
	SupportsMAU *bool  `json:"supportsMau"` // nil when it could not be checked
}

// Port is one interface as the device reports it.
type Port struct {
	Index      int64     `json:"ifIndex"`
	Name       string    `json:"name"` // ifDescr
	IfName     string    `json:"ifName"`
	Alias      string    `json:"alias"`
	SpeedMbps  int64     `json:"speedMbps"`
	MTU        int64     `json:"mtu"`
	MAC        string    `json:"mac"`
	Admin      int64     `json:"admin"`
	Oper       int64     `json:"oper"`
	LastChange time.Time `json:"lastChange"`
	LAG        int64     `json:"lag"` // ifIndex of the aggregate, 0 when alone
	MAU        *MAU      `json:"mau"`
}

// MAU describes the transceiver or copper interface behind a port. The JSON
// form is what switch_ports.mau stores.
type MAU struct {
	Type             string `json:"type,omitempty"` // empty when no module is present
	State            string `json:"state,omitempty"`
	Availability     string `json:"availability,omitempty"`
	Jack             string `json:"jack,omitempty"`
	AutonegSupported *bool  `json:"autonegSupported,omitempty"`
	AutonegEnabled   *bool  `json:"autonegEnabled,omitempty"`
}

type Reading struct {
	Device   Device    `json:"device"`
	Ports    []Port    `json:"ports"`
	LAGKnown bool      `json:"lagKnown"` // false keeps the stored aggregate
	At       time.Time `json:"at"`
}

// Read collects the device and all its ports. It fails as a whole when a
// needed table cannot be read, so half a port list is never stored.
func Read(ctx context.Context, t Target) (*Reading, error) {
	s, err := connect(ctx, t)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	r := &Reading{At: time.Now().UTC()}
	r.Device = Device{Description: text(s.system[0]), ObjectID: text(s.system[1]), UptimeTicks: optional(s.system[2])}
	if engine, err := s.get(oidBoots, oidEngTime); err == nil {
		r.Device.EngineBoots, r.Device.EngineTime = optional(engine[0]), optional(engine[1])
	}
	r.Device.Platform = Detect(r.Device.Description, r.Device.ObjectID)
	if serial, model, err := s.chassis(); err == nil {
		r.Device.Serial = serial
		if r.Device.Model == "" {
			r.Device.Model = model
		}
	}
	types := t.Types
	if len(types) == 0 {
		types = DefaultTypes
	}
	if err := s.interfaces(r, types); err != nil {
		return nil, err
	}
	s.media(r)
	s.aggregates(r)
	return r, nil
}

// chassis reads the serial number and model from ENTITY-MIB.
func (s *session) chassis() (serial, model string, err error) {
	const class, entity = 3, ".1.3.6.1.2.1.47.1.1.1.1."
	at := int64(0)
	if err = s.walk(entity+"5", func(i []int64, v gosnmp.SnmpPDU) {
		if n, _ := number(v); n == class && at == 0 {
			at = i[0]
		}
	}); err != nil || at == 0 {
		return
	}
	suffix := "." + itoa(at)
	v, err := s.get(entity+"11"+suffix, entity+"13"+suffix)
	if err != nil {
		return
	}
	return text(v[0]), text(v[1]), nil
}

func (s *session) interfaces(r *Reading, types []int) error {
	const ifTable, ifXTable = ".1.3.6.1.2.1.2.2.1.", ".1.3.6.1.2.1.31.1.1.1."
	rows := map[int64]*Port{}
	if err := s.walk(ifTable+"3", func(i []int64, v gosnmp.SnmpPDU) {
		if n, _ := number(v); slices.Contains(types, int(n)) {
			rows[i[0]] = &Port{Index: i[0]}
		}
	}); err != nil {
		return err
	}
	uptime := int64(0)
	if r.Device.UptimeTicks != nil {
		uptime = *r.Device.UptimeTicks
	}
	num := func(dst func(*Port) *int64) func(*Port, gosnmp.SnmpPDU) {
		return func(p *Port, v gosnmp.SnmpPDU) { *dst(p), _ = number(v) }
	}
	for _, c := range []struct {
		oid string
		set func(*Port, gosnmp.SnmpPDU)
	}{
		{ifTable + "2", func(p *Port, v gosnmp.SnmpPDU) { p.Name = clip(text(v)) }},
		{ifTable + "4", num(func(p *Port) *int64 { return &p.MTU })},
		{ifTable + "6", func(p *Port, v gosnmp.SnmpPDU) {
			if b, ok := v.Value.([]byte); ok && len(b) == 6 {
				p.MAC = hex.EncodeToString(b)
			}
		}},
		{ifTable + "7", num(func(p *Port) *int64 { return &p.Admin })},
		{ifTable + "8", num(func(p *Port) *int64 { return &p.Oper })},
		{ifTable + "9", func(p *Port, v gosnmp.SnmpPDU) {
			if n, ok := number(v); ok && r.Device.UptimeTicks != nil {
				ago := uptime - n
				if ago < 0 { // sysUpTime started again from zero since the change
					ago += 1 << 32
				}
				p.LastChange = r.At.Add(-time.Duration(ago) * 10 * time.Millisecond).Truncate(time.Second)
			}
		}},
		{ifXTable + "1", func(p *Port, v gosnmp.SnmpPDU) { p.IfName = clip(text(v)) }},
		{ifXTable + "15", num(func(p *Port) *int64 { return &p.SpeedMbps })},
		{ifXTable + "18", func(p *Port, v gosnmp.SnmpPDU) { p.Alias = clip(text(v)) }},
	} {
		if err := s.walk(c.oid, func(i []int64, v gosnmp.SnmpPDU) {
			if p := rows[i[0]]; p != nil {
				c.set(p, v)
			}
		}); err != nil {
			return err
		}
	}
	r.Ports = make([]Port, 0, len(rows))
	for _, p := range rows {
		if p.Name == "" {
			p.Name = p.IfName
		}
		if p.Name == "" {
			p.Name = "ifIndex " + itoa(p.Index)
		}
		r.Ports = append(r.Ports, *p)
	}
	slices.SortFunc(r.Ports, func(a, b Port) int { return int(a.Index - b.Index) })
	return nil
}

// media reads MAU-MIB. Many devices lack it, so a failure is not an error;
// the stored values stay when the device stopped answering half way.
func (s *session) media(r *Reading) {
	const mau = ".1.3.6.1.2.1.26."
	rows, first := map[int64]*MAU{}, map[int64]int64{}
	bool1 := func(v gosnmp.SnmpPDU) *bool { n, _ := number(v); b := n == 1; return &b }
	for n, c := range []struct {
		oid string
		set func(*MAU, gosnmp.SnmpPDU)
	}{
		{mau + "2.1.1.3", func(m *MAU, v gosnmp.SnmpPDU) { m.Type = mauType(text(v)) }},
		{mau + "2.1.1.4", func(m *MAU, v gosnmp.SnmpPDU) { m.State = named(mauStates, v) }},
		{mau + "2.1.1.5", func(m *MAU, v gosnmp.SnmpPDU) { m.Availability = named(mauMedia, v) }},
		{mau + "2.1.1.12", func(m *MAU, v gosnmp.SnmpPDU) { m.AutonegSupported = bool1(v) }},
		{mau + "5.1.1.1", func(m *MAU, v gosnmp.SnmpPDU) { m.AutonegEnabled = bool1(v) }},
		{mau + "2.2.1.2", func(m *MAU, v gosnmp.SnmpPDU) { m.Jack = named(mauJacks, v) }},
	} {
		err := s.walk(c.oid, func(i []int64, v gosnmp.SnmpPDU) {
			if len(i) < 2 {
				return
			}
			// A port can list several media. The first one is the module.
			if n == 0 && rows[i[0]] == nil {
				rows[i[0]], first[i[0]] = &MAU{}, i[1]
			}
			if m := rows[i[0]]; m != nil && first[i[0]] == i[1] {
				c.set(m, v)
			}
		})
		if err != nil {
			return
		}
	}
	supported := len(rows) > 0
	r.Device.SupportsMAU = &supported
	for i := range r.Ports {
		r.Ports[i].MAU = rows[r.Ports[i].Index]
	}
}

// aggregates reads which LAG each port belongs to from IEEE8023-LAG-MIB.
func (s *session) aggregates(r *Reading) {
	const port = ".1.2.840.10006.300.43.1.2.1.1."
	alone, member := map[int64]bool{}, map[int64]int64{}
	if s.walk(port+"24", func(i []int64, v gosnmp.SnmpPDU) { n, _ := number(v); alone[i[0]] = n != 1 }) != nil || len(alone) == 0 {
		return
	}
	if s.walk(port+"13", func(i []int64, v gosnmp.SnmpPDU) { member[i[0]], _ = number(v) }) != nil {
		return
	}
	r.LAGKnown = true
	for i := range r.Ports {
		if p := &r.Ports[i]; !alone[p.Index] && member[p.Index] != p.Index {
			p.LAG = member[p.Index]
		}
	}
}

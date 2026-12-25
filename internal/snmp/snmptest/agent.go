// Package snmptest is a small SNMP v2c agent for tests and demonstrations.
// It answers GET, GETNEXT and GETBULK on a loopback port.
package snmptest

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Values the agent sends with a type other than INTEGER or OCTET STRING.
type (
	OID       string
	Ticks     uint32
	Gauge     uint32
	Counter32 uint32
	Counter64 uint64
)

type entry struct {
	key  []uint32
	name string
	pdu  gosnmp.SnmpPDU
}

type Agent struct {
	conn net.PacketConn
	wg   sync.WaitGroup

	mu        sync.Mutex
	community string
	entries   []entry
	delay     time.Duration
	maxVars   int
	failBelow string
	silent    bool
}

// Start listens on addr, for example "127.0.0.1:0".
func Start(addr, community string, values map[string]any) (*Agent, error) {
	conn, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, err
	}
	a := &Agent{conn: conn, community: community, maxVars: 40}
	a.Serve(values)
	a.wg.Go(a.loop)
	return a, nil
}

func (a *Agent) Close() { a.conn.Close(); a.wg.Wait() }
func (a *Agent) Port() uint16 {
	return uint16(a.conn.LocalAddr().(*net.UDPAddr).Port)
}

// Serve replaces everything the agent knows.
func (a *Agent) Serve(values map[string]any) {
	list := make([]entry, 0, len(values))
	for name, v := range values {
		name = "." + strings.TrimPrefix(name, ".")
		list = append(list, entry{key: parse(name), name: name, pdu: pdu(name, v)})
	}
	slices.SortFunc(list, func(x, y entry) int { return slices.Compare(x.key, y.key) })
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = list
}

// Slow delays each answer, Silent gives none, SmallReplies refuses bulk
// requests above n rows, and FailBelow answers genErr for one subtree.
func (a *Agent) Slow(d time.Duration)  { a.mu.Lock(); a.delay = d; a.mu.Unlock() }
func (a *Agent) Silent(on bool)        { a.mu.Lock(); a.silent = on; a.mu.Unlock() }
func (a *Agent) SmallReplies(n int)    { a.mu.Lock(); a.maxVars = n; a.mu.Unlock() }
func (a *Agent) FailBelow(root string) { a.mu.Lock(); a.failBelow = root; a.mu.Unlock() }

func parse(oid string) []uint32 {
	var out []uint32
	for part := range strings.SplitSeq(strings.Trim(oid, "."), ".") {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			panic("snmptest: bad OID " + oid)
		}
		out = append(out, uint32(n))
	}
	return out
}

func pdu(name string, v any) gosnmp.SnmpPDU {
	switch v := v.(type) {
	case int:
		return gosnmp.SnmpPDU{Name: name, Type: gosnmp.Integer, Value: v}
	case string:
		return gosnmp.SnmpPDU{Name: name, Type: gosnmp.OctetString, Value: v}
	case []byte:
		return gosnmp.SnmpPDU{Name: name, Type: gosnmp.OctetString, Value: v}
	case OID:
		return gosnmp.SnmpPDU{Name: name, Type: gosnmp.ObjectIdentifier, Value: string(v)}
	case Ticks:
		return gosnmp.SnmpPDU{Name: name, Type: gosnmp.TimeTicks, Value: uint32(v)}
	case Gauge:
		return gosnmp.SnmpPDU{Name: name, Type: gosnmp.Gauge32, Value: uint32(v)}
	case Counter32:
		return gosnmp.SnmpPDU{Name: name, Type: gosnmp.Counter32, Value: uint32(v)}
	case Counter64:
		return gosnmp.SnmpPDU{Name: name, Type: gosnmp.Counter64, Value: uint64(v)}
	}
	panic(fmt.Sprintf("snmptest: no SNMP type for %T", v))
}

func (a *Agent) loop() {
	codec := &gosnmp.GoSNMP{Version: gosnmp.Version2c}
	buf := make([]byte, 65535)
	for {
		n, from, err := a.conn.ReadFrom(buf)
		if err != nil {
			return
		}
		req, err := codec.SnmpDecodePacket(buf[:n])
		if err != nil {
			continue
		}
		a.mu.Lock()
		delay, known := a.delay, req.Community == a.community && !a.silent
		if known {
			a.answer(req)
		}
		a.mu.Unlock()
		if !known {
			continue // real agents stay silent too
		}
		time.Sleep(delay)
		if out, err := req.MarshalMsg(); err == nil {
			_, _ = a.conn.WriteTo(out, from)
		}
	}
}

func (a *Agent) answer(p *gosnmp.SnmpPacket) {
	kind, asked := p.PDUType, p.Variables
	p.PDUType, p.Variables = gosnmp.GetResponse, nil
	next := func(oid string) (entry, bool) {
		i, exact := slices.BinarySearchFunc(a.entries, parse(oid), func(e entry, k []uint32) int { return slices.Compare(e.key, k) })
		if exact {
			i++
		}
		if i >= len(a.entries) {
			return entry{pdu: gosnmp.SnmpPDU{Name: oid, Type: gosnmp.EndOfMibView}}, false
		}
		return a.entries[i], true
	}
	rows := 1
	if kind == gosnmp.GetBulkRequest {
		rows = int(p.MaxRepetitions)
		if rows > a.maxVars {
			p.Error, p.MaxRepetitions, p.NonRepeaters, p.Variables = gosnmp.TooBig, 0, 0, asked
			return
		}
	}
	p.MaxRepetitions, p.NonRepeaters = 0, 0
	for _, v := range asked {
		if a.failBelow != "" && strings.HasPrefix(v.Name+".", a.failBelow+".") {
			p.Error, p.ErrorIndex, p.Variables = gosnmp.GenErr, 1, asked
			return
		}
		if kind == gosnmp.GetRequest {
			i, ok := slices.BinarySearchFunc(a.entries, parse(v.Name), func(e entry, k []uint32) int { return slices.Compare(e.key, k) })
			if ok {
				p.Variables = append(p.Variables, a.entries[i].pdu)
			} else {
				p.Variables = append(p.Variables, gosnmp.SnmpPDU{Name: v.Name, Type: gosnmp.NoSuchInstance})
			}
			continue
		}
		for at := v.Name; rows > 0; rows-- {
			e, more := next(at)
			p.Variables = append(p.Variables, e.pdu)
			if at = e.name; !more {
				break
			}
		}
	}
}

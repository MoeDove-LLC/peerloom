package fdb

import (
	"bytes"
	"context"
	"errors"
	"net"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
)

// fake answers walks from a map of object identifiers.
type fake map[string]any

func (f fake) Close() error { return nil }
func (f fake) Walk(root string, each func(string, any)) error {
	for oid, v := range f {
		if s, ok := strings.CutPrefix(oid, root+"."); ok {
			each(s, v)
		}
	}
	return nil
}

func list(t *testing.T, w Walker, vlans []int, per func(int) (Walker, error)) string {
	t.Helper()
	got, err := Read(w, vlans, per)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range got {
		out = append(out, strconv.Itoa(s.VLAN)+" "+s.IfName+" "+s.MAC)
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

func TestRead(t *testing.T) {
	base := func(descr string, extra fake) fake {
		f := fake{sysDescr + ".0": []byte(descr), ifDescr + ".7": []byte("Ethernet7"), ifDescr + ".900": []byte("Port-Channel1"), ifDescr + ".8": "ge-0/0/8.0", bridgeIfIndex + ".1": 7, bridgeIfIndex + ".2": 900, bridgeIfIndex + ".3": 8}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	plain := base("Some switch", fake{vlanFdbID + ".0.10": uint(1010), vlanFdbPort + ".1010.0.17.34.170.187.204": 1, vlanFdbPort + ".1010.0.17.34.170.187.205": 2,
		vlanFdbPort + ".20.0.17.34.170.187.206": 1, vlanFdbPort + ".1099.0.17.34.170.187.207": 1, vlanFdbPort + ".1010.0.17.34.170.187.208": 0})
	if got := list(t, plain, []int{10, 20}, nil); got != "10 Ethernet7 001122aabbcc; 10 Port-Channel1 001122aabbcd; 20 Ethernet7 001122aabbce" {
		t.Errorf("Q-BRIDGE: %s", got)
	}
	ex := base("Juniper Networks, Inc. ex4200", fake{jnxExVlanTag + ".5": 10, vlanFdbPort + ".5.2.0.0.0.0.1": 3})
	if got := list(t, ex, []int{10}, nil); got != "10 ge-0/0/8 020000000001" {
		t.Errorf("Juniper EX: %s", got)
	}
	els := base("Juniper Networks, Inc. qfx", fake{jnxL2aldTag + ".3": 10, jnxL2aldFdbID + ".3": 66, vlanFdbPort + ".66.2.0.0.0.0.2": 3})
	if got := list(t, els, []int{10}, nil); got != "10 ge-0/0/8 020000000002" {
		t.Errorf("Juniper ELS: %s", got)
	}
	cisco := base("Cisco NX-OS(tm) n5000", nil)
	per := func(tag int) (Walker, error) {
		if tag == 20 {
			return fake{}, nil
		}
		return fake{bridgeIfIndex + ".1": 7, bridgeFdb + ".2.0.0.0.0.3": 1}, nil
	}
	if got := list(t, cisco, []int{10, 20}, per); got != "10 Ethernet7 020000000003" {
		t.Errorf("Cisco: %s", got)
	}
	old := base("Old switch", fake{bridgeFdb + ".2.0.0.0.0.4": 1})
	if got := list(t, old, []int{10}, nil); got != "10 Ethernet7 020000000004" {
		t.Errorf("BRIDGE-MIB with one VLAN: %s", got)
	}
	if got := list(t, old, []int{10, 20}, nil); got != "" {
		t.Errorf("BRIDGE-MIB must not guess between VLANs: %s", got)
	}
}

func newLearner(t *testing.T) *Learner {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{7}, 32))
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind) VALUES (1,'A','a','A','full');
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'I','i'); INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'F','f','f'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R'); INSERT INTO vendors (id,name) VALUES (1,'V');
		INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (3,1,'LAN',10,'lan');
		INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,snmp_port,snmp_community_enc) VALUES (1,1,1,1,'sw1','127.0.0.1',1161,?1),(2,1,1,1,'sw2','127.0.0.2',161,?2),(3,1,1,1,'sw3','127.0.0.3',161,NULL);
		INSERT INTO switch_ports (id,switch_id,name,if_index,lag_if_index) VALUES (11,1,'Ethernet7',7,NULL),(12,1,'Ethernet9',9,NULL),(13,1,'Ethernet1',1,NULL);
		INSERT INTO ports (id,member_id,name,lag_number,lag) VALUES (1,1,NULL,NULL,0),(2,1,'Port-Channel',1,1);
		INSERT INTO port_links (port_id,switch_port_id,state) VALUES (1,11,'connected'),(2,12,'connected');
		INSERT INTO port_vlans (id,port_id,vlan_id) VALUES (1,1,3),(2,2,3)`, box.Seal("switch:1:snmp", "secret-one"), box.Seal("switch:2:snmp", "secret-two")); err != nil {
		t.Fatal(err)
	}
	return &Learner{DB: d, Box: box}
}

func TestLearn(t *testing.T) {
	l := newLearner(t)
	ctx := context.Background()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l.Now = func() time.Time { return at }
	table := fake{sysDescr + ".0": "x", ifDescr + ".7": "Ethernet7", ifDescr + ".900": "Port-Channel1", ifDescr + ".1": "Ethernet1", bridgeIfIndex + ".1": 7, bridgeIfIndex + ".2": 900, bridgeIfIndex + ".3": 1,
		vlanFdbPort + ".10.2.0.0.0.0.1": 1, vlanFdbPort + ".10.2.0.0.0.0.2": 2, vlanFdbPort + ".10.2.0.0.0.0.3": 3}
	l.Dialer = func(_ context.Context, to Target) (Walker, error) {
		if to != (Target{"127.0.0.1:1161", "secret-one"}) {
			return nil, errors.New("timeout")
		}
		return table, nil
	}
	state := func() string {
		var s string
		l.DB.QueryRow(`SELECT coalesce(group_concat(port_id || ':' || mac || ':' || substr(first_seen,1,10) || ':' || substr(last_seen,1,10), ' ' ORDER BY port_id, mac), '') FROM learned_macs`).Scan(&s)
		return s
	}
	rep, err := l.Run(ctx, "")
	if err != nil || rep.Switches != 1 || rep.Addresses != 2 || rep.Failed["sw2"] != "timeout" || rep.Failed["sw3"] != errNoCommunity.Error() {
		t.Fatalf("%+v %v", rep, err)
	}
	if got := state(); got != "1:020000000001:2026-01-01:2026-01-01 2:020000000002:2026-01-01:2026-01-01" {
		t.Errorf("first run, with the LAG learnt on its aggregate and the unassigned port left out: %s", got)
	}
	delete(table, vlanFdbPort+".10.2.0.0.0.0.2")
	at = at.AddDate(0, 0, 10)
	if _, err := l.Run(ctx, "sw1"); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != "1:020000000001:2026-01-01:2026-01-11 2:020000000002:2026-01-01:2026-01-01" {
		t.Errorf("first seen must stay, last seen must move: %s", got)
	}
	at = at.AddDate(0, 0, 25)
	if rep, _ := l.Run(ctx, ""); rep.Expired != 1 || strings.Contains(state(), "2:") {
		t.Errorf("an address unseen for 35 days goes: %+v %s", rep, state())
	}
	at = at.AddDate(1, 0, 0)
	l.Dialer = func(context.Context, Target) (Walker, error) { return nil, errors.New("down") }
	if rep, err := l.Run(ctx, ""); err != nil || rep.Expired != 0 || state() == "" {
		t.Errorf("when no switch answers, stored addresses stay: %+v %s", rep, state())
	}
	if _, err := l.Run(ctx, "nope"); err == nil {
		t.Error("an unknown switch name must be reported")
	}
}

// Two VLANs of one infrastructure may carry the same tag. What is learnt
// belongs to the one the port uses.
func TestLearnSharedTag(t *testing.T) {
	l := newLearner(t)
	if _, err := l.DB.Exec(`INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (4,1,'Second LAN',10,'second'),(2,1,'Third LAN',10,'third'); UPDATE port_vlans SET vlan_id = 4 WHERE port_id = 2;
		INSERT INTO ports (id,member_id) VALUES (3,1); INSERT INTO port_links (port_id,switch_port_id,state) VALUES (3,13,'connected')`); err != nil {
		t.Fatal(err)
	}
	table := fake{sysDescr + ".0": "x", ifDescr + ".7": "Ethernet7", ifDescr + ".900": "Port-Channel1", ifDescr + ".1": "Ethernet1", bridgeIfIndex + ".1": 7, bridgeIfIndex + ".2": 900, bridgeIfIndex + ".3": 1,
		vlanFdbPort + ".10.2.0.0.0.0.1": 1, vlanFdbPort + ".10.2.0.0.0.0.2": 2, vlanFdbPort + ".10.2.0.0.0.0.3": 3}
	l.Dialer = func(context.Context, Target) (Walker, error) { return table, nil }
	if _, err := l.Run(context.Background(), "sw1"); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := l.DB.QueryRow(`SELECT group_concat(port_id || ':' || vlan_id, ' ' ORDER BY port_id) FROM learned_macs`).Scan(&got); err != nil || got != "1:3 2:4" {
		t.Errorf("port and VLAN: %s, %v", got, err)
	}
}

// agent is a small SNMP v2c responder on the loopback interface.
func agent(t *testing.T, community string, values map[string]any) string {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	order := []string{}
	for k := range values {
		order = append(order, k)
	}
	less := func(a, b string) bool {
		x, y := strings.Split(a, "."), strings.Split(b, ".")
		for i := range min(len(x), len(y)) {
			m, _ := strconv.Atoi(x[i])
			n, _ := strconv.Atoi(y[i])
			if m != n {
				return m < n
			}
		}
		return len(x) < len(y)
	}
	sort.Slice(order, func(i, j int) bool { return less(order[i], order[j]) })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			q, err := (&gosnmp.GoSNMP{Version: gosnmp.Version2c}).SnmpDecodePacket(buf[:n])
			if err != nil || q.Community != community {
				continue
			}
			at := strings.TrimPrefix(q.Variables[0].Name, ".")
			reply := gosnmp.SnmpPacket{Version: gosnmp.Version2c, Community: community, PDUType: gosnmp.GetResponse, RequestID: q.RequestID}
			for _, oid := range order {
				if less(at, oid) && len(reply.Variables) < 10 {
					p := gosnmp.SnmpPDU{Name: "." + oid, Type: gosnmp.Integer, Value: values[oid]}
					if _, ok := values[oid].(string); ok {
						p.Type = gosnmp.OctetString
					}
					reply.Variables = append(reply.Variables, p)
				}
			}
			if len(reply.Variables) == 0 {
				reply.Variables = []gosnmp.SnmpPDU{{Name: "." + at, Type: gosnmp.EndOfMibView}}
			}
			if out, err := reply.MarshalMsg(); err == nil {
				c.WriteTo(out, from)
			}
		}
	}()
	return c.LocalAddr().String()
}

func TestOverSNMP(t *testing.T) {
	values := map[string]any{sysDescr + ".0": "Test switch", ifDescr + ".7": "Ethernet7", bridgeIfIndex + ".1": 7}
	for i := range 40 { // more than one reply holds
		values[vlanFdbPort+".10.2.0.0.0.0."+strconv.Itoa(i)] = 1
	}
	host := agent(t, "public", values)
	w, err := Dial(context.Background(), Target{host, "public"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	got, err := Read(w, []int{10}, nil)
	if err != nil || len(got) != 40 || got[0].IfName != "Ethernet7" || got[0].VLAN != 10 {
		t.Errorf("%d addresses, %v", len(got), err)
	}
	if _, err := Dial(context.Background(), Target{host, ""}); err == nil {
		t.Error("an empty community must be refused")
	}
}

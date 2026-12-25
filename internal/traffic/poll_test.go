package traffic

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"peerloom/internal/crypt"
	"peerloom/internal/db"
	"peerloom/internal/snmp"
	"peerloom/internal/snmp/snmptest"
)

// Every measured port has a weight of its own and receives weight kB/s, so a
// sum shows which ports are in it. By switch and interface number:
var weights = map[[2]int]int{
	{1, 1}: 1, {2, 1}: 2, // the two links of port 1, member 2
	{1, 2}: 4,               // port 2, member 3, in quarantine
	{1, 3}: 8,               // uplink of the reseller, member 4
	{1, 4}: 16,              // port 4, resold member 5
	{1, 5}: 32,              // fan-out port of the reseller towards member 5
	{1, 6}: 64, {2, 6}: 128, // both ends of the core link
	{2, 2}: 256,  // nobody's
	{2, 3}: 512,  // a core port that is not part of any bundle yet
	{3, 1}: 1024, // port 8, member 2, still waiting for its cross-connect
	{3, 2}: 2048, // port 9, member 3, in two VLANs
}

type lab struct {
	t       *testing.T
	main    *sql.DB
	store   *Store
	poller  *Poller
	now     time.Time
	agents  map[int]*snmptest.Agent
	devices map[int]*snmptest.Device
	moving  map[int]bool // switches whose counters and clock advance
}

func newLab(t *testing.T) *lab {
	t.Helper()
	ctx := t.Context()
	d, err := db.Open(filepath.Join(t.TempDir(), "main.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	box, _ := crypt.NewBox(bytes.Repeat([]byte{5}, 32))
	store, err := Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	l := &lab{t: t, main: d, store: store, now: time.Date(2026, 5, 1, 12, 0, 1, 0, time.UTC), agents: map[int]*snmptest.Agent{}, devices: map[int]*snmptest.Device{}, moving: map[int]bool{1: true, 2: true, 3: true}}
	l.poller = &Poller{DB: d, Box: box, Store: store, Timeout: 150 * time.Millisecond, Now: func() time.Time { return l.now }}
	l.exec(`INSERT INTO members (id,name,short_name,display_name,kind,asn,is_reseller) VALUES (1,'IX','ix','IX','internal',65500,0),(2,'A','a','A','full',64500,0),(3,'B','b','B','full',64501,0),(4,'R','r','R','full',64502,1);
		INSERT INTO members (id,name,short_name,display_name,kind,asn,reseller_id) VALUES (5,'S','s','S','full',64503,4);
		INSERT INTO infrastructures (id,name,short_name) VALUES (1,'One','one'),(2,'Two','two');
		INSERT INTO facilities (id,name,short_name,tag) VALUES (1,'North','n','n'),(2,'South','s','s'); INSERT INTO racks (id,facility_id,name) VALUES (1,1,'R1'),(2,2,'R2');
		INSERT INTO vendors (id,name) VALUES (1,'Arista'); INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'LAN',10,'lan'),(2,2,'LAN 2',10,'lan'),(3,2,'Extra',20,'extra')`)
	for sw := 1; sw <= 3; sw++ {
		dev := &snmptest.Device{Descr: "test", ObjectID: "1.3.6.1.4.1.30065.1", Uptime: 90_000_000, EngineTime: -1, NoMAU: true, NoLAG: true, Counters: map[int]snmptest.Counters{}}
		for n := 1; n <= 6; n++ {
			dev.Ports = append(dev.Ports, snmptest.Port{Index: n, Descr: fmt.Sprintf("Ethernet%d", n), Name: fmt.Sprintf("Et%d", n), Mbps: 10_000})
			dev.Counters[n] = snmptest.Counters{Octets: [2]uint64{1 << 40, 1 << 41}, Unicast: [2]uint64{1000, 1000}}
		}
		agent, err := snmptest.Start("127.0.0.1:0", "secret-community", dev.Values())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(agent.Close)
		l.agents[sw], l.devices[sw] = agent, dev
		l.exec(`INSERT INTO switches (id,infrastructure_id,rack_id,vendor_id,name,hostname,snmp_port,snmp_community_enc) VALUES (?,?,?,1,?,'127.0.0.1',?,?)`,
			sw, map[int]int{1: 1, 2: 1, 3: 2}[sw], map[int]int{1: 1, 2: 2, 3: 2}[sw], fmt.Sprintf("sw%d", sw), agent.Port(), box.Seal(snmp.CommunityPlace(int64(sw)), "secret-community"))
		for n := 1; n <= 6; n++ {
			l.exec(`INSERT INTO switch_ports (id,switch_id,role,name,if_name,if_index,speed_mbps) VALUES (?,?,'peering',?,?,?,10000)`, sw*100+n, sw, fmt.Sprintf("Ethernet%d", n), fmt.Sprintf("Et%d", n), n)
		}
	}
	l.exec(`UPDATE switch_ports SET role = 'reseller' WHERE id = 103; UPDATE switch_ports SET role = 'fanout' WHERE id = 105; UPDATE switch_ports SET role = 'core' WHERE id IN (106,206,203);
		INSERT INTO ports (id,member_id,lag) VALUES (1,2,1),(2,3,0),(3,4,0),(4,5,0),(5,4,0),(6,1,0),(7,1,0),(8,2,0),(9,3,0);
		INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (1,1,101,'connected'),(2,1,201,'connected'),(3,2,102,'quarantine'),(4,3,103,'connected'),(6,5,105,'connected'),(5,4,104,'connected'),
			(7,6,106,'connected'),(8,7,206,'connected'),(9,8,301,'awaitingxconnect'),(10,9,302,'connected');
		INSERT INTO port_vlans (port_id,vlan_id) VALUES (1,1),(2,1),(4,1),(9,2),(9,3);
		INSERT INTO core_bundles (id,kind,description,graph_title,enabled) VALUES (1,'ecmp','Core','Core',1); INSERT INTO core_links (id,bundle_id,link_a_id,link_b_id,enabled) VALUES (1,1,7,8,1)`)
	return l
}

func (l *lab) exec(q string, args ...any) {
	l.t.Helper()
	if _, err := l.main.Exec(q, args...); err != nil {
		l.t.Fatal(err)
	}
}

// pass lets time go by. Switches in l.moving count at their weights.
func (l *lab) pass(d time.Duration) {
	l.now = l.now.Add(d)
	for sw, dev := range l.devices {
		if !l.moving[sw] {
			continue
		}
		dev.Uptime += uint32(d / (10 * time.Millisecond))
		for n, c := range dev.Counters {
			amount := uint64(weights[[2]int{sw, n}]) * 1000 * uint64(d/time.Second)
			c.Octets[0] += amount
			c.Octets[1] += amount / 2
			c.Unicast[0] += amount / 1000
			dev.Counters[n] = c
		}
	}
	l.serve()
}

func (l *lab) serve() {
	for sw, dev := range l.devices {
		l.agents[sw].Serve(dev.Values())
	}
}

func (l *lab) poll(want Summary) {
	l.t.Helper()
	got, err := l.poller.Run(context.Background())
	if err != nil {
		l.t.Fatal(err)
	}
	if got != want {
		l.t.Fatalf("%s: %+v, want %+v", l.now.Format(time.TimeOnly), got, want)
	}
}

// in is what a series received in the period that ends at the given time, in
// kB/s, or -1 for a gap.
func (l *lab) in(kind Kind, ref int64, at time.Time) (float64, float64) {
	l.t.Helper()
	s, err := Resolve(l.t.Context(), l.main, kind, ref)
	if err != nil {
		l.t.Fatal(err)
	}
	end := closed(at.Unix(), slot)
	points, err := l.store.Read(l.t.Context(), s, Bits, Window{end - slot, end, slot})
	if err != nil {
		l.t.Fatal(err)
	}
	if len(points) == 0 {
		return -1, 0
	}
	if points[0].Out*2 != points[0].In {
		l.t.Errorf("%s %d: in %v, out %v", kind, ref, points[0].In, points[0].Out)
	}
	return points[0].In / 8000, points[0].Whole
}

func (l *lab) want(at time.Time, all map[string]float64) {
	l.t.Helper()
	for name, v := range all {
		var ref int64
		k, id, _ := strings.Cut(name, " ")
		fmt.Sscan(id, &ref)
		if got, _ := l.in(Kind(k), ref, at); got != v {
			l.t.Errorf("%s at %s: %v, want %v", name, at.Format(time.TimeOnly), got, v)
		}
	}
}

func TestWhereTrafficCounts(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3}) // counters only
	l.want(l.now, map[string]float64{"exchange 1": -1, "member 2": -1, "switchport 101": -1})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	members := 1.0 + 2 + 16 + 2048 // without port 2, which is in quarantine
	l.want(l.now, map[string]float64{
		"exchange 1": members, "infrastructure 1": 1 + 2 + 16, "infrastructure 2": 2048, "facility 1": 1 + 16, "facility 2": 2 + 2048,
		// Switches also show core, reseller and fan-out ports, used or not.
		"switch 1": 1 + 4 + 8 + 16 + 32 + 64, "switch 2": 2 + 128 + 512, "switch 3": 2048,
		"member 1": -1, "member 2": 3, "member 3": 4 + 2048, "member 4": 8 + 32, "member 5": 16,
		"port 1": 3, "link 1": 1, "link 2": 2, "port 2": 4, "port 8": -1, "link 9": -1, "port 6": -1, // a core port is no member port
		"switchport 101": 1, "switchport 202": 256, "switchport 301": 1024, "switchport 204": 0,
		"core-a 1": 64, "core-b 1": 128,
		"vlan 1": 1 + 2 + 16, "vlan 2": -1, "vlan 3": -1, // port 9 is in both and cannot be divided
	})
	// Asked again within the same five minutes, nothing is counted twice.
	l.now = l.now.Add(2 * time.Minute)
	l.poll(Summary{Already: 3})
	l.want(l.now, map[string]float64{"exchange 1": members, "link 1": 1})
}

func TestSwitchDown(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	first := l.now

	// Switch 2 misses one reading: the sums say that they are not complete,
	// and members on other switches are not touched.
	l.agents[2].Silent(true)
	l.pass(5 * time.Minute)
	missed := l.now
	l.poll(Summary{Read: 2, Failed: 1, Ports: 12})
	l.want(missed, map[string]float64{"exchange 1": 1 + 16 + 2048, "member 2": 1, "member 3": 4 + 2048, "link 2": -1, "switch 2": -1})
	if _, whole := l.in(Member, 2, missed); whole != 0.5 {
		t.Errorf("member 2 has %v of its ports", whole)
	}
	if _, whole := l.in(Member, 3, missed); whole != 1 {
		t.Errorf("member 3 has %v of its ports", whole)
	}
	h, err := l.store.Health(t.Context())
	if err != nil || h[2].Failures != 1 || h[2].Error != "timeout" || h[1].Error != "" || h[2].Slot != closed(first.Unix(), slot) {
		t.Errorf("health %+v %v", h, err)
	}

	// The next reading covers both periods. Its average fills the missed one.
	l.agents[2].Silent(false)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	for _, at := range []time.Time{missed, l.now} {
		l.want(at, map[string]float64{"exchange 1": 1 + 2 + 16 + 2048, "member 2": 3, "link 2": 2, "switch 2": 2 + 128 + 512})
		if _, whole := l.in(Exchange, 1, at); whole != 1 {
			t.Errorf("exchange has %v of its ports", whole)
		}
	}

	// Two missed readings stay a gap, and are not zero.
	l.agents[2].Silent(true)
	for range 2 {
		l.pass(5 * time.Minute)
		l.poll(Summary{Read: 2, Failed: 1, Ports: 12})
	}
	gap := l.now
	l.agents[2].Silent(false)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 12})
	l.want(gap, map[string]float64{"link 2": -1, "core-b 1": -1, "member 2": 1})
	l.want(l.now, map[string]float64{"link 2": -1})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	l.want(l.now, map[string]float64{"link 2": 2, "member 2": 3})

	// A switch that answers late in the same period still gets into the sums.
	l.agents[2].Silent(true)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 2, Failed: 1, Ports: 12})
	l.agents[2].Silent(false)
	l.pass(time.Minute)
	l.poll(Summary{Read: 1, Already: 2, Ports: 6})
	l.want(l.now, map[string]float64{"member 2": 3, "exchange 1": 1 + 2 + 16 + 2048})
	if _, whole := l.in(Exchange, 1, l.now); whole != 1 {
		t.Errorf("after the late answer the exchange has %v of its ports", whole)
	}
}

func TestRestartAndRenumbering(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})

	// Switch 1 starts again: counters fall back, and interfaces get new
	// numbers before the port list knows about it.
	dev := l.devices[1]
	l.pass(5 * time.Minute)
	dev.Uptime = 6000
	for i := range dev.Ports {
		dev.Ports[i].Index += 100
	}
	fresh := map[int]snmptest.Counters{}
	for n := range dev.Counters {
		fresh[n+100] = snmptest.Counters{Octets: [2]uint64{50, 50}}
	}
	dev.Counters = fresh
	l.serve()
	l.poll(Summary{Read: 3, Ports: 12})
	l.want(l.now, map[string]float64{"link 1": -1, "link 2": 2, "member 2": 2, "member 5": -1})

	// From the next reading on, each port is found by its name.
	l.moving[1] = false
	l.pass(5 * time.Minute)
	dev.Uptime += 30_000
	for n, c := range dev.Counters {
		w := uint64(weights[[2]int{1, n - 100}])
		c.Octets[0] += w * 300_000
		c.Octets[1] += w * 150_000
		dev.Counters[n] = c
	}
	l.serve()
	l.poll(Summary{Read: 3, Ports: 18})
	l.want(l.now, map[string]float64{"link 1": 1, "link 3": 4, "member 2": 3, "member 5": 16})

	// One interface disappears, another claims an impossible amount.
	l.pass(5 * time.Minute)
	dev.Uptime += 30_000
	delete(dev.Counters, 101)
	dev.Ports = dev.Ports[1:]
	c := dev.Counters[102]
	c.Octets[0] += 1 << 45
	dev.Counters[102] = c
	l.serve()
	l.poll(Summary{Read: 3, Ports: 16})
	l.want(l.now, map[string]float64{"link 1": -1, "link 3": -1, "member 2": 2, "member 5": 0})
	h, _ := l.store.Health(t.Context())
	if h[1].Silent[notPlugged] != 1 || h[1].Silent[tooFast] != 1 {
		t.Errorf("health %+v", h[1])
	}
	if _, whole := l.in(Member, 2, l.now); whole != 1 {
		t.Errorf("a port the switch no longer has marks its member as incomplete: %v", whole)
	}
}

func TestMoves(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	before := l.now

	// Port 4 of member 5 moves to a free port of another switch. Its history
	// goes along, and the old switch port keeps what happened on it.
	l.exec(`UPDATE port_links SET switch_port_id = 202 WHERE id = 5`)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	l.want(before, map[string]float64{"port 4": 16, "link 5": 16, "member 5": 16, "switchport 104": 16, "switchport 202": 256, "facility 1": 17})
	l.want(l.now, map[string]float64{"port 4": 256, "link 5": 256, "member 5": 256, "switchport 104": 16, "switchport 202": 256, "facility 1": 1, "facility 2": 2 + 256 + 2048})

	// The port is deleted and its number given to another member, who must not
	// see the old traffic.
	l.exec(`DELETE FROM ports WHERE id = 4; INSERT INTO ports (id,member_id) VALUES (4,3); INSERT INTO port_links (id,port_id,switch_port_id,state) VALUES (5,4,202,'connected')`)
	l.want(l.now, map[string]float64{"port 4": -1, "link 5": -1})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	l.want(l.now, map[string]float64{"port 4": 256, "link 5": 256, "member 5": -1})
	s, _ := Resolve(t.Context(), l.main, MemberPort, 4)
	if points, _ := l.store.Read(t.Context(), s, Bits, Window{0, l.now.Unix(), slot}); len(points) != 1 {
		t.Errorf("the new port 4 has %d values", len(points))
	}

	// A switch replaced by another device under the same record starts anew.
	l.exec(`UPDATE switches SET hostname = 'localhost' WHERE id = 3`)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 12})
	// Polling switched off: no failure, no value.
	l.exec(`UPDATE switches SET poll = 0 WHERE id = 3`)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 2, Ports: 12})
	if _, whole := l.in(Exchange, 1, l.now); whole != 1 {
		t.Errorf("a switch that is not polled makes the exchange incomplete")
	}
}

func TestRollUp(t *testing.T) {
	l := newLab(t)
	l.poll(Summary{Read: 3})
	// Port 101 is busy in one period, port 201 in the next. The highest sum is
	// not the sum of the highest values.
	weights[[2]int{1, 1}], weights[[2]int{2, 1}] = 100, 0
	defer func() { weights[[2]int{1, 1}], weights[[2]int{2, 1}] = 1, 2 }()
	start := l.now
	for i := range 6 {
		if i == 1 {
			weights[[2]int{1, 1}], weights[[2]int{2, 1}] = 0, 100
		} else if i == 2 {
			weights[[2]int{1, 1}], weights[[2]int{2, 1}] = 0, 0
		}
		l.pass(5 * time.Minute)
		l.poll(Summary{Read: 3, Ports: 18})
	}
	s, _ := Resolve(t.Context(), l.main, Member, 2)
	read := func(step int64) []Point {
		t.Helper()
		points, err := l.store.Read(t.Context(), s, Bits, Window{start.Unix() - 86400, l.now.Unix(), step})
		if err != nil {
			t.Fatal(err)
		}
		return points
	}
	half := read(1800)
	if len(half) != 1 || math.Abs(half[0].In-800_000*2/6.0) > 5 || half[0].MaxIn != 800_000 || half[0].Seconds != 1800 || half[0].Time != start.Unix()-1+1800 {
		t.Fatalf("half an hour: %+v", half)
	}
	// Longer periods are not over yet, but can be read all the same.
	for _, step := range []int64{7200, 86400} {
		if p := read(step); len(p) != 1 || math.Abs(p[0].In-half[0].In) > 5 || p[0].MaxIn != 800_000 || p[0].Time != closed(l.now.Unix(), slot) {
			t.Errorf("step %d: %+v", step, p)
		}
	}
	// Midnight closes the day. Nothing was read for most of it.
	l.now = time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	if text, err := l.store.Maintain(t.Context(), l.now); err != nil || !strings.Contains(text, "0 old rows") {
		t.Fatal(text, err)
	}
	day := read(86400)
	if len(day) != 1 || day[0].Time != l.now.Unix() || day[0].Seconds != 1800 || math.Abs(day[0].In-half[0].In) > 10 || day[0].MaxIn != 800_000 {
		t.Errorf("day: %+v", day)
	}
	if days, err := l.store.Days(t.Context(), 10, l.now); err != nil || len(days) != 1 || days[0] != l.now.Unix() {
		t.Errorf("days %v %v", days, err)
	}
	all, err := l.store.Compare(t.Context(), Member, Bits, Window{l.now.Unix() - 86400, l.now.Unix(), 86400})
	if st := all[s]; err != nil || st == nil || math.Abs(st.TotalIn-800_000*600) > 20_000 || st.MaxIn != 800_000 {
		t.Errorf("compare: %+v %v", st, err)
	}

	// Fine rows go in time; the day stays for good.
	nights := func(from, to int) {
		t.Helper()
		for i := from; i <= to; i++ {
			if _, err := l.store.Maintain(t.Context(), l.now.Add(time.Duration(i)*day24)); err != nil {
				t.Fatal(err)
			}
		}
	}
	nights(1, 15)
	if n := len(read(slot)); n != 0 {
		t.Errorf("%d five-minute rows are left after 15 days", n)
	}
	if n := len(read(1800)); n != 1 {
		t.Errorf("%d half hours are left after 15 days", n)
	}
	nights(16, 420)
	if a, b := len(read(7200)), len(read(86400)); a != 0 || b != 1 {
		t.Errorf("after years: %d and %d rows", a, b)
	}
	if last, err := l.store.Last(t.Context(), s, l.now.Add(2000*day24)); err != nil || last != l.now.Unix() {
		t.Errorf("last value at %d %v", last, err)
	}
}

const day24 = 24 * time.Hour

// A late answer changes a period that a longer one was already made of.
func TestLateRollUp(t *testing.T) {
	l := newLab(t)
	l.now = time.Date(2026, 5, 1, 11, 50, 0, 0, time.UTC)
	l.poll(Summary{Read: 3})
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	l.agents[2].Silent(true)
	l.pass(5 * time.Minute) // 12:00, the end of half an hour and of two hours
	l.poll(Summary{Read: 2, Failed: 1, Ports: 12})
	l.agents[2].Silent(false)
	l.pass(5 * time.Minute)
	l.poll(Summary{Read: 3, Ports: 18})
	s, _ := Resolve(t.Context(), l.main, Member, 2)
	for _, step := range []int64{1800, 7200} {
		points, err := l.store.Read(t.Context(), s, Bits, Window{l.now.Unix() - 7200, l.now.Unix(), step})
		if err != nil || len(points) != 2 || points[0].In != 24_000 || points[0].Whole != 1 || points[0].Seconds != 600 {
			t.Errorf("step %d: %+v %v", step, points, err)
		}
	}
}

func TestPollFailures(t *testing.T) {
	l := newLab(t)
	l.exec(`UPDATE switches SET snmp_community_enc = 'v1:broken' WHERE id = 1; UPDATE switches SET snmp_community_enc = '' WHERE id = 2`)
	l.poll(Summary{Read: 1, Failed: 1}) // switch 2 has no community, so nobody expects anything of it
	h, _ := l.store.Health(t.Context())
	if h[1].Error != "credential" || len(h) != 2 {
		t.Errorf("%+v", h)
	}
	l.store.reading.Lock()
	if _, err := l.poller.Run(t.Context()); err != ErrBusy {
		t.Errorf("two readings at once: %v", err)
	}
	l.store.reading.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := l.poller.Run(ctx); err == nil {
		t.Error("a stopped reading succeeded")
	}
}

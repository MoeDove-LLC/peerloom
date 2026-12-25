package history

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"peerloom/internal/rrd/rrdtest"
	"peerloom/internal/traffic"
)

func (p *place) sampled(name string, v rrdtest.Value) {
	p.t.Helper()
	for i, t := range []string{"bytes", "pkts"} {
		scale := []float64{1, 0.001}[i]
		p.put(strings.ReplaceAll(name, "TYPE", t)+".rrd", rrdtest.New(written.Unix(), [2]string{received, sent}, rrdtest.Sflow, func(end, seconds int64) (in, out, maxIn, maxOut float64) {
			in, out, maxIn, maxOut = v(end, seconds)
			return in * scale, out * scale, maxIn * scale, maxOut * scale
		}).Binary(rrdtest.AMD64))
	}
}

func (p *place) runSflow(dry bool) (*Report, string) {
	p.t.Helper()
	rep, err := Run(p.t.Context(), Options{Main: p.main, Store: p.store, Sflow: p.dir, Dry: dry, Now: now})
	if err != nil {
		p.t.Fatal(err)
	}
	var b strings.Builder
	rep.Write(&b)
	return rep, strings.Join(strings.Fields(b.String()), " ")
}

func TestSflowTree(t *testing.T) {
	p := newPlace(t)
	if _, err := p.main.Exec(`INSERT INTO vlans (id,infrastructure_id,name,tag,config_name,private,export_ixf) VALUES (1,1,'LAN',10,'lan',0,1),(2,1,'Private',20,'priv',1,0),(3,1234,'Other',30,'other',0,1),(4,1,'Again',30,'again',0,1);
		INSERT INTO port_vlans (id,port_id,vlan_id) VALUES (1,1,1),(2,2,1),(3,1,2),(4,2,2),(5,5,1),(6,5,3);
		UPDATE settings SET value = json_set(value, '$.vlans', 4, '$.port_vlans', 90) WHERE key = 'legacy.numbers';
		INSERT INTO settings (key, value) VALUES ('legacy.port_vlans', '{"1":[2,1],"2":[3,1],"3":[2,2],"4":[3,2],"5":[2,1],"6":[3,3],"7":[3,1]}')`); err != nil {
		t.Fatal(err)
	}
	started := written.Unix()/86400*86400 - 20*86400
	flat := func(in, out float64) rrdtest.Value {
		return func(end, seconds int64) (float64, float64, float64, float64) {
			if end-seconds < started {
				n := math.NaN()
				return n, n, n, n
			}
			return in, out, 3 * in, 3 * out
		}
	}
	p.sampled("ipv4/TYPE/individual/individual.ipv4.TYPE.src-00001", flat(1000, 2000))
	p.sampled("ipv4/TYPE/individual/individual.ipv4.TYPE.src-00003", flat(100, 200))
	p.sampled("ipv6/TYPE/individual/individual.ipv6.TYPE.src-00002", flat(7000, 8000))
	p.sampled("ipv4/TYPE/individual/individual.ipv4.TYPE.src-00005", flat(1, 1)) // it was member 2's, and is member 3's now
	p.sampled("ipv4/TYPE/individual/individual.ipv4.TYPE.src-00091", flat(1, 1)) // gone
	p.sampled("ipv4/TYPE/aggregate/aggregate.ipv4.TYPE.vlan00010", flat(5000, 5000))
	p.sampled("ipv4/TYPE/aggregate/aggregate.ipv4.TYPE.vlan00030", flat(1, 1)) // two VLANs
	// Member 2 receives 10 and sends 20 over the LAN, 1 and 2 over the private VLAN.
	p.sampled("ipv4/TYPE/p2p/src-00001/p2p.ipv4.TYPE.src-00001.dst-00002", flat(10, 20))
	p.sampled("ipv4/TYPE/p2p/src-00002/p2p.ipv4.TYPE.src-00002.dst-00001", flat(20, 10))
	p.sampled("ipv4/TYPE/p2p/src-00004/p2p.ipv4.TYPE.src-00004.dst-00003", flat(2, 1)) // only the side of member 3
	p.sampled("ipv4/TYPE/p2p/src-00001/p2p.ipv4.TYPE.src-00001.dst-00007", flat(4, 8)) // another port of member 3, gone since the move
	p.sampled("ipv4/TYPE/p2p/src-00001/p2p.ipv4.TYPE.src-00001.dst-00003", flat(1, 1)) // its own port
	p.sampled("ipv6/TYPE/p2p/src-00001/p2p.ipv6.TYPE.src-00001.dst-00002", flat(0, 0))
	p.put("ipv4/bytes/readme.xml", []byte("<x/>"))

	before := p.rows()
	if rep, _ := p.runSflow(true); rep.added() == 0 || p.rows() != before {
		t.Error("a dry run found nothing or stored something")
	}
	_, text := p.runSflow(false)
	for _, want := range []string{"VLANs of ports, by IP version 6 3 ", "members, by IP version 6 2 ", "VLANs, by IP version 2 1 ", "days between two members 6 1 40 2026-02-18", "holds several VLANs with the same tag together", "2 × is about a port that belonged to another member then", "2 × names a record that is gone (ipv4/bytes/individual/individual.ipv4.bytes.src-00091.rrd)",
		"2 × says the same as the file of the other side", "2 × is about two ports of the same member", "1 × is none of the files that the older system made from samples"} {
		if !strings.Contains(text, want) {
			t.Errorf("the report does not say %q\n%s", want, text)
		}
	}
	check := func(what string, s traffic.Subject, in, out, top float64) {
		t.Helper()
		for _, step := range traffic.Steps {
			points := p.read(s, traffic.Bits, step.Seconds)
			if len(points) == 0 || step.Seconds == 86400 && points[0].Time != started+86400 {
				t.Fatalf("%s: %d values in steps of %d", what, len(points), step.Seconds)
			}
			for _, v := range points {
				high := 8 * top
				if step.Seconds == 300 || v.Seconds < step.Seconds {
					high = v.MaxIn
				}
				if v.In != 8*in || v.Out != 8*out || v.MaxIn != high || !v.Older {
					t.Fatalf("%s, steps of %d: %+v, want %v %v", what, step.Seconds, v, 8*in, 8*out)
				}
			}
		}
	}
	check("port VLAN", p.series(traffic.PortVLAN4, 1), 1000, 2000, 3000)
	check("port VLAN with IPv6", p.series(traffic.PortVLAN6, 2), 7000, 8000, 21000)
	check("VLAN", p.series(traffic.VLAN4, 1), 5000, 5000, 15000)
	check("member with one VLAN", p.series(traffic.Member6, 3), 7000, 8000, 21000)
	check("member with two", p.series(traffic.Member4, 2), 1100, 2200, 3000) // nobody knows whether both were busiest at once
	if points := p.read(p.series(traffic.PortVLAN4, 5), traffic.Bits, 86400); len(points) != 0 {
		t.Error("a port VLAN shows what its former holder did")
	}

	w := traffic.Window{From: started, To: started + 86400, Step: 86400}
	partners := func(member int64, open bool) string {
		t.Helper()
		found, err := p.store.Partners(t.Context(), traffic.FlowView{Member: member, Open: open}, w, true)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, x := range found {
			out += fmt.Sprintf("%d IPv%d received %d sent %d packets %d %d; ", x.Member, x.Family, x.Bytes.In/86400, x.Bytes.Out/86400, x.Packets.In, x.Packets.Out)
		}
		return out
	}
	if got := partners(2, false); got != "3 IPv4 received 15 sent 30 packets 1296 2592; " {
		t.Errorf("member 2: %s", got)
	}
	if got := partners(3, true); got != "2 IPv4 received 28 sent 14 packets 2419 1210; " {
		t.Errorf("member 3, for others: %s", got)
	}
	points, samples, _, err := p.store.Pair(t.Context(), traffic.FlowView{Member: 2, Partner: 3, Open: true}, nil, traffic.Bits, traffic.Window{From: started, To: now.Unix(), Step: 86400}, true)
	if err != nil || len(points) != 20 || points[0].In != 8*14 || points[0].Out != 8*28 || points[0].MaxOut != 8*60 || samples.In != 0 {
		t.Errorf("the pair: %d days, %+v, %v", len(points), points, err)
	}

	// The list of members adds the days of pairs to the series of members. What
	// came over in both must not count twice.
	for _, step := range []int64{7200, 86400} {
		w := traffic.Window{From: started, To: started + 86400, Step: step}
		if both, err := p.store.ImportedTotals(t.Context(), w); err != nil || both[p.series(traffic.Member4, 2)] != 0 {
			t.Errorf("a day that the series has in steps of %d counts again: %v %v", step, both, err)
		}
	}
	// Its half hours have been deleted since, but its days have not: they count
	// in a list in half hours as well, and only once.
	early := traffic.Window{From: started, To: started + 86400, Step: 1800}
	days, err := p.store.ImportedTotals(t.Context(), early)
	if err != nil || days[p.series(traffic.Member4, 2)] != 0 {
		t.Errorf("a day whose half hours are gone counts again: %v %v", days, err)
	}
	sums, err := p.store.Compare(t.Context(), traffic.Member4, traffic.Bits, early)
	if st := sums[p.series(traffic.Member4, 2)]; err != nil || st == nil || st.AverageIn != 8*1100 || st.AverageOut != 8*2200 || st.Seconds != 86400 {
		t.Errorf("a day whose half hours are gone: %+v %v", st, err)
	}

	before = p.rows()
	if rep, text := p.runSflow(false); rep.added() != 0 || p.rows() != before {
		t.Errorf("a second run added %d values\n%s", rep.added(), text)
	}
}

// Once samples arrive here, the older system adds nothing to their first day.
func TestSflowTreeBesideOwnSamples(t *testing.T) {
	p := newPlace(t)
	if _, err := p.main.Exec(`INSERT INTO vlans (id,infrastructure_id,name,tag,config_name) VALUES (1,1,'LAN',10,'lan'); INSERT INTO port_vlans (id,port_id,vlan_id) VALUES (1,1,1),(2,2,1);
		UPDATE settings SET value = json_set(value, '$.vlans', 4, '$.port_vlans', 90) WHERE key = 'legacy.numbers'; INSERT INTO settings (key, value) VALUES ('legacy.port_vlans', '{"1":[2,1],"2":[3,1]}')`); err != nil {
		t.Fatal(err)
	}
	p.sampled("ipv4/TYPE/p2p/src-00001/p2p.ipv4.TYPE.src-00001.dst-00002", func(_, _ int64) (float64, float64, float64, float64) { return 1, 1, 1, 1 })
	first := written.Unix()/86400*86400 - 2*86400 + 3600 // two days ago at one in the morning
	if _, _, err := p.store.AddFlows(t.Context(), traffic.FlowPortion{Run: "a", Time: first, Number: 1, Agents: []traffic.FlowAgent{{Address: "192.0.2.1", Infrastructure: 1}},
		Pairs: []traffic.FlowPair{{From: p.series(traffic.PortVLAN4, 1), To: p.series(traffic.PortVLAN4, 2), FromMember: p.series(traffic.Member4, 2), ToMember: p.series(traffic.Member4, 3), Bytes: 5, Packets: 1, Samples: 1}}}, now); err != nil {
		t.Fatal(err)
	}
	rep, text := p.runSflow(false)
	if rep.added() != 3650-2 {
		t.Errorf("%d days came over\n%s", rep.added(), text)
	}
	found, err := p.store.Partners(t.Context(), traffic.FlowView{Member: 2}, traffic.Window{From: first - 3600, To: first - 3600 + 86400, Step: 86400}, true)
	if err != nil || len(found) != 1 || found[0].Bytes != (traffic.FlowAmount{Out: 5}) {
		t.Errorf("the first day of our own: %+v %v", found, err)
	}
}

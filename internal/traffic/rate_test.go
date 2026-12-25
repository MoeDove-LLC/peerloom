package traffic

import (
	"math"
	"testing"
	"time"

	"peerloom/internal/snmp"
)

func counted(bits int, octetsIn, octetsOut uint64) (s snapshot) {
	s.Index = 7
	for i := range s.Values {
		s.Values[i] = snmp.Counter{Bits: 64}
	}
	for _, k := range []snmp.Counted{snmp.ErrorsIn, snmp.ErrorsOut, snmp.DiscardsIn, snmp.DiscardsOut} {
		s.Values[k].Bits = 32
	}
	s.Values[snmp.OctetsIn], s.Values[snmp.OctetsOut] = snmp.Counter{Value: octetsIn, Bits: bits}, snmp.Counter{Value: octetsOut, Bits: bits}
	return s
}

func (s snapshot) with(k snmp.Counted, v uint64) snapshot { s.Values[k].Value = v; return s }

func TestRates(t *testing.T) {
	const max32 = 1 << 32
	other, moved, narrow := counted(64, 4e6, 4e6), counted(64, 4e6, 4e6), counted(64, 4e6, 4e6)
	other.Discontinuity, moved.Index = 99, 8
	narrow.Values[snmp.OctetsIn].Bits = 0
	for name, c := range map[string]struct {
		before, now snapshot
		elapsed     float64
		mbps        int64
		in          float64 // bytes per second, NaN for none
		why         string
	}{
		"steady":                               {counted(64, 1e6, 0), counted(64, 4e6, 0), 300, 1000, 1e4, ""},
		"real time, not five minutes":          {counted(64, 0, 0), counted(64, 3e6, 0), 312.5, 1000, 9600, ""},
		"idle is zero":                         {counted(64, 5, 5), counted(64, 5, 5), 300, 1000, 0, ""},
		"above 2^63":                           {counted(64, 1<<63-1000, 0), counted(64, 1<<63+2000, 0), 300, 1000, 10, ""},
		"64 bits went down: reset, not a wrap": {counted(64, 4e6, 0), counted(64, 1e6, 0), 300, 1000, math.NaN(), countersReset},
		"32 bits went round at 100 Mbit/s":     {counted(32, max32-1e6, 0), counted(32, 2e6, 0), 300, 100, 1e4, ""},
		"32 bits are too few at 1 Gbit/s":      {counted(32, 1e6, 0), counted(32, 4e6, 0), 300, 1000, math.NaN(), noValues},
		"32 bits and a missed reading":         {counted(32, 1e6, 0), counted(32, 4e6, 0), 600, 100, math.NaN(), longGap},
		"more than the port carries":           {counted(64, 0, 0), counted(64, 5e10, 0), 300, 1000, math.NaN(), tooFast},
		"just below line rate":                 {counted(64, 0, 0), counted(64, 300*124e6, 0), 300, 1000, 124e6, ""},
		"speed not known":                      {counted(64, 0, 0), counted(64, 300*12e9, 0), 300, 0, 12e9, ""},
		"counters were cleared":                {counted(64, 1e6, 1e6), other, 300, 1000, math.NaN(), countersReset},
		"another interface number":             {counted(64, 1e6, 1e6), moved, 300, 1000, math.NaN(), renumbered},
		"no octet counter":                     {counted(64, 1e6, 1e6), narrow, 300, 1000, math.NaN(), noValues},
		"width changed":                        {counted(32, 1e6, 0), counted(64, 4e6, 0), 300, 100, math.NaN(), countersReset},
		"no time passed":                       {counted(64, 1e6, 0), counted(64, 4e6, 0), 0, 1000, math.NaN(), longGap},
	} {
		got, why := rates(c.before, c.now, c.elapsed, c.mbps)
		if why != c.why || !same(got[0], c.in) {
			t.Errorf("%s: %v %q, want %v %q", name, got[0], why, c.in, c.why)
		}
		if why != "" && got.known() {
			t.Errorf("%s: a rejected reading has a rate", name)
		}
	}
}

func same(a, b float64) bool { return a == b || math.IsNaN(a) && math.IsNaN(b) }

func TestOtherCounters(t *testing.T) {
	before, now := counted(64, 0, 0), counted(64, 3e8, 0)
	for k, v := range map[snmp.Counted][2]uint64{
		snmp.UnicastIn: {100, 300_100}, snmp.MulticastIn: {0, 3000}, snmp.BroadcastIn: {0, 1500},
		snmp.ErrorsIn: {1<<32 - 30, 30}, snmp.DiscardsOut: {10, 40},
	} {
		before, now = before.with(k, v[0]), now.with(k, v[1])
	}
	got, why := rates(before, now, 300, 10_000)
	want := map[Category]float64{Bits: 1e6, Packets: 1015, Broadcasts: 5, Errors: 0.2}
	for c, v := range want {
		if got[2*int(c)] != v {
			t.Errorf("%s in: %v, want %v", c, got[2*int(c)], v)
		}
	}
	if why != "" || got[2*int(Discards)+1] != 0.1 || got[2*int(Discards)] != 0 {
		t.Errorf("discards %v, %q", got, why)
	}
	// Clearing an error counter looks like going round. It must not become a
	// peak of millions, and must not cost the traffic of the same reading.
	got, why = rates(before.with(snmp.ErrorsIn, 5_000_000), now.with(snmp.ErrorsIn, 0), 300, 10_000)
	if why != "" || !math.IsNaN(got[2*int(Errors)]) || got[0] != 1e6 {
		t.Errorf("cleared errors: %v %q", got, why)
	}
	// A device without 64-bit packet counters: nothing rather than nonsense.
	before.Values[snmp.UnicastIn].Bits, now.Values[snmp.UnicastIn].Bits = 32, 32
	if got, _ = rates(before, now, 300, 100_000); !math.IsNaN(got[2*int(Packets)]) || got[0] != 1e6 {
		t.Errorf("narrow packet counter at 100 Gbit/s: %v", got)
	}
}

func TestClock(t *testing.T) {
	start := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	at := func(seconds float64, uptime int64) clock {
		c := clock{At: start.Add(time.Duration(seconds * float64(time.Second)))}
		if uptime >= 0 {
			ticks := uint32(uptime)
			c.Uptime = &ticks
		}
		return c
	}
	for name, c := range map[string]struct {
		before, now clock
		seconds     float64
		restarted   bool
	}{
		"its own clock counts":                 {at(0, 100_000), at(304, 130_100), 301, false},
		"no clock of its own":                  {at(0, -1), at(304, -1), 304, false},
		"started again":                        {at(0, 900_000), at(300, 5_000), 300, true},
		"started again soon after a start":     {at(0, 1_000), at(300, 9_000), 300, true},
		"back to zero after 497 days":          {at(0, 1<<32-10_000), at(300, 20_000), 300, false},
		"the server's clock was set back 1 h":  {at(0, 100_000), at(-3300, 130_000), 300, false},
		"the server's clock went ahead by 1 h": {at(0, 100_000), at(3900, 130_000), 3900, true}, // costs one reading, never a wrong one
	} {
		seconds, restarted := c.now.since(c.before)
		if seconds != c.seconds || restarted != c.restarted {
			t.Errorf("%s: %v %v, want %v %v", name, seconds, restarted, c.seconds, c.restarted)
		}
	}
}

func TestPack(t *testing.T) {
	s := counted(64, math.MaxUint64, 0).with(snmp.ErrorsOut, 1<<32-1)
	s.Values[snmp.MulticastIn] = snmp.Counter{}
	back, err := unpack(s.pack())
	if err != nil || back != s.Values {
		t.Errorf("%s: %v %v", s.pack(), back, err)
	}
	for _, bad := range []string{"", "1 2 3", "x" + s.pack()} {
		if _, err := unpack(bad); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestSummarise(t *testing.T) {
	nan := math.NaN()
	st := Summarise([]Point{
		{Time: 300, In: 10, Out: 1, MaxIn: 10, MaxOut: 1, Seconds: 300}, {Time: 600, In: 30, Out: 1, MaxIn: 50, MaxOut: 1, Seconds: 300},
		// 900 is missing: neither zero in the average nor traffic in the total.
		{Time: 1200, In: 20, Out: nan, MaxIn: 50, MaxOut: nan, Seconds: 300},
	})
	if st.AverageIn != 20 || st.TotalIn != 18_000 || st.MaxIn != 50 || st.MaxInAt != 600 || st.CurrentIn != 20 || st.TotalOut != 600 || st.Seconds != 900 || st.Last != 1200 {
		t.Errorf("%+v", st)
	}
	if Summarise(nil) != nil {
		t.Error("nothing measured has a summary")
	}
	var points []Point
	for i := range 100 {
		points = append(points, Point{In: float64(100 - i), Out: nan})
	}
	in, out := percentile(points, 95, func(p Point) float64 { return p.In }), percentile(points, 95, func(p Point) float64 { return p.Out })
	if in != 95 || !math.IsNaN(out) {
		t.Errorf("95th percentile: %v %v", in, out)
	}
}

func TestStepFor(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	const h = 3600
	for _, c := range [][3]int64{ // hours ago, length in hours, seconds
		{24, 24, 300}, {7 * 24, 7 * 24, 1800}, {30 * 24, 30 * 24, 7200}, {365 * 24, 365 * 24, 86400},
		{20 * 24, 24, 1800}, {100 * 24, 24, 7200}, {900 * 24, 24, 86400}, // too old for the finer ones
	} {
		from := now.Unix() - c[0]*h
		if got := StepFor(from, from+c[1]*h, 400, now); got != c[2] {
			t.Errorf("%d hours, %d hours ago: step %d, want %d", c[1], c[0], got, c[2])
		}
	}
}

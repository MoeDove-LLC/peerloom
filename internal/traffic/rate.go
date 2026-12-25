package traffic

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"peerloom/internal/snmp"
)

// Category is a kind of measurement. Its value is also its place in Rates.
type Category int

const (
	Bits       Category = iota // bytes per second in Rates and in the file
	Packets                    // unicast, multicast and broadcast together
	Broadcasts                 // broadcast alone, also part of Packets
	Errors
	Discards
	categories
)

var categoryNames = [categories]string{"bits", "packets", "broadcasts", "errors", "discards"}

func (c Category) String() string { return categoryNames[c] }

func ParseCategory(s string) (Category, bool) {
	for i, n := range categoryNames {
		if n == s {
			return Category(i), true
		}
	}
	return Bits, false
}

// Rates holds what a port did per second: for each category received and then
// sent, seen from the switch. NaN means that it is not known, never zero.
type Rates [2 * int(categories)]float64

func unknown() (r Rates) {
	for i := range r {
		r[i] = math.NaN()
	}
	return r
}

// scale is what a rate is multiplied with to become a whole number in the
// file. Whole numbers take up to six bytes there, and none for zero, where a
// fraction always takes eight. Errors are few, and each one counts: one in two
// hours has to survive as an average of two hours.
func (c Category) scale() float64 {
	switch c {
	case Bits:
		return 1
	case Errors, Discards:
		return 1_000_000
	}
	return 1000
}

func (r Rates) known() bool { return !math.IsNaN(r[0]) && !math.IsNaN(r[1]) }

// plus adds two readings; what is unknown on one side only takes nothing away
// from the other.
func (r Rates) plus(o Rates) Rates {
	for i, v := range o {
		switch {
		case math.IsNaN(r[i]):
			r[i] = v
		case !math.IsNaN(v):
			r[i] += v
		}
	}
	return r
}

// snapshot is what was counted on one port at one moment.
type snapshot struct {
	Index         int64
	Discontinuity uint64
	Values        [snmp.CounterKinds]snmp.Counter
}

// pack writes raw counters as text: 64-bit values do not fit SQLite's signed
// integers. A narrow value ends in "n", a missing one is empty.
func (s snapshot) pack() string {
	var b strings.Builder
	for i, v := range s.Values {
		if i > 0 {
			b.WriteByte(' ')
		}
		switch v.Bits {
		case 64:
			b.WriteString(strconv.FormatUint(v.Value, 10))
		case 32:
			b.WriteString(strconv.FormatUint(v.Value, 10) + "n")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

func unpack(text string) (out [snmp.CounterKinds]snmp.Counter, err error) {
	parts := strings.Fields(text)
	if len(parts) != len(out) {
		return out, fmt.Errorf("%d counters where %d belong", len(parts), len(out))
	}
	for i, p := range parts {
		if p == "-" {
			continue
		}
		digits, narrow := strings.CutSuffix(p, "n")
		out[i].Bits = 64
		if narrow {
			out[i].Bits = 32
		}
		if out[i].Value, err = strconv.ParseUint(digits, 10, 64); err != nil {
			return out, err
		}
	}
	return out, nil
}

// clock is when a switch answered, by the server's clock and by its own.
type clock struct {
	At     time.Time
	Uptime *uint32 // hundredths of a second
}

// Both clocks may disagree by this much between two readings. It allows for
// slow answers and small corrections of the server's clock.
const drift = 30.0

// since returns the seconds between two readings and whether the switch
// started again in between. Its own clock is the better one, because it is
// read together with the counters.
func (c clock) since(before clock) (seconds float64, restarted bool) {
	wall := c.At.Sub(before.At).Seconds()
	if c.Uptime == nil || before.Uptime == nil {
		return wall, false
	}
	// Unsigned, so that the return to zero after 497 days comes out right.
	own := float64(*c.Uptime-*before.Uptime) / 100
	switch {
	case math.Abs(own-wall) <= drift:
		return own, false
	case *c.Uptime < *before.Uptime, own < wall:
		return wall, true
	case own > 4*slot:
		// Too long to be explained by the server's clock, because readings that
		// far apart are not compared: another device answers now.
		return wall, true
	}
	return own, false // the server's clock was set back
}

// Why a reading gives no rate. The counters are kept all the same, so the next
// reading has something to compare with.
const (
	noValues      = "counters"   // the port has no usable traffic counters
	leftOut       = "partial"    // it had some before, but not in this answer
	firstReading  = "first"      // nothing to compare with yet
	longGap       = "gap"        // more than one reading is missing
	switchRestart = "restart"    // the switch started again
	countersReset = "reset"      // counters were cleared or began again
	renumbered    = "renumbered" // the port has another interface number now
	tooFast       = "spike"      // more than the port can carry
	notPlugged    = "notpresent" // the switch does not list the port
)

// Ethernet frames take at least 64 bytes and 20 more for the space in between.
const smallestFrame = 84

// Room for clocks that are not exact.
const tolerance = 1.1

// fastest is assumed for a port whose speed nobody knows, in Mbit/s.
const fastest = 1_600_000

// rates compares two readings of a port that are elapsed seconds apart.
func rates(before, now snapshot, elapsed float64, speedMbps int64) (Rates, string) {
	if now.Values[snmp.OctetsIn].Bits == 0 || now.Values[snmp.OctetsOut].Bits == 0 {
		return unknown(), noValues
	}
	switch {
	case before.Index != now.Index:
		return unknown(), renumbered
	case before.Discontinuity != now.Discontinuity:
		return unknown(), countersReset
	case elapsed <= 0:
		return unknown(), longGap
	}
	if speedMbps <= 0 {
		speedMbps = fastest
	}
	bytes := float64(speedMbps) * 1e6 / 8 * tolerance
	frames := bytes / smallestFrame
	out := unknown()
	get := func(k snmp.Counted, limit float64) (float64, string) {
		return rate(before.Values[k], now.Values[k], elapsed, limit)
	}
	// Only a counter that cannot go round twice between two readings will do
	// for bytes and packets. A narrow one is full after six minutes at 100 Mbit/s.
	fits := func(k snmp.Counted, limit float64) bool {
		return now.Values[k].Bits == 64 || limit*elapsed <= 1<<32
	}
	var why string
	for d := range 2 { // received, sent
		at := snmp.OctetsIn + snmp.Counted(d)
		if !fits(at, bytes) {
			if bytes*slot <= 1<<32 {
				return unknown(), longGap // wide enough when no reading is missing
			}
			return unknown(), noValues
		}
		var reason string
		if out[d], reason = get(at, bytes); reason != "" {
			why = reason
		}
	}
	if why != "" {
		// When the main counter jumped, the others are not to be trusted.
		return unknown(), why
	}
	for d := range 2 {
		at := snmp.Counted(d)
		if fits(snmp.UnicastIn+at, frames) {
			out[2*int(Packets)+d], _ = get(snmp.UnicastIn+at, frames)
		}
		for _, k := range []snmp.Counted{snmp.MulticastIn + at, snmp.BroadcastIn + at} {
			if now.Values[k].Bits == 0 {
				continue
			}
			v, _ := get(k, frames)
			out[2*int(Packets)+d] += v
			if k == snmp.BroadcastIn+at {
				out[2*int(Broadcasts)+d] = v
			}
		}
		out[2*int(Errors)+d], _ = get(snmp.ErrorsIn+at, frames)
		// More can be dropped than fits the port: several ports send to one.
		out[2*int(Discards)+d], _ = get(snmp.DiscardsIn+at, frames*20)
	}
	return out, ""
}

// rate compares one counter. limit is the highest believable rate.
func rate(before, now snmp.Counter, elapsed, limit float64) (float64, string) {
	if before.Bits == 0 || before.Bits != now.Bits {
		return math.NaN(), countersReset
	}
	delta := now.Value - before.Value
	if now.Bits == 32 {
		delta = uint64(uint32(delta))
		// Clearing a small count looks like going round once. Where the limit
		// cannot tell the two apart, a step of a quarter of the range decides.
		if limit*elapsed > 1<<32 && delta > 1<<30 {
			return math.NaN(), countersReset
		}
	} else if now.Value < before.Value {
		return math.NaN(), countersReset // 64 bits never go round in practice
	}
	v := float64(delta) / elapsed
	if v > limit {
		if now.Value < before.Value {
			return math.NaN(), countersReset
		}
		return math.NaN(), tooFast
	}
	return v, ""
}

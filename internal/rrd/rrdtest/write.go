// Package rrdtest writes files of RRDtool and MRTG for tests, byte by byte as
// the computers that made them would have.
package rrdtest

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

// Machine is a kind of computer: how it orders the bytes of a number, how many
// it uses for a long, and on what multiple a double lies in a structure.
type Machine struct {
	Order       binary.ByteOrder
	Word, Align int
}

var (
	AMD64 = Machine{binary.LittleEndian, 8, 8}
	I386  = Machine{binary.LittleEndian, 4, 4}
	ARM   = Machine{binary.LittleEndian, 4, 8}
	SPARC = Machine{binary.BigEndian, 8, 8}
)

// Archive is one resolution. Rows end with the newest one, which belongs to the
// last full period before File.Updated.
type Archive struct {
	Function string
	Each     int // steps in a period
	Rows     [][]float64
}

type File struct {
	Version  string // 0003 when empty
	Step     int
	Updated  int64
	Sources  []string
	Archives []Archive
}

// Value is something to store: v(end of the period, its length).
type Value func(end, seconds int64) (in, out, maxIn, maxOut float64)

// Geometry is how many rows of how many steps are kept.
type Geometry [][2]int

// What MRTG and the collector of sFlow samples used, with steps of 5 minutes.
var (
	MRTG  = Geometry{{600, 1}, {700, 6}, {775, 24}, {797, 288}}
	Sflow = Geometry{{600, 1}, {700, 6}, {750, 24}, {3650, 288}}
)

// New fills averages and highest values for all periods up to the given moment.
func New(updated int64, sources [2]string, g Geometry, v Value) File {
	f := File{Step: 300, Updated: updated, Sources: sources[:]}
	for _, function := range []string{"AVERAGE", "MAX"} {
		for _, r := range g {
			a, seconds := Archive{Function: function, Each: r[1]}, int64(r[1]*300)
			for n := r[0] - 1; n >= 0; n-- {
				in, out, maxIn, maxOut := v(updated-updated%seconds-int64(n)*seconds, seconds)
				if function == "MAX" {
					in, out = maxIn, maxOut
				}
				a.Rows = append(a.Rows, []float64{in, out})
			}
			f.Archives = append(f.Archives, a)
		}
	}
	return f
}

// Binary is the file as the machine writes it.
func (f File) Binary(m Machine) []byte {
	var b bytes.Buffer
	begin := 0 // of the structure being written
	pad := func(to int) {
		for (b.Len()-begin)%to != 0 {
			b.WriteByte(0)
		}
	}
	long := func(n int64) {
		pad(m.Word)
		if m.Word == 4 {
			binary.Write(&b, m.Order, int32(n))
		} else {
			binary.Write(&b, m.Order, n)
		}
	}
	double := func(v float64) { pad(m.Align); binary.Write(&b, m.Order, math.Float64bits(v)) }
	text := func(s string, n int) { b.WriteString(s + strings.Repeat("\x00", n-len(s))) }
	done := func() { pad(m.Align); begin = b.Len() }

	version := f.Version
	if version == "" {
		version = "0003"
	}
	text("RRD", 4)
	text(version, 5)
	double(8.642135e130)
	long(int64(len(f.Sources)))
	long(int64(len(f.Archives)))
	long(int64(f.Step))
	for range 10 {
		double(0)
	}
	done()
	for _, s := range f.Sources {
		text(s, 20)
		text("COUNTER", 20)
		for _, v := range []float64{0, 0, 1.25e8, 0, 0, 0, 0, 0, 0, 0} {
			double(v)
		}
		done()
	}
	for _, a := range f.Archives {
		text(a.Function, 20)
		long(int64(len(a.Rows)))
		long(int64(a.Each))
		double(0.5)
		for range 9 {
			double(0)
		}
		done()
	}
	long(f.Updated)
	if version >= "0003" {
		long(250_000) // a part of the second
	}
	begin = b.Len()
	for range f.Sources {
		text("123456", 30)
		for range 10 {
			double(7)
		}
		done()
	}
	for range len(f.Sources) * len(f.Archives) * 10 {
		double(3)
	}
	// The newest row can lie anywhere; the ones after it are the oldest.
	at := func(a Archive) int { return (len(a.Rows)*2/3 + 1) % len(a.Rows) }
	for _, a := range f.Archives {
		long(int64(at(a)))
	}
	begin = b.Len()
	for _, a := range f.Archives {
		for i := range a.Rows {
			for _, v := range a.Rows[(i-at(a)-1+2*len(a.Rows))%len(a.Rows)] {
				double(v)
			}
		}
	}
	return b.Bytes()
}

// Dump is what "rrdtool dump" prints.
func (f File) Dump() string {
	var b strings.Builder
	fmt.Fprintf(&b, "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<!DOCTYPE rrd SYSTEM \"https://oss.oetiker.ch/rrdtool/rrdtool.dtd\">\n<!-- Round Robin Database Dump -->\n<rrd>\n\t<version>0003</version>\n\t<step>%d</step> <!-- Seconds -->\n\t<lastupdate>%d</lastupdate> <!-- some day -->\n\n", f.Step, f.Updated)
	for _, s := range f.Sources {
		fmt.Fprintf(&b, "\t<ds>\n\t\t<name> %s </name>\n\t\t<type> COUNTER </type>\n\t\t<minimal_heartbeat>600</minimal_heartbeat>\n\t\t<min>0.0000000000e+00</min>\n\t\t<max>NaN</max>\n\n\t\t<!-- PDP Status -->\n\t\t<last_ds>123</last_ds>\n\t\t<value>0.0000000000e+00</value>\n\t\t<unknown_sec> 0 </unknown_sec>\n\t</ds>\n\n", s)
	}
	b.WriteString("\t<!-- Round Robin Archives -->\n")
	for _, a := range f.Archives {
		fmt.Fprintf(&b, "\t<rra>\n\t\t<cf>%s</cf>\n\t\t<pdp_per_row>%d</pdp_per_row> <!-- %d seconds -->\n\n\t\t<params>\n\t\t<xff>5.0000000000e-01</xff>\n\t\t</params>\n\t\t<cdp_prep>\n", a.Function, a.Each, a.Each*f.Step)
		for range f.Sources {
			b.WriteString("\t\t\t<ds>\n\t\t\t<primary_value>NaN</primary_value>\n\t\t\t<value>NaN</value>\n\t\t\t<unknown_datapoints>0</unknown_datapoints>\n\t\t\t</ds>\n")
		}
		b.WriteString("\t\t</cdp_prep>\n\t\t<database>\n")
		for _, r := range a.Rows {
			b.WriteString("\t\t\t<!-- 2026-01-02 03:04:05 UTC / 1767323045 --> <row>")
			for _, v := range r {
				if math.IsNaN(v) {
					b.WriteString("<v>NaN</v>")
				} else {
					fmt.Fprintf(&b, "<v>%.10e</v>", v)
				}
			}
			b.WriteString("</row>\n")
		}
		b.WriteString("\t\t</database>\n\t</rra>\n")
	}
	b.WriteString("</rrd>\n")
	return b.String()
}

// Log is a log file of MRTG that was written at the given moment. v is asked for
// the end of each period, and gives NaN for the time before the file began, for
// which MRTG writes zeros.
func Log(now int64, v Value) string {
	var b strings.Builder
	line := func(start, end int64) {
		in, out, maxIn, maxOut := v(end, end-start)
		if math.IsNaN(in) {
			in, out, maxIn, maxOut = 0, 0, 0, 0
		}
		fmt.Fprintf(&b, "%d %.0f %.0f %.0f %.0f\n", start, in, out, maxIn, maxOut)
	}
	fmt.Fprintf(&b, "%d 123456789 987654321\n", now)
	fmt.Fprintf(&b, "%d 1 1 1 1\n", now) // the latest reading, once more in the next line
	end := now
	for _, zone := range [][2]int64{{600, 300}, {600, 1800}, {600, 7200}, {732, 86400}} {
		for range zone[0] {
			start := (end - 1) / zone[1] * zone[1]
			line(start, end)
			end = start
		}
	}
	return b.String()
}

// Package rrd reads the files in which older tools keep measurements: the
// round-robin databases of RRDtool, the text that "rrdtool dump" writes, and
// the log files of MRTG. It writes nothing.
package rrd

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Span is what went in and out between two moments, per second. NaN is unknown.
type Span struct {
	Start, End    int64
	In, Out       float64
	MaxIn, MaxOut float64 // highest value inside
}

// Layer is a run of spans that do not overlap, oldest first. A file has one for
// each resolution it keeps. Where nothing is known there is no span.
type Layer struct {
	From  int64 // how far this resolution goes back, known or not
	Spans []Span
}

// Length is that of the longest span.
func (l Layer) Length() (n int64) {
	for _, s := range l.Spans {
		n = max(n, s.End-s.Start)
	}
	return n
}

// File is a round-robin database.
type File struct {
	Updated  int64
	Sources  []string
	Archives []Archive
}

// Archive holds the values of one resolution, oldest first: a row for each
// period, in it one value for each source.
type Archive struct {
	Function string // AVERAGE, MAX, MIN or LAST
	Seconds  int64  // length of a period
	End      int64  // of the newest period
	Rows     [][]float64
}

// ErrForeign is a file whose layout is that of a computer this package does not
// know, or one that is cut off.
var ErrForeign = errors.New("the file is cut off, or was written by a kind of computer whose layout is not known")

var magic = []byte("RRD\x00")

// Parse reads a round-robin database, or the text that "rrdtool dump" made of it.
func Parse(b []byte) (*File, error) {
	switch text := bytes.TrimLeft(b, " \t\r\n\ufeff"); {
	case bytes.HasPrefix(b, magic):
		return parseBinary(b)
	case bytes.HasPrefix(text, []byte("<")):
		return parseDump(text)
	}
	return nil, errors.New("this is no file of RRDtool")
}

// cookie is a number that every file holds, in the way of writing numbers of the
// computer that made it.
const cookie = 8.642135e130

// layout is how a compiler lays out the structures of RRDtool. The file is
// a copy of the memory.
type layout struct {
	order binary.ByteOrder
	word  int // size of a long
	align int // of a double inside a structure
}

var layouts = []layout{
	{binary.LittleEndian, 8, 8}, {binary.LittleEndian, 4, 4}, {binary.LittleEndian, 4, 8},
	{binary.BigEndian, 8, 8}, {binary.BigEndian, 4, 8}, {binary.BigEndian, 4, 4},
}

func (l layout) up(n, to int) int { return (n + to - 1) / to * to }

func (l layout) long(b []byte) int64 {
	if l.word == 4 {
		return int64(l.order.Uint32(b))
	}
	return int64(l.order.Uint64(b))
}

func (l layout) double(b []byte) float64 { return math.Float64frombits(l.order.Uint64(b)) }

const (
	params = 80 // ten numbers of eight bytes, whatever the computer
	name   = 20
	most   = 1 << 24 // sources, archives or rows; more is damage. Five minutes of ten years are a million rows
)

func parseBinary(b []byte) (*File, error) {
	version, err := strconv.Atoi(strings.Trim(string(b[min(4, len(b)):min(9, len(b))]), "\x00 "))
	if err != nil || version < 1 || version > 5 {
		return nil, errors.New("this file of RRDtool has a version that is not known")
	}
	for _, l := range layouts {
		if f := l.read(b, version); f != nil {
			return f, nil
		}
	}
	return nil, ErrForeign
}

// read returns nil when the file has another layout.
func (l layout) read(b []byte, version int) *File {
	at := l.up(9, l.align) // of the cookie
	head := l.up(at+8+3*l.word, l.align) + params
	if len(b) < head || l.double(b[at:]) != cookie {
		return nil
	}
	sources, archives, step := l.long(b[at+8:]), l.long(b[at+8+l.word:]), l.long(b[at+8+2*l.word:])
	if sources < 1 || sources > most || archives < 1 || archives > most || step < 1 || step > most {
		return nil
	}
	f := &File{}
	at = head
	next := func(n int) []byte { // nil at the end of the file
		if n < 0 || len(b)-at < n {
			at = len(b) + 1
			return nil
		}
		at += n
		return b[at-n : at]
	}
	text := func(b []byte) string {
		s, _, _ := bytes.Cut(b, []byte{0})
		return string(s)
	}
	for range sources {
		d := next(2*name + params)
		if d == nil {
			return nil
		}
		f.Sources = append(f.Sources, text(d[:name]))
	}
	rows := make([]int64, 0, 8)
	count := l.up(name, l.word)
	for range archives {
		d := next(l.up(count+2*l.word, l.align) + params)
		if d == nil {
			return nil
		}
		n, each := l.long(d[count:]), l.long(d[count+l.word:])
		if n < 1 || n > most || each < 1 || each > most {
			return nil
		}
		rows = append(rows, n)
		f.Archives = append(f.Archives, Archive{Function: text(d[:name]), Seconds: each * step})
	}
	live := next(l.word)
	if live == nil {
		return nil
	}
	if f.Updated = l.long(live); f.Updated < 1 {
		return nil
	}
	if version >= 3 {
		next(l.word) // and the part of a second
	}
	next(int(sources) * (32 + params))
	next(int(sources) * int(archives) * params)
	pointers := next(int(archives) * l.word)
	if pointers == nil {
		return nil
	}
	for i := range f.Archives {
		a := &f.Archives[i]
		a.End = f.Updated - f.Updated%a.Seconds
		newest := l.long(pointers[i*l.word:])
		values := next(int(rows[i]) * int(sources) * 8)
		if values == nil || newest < 0 || newest >= rows[i] {
			return nil
		}
		for r := range rows[i] {
			row := make([]float64, sources)
			from := (newest + 1 + r) % rows[i] * sources
			for s := range row {
				row[s] = l.double(values[(from+int64(s))*8:])
			}
			a.Rows = append(a.Rows, row)
		}
	}
	if at != len(b) {
		return nil
	}
	return f
}

func parseDump(b []byte) (*File, error) {
	var x struct {
		XMLName xml.Name `xml:"rrd"`
		Step    string   `xml:"step"`
		Updated string   `xml:"lastupdate"`
		Sources []string `xml:"ds>name"`
		Archive []struct {
			Function string `xml:"cf"`
			Each     string `xml:"pdp_per_row"`
			Rows     []struct {
				Values []string `xml:"v"`
			} `xml:"database>row"`
		} `xml:"rra"`
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	// The text is ASCII, whatever its first line says.
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	if err := d.Decode(&x); err != nil {
		return nil, fmt.Errorf("this is no complete output of rrdtool dump: %w", err)
	}
	number := func(s string) int64 {
		n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return n
	}
	f := &File{Updated: number(x.Updated)}
	step := number(x.Step)
	if step < 1 || f.Updated < 1 || len(x.Sources) == 0 {
		return nil, errors.New("this output of rrdtool dump has no step, no time or no sources")
	}
	for _, s := range x.Sources {
		f.Sources = append(f.Sources, strings.TrimSpace(s))
	}
	for _, r := range x.Archive {
		a := Archive{Function: strings.TrimSpace(r.Function), Seconds: number(r.Each) * step}
		if a.Seconds < 1 {
			return nil, errors.New("an archive in this output of rrdtool dump does not say how long its periods are")
		}
		a.End = f.Updated - f.Updated%a.Seconds
		for _, row := range r.Rows {
			if len(row.Values) != len(f.Sources) {
				return nil, errors.New("a row in this output of rrdtool dump has more or fewer values than there are sources")
			}
			values := make([]float64, len(row.Values))
			for i, v := range row.Values {
				n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil { // "-nan" too
					n = math.NaN()
				}
				values[i] = n
			}
			a.Rows = append(a.Rows, values)
		}
		f.Archives = append(f.Archives, a)
	}
	return f, nil
}

// Layers pairs the averages of two sources with their highest values, for each
// resolution, the finest first.
func (f *File) Layers(in, out string) ([]Layer, error) {
	i, o := slices.Index(f.Sources, in), slices.Index(f.Sources, out)
	if i < 0 || o < 0 {
		return nil, fmt.Errorf("the file holds %s, not %s and %s", strings.Join(f.Sources, ", "), in, out)
	}
	var all []Layer
	for _, a := range f.Archives {
		if a.Function != "AVERAGE" {
			continue
		}
		highest := map[int64][]float64{}
		for _, m := range f.Archives {
			if m.Function == "MAX" && m.Seconds == a.Seconds {
				for r, row := range m.Rows {
					highest[m.time(r)] = row
				}
			}
		}
		l := Layer{From: a.time(0) - a.Seconds}
		for r, row := range a.Rows {
			s := Span{Start: a.time(r) - a.Seconds, End: a.time(r), In: finite(row[i]), Out: finite(row[o]), MaxIn: math.NaN(), MaxOut: math.NaN()}
			if top := highest[s.End]; top != nil {
				s.MaxIn, s.MaxOut = finite(top[i]), finite(top[o])
			}
			if !math.IsNaN(s.In) || !math.IsNaN(s.Out) {
				l.Spans = append(l.Spans, s)
			}
		}
		if len(l.Spans) > 0 {
			all = append(all, l)
		}
	}
	slices.SortStableFunc(all, func(a, b Layer) int { return cmp.Compare(a.Length(), b.Length()) })
	return all, nil
}

func (a Archive) time(row int) int64 { return a.End - int64(len(a.Rows)-1-row)*a.Seconds }

func finite(v float64) float64 {
	if math.IsInf(v, 0) || v < 0 {
		return math.NaN()
	}
	return v
}

// ParseLog reads a log file of MRTG. Its first line holds raw counters. Every
// other one has a time, the averages in and out and the highest values, newest
// first, and is valid from its own time up to that of the line above it.
//
// MRTG fills a new file with zeros for the time before it began, and does not
// say where that ends. See Began.
func ParseLog(b []byte) (l Layer, err error) {
	lines := strings.Split(string(b), "\n")
	if n := strings.Fields(lines[0]); len(n) != 3 {
		return l, errors.New("this is no log file of MRTG")
	}
	above := int64(0)
	for _, line := range lines[1:] {
		n := strings.Fields(line)
		if len(n) != 5 {
			continue
		}
		var v [5]float64
		bad := false
		for i, s := range n {
			var err error
			v[i], err = strconv.ParseFloat(s, 64)
			bad = bad || err != nil || v[i] < 0
		}
		at := int64(v[0])
		if bad || at <= 0 {
			continue
		}
		if above > at {
			l.Spans = append(l.Spans, Span{Start: at, End: above, In: v[1], Out: v[2], MaxIn: v[3], MaxOut: v[4]})
		}
		if above == 0 || at < above {
			above = at
		}
	}
	slices.Reverse(l.Spans)
	if len(l.Spans) > 0 {
		l.From = l.Spans[0].Start
	}
	return l, nil
}

// Began is when a log file holds something else than zeros for the first time,
// or 0 when it never does.
func (l Layer) Began() int64 {
	for _, s := range l.Spans {
		if s.In != 0 || s.Out != 0 || s.MaxIn != 0 || s.MaxOut != 0 {
			return s.Start
		}
	}
	return 0
}

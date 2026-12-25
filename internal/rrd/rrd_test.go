package rrd

import (
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"

	"peerloom/internal/rrd/rrdtest"
)

const updated = 1_767_323_045 // 2026-01-02 03:04:05 UTC, 245 seconds after a round time

// rising tells every period and direction apart. There is a gap in it.
func rising(end, seconds int64) (in, out, maxIn, maxOut float64) {
	if end > 1_767_300_000 && end <= 1_767_307_200 {
		nan := math.NaN()
		return nan, nan, nan, nan
	}
	v := float64(end-1_400_000_000) / 300
	return v, v / 2, v + float64(seconds), v/2 + float64(seconds)
}

func small() rrdtest.File {
	return rrdtest.New(updated, [2]string{"ds0", "ds1"}, rrdtest.Geometry{{40, 1}, {30, 6}, {20, 24}, {10, 288}}, rising)
}

// The places of the numbers in the file of a 64-bit computer, as documented.
// The writer of the tests must not merely agree with the reader.
func TestWriterFollowsTheLayout(t *testing.T) {
	b := small().Binary(rrdtest.AMD64)
	le := binary.LittleEndian
	number := func(at int) uint64 { return le.Uint64(b[at:]) }
	const sources, archives = 2, 8
	defs := 128 + sources*120
	live := defs + archives*120
	pointers := live + 16 + sources*112 + sources*archives*80
	if string(b[:9]) != "RRD\x000003\x00" || math.Float64frombits(number(16)) != 8.642135e130 || number(24) != sources || number(32) != archives || number(40) != 300 {
		t.Errorf("head: % x", b[:48])
	}
	if string(b[128:131]) != "ds0" || string(b[248:251]) != "ds1" || string(b[defs:defs+7]) != "AVERAGE" || number(defs+24) != 40 || number(defs+32) != 1 || number(defs+120+24) != 30 || number(defs+120+32) != 6 {
		t.Error("sources and archives are not where they belong")
	}
	if number(live) != updated || number(pointers) != 27 {
		t.Errorf("last update %d, newest row %d", number(live), number(pointers))
	}
	if want := pointers + archives*8 + 2*(40+30+20+10)*sources*8; len(b) != want {
		t.Errorf("%d bytes, want %d", len(b), want)
	}
	in, _, _, _ := rising(updated-updated%300, 300)
	if got := math.Float64frombits(number(pointers + archives*8 + 27*sources*8)); got != in {
		t.Errorf("the newest row holds %v, want %v", got, in)
	}
}

func TestParse(t *testing.T) {
	f := small()
	old := small()
	old.Version = "0001"
	files := map[string][]byte{
		"64 bits": f.Binary(rrdtest.AMD64), "32 bits": f.Binary(rrdtest.I386), "32 bits, aligned": f.Binary(rrdtest.ARM), "big-endian": f.Binary(rrdtest.SPARC),
		"first version": old.Binary(rrdtest.AMD64), "first version, 32 bits": old.Binary(rrdtest.I386), "dump": []byte(f.Dump()),
		"dump with -nan": []byte(strings.ReplaceAll(f.Dump(), "<v>NaN</v>", "<v> -nan </v>")),
	}
	for name, b := range files {
		got, err := Parse(b)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		layers, err := got.Layers("ds0", "ds1")
		if err != nil || len(layers) != 4 || got.Updated != updated {
			t.Errorf("%s: %d resolutions, last update %d, %v", name, len(layers), got.Updated, err)
			continue
		}
		for i, seconds := range []int64{300, 1800, 7200, 86400} {
			l := layers[i].Spans
			known := 0
			for n := range []int{40, 30, 20, 10}[i] {
				if in, _, _, _ := rising(updated-updated%seconds-int64(n)*seconds, seconds); !math.IsNaN(in) {
					known++
				}
			}
			if len(l) != known || known == 0 || l[len(l)-1].End != updated-updated%seconds {
				t.Errorf("%s: %d periods of %d seconds up to %d, want %d", name, len(l), seconds, l[len(l)-1].End, known)
			}
			for _, s := range l {
				in, out, maxIn, maxOut := rising(s.End, seconds)
				if near := func(a, b float64) bool { return math.Abs(a-b) < 1e-3 }; s.End-s.Start != seconds || !near(s.In, in) || !near(s.Out, out) || !near(s.MaxIn, maxIn) || !near(s.MaxOut, maxOut) {
					t.Fatalf("%s: %+v, want %v %v %v %v", name, s, in, out, maxIn, maxOut)
				}
			}
		}
		if _, err := got.Layers("traffic_in", "traffic_out"); err == nil || !strings.Contains(err.Error(), "the file holds ds0, ds1") {
			t.Errorf("%s: sources that are not there: %v", name, err)
		}
	}
}

func TestParseRefuses(t *testing.T) {
	b := small().Binary(rrdtest.AMD64)
	changed := func(at int, v byte) []byte { c := append([]byte{}, b...); c[at] = v; return c }
	for name, c := range map[string]struct {
		file    []byte
		foreign bool
	}{
		"cut off": {b[:len(b)-8], true}, "cut off in the head": {b[:60], true}, "longer": {append(append([]byte{}, b...), 0), true}, "another way to write numbers": {changed(16, 1), true},
		"no sources": {changed(24, 0), true}, "endless sources": {changed(30, 9), true}, "pointer outside": {changed(128+240+960+16+224+1280+4, 1), true},
		"a time before 1970": {changed(128+240+960+7, 0xff), true}, "another version": {changed(7, '9'), false}, "a picture": {[]byte("\x89PNG\r\n"), false}, "nothing": {nil, false}, "only the name": {[]byte("RRD\x00"), false},
		"half a dump": {[]byte(small().Dump()[:3000]), false}, "a web page": {[]byte("<html></html>"), false}, "a dump without rows that fit": {[]byte(strings.Replace(small().Dump(), "<row>", "<row><v>1</v>", 1)), false},
	} {
		if f, err := Parse(c.file); err == nil || errors.Is(err, ErrForeign) != c.foreign {
			t.Errorf("%s: %v %v", name, f != nil, err)
		}
	}
}

func TestParseLog(t *testing.T) {
	// A line is valid from its time to that of the line above it.
	l, err := ParseLog([]byte("1000200 55 66\n1000200 9 9 9 9\n999990 7 8 7 8\n999900 5 6 50 60\nbroken line\n999600 1 2 3 x\n999300 3 4 30 40\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Span{{999300, 999900, 3, 4, 30, 40}, {999900, 999990, 5, 6, 50, 60}, {999990, 1000200, 7, 8, 7, 8}}
	if len(l.Spans) != len(want) || l.From != 999300 {
		t.Fatalf("%+v", l)
	}
	for i := range want {
		if l.Spans[i] != want[i] {
			t.Errorf("%+v, want %+v", l.Spans[i], want[i])
		}
	}
	for _, text := range []string{"", "RRD", "Starting MRTG\n1 2 3 4 5\n"} {
		if _, err := ParseLog([]byte(text)); err == nil {
			t.Errorf("%q passes for a log", text)
		}
	}
	const began = 1_766_000_000 - 1_766_000_000%86400
	l, err = ParseLog([]byte(rrdtest.Log(updated, func(end, seconds int64) (in, out, maxIn, maxOut float64) {
		if end <= began {
			return math.NaN(), 0, 0, 0
		}
		return 1, 2, 3, 4
	})))
	if n := len(l.Spans); err != nil || n != 2532 || l.Began() != began || l.Spans[n-1].End != updated || l.Length() != 86400 {
		t.Errorf("%d periods since %d, %v", n, l.Began(), err)
	}
	if (Layer{Spans: []Span{{Start: 1, End: 2}}}).Began() != 0 {
		t.Error("a file of zeros has a beginning")
	}
}

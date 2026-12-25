// Package trafficimage draws traffic charts as PNG and SVG pictures, for pages
// of other sites and for mail, where the interactive chart cannot run.
//
// A chart is laid out once and drawn on one of two canvases, so both formats
// show the same.
package trafficimage

import (
	"fmt"
	"image/color"
	"io"
	"math"
	"strings"
	"time"
	"unicode"

	"peerloom/internal/traffic"
)

// Chart is what a picture shows. Texts arrive translated.
type Chart struct {
	Title, Subtitle string
	In, Out         string    // names of the two lines
	Columns         [4]string // heads of the figures: highest, average, 95th percentile, now
	Empty           string    // said when there are no values
	From, To, Step  int64
	Points          []traffic.Point
	Percentile      [2]float64
	Unit            string // "bit/s", "pkt/s"
	Dark            bool
	Dense           bool // twice the pixels, for sharp screens
}

const (
	width, height          = 880, 340
	left, right, top, base = 76, 20, 62, 246 // the plot, in pixels from the edges of the picture
)

type point struct{ x, y float64 }

type canvas interface {
	fill(shape []point, c color.NRGBA)
	stroke(line []point, width float64, c color.NRGBA)
	// text starts at x, ends there (align 1) or is centred on it (align 0.5).
	text(x, y, size, align float64, c color.NRGBA, s string)
	finish(io.Writer) error
}

// The same two hues as in the interface, checked for each background.
type colours struct{ paper, ink, muted, line, in, out color.NRGBA }

func rgb(hex uint32) color.NRGBA {
	return color.NRGBA{uint8(hex >> 16), uint8(hex >> 8), uint8(hex), 255}
}

var light = colours{rgb(0xffffff), rgb(0x16211f), rgb(0x586664), rgb(0xd8dedc), rgb(0x1f73d1), rgb(0xe0601a)}
var dark = colours{rgb(0x121f1e), rgb(0xe8eeec), rgb(0x9fadaa), rgb(0x2a3a38), rgb(0x338ced), rgb(0xe76624)}

func (c Chart) PNG(w io.Writer) error {
	p, err := newPicture(width, height, map[bool]int{false: 1, true: 2}[c.Dense])
	if err != nil {
		return err
	}
	c.draw(p)
	return p.finish(w)
}

func (c Chart) SVG(w io.Writer) error {
	v := &vectors{}
	c.draw(v)
	return v.finish(w)
}

func (c Chart) draw(to canvas) {
	ink := light
	if c.Dark {
		ink = dark
	}
	rect := func(x0, y0, x1, y1 float64, with color.NRGBA) {
		to.fill([]point{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}, with)
	}
	rect(0, 0, width, height, ink.paper)
	to.text(left, 24, 16, 0, ink.ink, shorten(c.Title, (width-left-right)/16))
	to.text(left, 44, 12, 0, ink.muted, shorten(c.Subtitle, (width-left-right)/12))

	highest, known := 0.0, false
	for _, p := range c.Points {
		for _, v := range []float64{p.In, p.Out} {
			known = known || !math.IsNaN(v)
			if v > highest {
				highest = v
			}
		}
	}
	tick := Tick(highest, 4)
	limit := tick * math.Ceil(math.Max(highest, tick)/tick)
	x := func(t int64) float64 {
		return left + float64(t-c.From)/float64(c.To-c.From)*(width-left-right)
	}
	y := func(v float64) float64 { return base - v/limit*(base-top) }
	for v := 0.0; v <= limit*1.0001; v += tick {
		to.stroke([]point{{left, y(v)}, {width - right, y(v)}}, 1, ink.line)
		to.text(left-8, y(v)+4, 11, 1, ink.muted, Format(v, limit, ""))
	}
	to.text(left-8, top-12, 11, 1, ink.muted, c.Unit)
	c.times(func(t int64, label string) {
		to.stroke([]point{{x(t), base}, {x(t), base + 5}}, 1, ink.line)
		to.text(x(t), base+19, 11, 0.5, ink.muted, label)
	})
	if !known {
		to.text((left+width-right)/2, (top+base)/2+4, 14, 0.5, ink.muted, c.Empty)
		return
	}
	for i, get := range []func(traffic.Point) float64{func(p traffic.Point) float64 { return p.In }, func(p traffic.Point) float64 { return p.Out }} {
		hue := []color.NRGBA{ink.in, ink.out}[i]
		for _, run := range c.runs(get) {
			line := make([]point, len(run))
			for j, p := range run {
				line[j] = point{x(p.Time), y(get(p))}
			}
			if len(line) == 1 { // one value between two gaps would not show
				line = append(line, point{line[0].x + 2, line[0].y})
			}
			if i == 0 {
				area := append(append([]point{{line[0].x, base}}, line...), point{line[len(line)-1].x, base})
				soft := hue
				soft.A = 34
				to.fill(area, soft)
			}
			to.stroke(line, 1.8, hue)
		}
	}
	st := traffic.Summarise(c.Points)
	rows := [2][4]float64{{st.MaxIn, st.AverageIn, c.Percentile[0], st.CurrentIn}, {st.MaxOut, st.AverageOut, c.Percentile[1], st.CurrentOut}}
	for j, head := range c.Columns {
		to.text(float64(370+j*150), 288, 11, 1, ink.muted, head)
	}
	for i, name := range []string{c.In, c.Out} {
		at := 307 + float64(i)*20
		to.stroke([]point{{left, at - 4}, {left + 18, at - 4}}, 3, []color.NRGBA{ink.in, ink.out}[i])
		to.text(left+26, at, 12, 0, ink.ink, shorten(name, 16)) // a partner can have a long name
		for j, v := range rows[i] {
			to.text(float64(370+j*150), at, 12, 1, ink.ink, Format(v, v, c.Unit))
		}
	}
}

// runs cuts a series where readings are missing. A gap stays open.
func (c Chart) runs(get func(traffic.Point) float64) (out [][]traffic.Point) {
	var run []traffic.Point
	last := int64(0)
	for _, p := range c.Points {
		if math.IsNaN(get(p)) {
			continue
		}
		if len(run) > 0 && p.Time-last > c.Step*3/2 {
			out, run = append(out, run), nil
		}
		run, last = append(run, p), p.Time
	}
	if len(run) > 0 {
		out = append(out, run)
	}
	return out
}

// times marks round moments in UTC, about eight of them.
func (c Chart) times(mark func(int64, string)) {
	const hour, day = 3600, 86400
	span := c.To - c.From
	if span > 100*day {
		at := time.Unix(c.From, 0).UTC()
		months := int(max(1, span/(8*30*day)))
		at = time.Date(at.Year(), at.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		for ; at.Unix() <= c.To; at = at.AddDate(0, months, 0) {
			mark(at.Unix(), at.Format("2006-01"))
		}
		return
	}
	step := int64(14 * day)
	for _, s := range []int64{hour / 4, hour / 2, hour, 3 * hour, 6 * hour, 12 * hour, day, 2 * day, 4 * day, 7 * day} {
		if span/s <= 9 {
			step = s
			break
		}
	}
	for t := c.From - c.From%step + step; t <= c.To; t += step {
		at, layout := time.Unix(t, 0).UTC(), "15:04"
		if t%day == 0 || step >= day {
			layout = "01-02"
		}
		mark(t, at.Format(layout))
	}
}

// Tick is a round distance that divides highest into about n parts.
func Tick(highest float64, n int) float64 {
	if !(highest > 0) {
		return 1
	}
	rough := highest / float64(n)
	unit := math.Pow(10, math.Floor(math.Log10(rough)))
	for _, m := range []float64{1, 2, 2.5, 5} {
		if rough <= m*unit*1.0001 {
			return m * unit
		}
	}
	return 10 * unit
}

// Format writes a rate with the prefix that suits scale, in steps of 1000.
func Format(v, scale float64, unit string) string {
	if math.IsNaN(v) {
		return "–"
	}
	if v == 0 && unit == "" {
		return "0"
	}
	prefix := ""
	for _, p := range []string{"k", "M", "G", "T", "P", "E"} {
		if math.Abs(scale) < 999.5 { // more would be rounded to 1000
			break
		}
		v, scale, prefix = v/1000, scale/1000, p
	}
	digits := 2
	switch a := math.Abs(v); {
	case a >= 100:
		digits = 0
	case a >= 10:
		digits = 1
	case a > 0 && a < 0.1 && prefix == "": // a faulty frame now and then is not zero
		digits = 1 - int(math.Floor(math.Log10(a)))
	}
	text := fmt.Sprintf("%.*f", digits, v)
	if strings.Contains(text, ".") {
		text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	}
	if unit == "" {
		return text + map[bool]string{true: " " + prefix}[prefix != ""]
	}
	return text + " " + prefix + unit
}

// shorten cuts a text that takes more than room, counted in the height of its
// letters. Chinese characters are about twice as wide as Latin ones.
func shorten(s string, room float64) string {
	used, fits := 1.0, len(s) // one for the dots
	for i, r := range s {
		used += map[bool]float64{true: 1, false: 0.6}[r >= 0x2e80]
		if unicode.IsUpper(r) {
			used += 0.2
		}
		if used > room {
			fits = min(fits, i)
		}
	}
	if used-1 <= room {
		return s
	}
	return s[:fits] + "…"
}

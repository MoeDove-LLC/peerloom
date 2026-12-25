package trafficimage

import (
	"image/color"
	"io"
	"math"
	"strconv"

	"peerloom/internal/traffic"
)

// Latency is a picture of how long an address took to answer. The line is the
// median, the soft band reaches from the fastest to the slowest answer. The strip
// below shows which share of the requests was lost.
type Latency struct {
	Title, Subtitle string
	Columns         [4]string // heads of the figures: lowest, median, highest, lost
	Median, Band    string    // names of the line and of the band
	Lost            string    // name of the strip
	Empty           string
	From, To, Step  int64
	Points          []traffic.Answers
	Dark, Dense     bool
}

const (
	latencyBase = 196 // the plot of the times ends here
	stripTop    = 214
)

var lostLight, lostDark = rgb(0xc4342d), rgb(0xf0817a)

func (c Latency) PNG(w io.Writer) error {
	p, err := newPicture(width, height, map[bool]int{false: 1, true: 2}[c.Dense])
	if err != nil {
		return err
	}
	c.draw(p)
	return p.finish(w)
}

func (c Latency) SVG(w io.Writer) error {
	v := &vectors{}
	c.draw(v)
	return v.finish(w)
}

// Ceiling is how high a chart of latency reaches, in the unit of the values. A
// single slow answer would press the medians flat, so the band is cut off at
// four times the highest of them.
func Ceiling(points []traffic.Answers) float64 {
	median, high := 0.0, 0.0
	for _, p := range points {
		if p.Received > 0 {
			median, high = max(median, p.Median), max(high, p.High)
		}
	}
	return min(high, 4*median)
}

func (c Latency) draw(to canvas) {
	ink, bad := light, lostLight
	if c.Dark {
		ink, bad = dark, lostDark
	}
	soft := ink.in
	soft.A = 60
	rect := func(x0, y0, x1, y1 float64, with color.NRGBA) {
		to.fill([]point{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}, with)
	}
	rect(0, 0, width, height, ink.paper)
	to.text(left, 24, 16, 0, ink.ink, shorten(c.Title, (width-left-right)/16))
	to.text(left, 44, 12, 0, ink.muted, shorten(c.Subtitle, (width-left-right)/12))
	highest := Ceiling(c.Points) / 1e3
	tick := Tick(highest, 3)
	limit := tick * math.Ceil(math.Max(highest, tick)/tick-1e-9)
	x := func(t int64) float64 {
		return left + float64(t-c.From)/float64(c.To-c.From)*(width-left-right)
	}
	y := func(micros float64) float64 {
		return latencyBase - min(micros/1e3/limit, 1)*(latencyBase-top)
	}
	for v := 0.0; v <= limit*1.0001; v += tick {
		at := y(v * 1e3)
		to.stroke([]point{{left, at}, {width - right, at}}, 1, ink.line)
		to.text(left-8, at+4, 11, 1, ink.muted, strconv.FormatFloat(v, 'g', 3, 64))
	}
	to.text(left-8, top-12, 11, 1, ink.muted, "ms")
	to.stroke([]point{{left, base}, {width - right, base}}, 1, ink.line)
	to.stroke([]point{{left, stripTop}, {width - right, stripTop}}, 1, ink.line)
	to.text(left-8, stripTop+5, 11, 1, ink.muted, "100%")
	to.text(left-8, base+4, 11, 1, ink.muted, "0%")
	Chart{From: c.From, To: c.To}.times(func(t int64, label string) {
		to.stroke([]point{{x(t), base}, {x(t), base + 5}}, 1, ink.line)
		to.text(x(t), base+19, 11, 0.5, ink.muted, label)
	})
	if len(c.Points) == 0 {
		to.text((left+width-right)/2, (top+latencyBase)/2+4, 14, 0.5, ink.muted, c.Empty)
		return
	}
	wide := max(x(c.From+c.Step)-left, 1.5)
	var run []traffic.Answers
	flush := func() {
		if len(run) == 0 {
			return
		}
		var line, below, band []point
		for _, p := range run {
			line, band, below = append(line, point{x(p.Time), y(p.Median)}), append(band, point{x(p.Time), y(p.High)}), append(below, point{x(p.Time), y(p.Low)})
		}
		if len(line) == 1 { // one value between two gaps would not show
			for _, l := range []*[]point{&line, &band, &below} {
				*l = append(*l, point{(*l)[0].x + 2, (*l)[0].y})
			}
		}
		for i := len(below) - 1; i >= 0; i-- {
			band = append(band, below[i])
		}
		to.fill(band, soft)
		to.stroke(line, 1.8, ink.in)
		run = nil
	}
	for _, p := range c.Points {
		if len(run) > 0 && (p.Received == 0 || p.Time-run[len(run)-1].Time > c.Step*3/2) {
			flush()
		}
		if p.Received > 0 {
			run = append(run, p)
		}
		if lost := p.Lost(); lost > 0 {
			end := min(x(p.Time), width-right) // each reaches a little below the one before, or a seam shows
			rect(max(end-wide-0.6, left), base-max(lost*(base-stripTop), 1.5), end, base, bad)
		}
	}
	flush()
	all := traffic.Together(c.Points)
	for j, head := range c.Columns {
		to.text(float64(370+j*150), 288, 11, 1, ink.muted, head)
		text := Milliseconds([]float64{all.Low, all.Median, all.High, 0}[j])
		if j == 3 {
			text = strconv.FormatFloat(math.Round(all.Lost()*1000)/10, 'f', -1, 64) + "%"
		}
		to.text(float64(370+j*150), 307, 12, 1, ink.ink, text)
	}
	to.stroke([]point{{left, 303}, {left + 18, 303}}, 3, ink.in)
	to.text(left+26, 307, 12, 0, ink.ink, c.Median)
	rect(left, 318, left+18, 328, soft)
	to.text(left+26, 327, 12, 0, ink.ink, c.Band)
	rect(370, 318, 388, 328, bad)
	to.text(396, 327, 12, 0, ink.ink, c.Lost)
}

// Milliseconds writes microseconds with three digits.
func Milliseconds(micros float64) string {
	if math.IsNaN(micros) {
		return "–"
	}
	v := micros / 1e3
	if v >= 100 {
		return strconv.FormatFloat(v, 'f', 0, 64) + " ms"
	}
	return strconv.FormatFloat(v, 'g', 3, 64) + " ms"
}

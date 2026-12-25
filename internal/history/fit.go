package history

import (
	"math"

	"peerloom/internal/rrd"
	"peerloom/internal/traffic"
)

const slot = 300 // seconds of the shortest period

// cell is one direction pair in one period, being added up.
type cell struct {
	in, out       float64 // per second, times the seconds they are known for
	inFor, outFor int64
	maxIn, maxOut float64
}

// fit puts the values of one file into periods of the given length, by their
// end. Spans longer than that do not fit and stay out. A file keeps the same time
// in several resolutions. A long period does not say how much of it was measured,
// and one that is not over is missing, so the shortest resolution that goes back
// to the begin of a period decides.
func fit(layers []rrd.Layer, step int64) map[int64]cell {
	out, begun := map[int64]cell{}, map[int64]cell{}
	for _, l := range layers {
		here := map[int64]cell{}
		for _, s := range l.Spans {
			length := s.End - s.Start
			if length <= 0 || length > step {
				continue
			}
			// Periods lie at round times, so a span is inside one of them. If it
			// is not, it belongs to the one with its middle.
			middle := s.Start + length/2
			end := middle - middle%step + step
			c, ok := here[end]
			if !ok {
				c.maxIn, c.maxOut = math.NaN(), math.NaN()
			}
			add := func(sum *float64, known *int64, highest *float64, v, top float64) {
				if math.IsNaN(v) {
					return
				}
				*sum, *known = *sum+v*float64(length), *known+length
				if math.IsNaN(top) && length <= slot {
					top = v // five minutes are their own highest value
				}
				if !math.IsNaN(top) && !(top <= *highest) {
					*highest = top
				}
			}
			add(&c.in, &c.inFor, &c.maxIn, s.In, s.MaxIn)
			add(&c.out, &c.outFor, &c.maxOut, s.Out, s.MaxOut)
			here[end] = c
		}
		for end, c := range here {
			if _, ok := out[end]; ok || c.inFor+c.outFor == 0 {
				continue
			}
			if end-step < l.From {
				begun[end] = c // unless a longer one knows all of it
			} else {
				out[end] = c
			}
		}
	}
	for end, c := range begun {
		if _, ok := out[end]; !ok {
			out[end] = c
		}
	}
	return out
}

// measures are the files of one series by what they count, each with its layers.
// Several files of the same come in the order in which they are believed.
type measures map[traffic.Category][][]rrd.Layer

// periods turns files into the rows of a series, by the length of the periods.
// Outside bounds nothing is taken.
func (m measures) periods(inside func(start, end int64) bool) map[int64][]traffic.Past {
	out := map[int64][]traffic.Past{}
	for _, step := range traffic.Steps {
		rows := map[int64]*traffic.Past{}
		for category, files := range m {
			taken := map[int64]bool{}
			for _, layers := range files {
				for end, c := range fit(layers, step.Seconds) {
					if taken[end] || !inside(end-step.Seconds, end) {
						continue
					}
					taken[end] = true
					row := rows[end]
					if row == nil {
						row = &traffic.Past{End: end, Average: traffic.NoRates(), Highest: traffic.NoRates()}
						rows[end] = row
					}
					i := 2 * int(category)
					row.Samples = max(row.Samples, (max(c.inFor, c.outFor)+slot/2)/slot, 1)
					if c.inFor > 0 {
						row.Average[i], row.Highest[i] = c.in/float64(c.inFor), c.maxIn
					}
					if c.outFor > 0 {
						row.Average[i+1], row.Highest[i+1] = c.out/float64(c.outFor), c.maxOut
					}
				}
			}
		}
		for _, row := range rows {
			out[step.Seconds] = append(out[step.Seconds], *row)
		}
	}
	return out
}

// known is the time from the first to the last value.
func (m measures) known() (from, to int64) {
	from = math.MaxInt64
	for _, files := range m {
		for _, layers := range files {
			for _, l := range layers {
				if n := len(l.Spans); n > 0 {
					from, to = min(from, l.Spans[0].Start), max(to, l.Spans[n-1].End)
				}
			}
		}
	}
	return from, to
}

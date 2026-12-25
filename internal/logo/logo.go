// Package logo turns uploaded pictures into the small PNG files that pages show.
package logo

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"
)

const (
	MaxBytes = 2 << 20
	MaxSide  = 4000 // pixels, of an upload and of what is made from it
	height   = 80   // of every logo of a member. Other websites rely on it
)

// What is wrong with an upload. The interface has a text for each code.
var (
	ErrPNG   = errors.New("png")
	ErrSize  = errors.New("pixels")
	ErrShape = errors.New("proportion")
)

// Shown is a stored logo as pages need it to draw one.
type Shown struct {
	URL      string `json:"url"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Backdrop string `json:"backdrop"` // see Picture
}

// Picture is an upload as it is stored: a new file made from its pixels alone.
type Picture struct {
	PNG           []byte
	Width, Height int
	Edge          float64 // share of the outermost pixels of the upload that are fully transparent
	Backdrop      string  // the ground it needs: "light", "dark", or "" for any
}

// Member makes the logo of a member, 80 pixels high and as wide as that takes.
func Member(data []byte) (Picture, error) {
	return convert(data, func(w, h int) (int, int) { return max(1, (w*height+h/2)/h), height })
}

// Exchange makes the logo of the exchange. Pages show it in at most half this
// size, so that it is sharp on every screen. A smaller one stays as it is.
func Exchange(data []byte) (Picture, error) {
	return convert(data, func(w, h int) (int, int) {
		f := min(1, 768/float64(w), 240/float64(h))
		return max(1, int(math.Round(f*float64(w)))), max(1, int(math.Round(f*float64(h))))
	})
}

func convert(data []byte, fit func(w, h int) (int, int)) (Picture, error) {
	turn.Lock()
	defer turn.Unlock()
	img, err := decode(data)
	if err != nil {
		return Picture{}, err
	}
	w, h := fit(img.Bounds().Dx(), img.Bounds().Dy())
	if w > MaxSide {
		return Picture{}, ErrShape
	}
	small := scale(img, w, h)
	var out bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, small); err != nil {
		return Picture{}, err
	}
	return Picture{PNG: out.Bytes(), Width: w, Height: h, Edge: edge(img), Backdrop: backdrop(small)}, nil
}

// Look measures a file that is kept as it is.
func Look(data []byte) (Picture, error) {
	turn.Lock()
	defer turn.Unlock()
	img, err := decode(data)
	if err != nil {
		return Picture{}, err
	}
	return Picture{PNG: data, Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Edge: edge(img), Backdrop: backdrop(img)}, nil
}

// A picture of the largest size can take 250 MB while it is worked on, whatever
// the size of its file, so they take turns.
var turn sync.Mutex

func decode(data []byte) (image.RGBA64Image, error) {
	c, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, ErrPNG
	}
	if c.Width < 1 || c.Height < 1 || c.Width > MaxSide || c.Height > MaxSide {
		return nil, ErrSize // before anything makes room for the pixels
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrPNG
	}
	return img.(image.RGBA64Image), nil // all kinds in the standard library are
}

// edge counts every pixel of the outer frame once. Almost transparent is not
// transparent, as in the older system.
func edge(img image.RGBA64Image) float64 {
	b, clear, all := img.Bounds(), 0, 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		step := max(1, b.Dx()-1) // only both ends of a row, except in the first and last
		if y == b.Min.Y || y == b.Max.Y-1 {
			step = 1
		}
		for x := b.Min.X; x < b.Max.X; x += step {
			if all++; img.RGBA64At(x, y).A == 0 {
				clear++
			}
		}
	}
	return float64(clear) / float64(all)
}

// backdrop finds the ground on which a logo can be read: a light one when much
// of it is dark, a dark one when much of it is white. It does not matter for
// one that brings a ground of its own. Of capital letters without a margin more
// than half of the edge can be filled, so a little that is see-through will do.
func backdrop(img image.RGBA64Image) string {
	if edge(img) < 0.2 {
		return ""
	}
	var dark, light, all float64
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBA64At(x, y)
			if c.A == 0 {
				continue
			}
			seen := float64(c.A)
			all += seen
			switch y := (0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)) / seen; {
			case y < 0.35:
				dark += seen
			case y > 0.8:
				light += seen
			}
		}
	}
	switch much := 0.15 * all; {
	case dark > much && dark >= light:
		return "light"
	case light > much:
		return "dark"
	}
	return ""
}

// scale resizes a picture so that every pixel of it counts. The colours are
// weighted by their opacity, or see-through edges would get a dark rim.
func scale(src image.RGBA64Image, w, h int) *image.NRGBA {
	b := src.Bounds()
	rows, cols := shares(b.Dy(), h), shares(b.Dx(), w)
	wide := make([]float32, 4*b.Dx())
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y, r := range rows {
		clear(wide)
		for i, f := range r.of {
			for x := range b.Dx() {
				c, at := src.RGBA64At(b.Min.X+x, b.Min.Y+r.from+i), wide[4*x:4*x+4]
				at[0] += f * float32(c.R)
				at[1] += f * float32(c.G)
				at[2] += f * float32(c.B)
				at[3] += f * float32(c.A)
			}
		}
		for x, c := range cols {
			var p [4]float32
			for i, f := range c.of {
				for k := range p {
					p[k] += f * wide[4*(c.from+i)+k]
				}
			}
			if p[3] < 0.5 {
				continue
			}
			part := func(v float32) uint8 { return uint8(min(255, 255*v/p[3]+0.5)) }
			out.SetNRGBA(x, y, color.NRGBA{R: part(p[0]), G: part(p[1]), B: part(p[2]), A: uint8(min(255, p[3]/257+0.5))})
		}
	}
	return out
}

// share is what one line of the result takes from the lines of the source.
type share struct {
	from int
	of   []float32
}

func shares(from, to int) []share {
	out := make([]share, to)
	step := float64(from) / float64(to)
	reach := max(1, step)
	for i := range out {
		middle := (float64(i)+0.5)*step - 0.5
		first, last := max(0, int(math.Ceil(middle-reach))), min(from-1, int(math.Floor(middle+reach)))
		sum := 0.0
		s := share{from: first}
		for n := first; n <= last; n++ {
			f := 1 - math.Abs(float64(n)-middle)/reach
			sum += f
			s.of = append(s.of, float32(f))
		}
		for n := range s.of {
			s.of[n] /= float32(sum)
		}
		out[i] = s
	}
	return out
}

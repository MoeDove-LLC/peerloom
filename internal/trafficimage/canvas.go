package trafficimage

import (
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"

	"peerloom/internal/loa"
)

// picture draws pixels, density of them for each unit of the layout.
type picture struct {
	density float64

	img   *image.RGBA
	ras   *vector.Rasterizer
	next  [][]point // shapes of the next coat of paint, in pixels
	fonts [2]*sfnt.Font
	faces map[faceKey]font.Face
	buf   sfnt.Buffer
}

type faceKey struct {
	font int
	size float64
}

func newPicture(w, h, density int) (*picture, error) {
	latin, chinese, err := loa.Fonts()
	if err != nil {
		return nil, err
	}
	return &picture{density: float64(density), img: image.NewRGBA(image.Rect(0, 0, w*density, h*density)), ras: vector.NewRasterizer(0, 0), fonts: [2]*sfnt.Font{latin, chinese}, faces: map[faceKey]font.Face{}}, nil
}

// paint covers what lies inside the shapes given to path since the last time.
// Only the part of the picture around them is touched: a line with hundreds of
// gaps has hundreds of pieces, and the whole picture for each took minutes.
func (p *picture) paint(c color.NRGBA) {
	low, high := point{math.Inf(1), math.Inf(1)}, point{math.Inf(-1), math.Inf(-1)}
	for _, shape := range p.next {
		for _, q := range shape {
			low.x, low.y, high.x, high.y = min(low.x, q.x), min(low.y, q.y), max(high.x, q.x), max(high.y, q.y)
		}
	}
	if len(p.next) > 0 {
		area := image.Rect(int(math.Floor(low.x)), int(math.Floor(low.y)), int(math.Ceil(high.x)), int(math.Ceil(high.y))).Intersect(p.img.Bounds())
		if !area.Empty() {
			p.ras.Reset(area.Dx(), area.Dy())
			p.ras.DrawOp = draw.Over
			for _, shape := range p.next {
				for i, q := range shape {
					x, y := float32(q.x-float64(area.Min.X)), float32(q.y-float64(area.Min.Y))
					if i == 0 {
						p.ras.MoveTo(x, y)
					} else {
						p.ras.LineTo(x, y)
					}
				}
				p.ras.ClosePath()
			}
			p.ras.Draw(p.img, area, image.NewUniform(c), image.Point{})
		}
	}
	p.next = p.next[:0]
}

func (p *picture) path(shape []point) {
	pixels := make([]point, len(shape))
	for i, q := range shape {
		pixels[i] = point{q.x * p.density, q.y * p.density}
	}
	p.next = append(p.next, pixels)
}

func (p *picture) fill(shape []point, c color.NRGBA) {
	p.path(shape)
	p.paint(c)
}

// stroke draws each piece as a rectangle and each corner as a small disc. All
// shapes turn the same way round, because opposite ones would cancel out where
// they overlap.
func (p *picture) stroke(line []point, width float64, c color.NRGBA) {
	r := width / 2
	for i := 1; i < len(line); i++ {
		a, b := line[i-1], line[i]
		dx, dy := b.x-a.x, b.y-a.y
		long := math.Hypot(dx, dy)
		if long == 0 {
			continue
		}
		nx, ny := -dy/long*r, dx/long*r
		p.path([]point{{a.x + nx, a.y + ny}, {a.x - nx, a.y - ny}, {b.x - nx, b.y - ny}, {b.x + nx, b.y + ny}})
		if i > 1 && width > 1 {
			disc := make([]point, 8)
			for j := range disc {
				turn := float64(j) * math.Pi / 4
				disc[j] = point{a.x + r*math.Cos(turn), a.y + r*math.Sin(turn)}
			}
			p.path(disc)
		}
	}
	p.paint(c)
}

func (p *picture) face(r rune, size float64) (font.Face, error) {
	key := faceKey{0, size}
	for i, f := range p.fonts {
		if n, err := f.GlyphIndex(&p.buf, r); err == nil && n != 0 {
			key.font = i
			break
		}
	}
	if p.faces[key] == nil {
		f, err := opentype.NewFace(p.fonts[key.font], &opentype.FaceOptions{Size: size * p.density, DPI: 72, Hinting: font.HintingNone})
		if err != nil {
			return nil, err
		}
		p.faces[key] = f
	}
	return p.faces[key], nil
}

func (p *picture) text(x, y, size, align float64, c color.NRGBA, s string) {
	long := fixed.Int26_6(0)
	for _, r := range s {
		if f, err := p.face(r, size); err == nil {
			adv, _ := f.GlyphAdvance(r)
			long += adv
		}
	}
	at := fixed.Point26_6{X: fixed.Int26_6(x*p.density*64) - fixed.Int26_6(float64(long)*align), Y: fixed.Int26_6(y * p.density * 64)}
	for _, r := range s {
		f, err := p.face(r, size)
		if err != nil {
			continue
		}
		d := font.Drawer{Dst: p.img, Src: image.NewUniform(c), Face: f, Dot: at}
		d.DrawString(string(r))
		at = d.Dot
	}
}

func (p *picture) finish(w io.Writer) error {
	return (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(w, p.img)
}

// vectors writes SVG. It holds no script and refers to nothing outside.
type vectors struct{ body strings.Builder }

func paint(kind string, c color.NRGBA) string {
	s := fmt.Sprintf(`%s="#%02x%02x%02x"`, kind, c.R, c.G, c.B)
	if c.A < 255 {
		s += fmt.Sprintf(` %s-opacity="%.2f"`, kind, float64(c.A)/255)
	}
	return s
}

func coordinates(shape []point) string {
	var b strings.Builder
	for i, p := range shape {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%.1f,%.1f", p.x, p.y)
	}
	return b.String()
}

func (v *vectors) fill(shape []point, c color.NRGBA) {
	fmt.Fprintf(&v.body, `<polygon points="%s" %s/>`+"\n", coordinates(shape), paint("fill", c))
}

func (v *vectors) stroke(line []point, width float64, c color.NRGBA) {
	fmt.Fprintf(&v.body, `<polyline points="%s" fill="none" %s stroke-width="%g" stroke-linejoin="round"/>`+"\n", coordinates(line), paint("stroke", c), width)
}

func (v *vectors) text(x, y, size, align float64, c color.NRGBA, s string) {
	anchor := map[float64]string{0: "start", 0.5: "middle", 1: "end"}[align]
	fmt.Fprintf(&v.body, `<text x="%.1f" y="%.1f" font-size="%g" text-anchor="%s" %s>`, x, y, size, anchor, paint("fill", c))
	_ = xml.EscapeText(&v.body, []byte(s))
	v.body.WriteString("</text>\n")
}

func (v *vectors) finish(w io.Writer) error {
	_, err := fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %[1]d %[2]d" font-family="ui-sans-serif, system-ui, 'Noto Sans', sans-serif">
%s</svg>
`, width, height, v.body.String())
	return err
}

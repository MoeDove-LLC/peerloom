// Package loa draws letters of authority as PDF. A letter lets a member order
// a cross-connect to one position on the exchange's patch panel.
package loa

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"strings"
	"time"
	"unicode"

	"codeberg.org/go-pdf/fpdf"
	"github.com/boombuler/barcode/qr"
)

type Letter struct {
	Language        string // English, Chinese or Both
	Reference       string
	Exchange        string
	Address         string
	Member          string
	Issued, Expires time.Time
	Facility        string
	Rack            string
	Panel           string
	Port            string
	Cable           string
	Email, Phone    string
	Terms, Footer   string // Terms replaces the standard conditions
	URL             string
	Logo            []byte // from Logo
	Sample          bool   // marks a preview so nobody mistakes it for a real one
}

// Page geometry in millimetres.
const (
	pageW, pageH = 210.0, 297.0
	left, right  = 22.0, 188.0
	bottom       = 274.5
	width        = right - left
	pt           = 0.352778 // millimetres in a point
)

type rgb struct{ r, g, b int }

var (
	ink   = rgb{27, 37, 35}
	muted = rgb{88, 102, 98}
	brand = rgb{24, 92, 88}
	hair  = rgb{205, 214, 211}
	amber = rgb{176, 104, 20}
	sand  = rgb{251, 246, 236}
	faint = rgb{226, 231, 229}
)

type style struct {
	size  float64
	color rgb
	bold  bool
}

var (
	body    = style{10, ink, false}
	small   = style{8.5, muted, false}
	heading = style{11.5, brand, true}
)

type sheet struct {
	*fpdf.Fpdf
	glyphs
	l    Letter
	y    float64
	lead float64 // closer than 1 when the lines move together
	err  error
}

// Render returns the letter as a PDF document. When little is missing for one
// page, the lines move closer together: a second page that holds nothing but
// the code to check gets lost at the door.
func Render(l Letter) ([]byte, error) {
	var first []byte
	for _, lead := range []float64{1, 0.95, 0.9, 0.86} {
		out, pages, err := render(l, lead)
		if err != nil || pages == 1 {
			return out, err
		}
		if first == nil {
			first = out
		}
	}
	return first, nil
}

func render(l Letter, lead float64) ([]byte, int, error) {
	fs, err := faces()
	if err != nil {
		return nil, 0, err
	}
	for _, s := range []*string{&l.Reference, &l.Exchange, &l.Address, &l.Member, &l.Facility, &l.Rack, &l.Panel, &l.Port, &l.Cable, &l.Email, &l.Phone, &l.Terms, &l.Footer} {
		*s = clean(*s)
	}
	p := fpdf.New("P", "mm", "A4", "")
	p.SetAutoPageBreak(false, 0)
	p.SetMargins(0, 0, 0)
	for _, f := range fs {
		p.AddUTF8FontFromBytes(f.name, "", f.data)
	}
	title := "LoA - " + l.Reference + " - " + l.Issued.Format(time.DateOnly)
	p.SetTitle(title, true)
	p.SetAuthor(l.Exchange, true)
	p.SetCreator("Peerloom", true)
	p.SetProducer("Peerloom", true)
	p.SetCreationDate(l.Issued)
	p.SetModificationDate(l.Issued)
	s := &sheet{Fpdf: p, glyphs: glyphs{faces: fs, seen: map[rune]glyph{}}, l: l, lead: lead}
	s.page()
	s.head()
	s.grant()
	s.place()
	s.warning()
	s.terms()
	s.verify()
	if s.err != nil {
		return nil, 0, s.err
	}
	var out bytes.Buffer
	if err := p.Output(&out); err != nil {
		return nil, 0, err
	}
	return out.Bytes(), p.PageNo(), nil
}

// page starts a page with its footer, and the sample mark below everything.
func (s *sheet) page() {
	s.AddPage()
	if s.l.Sample {
		s.TransformBegin()
		s.TransformRotate(50, pageW/2, pageH/2)
		mark := style{50, faint, true}
		text := s.l.say("sample")
		if s.l.Language == Both {
			mark.size = 36
		}
		s.text((pageW-s.wide(text, mark.size))/2, pageH/2, mark, text)
		s.TransformEnd()
	}
	s.fill(brand)
	s.Rect(0, 0, pageW, 3, "F")
	s.rule(279, hair)
	y := 283.0
	if s.PageNo() > 1 || s.l.Footer == "" {
		s.text(left, y, small, s.l.Reference)
	}
	page := s.l.say("page") + " " + string(rune('0'+min(s.PageNo(), 9)))
	s.text(right-s.wide(page, small.size), y, small, page)
	if s.PageNo() == 1 {
		for i, line := range s.wrap(s.l.Footer, small.size-1, width-32) {
			if i < 3 {
				s.text(left, y+float64(i)*3.6, style{small.size - 1, muted, false}, line)
			}
		}
	}
	s.y = 18
}

// down goes down by h millimetres, or by less when the lines are closer.
func (s *sheet) down(h float64) { s.y += h * s.lead }

// room moves to a new page when h millimetres no longer fit.
func (s *sheet) room(h float64) {
	if s.y+h > bottom {
		s.page()
	}
}

func (s *sheet) head() {
	top := s.y
	x, y := left, top
	if len(s.l.Logo) > 0 {
		info := s.RegisterImageOptionsReader("logo", fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(s.l.Logo))
		if s.Ok() {
			w, h := 60.0, 60.0*info.Height()/info.Width()
			if h > 16 {
				w, h = 16*info.Width()/info.Height(), 16
			}
			s.ImageOptions("logo", x, y-3, w, h, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
			y += h + 3
		}
	}
	y += 3
	for _, line := range s.wrap(s.l.Exchange, 11, 92) {
		s.text(x, y, style{11, ink, true}, line)
		y += 5
	}
	for i, line := range s.wrap(s.l.Address, small.size, 92) {
		if i < 6 {
			s.text(x, y, small, line)
			y += 4
		}
	}
	// Key facts sit at the right, one per line.
	fy := top + 3
	for _, f := range [][2]string{{"reference", s.l.Reference}, {"issued", Date(s.l.Issued, s.l.Language)}, {"expires", Date(s.l.Expires, s.l.Language)}} {
		s.text(125, fy, small, s.l.say(f[0]))
		s.text(right-s.wide(f[1], 10), fy, style{10, ink, f[0] == "reference"}, f[1])
		s.rule2(125, right, fy+2.4, hair)
		fy += 7.5
	}
	s.y = max(y, fy) + 7.5
	s.text(left, s.y, style{23, ink, true}, s.l.say("title"))
	s.y += 8
}

func (s *sheet) grant() {
	s.text(left, s.y, small, s.l.say("for"))
	s.down(6)
	for _, line := range s.wrap(s.l.Member, 14, width) {
		s.text(left, s.y, style{14, brand, true}, line)
		s.down(6.5)
	}
	s.down(1)
	for _, p := range s.l.long("grant") {
		s.paragraph(left, width, body, p)
	}
	s.down(3)
}

func (s *sheet) place() {
	s.section("where")
	const label = 52.0
	rows := [][2]string{{"facility", s.l.Facility}, {"rack", s.l.Rack}, {"panel", s.l.Panel}, {"port", s.l.Port}, {"cable", s.l.Cable}}
	s.rule(s.y-3, brand)
	for _, r := range rows {
		lines := s.wrap(r[1], 11, width-label)
		s.room((float64(len(lines))*5 + 3) * s.lead)
		s.down(1.4)
		s.text(left, s.y, small, s.l.say(r[0]))
		for _, line := range lines {
			s.text(left+label, s.y, style{11, ink, r[0] == "port" || r[0] == "panel"}, line)
			s.down(5)
		}
		s.rule(s.y-2.7, hair)
		s.down(1.2)
	}
	s.down(1)
}

func (s *sheet) warning() {
	const pad = 5.0
	var lines []string
	for _, p := range s.l.before() {
		lines = append(lines, s.wrap(p, body.size, width-2*pad)...)
	}
	var contact []string
	for _, v := range []string{s.l.Phone, s.l.Email} {
		if v != "" {
			contact = append(contact, v)
		}
	}
	if len(contact) > 0 {
		lines = append(lines, s.wrap(s.l.say("contact")+": "+strings.Join(contact, "   "), body.size, width-2*pad)...)
	}
	h := (float64(len(lines))*4.9 + 10) * s.lead
	s.room(h)
	s.fill(sand)
	s.Rect(left, s.y-3, width, h, "F")
	s.fill(amber)
	s.Rect(left, s.y-3, 1.2, h, "F")
	s.down(3)
	s.text(left+pad, s.y, style{11, amber, true}, s.l.say("before"))
	s.down(5.6)
	for _, line := range lines {
		s.text(left+pad, s.y, body, line)
		s.down(4.9)
	}
	s.down(6.5)
}

func (s *sheet) terms() {
	s.section("terms")
	texts := s.l.long("termsText")
	if s.l.Terms != "" {
		texts = []string{s.l.fill(s.l.Terms)}
	}
	for _, t := range texts {
		for _, line := range strings.Split(t, "\n") {
			if line = strings.TrimSpace(line); line == "" {
				continue
			}
			s.room(5 * s.lead)
			s.fill(muted)
			s.Rect(left+0.6, s.y-1.7, 1, 1, "F")
			s.paragraph(left+5, width-5, style{9, ink, false}, line)
		}
	}
	s.down(2)
}

func (s *sheet) verify() {
	const side = 25.0
	code, err := qr.Encode(s.l.URL, qr.M, qr.Auto)
	if err != nil {
		s.err = errors.Join(s.err, err)
		return
	}
	s.room(side)
	s.rule(s.y-3, hair)
	s.down(3)
	top := s.y
	b := code.Bounds()
	cell := side / float64(b.Dx())
	s.fill(ink)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			n := 0
			for x+n < b.Max.X && color.GrayModel.Convert(code.At(x+n, y)).(color.Gray).Y < 128 {
				n++
			}
			if n > 0 {
				s.Rect(right-side+float64(x-b.Min.X)*cell, top-3+float64(y-b.Min.Y)*cell, float64(n)*cell, cell, "F")
				x += n
			}
		}
	}
	w := width - side - 8
	s.text(left, s.y+1, heading, s.l.say("verify"))
	s.down(6.5)
	for _, p := range s.l.long("verifyText") {
		s.paragraph(left, w, style{9, ink, false}, p)
	}
	for _, line := range s.wrap(s.l.URL, 8.5, w) {
		s.text(left, s.y+0.6, style{8.5, brand, false}, line)
		s.LinkString(left, s.y-2.6, s.wide(line, 8.5), 4.2, s.l.URL)
		s.down(4.2)
	}
}

func (s *sheet) section(key string) {
	s.room(20 * s.lead)
	s.text(left, s.y, heading, s.l.say(key))
	s.down(6)
}

func (s *sheet) paragraph(x, w float64, st style, text string) {
	step := st.size * pt * 1.42
	for _, line := range s.wrap(text, st.size, w) {
		s.room(step * s.lead)
		s.text(x, s.y, st, line)
		s.down(step)
	}
	s.down(0.7)
}

func (s *sheet) fill(c rgb) { s.SetFillColor(c.r, c.g, c.b) }

func (s *sheet) rule(y float64, c rgb) { s.rule2(left, right, y, c) }
func (s *sheet) rule2(x1, x2, y float64, c rgb) {
	s.SetDrawColor(c.r, c.g, c.b)
	s.SetLineWidth(0.2)
	s.Line(x1, y, x2, y)
}

// text draws one line with its baseline at y, changing font where needed.
func (s *sheet) text(x, y float64, st style, text string) {
	s.SetTextColor(st.color.r, st.color.g, st.color.b)
	if st.bold { // outlining the letters saves embedding a second weight
		s.SetDrawColor(st.color.r, st.color.g, st.color.b)
		s.SetLineWidth(st.size * pt * 0.028)
		s.SetTextRenderingMode(2)
		defer s.SetTextRenderingMode(0)
	}
	var run strings.Builder
	at, start, now := x, x, -1
	flush := func() {
		if run.Len() > 0 {
			s.SetFont(s.faces[now].name, "", st.size)
			s.Text(start, y, run.String())
			run.Reset()
		}
	}
	for _, r := range text {
		g, err := s.find(r)
		if err != nil {
			s.err = errors.Join(s.err, err)
			return
		}
		if g.face != now {
			flush()
			start, now = at, g.face
		}
		run.WriteRune(g.r)
		at += g.width * st.size * pt
	}
	flush()
}

func (s *sheet) wide(text string, size float64) (w float64) {
	for _, r := range text {
		g, err := s.find(r)
		s.err = errors.Join(s.err, err)
		w += g.width * size * pt
	}
	return w
}

// wrap breaks text into lines. Chinese may break between any two characters,
// except next to punctuation that belongs to its neighbour.
func (s *sheet) wrap(text string, size, w float64) []string {
	var out []string
	for _, part := range strings.Split(strings.TrimSpace(text), "\n") {
		rs := []rune(strings.TrimSpace(part))
		if len(rs) == 0 {
			continue
		}
		start, cut, used := 0, 0, 0.0
		for i := 0; i < len(rs); i++ {
			if i > start && breaks(rs[i-1], rs[i]) {
				cut = i
			}
			used += s.wide(string(rs[i]), size)
			if used > w && i > start && !unicode.IsSpace(rs[i]) {
				if cut <= start {
					cut = i
				}
				out = append(out, strings.TrimRight(string(rs[start:cut]), " "))
				start, used = cut, s.wide(string(rs[cut:i+1]), size)
			}
		}
		out = append(out, strings.TrimRight(string(rs[start:]), " "))
	}
	return out
}

func breaks(prev, next rune) bool {
	if unicode.IsSpace(next) {
		return false
	}
	if unicode.IsSpace(prev) || prev == '/' {
		return true
	}
	wide := func(r rune) bool { return r >= 0x2E80 && r <= 0xFFEF }
	return (wide(prev) || wide(next)) && !strings.ContainsRune("，。、；：？！）》」』】〉,.;:?!)]}", next) && !strings.ContainsRune("（《「『【〈([{", prev)
}

var ErrLogo = errors.New("the logo must be a PNG or JPEG of at most 4 megapixels")

// Logo checks an uploaded picture and rewrites it as a plain PNG, so only
// pixels ever reach the PDF. The size is checked before anything is decoded.
func Logo(data []byte) ([]byte, error) {
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || c.Width < 1 || c.Height < 1 || c.Width > 4_000_000/c.Height {
		return nil, ErrLogo
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrLogo
	}
	dst := image.NewNRGBA(image.Rect(0, 0, c.Width, c.Height))
	draw.Draw(dst, dst.Bounds(), src, src.Bounds().Min, draw.Src)
	var out bytes.Buffer
	err = png.Encode(&out, dst)
	return out.Bytes(), err
}

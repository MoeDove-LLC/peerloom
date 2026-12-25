package logo

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"
)

func encoded(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// drawn is a see-through picture with a filled middle.
func drawn(w, h, margin int, c color.Color) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds().Inset(margin), image.NewUniform(c), image.Point{}, draw.Src)
	return img
}

func TestMemberLogoIs80High(t *testing.T) {
	for _, c := range [][3]int{{400, 160, 200}, {800, 80, 800}, {30, 40, 60}, {4000, 4000, 80}, {1, 4000, 1}, {333, 100, 266}} {
		p, err := Member(encoded(t, drawn(c[0], c[1], 0, color.Black)))
		if err != nil {
			t.Fatal(c, err)
		}
		got, err := png.Decode(bytes.NewReader(p.PNG))
		if err != nil || got.Bounds() != image.Rect(0, 0, c[2], 80) || p.Width != c[2] || p.Height != 80 {
			t.Errorf("%v became %v: %dx%d %v", c, got.Bounds(), p.Width, p.Height, err)
		}
	}
}

func TestExchangeLogoIsNeverEnlarged(t *testing.T) {
	for _, c := range [][4]int{{100, 40, 100, 40}, {1536, 100, 768, 50}, {480, 480, 240, 240}} {
		if p, err := Exchange(encoded(t, drawn(c[0], c[1], 0, color.Black))); err != nil || p.Width != c[2] || p.Height != c[3] {
			t.Errorf("%v became %dx%d %v", c, p.Width, p.Height, err)
		}
	}
}

// A see-through edge must not darken: the colour of a pixel that nobody sees
// does not count.
func TestScalingKeepsColours(t *testing.T) {
	red := color.NRGBA{R: 200, G: 30, B: 40, A: 255}
	p, err := Member(encoded(t, drawn(640, 320, 101, red)))
	if err != nil {
		t.Fatal(err)
	}
	img, _ := png.Decode(bytes.NewReader(p.PNG))
	seen, half := 0, 0
	for y := range 80 {
		for x := range 160 {
			c := img.At(x, y).(color.NRGBA)
			if c.A == 0 {
				continue
			}
			if seen++; c.A < 255 {
				half++
			}
			if d := max(c.R, red.R) - min(c.R, red.R) + max(c.G, red.G) - min(c.G, red.G) + max(c.B, red.B) - min(c.B, red.B); c.A > 20 && d > 6 {
				t.Fatalf("pixel %d,%d is %v", x, y, c)
			}
		}
	}
	if seen < 3000 || seen > 3600 || half == 0 {
		t.Errorf("%d pixels to see, %d of them soft", seen, half)
	}
}

func TestEdge(t *testing.T) {
	img := drawn(10, 5, 0, color.Black) // 26 pixels in the outer frame
	for i, want := range []float64{0, 1. / 26, 2. / 26} {
		if got := edge(img); got != want {
			t.Errorf("%d pixels cleared: %v want %v", i, got, want)
		}
		img.Set(i, 0, color.Transparent)
	}
	img.Set(5, 2, color.Transparent) // inside
	img.Set(9, 4, color.NRGBA{A: 1}) // almost
	if got := edge(img); got != 3./26 {
		t.Errorf("inside and almost: %v", got)
	}
	for _, size := range []image.Point{{1, 1}, {1, 9}, {9, 1}, {2, 2}} {
		if got := edge(image.NewNRGBA(image.Rectangle{Max: size})); got != 1 {
			t.Errorf("%v: %v", size, got)
		}
	}
}

func TestBackdrop(t *testing.T) {
	white, black, blue := color.NRGBA{250, 250, 250, 255}, color.NRGBA{20, 20, 30, 255}, color.NRGBA{40, 130, 220, 255}
	both := drawn(100, 80, 10, blue)
	word := drawn(100, 20, 0, white) // like capital letters without a margin
	draw.Draw(word, image.Rect(0, 5, 30, 20), image.Transparent, image.Point{}, draw.Src)
	draw.Draw(word, image.Rect(60, 5, 100, 15), image.Transparent, image.Point{}, draw.Src)
	draw.Draw(both, image.Rect(60, 10, 90, 70), image.NewUniform(white), image.Point{}, draw.Src)
	for name, c := range map[string]struct {
		img  image.Image
		want string
	}{
		"black": {drawn(100, 80, 10, black), "light"}, "white": {drawn(100, 80, 10, white), "dark"}, "blue": {drawn(100, 80, 10, blue), ""},
		"own ground": {drawn(100, 80, 0, white), ""}, "blue with white letters": {both, "dark"},
		"white capitals": {word, "dark"},
	} {
		if p, err := Member(encoded(t, c.img)); err != nil || p.Backdrop != c.want {
			t.Errorf("%s: %q %v, want %q", name, p.Backdrop, err, c.want)
		}
	}
}

// claims is a small file whose header promises a picture of this size.
func claims(t *testing.T, w, h uint32) []byte {
	b := encoded(t, image.NewNRGBA(image.Rect(0, 0, 1, 1)))
	binary.BigEndian.PutUint32(b[16:], w)
	binary.BigEndian.PutUint32(b[20:], h)
	binary.BigEndian.PutUint32(b[29:], crc32.ChecksumIEEE(b[12:29]))
	return b
}

func TestHostileFiles(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, drawn(10, 10, 0, color.Black), nil); err != nil {
		t.Fatal(err)
	}
	good := encoded(t, drawn(40, 40, 0, color.Black))
	for name, c := range map[string]struct {
		data []byte
		want error
	}{
		"empty": {nil, ErrPNG}, "text": {[]byte("<svg onload=x>"), ErrPNG}, "jpeg": {jpg.Bytes(), ErrPNG}, "cut short": {good[:len(good)-20], ErrPNG},
		"too wide": {claims(t, MaxSide+1, 10), ErrSize}, "too high": {claims(t, 10, MaxSide+1), ErrSize}, "a bomb": {claims(t, 60000, 60000), ErrSize}, "less than it says": {claims(t, 4000, 4000), ErrPNG},
		"a line": {encoded(t, image.NewGray(image.Rect(0, 0, 4000, 79))), ErrShape},
	} {
		if _, err := Member(c.data); err != c.want {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// What somebody hides behind the picture does not come along.
	p, err := Member(append(bytes.Clone(good), "<script>alert(1)</script>"...))
	if err != nil || bytes.Contains(p.PNG, []byte("script")) {
		t.Errorf("something came along: %v", err)
	}
}

func chunk(kind string, data []byte) []byte {
	b := append(binary.BigEndian.AppendUint32(nil, uint32(len(data))), kind...)
	b = append(b, data...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[4:]))
}

// interlaced writes a picture in the seven passes of PNG, with 16 bits a colour.
func interlaced(img *image.NRGBA) []byte {
	var rows, head bytes.Buffer
	z := zlib.NewWriter(&rows)
	for _, p := range [][4]int{{0, 0, 8, 8}, {4, 0, 8, 8}, {0, 4, 4, 8}, {2, 0, 4, 4}, {0, 2, 2, 4}, {1, 0, 2, 2}, {0, 1, 1, 2}} {
		for y := p[1]; y < img.Rect.Dy(); y += p[3] {
			z.Write([]byte{0}) // no filter
			for x := p[0]; x < img.Rect.Dx(); x += p[2] {
				c := img.NRGBAAt(x, y)
				z.Write([]byte{c.R, c.R, c.G, c.G, c.B, c.B, c.A, c.A})
			}
		}
	}
	z.Close()
	binary.Write(&head, binary.BigEndian, []uint32{uint32(img.Rect.Dx()), uint32(img.Rect.Dy())})
	head.Write([]byte{16, 6, 0, 0, 1})
	return slices.Concat([]byte("\x89PNG\r\n\x1a\n"), chunk("IHDR", head.Bytes()), chunk("IDAT", rows.Bytes()), chunk("IEND", nil))
}

// The same picture gives the same logo, however its file is made. Of an animated
// one that is the first picture.
func TestEveryKindOfPNG(t *testing.T) {
	src := drawn(60, 40, 9, color.NRGBA{200, 30, 40, 255})
	plain := encoded(t, src)
	want, err := Member(plain)
	if err != nil {
		t.Fatal(err)
	}
	deep, few := image.NewNRGBA64(src.Rect), image.NewPaletted(src.Rect, color.Palette{color.NRGBA{}, color.NRGBA{200, 30, 40, 255}})
	draw.Draw(deep, src.Rect, src, image.Point{}, draw.Src)
	draw.Draw(few, src.Rect, src, image.Point{}, draw.Src)
	first := bytes.Index(plain, []byte("IDAT")) - 4
	animated := slices.Concat(plain[:first], chunk("acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0}), plain[first:len(plain)-12], chunk("fdAT", []byte("\x00\x00\x00\x01<script>")), plain[len(plain)-12:])
	for name, data := range map[string][]byte{"16 bits": encoded(t, deep), "palette": encoded(t, few), "interlaced": interlaced(src), "animated": animated} {
		if got, err := Member(data); err != nil || !bytes.Equal(got.PNG, want.PNG) || got.Edge != 1 {
			t.Errorf("%s: %dx%d %v", name, got.Width, got.Height, err)
		}
	}
	// Wherever a file ends too early, it is refused.
	for n := range plain {
		if _, err := Member(plain[:n]); err != ErrPNG {
			t.Fatalf("%d of %d bytes: %v", n, len(plain), err)
		}
	}
}

func TestLookKeepsTheFile(t *testing.T) {
	data := encoded(t, drawn(200, 80, 5, color.Black))
	if p, err := Look(data); err != nil || !bytes.Equal(p.PNG, data) || p.Width != 200 || p.Edge != 1 || p.Backdrop != "light" {
		t.Errorf("%+v %v", p, err)
	}
}

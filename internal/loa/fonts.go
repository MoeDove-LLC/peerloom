package loa

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Two fonts, because neither covers both scripts: the Chinese one lacks most
// accented Latin letters. Origin and licences are in font/SOURCES.txt.
var (
	//go:embed font/NotoSans-Regular.ttf.gz
	latinGz []byte
	//go:embed font/NotoSansSC-Regular.ttf.gz
	chineseGz []byte
)

type face struct {
	name string
	data []byte
	font *sfnt.Font
	unit fixed.Int26_6
}

const stand = '□' // printed for a character that neither font has

var faces = sync.OnceValues(func() ([]face, error) {
	out := []face{{name: "latin", data: latinGz}, {name: "chinese", data: chineseGz}}
	for i := range out {
		z, err := gzip.NewReader(bytes.NewReader(out[i].data))
		if err != nil {
			return nil, err
		}
		if out[i].data, err = io.ReadAll(z); err != nil {
			return nil, err
		}
		if out[i].font, err = sfnt.Parse(out[i].data); err != nil {
			return nil, err
		}
		out[i].unit = fixed.I(int(out[i].font.UnitsPerEm()))
	}
	return out, nil
})

// glyphs measures text and picks the font of each character. It is not safe
// for concurrent use, so every letter makes its own.
type glyphs struct {
	faces []face
	buf   sfnt.Buffer
	seen  map[rune]glyph
}
type glyph struct {
	r     rune
	face  int
	width float64 // in ems
}

func (g *glyphs) find(r rune) (glyph, error) {
	if v, ok := g.seen[r]; ok {
		return v, nil
	}
	v := glyph{r: r, face: -1}
	for i := range g.faces {
		if r > 0xFFFF { // the PDF library writes two-byte codes only
			break
		}
		if n, err := g.faces[i].font.GlyphIndex(&g.buf, r); err != nil {
			return v, err
		} else if n != 0 {
			adv, err := g.faces[i].font.GlyphAdvance(&g.buf, n, g.faces[i].unit, font.HintingNone)
			if err != nil {
				return v, err
			}
			v.face, v.width = i, float64(adv)/float64(g.faces[i].unit)
			break
		}
	}
	if v.face < 0 {
		sub, err := g.find(stand)
		if err != nil {
			return v, err
		}
		v = sub
	}
	g.seen[r] = v
	return v, nil
}

// clean drops control and direction characters, which would let a name
// rearrange or hide the text around it.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t' || r == '\u00a0':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar:
			return -1
		}
		return r
	}, s)
}

// Missing lists the characters that a letter would show as an empty box.
func Missing(texts ...string) (string, error) {
	fs, err := faces()
	if err != nil {
		return "", err
	}
	g := glyphs{faces: fs, seen: map[rune]glyph{}}
	var out strings.Builder
	for _, r := range clean(strings.Join(texts, "")) {
		v, err := g.find(r)
		if err != nil {
			return "", err
		}
		if r != '\n' && v.r != r && !strings.ContainsRune(out.String(), r) {
			out.WriteRune(r)
		}
	}
	return out.String(), nil
}

// Fonts returns the Latin and the Chinese font, for other pictures and papers.
func Fonts() (latin, chinese *sfnt.Font, err error) {
	fs, err := faces()
	if err != nil {
		return nil, nil, err
	}
	return fs[0].font, fs[1].font, nil
}

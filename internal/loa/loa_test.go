package loa

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sample(language string) Letter {
	img := image.NewRGBA(image.Rect(0, 0, 300, 80))
	for x := range 300 {
		for y := range 80 {
			img.Set(x, y, color.RGBA{24, uint8(80 + x/3), 88, 255})
		}
	}
	var logo bytes.Buffer
	png.Encode(&logo, img)
	return Letter{
		Language: language, Reference: "PPP-00042", Exchange: "上海示例交换中心 Example IX", Address: "1 Example Street\nDublin 2", Member: "Łódź网络科技有限公司",
		Issued: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), Expires: time.Date(2027, 2, 22, 0, 0, 0, 0, time.UTC),
		Facility: "North Campus 一号机房", Rack: "R-12", Panel: "PP-3", Port: "F1/F2", Cable: "Single-mode fibre / LC", Email: "noc@example.net", Phone: "+353 1 000 0000",
		Footer: "Example IX is a company limited by guarantee", URL: "https://ix.example.net/patch-panel-port/42/loa/verify/ABCDEFGHIJKLMNOPQRSTUVWXY", Logo: logo.Bytes(),
	}
}

func TestRender(t *testing.T) {
	for _, lang := range []string{English, Chinese, Both} {
		l := sample(lang)
		if lang == Both {
			l.Sample = true
		}
		b, err := Render(l)
		if err != nil {
			t.Fatal(lang, err)
		}
		if !bytes.HasPrefix(b, []byte("%PDF-")) || len(b) > 300_000 {
			t.Errorf("%s: %d bytes starting %q", lang, len(b), b[:8])
		}
		if n := bytes.Count(b, []byte("/Type /Page\n")); n != 1 {
			t.Errorf("%s: standard letter takes %d pages", lang, n)
		}
		if !bytes.Contains(b, []byte(l.URL)) {
			t.Errorf("%s: no link to the check page", lang)
		}
		// Set LOA_OUT to look at the result.
		if dir := os.Getenv("LOA_OUT"); dir != "" {
			if err := os.WriteFile(filepath.Join(dir, "loa-"+lang+".pdf"), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The registered name of a company is often long, and so are the names of places.
	full := sample(Both)
	full.Member, full.Facility, full.Address = "Pudong Example Network Technology Company Limited", "上海外高桥保税区第三数据中心 二号楼", "1 Example Street\nNorth Quarter\nDublin 2\nD02 XY45\nIreland"
	b, err := Render(full)
	if err != nil || bytes.Count(b, []byte("/Type /Page\n")) != 1 {
		t.Errorf("a letter with long names takes more than one page: %v", err)
	}
	if dir := os.Getenv("LOA_OUT"); dir != "" {
		os.WriteFile(filepath.Join(dir, "loa-full.pdf"), b, 0o600)
	}
	long := sample(English)
	long.Terms = strings.Repeat("A rather long condition for {member} that runs on and on. ", 200)
	if b, err := Render(long); err != nil || bytes.Count(b, []byte("/Type /Page\n")) < 2 {
		t.Errorf("long conditions should continue on another page: %v", err)
	}
}

// Nobody is told to call without a number or an address.
func TestContact(t *testing.T) {
	l := sample(Both)
	if s := strings.Join(l.before(), " "); !strings.Contains(s, "call us") || !strings.Contains(s, "联系我们") {
		t.Errorf("with a contact: %s", s)
	}
	l.Email, l.Phone = "", ""
	if s := strings.Join(l.before(), " "); strings.Contains(s, " us") || strings.Contains(s, "我们") || !strings.Contains(s, "whoever gave you") || !strings.Contains(s, "交给你的人") {
		t.Errorf("without a contact: %s", s)
	}
	if b, err := Render(l); err != nil || bytes.Count(b, []byte("/Type /Page\n")) != 1 {
		t.Errorf("without a contact it takes more than one page: %v", err)
	}
}

func TestMissing(t *testing.T) {
	got, err := Missing("Łódź 上海 Đại học", "한국 𠮷 한\u202e")
	if err != nil || got != "한국𠮷" {
		t.Errorf("%q %v", got, err)
	}
}

func TestWrap(t *testing.T) {
	fs, err := faces()
	if err != nil {
		t.Fatal(err)
	}
	s := &sheet{glyphs: glyphs{faces: fs, seen: map[rune]glyph{}}}
	for _, text := range []string{"上海网络有限公司，北京网络有限公司。（广州）", "one two three four-five " + strings.Repeat("x", 60)} {
		lines := s.wrap(text, 10, 30)
		for _, l := range lines {
			if w := s.wide(l, 10); w > 30 {
				t.Errorf("%q is %.1f mm wide", l, w)
			}
			if strings.ContainsAny(string([]rune(l)[0]), "，。）") || strings.HasSuffix(l, "（") {
				t.Errorf("punctuation left alone: %q", l)
			}
		}
		strip := func(s string) string { return strings.ReplaceAll(s, " ", "") }
		if strip(strings.Join(lines, "")) != strip(text) {
			t.Errorf("text lost: %q", lines)
		}
	}
}

func TestLogo(t *testing.T) {
	var huge bytes.Buffer
	png.Encode(&huge, image.NewGray(image.Rect(0, 0, 5000, 1000)))
	for name, b := range map[string][]byte{"text": []byte("<svg onload=x>"), "empty": nil, "too many pixels": huge.Bytes(), "cut short": sample(English).Logo[:60]} {
		if _, err := Logo(b); err != ErrLogo {
			t.Errorf("%s: %v", name, err)
		}
	}
	out, err := Logo(sample(English).Logo)
	if err != nil || len(out) == 0 {
		t.Error(err)
	}
}

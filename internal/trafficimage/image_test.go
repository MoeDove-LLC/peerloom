package trafficimage

import (
	"bytes"
	"encoding/xml"
	"errors"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"peerloom/internal/traffic"
)

func sample(dark bool) Chart {
	from := time.Date(2026, 5, 1, 6, 0, 0, 0, time.UTC).Unix()
	c := Chart{Title: "Example Net · 示例交换中心 <IX>", Subtitle: "Traffic, average of 5 minutes", In: "In", Out: "Out", Columns: [4]string{"Highest", "Average", "95th percentile", "Latest"}, Empty: "No values yet",
		From: from, To: from + 86400, Step: 300, Percentile: [2]float64{8.1e9, 3.4e9}, Unit: "bit/s", Dark: dark}
	for t := from + 300; t <= c.To; t += 300 {
		if hour := (t - from) / 3600; hour == 9 || hour == 10 {
			continue // a gap
		}
		turn := float64(t-from) / 86400 * 2 * math.Pi
		in, out := 5e9*(1.2-math.Cos(turn))+2e8*math.Sin(turn*37), 2.1e9*(1.3-math.Cos(turn))+1e8*math.Sin(turn*61)
		c.Points = append(c.Points, traffic.Point{Time: t, In: in, Out: out, MaxIn: in, MaxOut: out, Seconds: 300, Whole: 1})
	}
	return c
}

func TestPictures(t *testing.T) {
	for _, dark := range []bool{false, true} {
		const density = 2
		var b bytes.Buffer
		c := sample(dark)
		c.Dense = true
		if err := c.PNG(&b); err != nil {
			t.Fatal(err)
		}
		if dir := os.Getenv("CHART_SAMPLES"); dir != "" {
			os.WriteFile(dir+map[bool]string{false: "/light.png", true: "/dark.png"}[dark], b.Bytes(), 0o600)
		}
		if b.Len() > 200_000 {
			t.Errorf("the picture takes %d bytes", b.Len())
		}
		img, err := png.Decode(&b)
		if err != nil {
			t.Fatal(err)
		}
		// Both lines are there, and nothing is drawn across the gap.
		seen := map[color.NRGBA]int{}
		x := func(hour float64) int { return int((left + hour/24*(width-left-right)) * density) }
		look := func(from, to int) map[color.NRGBA]int {
			seen = map[color.NRGBA]int{}
			for x := from; x < to; x++ {
				for y := (top + 1) * density; y < (base-1)*density; y++ {
					seen[color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)]++
				}
			}
			return seen
		}
		hue := light
		if dark {
			hue = darkPalette()
		}
		if all := look(x(0), x(9)); all[hue.in] < 200 || all[hue.out] < 200 {
			t.Errorf("dark %v: %d and %d pixels of the lines", dark, all[hue.in], all[hue.out])
		}
		if gap := look(x(9.2), x(10.8)); gap[hue.in]+gap[hue.out] > 0 {
			t.Errorf("dark %v: a line crosses the gap", dark)
		}
	}
}

// The loop variable hides the palette of the same name.
func darkPalette() colours { return dark }

func TestVectors(t *testing.T) {
	var b bytes.Buffer
	if err := sample(false).SVG(&b); err != nil {
		t.Fatal(err)
	}
	text := b.String()
	for d := xml.NewDecoder(&b); ; {
		if _, err := d.Token(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(text, "&lt;IX&gt;") || strings.Contains(text, "NaN") || strings.Count(text, "<polyline") < 8 {
		t.Error(text)
	}
	c := sample(false)
	c.Points = nil
	b.Reset()
	if err := c.SVG(&b); err != nil || !strings.Contains(b.String(), "No values yet") {
		t.Errorf("empty chart: %v %s", err, b.String())
	}
}

// The name of the exchange ends the title. A long name of a member before it
// is cut and does not run out of the picture, in either script.
func TestLongTitles(t *testing.T) {
	for _, name := range []string{strings.Repeat("示例网络科技有限公司", 9), strings.Repeat("WORLDWIDE NETWORKS ", 6), strings.Repeat("an example of a name ", 6)} {
		c := sample(false)
		c.Title = name
		var b bytes.Buffer
		if err := c.PNG(&b); err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(&b)
		if err != nil {
			t.Fatal(err)
		}
		last := 0
		for y := range 34 {
			for x := range width {
				if color.NRGBAModel.Convert(img.At(x, y)) != light.paper {
					last = max(last, x)
				}
			}
		}
		if last > width-right || last < width/2 {
			t.Errorf("%s: the title ends at %d of %d", name, last, width)
		}
	}
	if s := "Example Net · 示例交换中心"; shorten(s, 49) != s {
		t.Error("a short title was cut")
	}
}

// The name of a partner stands before the numbers and does not run into them.
func TestLongPartners(t *testing.T) {
	for _, name := range []string{"Received from " + strings.Repeat("an example of a name ", 6), "接收自 " + strings.Repeat("示例网络科技有限公司", 9), "In (towards the exchange)", "流入（到交换中心）"} {
		c := sample(false)
		c.In = name
		var b bytes.Buffer
		if err := c.PNG(&b); err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(&b)
		if err != nil {
			t.Fatal(err)
		}
		for y := 296; y < 312; y++ {
			for x := 301; x < 304; x++ { // "10.1 Gbit/s" begins after that
				if color.NRGBAModel.Convert(img.At(x, y)) != light.paper {
					t.Fatalf("%s reaches %d", name, x)
				}
			}
		}
		if short := len([]rune(name)) < 26; short != (shorten(name, 16) == name) {
			t.Errorf("%s becomes %s", name, shorten(name, 16))
		}
	}
}

// Every gap cuts the lines into more pieces. Whoever may see the picture could
// otherwise keep the server busy for minutes with a single request.
func TestPictureWithManyGaps(t *testing.T) {
	c := sample(false)
	c.Points, c.From = nil, c.To-3000*300
	for i := range int64(3000) {
		if i%3 != 2 {
			c.Points = append(c.Points, traffic.Point{Time: c.From + (i+1)*300, In: float64(i%97) * 1e7, Out: float64(i%53) * 1e7, Seconds: 300, Whole: 1})
		}
	}
	began := time.Now()
	if err := c.PNG(io.Discard); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("a picture with 1000 gaps took %s", took)
	}
}

// A device without packet counters: there are periods, but nothing is known.
func TestPictureOfUnknownValues(t *testing.T) {
	c := sample(false)
	for i := range c.Points {
		p := &c.Points[i]
		p.In, p.Out, p.MaxIn, p.MaxOut = math.NaN(), math.NaN(), math.NaN(), math.NaN()
	}
	var b bytes.Buffer
	if err := c.SVG(&b); err != nil || !strings.Contains(b.String(), "No values yet") {
		t.Errorf("%v %s", err, b.String())
	}
}

func TestFormat(t *testing.T) {
	for _, c := range []struct {
		v, scale float64
		unit     string
		want     string
	}{{0, 0, "bit/s", "0 bit/s"}, {999, 999, "bit/s", "999 bit/s"}, {1234, 1234, "bit/s", "1.23 kbit/s"}, {8.1e9, 8.1e9, "bit/s", "8.1 Gbit/s"}, {123456e6, 123456e6, "bit/s", "123 Gbit/s"}, {5e8, 2e9, "", "0.5 G"}, {0, 2e9, "", "0"}, {999.6e6, 999.6e6, "bit/s", "1 Gbit/s"}, {3.2e18, 3.2e18, "bit/s", "3.2 Ebit/s"}, {0.25, 0.25, "/s", "0.25 /s"}, {1.0 / 3600, 0.0033, "/s", "0.00028 /s"}, {0.0999, 1, "/s", "0.1 /s"}, {math.NaN(), 1, "/s", "–"}} {
		if got := Format(c.v, c.scale, c.unit); got != c.want {
			t.Errorf("%v: %q want %q", c.v, got, c.want)
		}
	}
	for highest, want := range map[float64]float64{0: 1, 7: 2, 9.5e9: 2.5e9, 1e6: 250000, 1.1e6: 5e5, math.NaN(): 1} {
		if got := Tick(highest, 4); math.Abs(got-want) > want/1e6 {
			t.Errorf("tick for %v: %v want %v", highest, got, want)
		}
	}
}

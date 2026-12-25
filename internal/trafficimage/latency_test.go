package trafficimage

import (
	"bytes"
	"encoding/xml"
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

func latencySample(dark bool) Latency {
	from := time.Date(2026, 5, 1, 6, 0, 0, 0, time.UTC).Unix()
	c := Latency{Title: "192.0.2.1 · Peering LAN · 示例交换中心 <IX>", Subtitle: "Answers to ping", Columns: [4]string{"Fastest", "Median", "Slowest", "Lost"}, Median: "Median", Band: "Fastest to slowest answer", Lost: "Requests without an answer", Empty: "No values yet",
		From: from, To: from + 86400, Step: 300, Dark: dark}
	nan := math.NaN()
	for t := from + 300; t <= c.To; t += 300 {
		turn := float64(t-from) / 86400 * 2 * math.Pi
		x := traffic.Answers{Time: t, Rounds: 1, Sent: 20, Received: 20, Median: 400 + 60*math.Sin(turn)}
		x.Low, x.High = x.Median*0.8, x.Median*1.5
		switch hour := (t - from) / 3600; {
		case hour == 9 || hour == 10:
			continue // not measured
		case hour == 15:
			x.Received, x.Low, x.Median, x.High = 0, nan, nan, nan
		case hour == 20:
			x.Received, x.High = 15, 30_000
		}
		c.Points = append(c.Points, x)
	}
	return c
}

func TestLatencyPicture(t *testing.T) {
	for _, x := range []struct {
		dark bool
		ink  colours
	}{{false, light}, {true, dark}} {
		dark := x.dark
		c := latencySample(dark)
		var b bytes.Buffer
		if err := c.PNG(&b); err != nil {
			t.Fatal(err)
		}
		if dir := os.Getenv("CHART_SAMPLES"); dir != "" {
			os.WriteFile(dir+map[bool]string{false: "/latency-light.png", true: "/latency-dark.png"}[dark], b.Bytes(), 0o600)
		}
		img, err := png.Decode(&b)
		if err != nil {
			t.Fatal(err)
		}
		// How many pixels of a colour, or nearly so at an edge, are in the middle of an hour.
		near := func(a, b uint8) bool { return max(a, b)-min(a, b) < 24 }
		count := func(hour float64, from, to int, hue color.NRGBA) (n int) {
			x := int(left + hour/24*(width-left-right))
			for y := from; y < to; y++ {
				if c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA); near(c.R, hue.R) && near(c.G, hue.G) && near(c.B, hue.B) {
					n++
				}
			}
			return n
		}
		line, bad := x.ink.in, map[bool]color.NRGBA{false: lostLight, true: lostDark}[dark]
		for _, x := range []struct {
			hour       float64
			line, lost bool
		}{{5.5, true, false}, {10, false, false}, {15.5, false, true}, {20.5, true, true}} {
			if got := count(x.hour, top, latencyBase, line) > 0; got != x.line {
				t.Errorf("dark %v, %g o'clock: line %v", dark, x.hour, got)
			}
			if got := count(x.hour, stripTop+2, base-1, bad) > 0; got != x.lost {
				t.Errorf("dark %v, %g o'clock: lost %v", dark, x.hour, got)
			}
		}
		if all, some := count(15.5, stripTop, base, bad), count(20.5, stripTop, base, bad); some < 5 || some > all/3 {
			t.Errorf("a quarter lost shows as %d of %d", some, all)
		}
	}
	if got := Ceiling(latencySample(false).Points); got != 4*460 {
		t.Errorf("one slow hour stretches the chart to %g", got)
	}
}

func TestLatencyVectors(t *testing.T) {
	var b bytes.Buffer
	if err := latencySample(false).SVG(&b); err != nil {
		t.Fatal(err)
	}
	for d := xml.NewDecoder(bytes.NewReader(b.Bytes())); ; {
		if _, err := d.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"192.0.2.1 · Peering LAN · 示例交换中心 &lt;IX&gt;", ">0.397 ms<", ">30 ms<", "Requests without an answer"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %s", want)
		}
	}
	c := latencySample(false)
	c.Points, b = nil, bytes.Buffer{}
	if err := c.SVG(&b); err != nil || !strings.Contains(b.String(), "No values yet") {
		t.Errorf("without values: %v", err)
	}
}
